// Package agent implements the "Agent Manager" / control-plane deployment
// component. It deploys every service declared in persys-cloud's own
// docker-compose.yml (see internal/catalog) according to spec.host.mode,
// with no mixing of deployment mechanisms within a mode:
//
//   - systemd: every service -- control-plane binaries AND backing
//     services like Vault/etcd/MongoDB/Redis/CoreDNS -- becomes its own
//     systemd unit (internal/host.Systemd.DeployCatalog). No compose
//     involved.
//   - container: the real docker-compose.yml is run as-is via
//     `docker compose up -d --build` (internal/host.Compose). No
//     per-service systemd units involved.
//   - vm: a VM is provisioned (internal/host.VM), then the same
//     docker-compose.yml is run *inside* that VM.
//
// Compute-agent rollout across a multi-node pool (as opposed to the local
// AIO control plane) remains the separate concern of DeployPool, which
// delegates to the configured Provider (anvil-mock/ansible/anvil).
package agent

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/persys-dev/persys-ignite/internal/catalog"
	"github.com/persys-dev/persys-ignite/internal/config"
	"github.com/persys-dev/persys-ignite/internal/host"
	"github.com/persys-dev/persys-ignite/internal/provider"
)

// ComposeFilePath is the location of persys-cloud's own compose file,
// relative to the repo root. Fixed, not configurable: it's the one
// checked-in location the project uses.
const ComposeFilePath = "infra/docker/docker-compose.yml"

type Manager struct {
	Systemd *host.Systemd
	Compose *host.Compose
	VM      *host.VM

	// WorkDir is Ignite's local state/build directory (binaries, cloud-init
	// seeds, ansible run files all live under here).
	WorkDir string
	// ControlPlanePlaybook overrides the default
	// "ansible/playbook-control-plane.yml" path (relative to Ignite's
	// working directory, matching the ansible Provider's convention) used
	// for VM host mode.
	ControlPlanePlaybook string
}

func NewManager(sysd *host.Systemd, compose *host.Compose, vm *host.VM, workDir string) *Manager {
	return &Manager{Systemd: sysd, Compose: compose, VM: vm, WorkDir: workDir}
}

// ServiceStatus is the health of one catalog service, regardless of which
// host mode deployed it.
type ServiceStatus struct {
	Name  string `json:"name"`
	State string `json:"state"` // "active" | "inactive" | "unknown"
}

// DeployControlPlane loads the service catalog from the cloned repo (at
// infra/docker/docker-compose.yml) and deploys it according to
// cluster.Spec.Host.Mode. Returns per-service status for state reporting.
func (m *Manager) DeployControlPlane(ctx context.Context, repoDir string, cluster *config.Cluster) ([]ServiceStatus, error) {
	composePath := filepath.Join(repoDir, ComposeFilePath)
	cat, err := catalog.Parse(composePath)
	if err != nil {
		return nil, fmt.Errorf(
			"loading service catalog from %s (this must be persys-cloud's own compose file "+
				"at %s -- Ignite deploys whatever services it declares, with no hardcoded list): %w",
			composePath, ComposeFilePath, err)
	}

	mode := cluster.Spec.Host.Mode
	if mode == config.HostModeAuto {
		mode = m.detectMode()
	}

	switch mode {
	case config.HostModeSystemd:
		if err := m.Systemd.DeployCatalog(ctx, m.WorkDir, cat); err != nil {
			return m.statusFromSystemd(ctx, cat), fmt.Errorf("systemd deployment: %w", err)
		}
		return m.statusFromSystemd(ctx, cat), nil

	case config.HostModeContainer:
		if err := m.Compose.Up(ctx, repoDir, ComposeFilePath); err != nil {
			return m.statusFromCompose(ctx, repoDir), fmt.Errorf("docker compose deployment: %w", err)
		}
		return m.statusFromCompose(ctx, repoDir), nil

	case config.HostModeVM:
		if m.VM == nil {
			return nil, fmt.Errorf("host mode 'vm' requires a configured VM adapter")
		}
		ip, err := m.VM.EnsureRunning(ctx, m.WorkDir)
		if err != nil {
			return nil, fmt.Errorf("provisioning control-plane VM: %w", err)
		}
		playbook := m.ControlPlanePlaybook
		if playbook == "" {
			playbook = "ansible/playbook-control-plane.yml"
		}
		if err := m.VM.DeployComposeStack(ctx, m.WorkDir, ip, cluster.Spec.GitOps.UpstreamRepo, "main", ComposeFilePath, playbook); err != nil {
			return nil, fmt.Errorf("deploying compose stack inside VM: %w", err)
		}
		// Status for VM mode is best-effort: it depends on SSH + Docker
		// being reachable, both of which DeployComposeStack already
		// exercised successfully to get here.
		names := make([]ServiceStatus, 0, len(cat.Services))
		for _, s := range cat.Services {
			names = append(names, ServiceStatus{Name: s.Name, State: "unknown (see VM directly: docker compose ps)"})
		}
		return names, nil

	default:
		return nil, fmt.Errorf("unsupported host mode %q for control-plane deployment", mode)
	}
}

func (m *Manager) detectMode() config.HostMode {
	if !m.Systemd.DryRun {
		return config.HostModeSystemd
	}
	if m.Compose != nil && !m.Compose.DryRun {
		return config.HostModeContainer
	}
	return config.HostModeSystemd // report the honest dry-run rather than silently picking VM
}

func (m *Manager) statusFromSystemd(ctx context.Context, cat *catalog.Catalog) []ServiceStatus {
	states := m.Systemd.StatusCatalog(ctx, cat)
	out := make([]ServiceStatus, 0, len(cat.Services))
	for _, s := range cat.Services {
		out = append(out, ServiceStatus{Name: s.Name, State: states[s.Name]})
	}
	return out
}

func (m *Manager) statusFromCompose(ctx context.Context, repoDir string) []ServiceStatus {
	states, err := m.Compose.Ps(ctx, repoDir, ComposeFilePath)
	if err != nil || states == nil {
		return nil
	}
	out := make([]ServiceStatus, 0, len(states))
	for name, state := range states {
		out = append(out, ServiceStatus{Name: name, State: state})
	}
	return out
}

// DeployPool converges a ComputePool to its desired replica count using the
// given Provider (anvil-mock, ansible, or a future real Anvil), returning
// the resulting node set for status/state reporting. This is separate from
// DeployControlPlane: it's about scaling compute-agent across a fleet of
// nodes, not the local (AIO) control plane.
func (m *Manager) DeployPool(ctx context.Context, p provider.Provider, pool config.ComputePool) ([]provider.Node, error) {
	nodes, err := p.EnsureCapacity(ctx, pool)
	if err != nil {
		return nodes, fmt.Errorf("provider %s: ensuring capacity for pool %s: %w", p.Name(), pool.Name, err)
	}
	return nodes, nil
}
