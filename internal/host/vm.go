// VM implements the "vm" Host Adapter mode: provision a local VM via
// libvirt (cloud-init based), then deploy persys-cloud's own
// docker-compose.yml *inside* that VM -- the same compose-based
// deployment "container" mode uses on the bare host, just executed inside
// an isolated VM instead. The install-docker-and-run-compose step reuses
// the existing Ansible plumbing (ansible/playbook-control-plane.yml)
// rather than inventing a separate remote-exec mechanism.
package host

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type VM struct {
	URI        string // libvirt connection URI, default qemu:///system
	Name       string // domain name, default "persys-control-plane"
	ImagePath  string // path to a cloud image (qcow2) to base the VM on
	SSHUser    string
	SSHPubKey  string // public key content to inject via cloud-init
	SSHKeyPath string // private key path, for the Ansible run
	Memory     string // e.g. "4096" (MiB)
	VCPUs      string // e.g. "2"

	DryRun bool
}

func NewVM(uri, name, imagePath, sshUser, sshPubKey, sshKeyPath string) *VM {
	if uri == "" {
		uri = "qemu:///system"
	}
	if name == "" {
		name = "persys-control-plane"
	}
	if sshUser == "" {
		sshUser = "ubuntu"
	}
	v := &VM{
		URI: uri, Name: name, ImagePath: imagePath,
		SSHUser: sshUser, SSHPubKey: sshPubKey, SSHKeyPath: sshKeyPath,
		Memory: "4096", VCPUs: "2",
	}
	if _, err := exec.LookPath("virt-install"); err != nil {
		v.DryRun = true
	}
	if _, err := exec.LookPath("genisoimage"); err != nil {
		v.DryRun = true
	}
	return v
}

// EnsureRunning creates the VM (via virt-install + a cloud-init seed) if it
// doesn't already exist, then waits for it to obtain an IP address and
// accept SSH connections. Returns that IP.
func (v *VM) EnsureRunning(ctx context.Context, workDir string) (string, error) {
	if v.DryRun {
		fmt.Printf("[dry-run] would ensure libvirt VM %q exists (virt-install/genisoimage not found, "+
			"or run explicitly in dry-run) -- install libvirt-clients, virtinst, and genisoimage to enable VM host mode\n", v.Name)
		return "", nil
	}
	if v.ImagePath == "" {
		return "", fmt.Errorf(
			"host.mode 'vm' requires a base cloud image; set IGNITE_VM_IMAGE to the path of an " +
				"Ubuntu (or similar) cloud .qcow2 image")
	}
	if !v.exists(ctx) {
		if err := v.create(ctx, workDir); err != nil {
			return "", fmt.Errorf("creating VM %s: %w", v.Name, err)
		}
	} else if !v.running(ctx) {
		if out, err := exec.CommandContext(ctx, "virsh", "-c", v.URI, "start", v.Name).CombinedOutput(); err != nil {
			return "", fmt.Errorf("starting existing VM %s: %w: %s", v.Name, err, out)
		}
	}
	return v.waitForSSH(ctx)
}

func (v *VM) exists(ctx context.Context) bool {
	return exec.CommandContext(ctx, "virsh", "-c", v.URI, "dominfo", v.Name).Run() == nil
}

func (v *VM) running(ctx context.Context) bool {
	out, err := exec.CommandContext(ctx, "virsh", "-c", v.URI, "domstate", v.Name).Output()
	return err == nil && strings.TrimSpace(string(out)) == "running"
}

func (v *VM) create(ctx context.Context, workDir string) error {
	seedISO, err := v.buildCloudInitSeed(workDir)
	if err != nil {
		return fmt.Errorf("building cloud-init seed: %w", err)
	}
	args := []string{
		"-c", v.URI,
		"--name", v.Name,
		"--memory", v.Memory,
		"--vcpus", v.VCPUs,
		"--disk", "path=" + v.ImagePath + ",device=disk",
		"--disk", "path=" + seedISO + ",device=cdrom",
		"--os-variant", "detect=on,require=off",
		"--network", "network=default",
		"--import",
		"--noautoconsole",
	}
	out, err := exec.CommandContext(ctx, "virt-install", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("virt-install: %w: %s", err, out)
	}
	return nil
}

const cloudInitUserData = `#cloud-config
users:
  - name: %s
    sudo: ALL=(ALL) NOPASSWD:ALL
    shell: /bin/bash
    ssh_authorized_keys:
      - %s
package_update: true
packages:
  - docker.io
  - docker-compose-plugin
runcmd:
  - systemctl enable --now docker
`

const cloudInitMetaData = `instance-id: %s
local-hostname: %s
`

// buildCloudInitSeed writes user-data/meta-data and packs them into a
// NoCloud seed ISO via genisoimage, so virt-install can inject them.
func (v *VM) buildCloudInitSeed(workDir string) (string, error) {
	dir := filepath.Join(workDir, "cloud-init", v.Name)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	userData := fmt.Sprintf(cloudInitUserData, v.SSHUser, v.SSHPubKey)
	metaData := fmt.Sprintf(cloudInitMetaData, v.Name, v.Name)
	if err := os.WriteFile(filepath.Join(dir, "user-data"), []byte(userData), 0o640); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "meta-data"), []byte(metaData), 0o640); err != nil {
		return "", err
	}
	isoPath := filepath.Join(dir, "seed.iso")
	cmd := exec.Command("genisoimage", "-output", isoPath, "-volid", "cidata", "-joliet", "-rock",
		filepath.Join(dir, "user-data"), filepath.Join(dir, "meta-data"))
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("genisoimage: %w: %s", err, out)
	}
	return isoPath, nil
}

var ipRegex = regexp.MustCompile(`\b(\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3})\b`)

// waitForSSH polls `virsh domifaddr` for a DHCP lease, then polls the SSH
// port directly, up to a few minutes total -- cloud-init + package install
// genuinely takes a while on first boot.
func (v *VM) waitForSSH(ctx context.Context) (string, error) {
	deadline := time.Now().Add(5 * time.Minute)
	var ip string
	for time.Now().Before(deadline) {
		out, err := exec.CommandContext(ctx, "virsh", "-c", v.URI, "domifaddr", v.Name).Output()
		if err == nil {
			if m := ipRegex.FindString(string(out)); m != "" {
				ip = m
				break
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
	if ip == "" {
		return "", fmt.Errorf("VM %s did not obtain a DHCP lease within 5 minutes", v.Name)
	}
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(ip, "22"), 3*time.Second)
		if err == nil {
			_ = conn.Close()
			return ip, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
	return "", fmt.Errorf("VM %s (%s) never became SSH-reachable within 5 minutes", v.Name, ip)
}

// DeployComposeStack runs ansible/playbook-control-plane.yml against the
// VM: installs Docker (redundant with cloud-init but idempotent/safe),
// clones repoURL at repoRef, and runs the repo's own composeFile.
func (v *VM) DeployComposeStack(ctx context.Context, workDir, ip, repoURL, repoRef, composeFile, playbookPath string) error {
	if v.DryRun || ip == "" {
		fmt.Printf("[dry-run] would run ansible-playbook %s against VM at %s (repo=%s ref=%s compose=%s)\n",
			playbookPath, ip, repoURL, repoRef, composeFile)
		return nil
	}
	if _, err := exec.LookPath("ansible-playbook"); err != nil {
		return fmt.Errorf("ansible-playbook not found in PATH; install Ansible to enable VM host mode")
	}

	invDir := filepath.Join(workDir, "ansible-run")
	if err := os.MkdirAll(invDir, 0o750); err != nil {
		return err
	}
	inv := fmt.Sprintf("[control_plane]\n%s ansible_host=%s ansible_user=%s ansible_port=22", v.Name, ip, v.SSHUser)
	if v.SSHKeyPath != "" {
		inv += fmt.Sprintf(" ansible_ssh_private_key_file=%s", v.SSHKeyPath)
	}
	inv += "\n"
	invPath := filepath.Join(invDir, "inventory-control-plane.ini")
	if err := os.WriteFile(invPath, []byte(inv), 0o640); err != nil {
		return err
	}

	extraVars := fmt.Sprintf("repo_url=%s repo_ref=%s compose_file=%s", repoURL, repoRef, composeFile)
	cmd := exec.CommandContext(ctx, "ansible-playbook", "-i", invPath, playbookPath, "--extra-vars", extraVars)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("ansible-playbook failed: %w\n%s", err, out)
	}
	return nil
}
