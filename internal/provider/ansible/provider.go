// Package ansible implements the recommended interim Provider for real
// (non-simulated) clusters until Persys Anvil ships bare-metal
// auto-discovery and zero-touch PXE provisioning.
//
// Rather than discovering hardware, this provider consumes the statically
// declared host list at spec.computePools[].nodes (IP/hostname + SSH
// details) and:
//
//  1. Checks reachability of each declared host (TCP dial to its SSH port),
//     which becomes the "DiscoverNodes" actual state.
//  2. On EnsureCapacity, generates an Ansible inventory from those hosts and
//     shells out to `ansible-playbook` against the bundled
//     ansible/playbook-compute-agent.yml, which installs/configures and
//     starts compute-agent as a systemd service.
//
// This keeps the operational model identical to what Anvil will eventually
// automate (declare desired capacity, Ignite converges it) while being
// honest that hardware must be provisioned by the operator (bare-metal,
// cloud VM, whatever) ahead of time. See docs/ANSIBLE_PROVISIONING.md.
package ansible

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/persys-dev/persys-ignite/internal/config"
	"github.com/persys-dev/persys-ignite/internal/provider"
)

type Provider struct {
	// PlaybookPath points at the compute-agent install playbook, defaults
	// to ansible/playbook-compute-agent.yml relative to WorkDir if empty.
	PlaybookPath string
	// WorkDir is where generated inventory files are written.
	WorkDir string
	// DialTimeout bounds the reachability check per host.
	DialTimeout time.Duration
	// Runner allows tests to intercept command execution.
	Runner func(ctx context.Context, name string, args ...string) ([]byte, error)
}

func New(workDir, playbookPath string) *Provider {
	return &Provider{
		PlaybookPath: playbookPath,
		WorkDir:      workDir,
		DialTimeout:  3 * time.Second,
		Runner:       defaultRunner,
	}
}

func defaultRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.Bytes(), err
}

func (p *Provider) Name() string { return "ansible" }

func (p *Provider) DiscoverNodes(ctx context.Context, pool config.ComputePool) ([]provider.Node, error) {
	nodes := make([]provider.Node, 0, len(pool.Nodes))
	for _, sn := range pool.Nodes {
		port := sn.Port
		if port == 0 {
			port = 22
		}
		state := provider.NodeReady
		msg := "reachable (assumed provisioned; run `ignite apply` to (re)install compute-agent)"
		addr := net.JoinHostPort(sn.Host, fmt.Sprintf("%d", port))
		conn, err := net.DialTimeout("tcp", addr, p.DialTimeout)
		if err != nil {
			state = provider.NodeUnreachable
			msg = fmt.Sprintf("SSH port %d unreachable: %v", port, err)
		} else {
			_ = conn.Close()
		}
		nodes = append(nodes, provider.Node{
			ID:            sn.Host,
			Name:          sn.Name,
			Pool:          pool.Name,
			Address:       sn.Host,
			HardwareClass: pool.HardwareClass,
			State:         state,
			AgentVersion:  pool.Agent.Version,
			Labels:        sn.Labels,
			Message:       msg,
		})
	}
	return nodes, nil
}

// EnsureCapacity generates an inventory from the pool's static nodes and
// runs the compute-agent install playbook against every reachable host.
// Capacity itself (adding/removing machines) is NOT automated here -- that
// requires a human (or Terraform/cloud-init/Anvil) to add entries to
// spec.computePools[].nodes first. Validate() already enforces
// len(nodes) >= replicas for this provider.
func (p *Provider) EnsureCapacity(ctx context.Context, pool config.ComputePool) ([]provider.Node, error) {
	nodes, err := p.DiscoverNodes(ctx, pool)
	if err != nil {
		return nil, err
	}

	reachable := make([]config.StaticNode, 0, len(pool.Nodes))
	byHost := map[string]*provider.Node{}
	for i := range nodes {
		byHost[nodes[i].Address] = &nodes[i]
	}
	for _, sn := range pool.Nodes {
		if n, ok := byHost[sn.Host]; ok && n.State == provider.NodeReady {
			reachable = append(reachable, sn)
		}
	}
	if len(reachable) == 0 {
		return nodes, fmt.Errorf("no reachable nodes in pool %q; check spec.computePools[].nodes and SSH connectivity", pool.Name)
	}

	inventoryPath, err := p.writeInventory(pool.Name, reachable)
	if err != nil {
		return nodes, fmt.Errorf("writing ansible inventory: %w", err)
	}

	playbook := p.PlaybookPath
	if playbook == "" {
		playbook = "ansible/playbook-compute-agent.yml"
	}
	if _, err := os.Stat(playbook); err != nil {
		return nodes, fmt.Errorf("playbook not found at %s (set --playbook or IGNITE_ANSIBLE_PLAYBOOK): %w", playbook, err)
	}
	if _, err := exec.LookPath("ansible-playbook"); err != nil {
		return nodes, fmt.Errorf(
			"ansible-playbook not found in PATH; install Ansible on this host, or install compute-agent " +
				"manually per docs/ANSIBLE_PROVISIONING.md, then let `ignite apply` re-run once nodes report Ready")
	}

	extraVars := fmt.Sprintf("agent_image=%s agent_version=%s pool_name=%s",
		pool.Agent.Image, pool.Agent.Version, pool.Name)
	out, err := p.Runner(ctx, "ansible-playbook",
		"-i", inventoryPath,
		playbook,
		"--extra-vars", extraVars,
	)
	if err != nil {
		for i := range nodes {
			if nodes[i].State == provider.NodeReady {
				nodes[i].State = provider.NodeFailed
				nodes[i].Message = "ansible-playbook run failed: " + firstLine(string(out))
			}
		}
		return nodes, fmt.Errorf("ansible-playbook failed: %w\n%s", err, out)
	}

	for i := range nodes {
		if nodes[i].State == provider.NodeReady {
			nodes[i].Message = "compute-agent installed/verified via ansible"
		}
	}
	return nodes, nil
}

func (p *Provider) writeInventory(poolName string, nodes []config.StaticNode) (string, error) {
	if err := os.MkdirAll(p.WorkDir, 0o750); err != nil {
		return "", err
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "[%s]\n", poolName)
	for _, n := range nodes {
		user := n.User
		if user == "" {
			user = "root"
		}
		port := n.Port
		if port == 0 {
			port = 22
		}
		line := fmt.Sprintf("%s ansible_host=%s ansible_user=%s ansible_port=%d", n.Name, n.Host, user, port)
		if n.SSHKeyPath != "" {
			line += fmt.Sprintf(" ansible_ssh_private_key_file=%s", n.SSHKeyPath)
		}
		sb.WriteString(line + "\n")
	}
	path := filepath.Join(p.WorkDir, fmt.Sprintf("inventory-%s.ini", poolName))
	if err := os.WriteFile(path, []byte(sb.String()), 0o640); err != nil {
		return "", err
	}
	return path, nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	if len(s) > 200 {
		return s[:200]
	}
	return s
}
