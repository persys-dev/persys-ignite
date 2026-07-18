// Package preflight probes the local host for the tools each Host Adapter
// needs (Docker/Compose, the Go toolchain, systemd, QEMU/libvirt, Ansible)
// and recommends the best-fit spec.host.mode for `ignite init` to use,
// rather than defaulting blindly to "auto" and letting the user discover
// what's missing only when `ignite bootstrap` fails partway through.
package preflight

import (
	"context"
	"os"
	"os/exec"
	"time"
)

// Report captures what's available on the current host.
type Report struct {
	IsRoot bool

	HasDocker        bool
	HasDockerCompose bool
	DockerErr        string

	HasGo bool

	// SystemdBooted is true only if this host was actually booted with
	// systemd as PID 1 (checked via /run/systemd/system), not just that a
	// `systemctl` binary happens to exist -- the same signal
	// systemd-detect-virt/other tools use, and a much more reliable check
	// than "is the binary on PATH" in a container.
	SystemdBooted bool
	HasSystemctl  bool

	HasKVM         bool // /dev/kvm exists (hardware virtualization)
	HasVirtInstall bool
	HasGenisoimage bool
	HasVirsh       bool

	HasAnsible bool
}

// Check runs all probes. Each probe is individually best-effort: a missing
// tool is recorded, never treated as a fatal error.
func Check(ctx context.Context) Report {
	var r Report
	r.IsRoot = os.Geteuid() == 0

	r.HasDocker, r.DockerErr = checkDocker(ctx)
	r.HasDockerCompose = checkDockerCompose(ctx)
	r.HasGo = binExists("go")

	r.HasSystemctl = binExists("systemctl")
	if _, err := os.Stat("/run/systemd/system"); err == nil {
		r.SystemdBooted = true
	}

	if _, err := os.Stat("/dev/kvm"); err == nil {
		r.HasKVM = true
	}
	r.HasVirtInstall = binExists("virt-install")
	r.HasGenisoimage = binExists("genisoimage")
	r.HasVirsh = binExists("virsh")

	r.HasAnsible = binExists("ansible-playbook")

	return r
}

func binExists(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func checkDocker(ctx context.Context) (bool, string) {
	if !binExists("docker") {
		return false, "docker not found in PATH"
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "docker", "info").CombinedOutput()
	if err != nil {
		return false, "docker found but `docker info` failed (daemon not running, or no permission): " + firstLine(string(out))
	}
	return true, ""
}

func checkDockerCompose(ctx context.Context) bool {
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if exec.CommandContext(cctx, "docker", "compose", "version").Run() == nil {
		return true
	}
	return binExists("docker-compose")
}

func firstLine(s string) string {
	for i, r := range s {
		if r == '\n' {
			return s[:i]
		}
	}
	if len(s) > 160 {
		return s[:160]
	}
	return s
}
