package preflight

import (
	"github.com/persys-dev/persys-ignite/internal/config"
)

// Recommendation is Check()'s conclusion: which spec.host.mode fits this
// host best, why, and what's still missing for the modes that weren't
// picked (so a report can show the full picture, not just the winner).
type Recommendation struct {
	Mode      config.HostMode
	Ready     bool // true if Mode's prerequisites are fully satisfied right now
	Reasoning string
	Missing   []string // what to install to make Mode fully ready
}

// Recommend picks the best-fit host mode for this host, in priority order:
// systemd (fastest, least overhead, needs root+systemd+go+docker) >
// container (simplest, needs only docker+compose) > vm (needs
// virtualization + Ansible, for hosts that can't/won't run either of the
// above directly). If nothing is fully ready, it still returns a
// recommendation (container, since it's normally the smallest lift) with
// Ready=false and Missing populated, rather than refusing to answer.
func (r Report) Recommend() Recommendation {
	systemdMissing := r.missingForSystemd()
	if len(systemdMissing) == 0 {
		return Recommendation{
			Mode:  config.HostModeSystemd,
			Ready: true,
			Reasoning: "Running as root with systemd as PID 1, the Go toolchain, and Docker all present -- " +
				"systemd mode gets you native supervision for the Go-built services and the least overhead " +
				"overall, with Docker used only for the third-party backing services (Vault/etcd/Mongo/Redis/CoreDNS).",
		}
	}

	containerMissing := r.missingForContainer()
	if len(containerMissing) == 0 {
		reasoning := "Docker + Compose are available; systemd mode isn't fully usable here (" +
			joinMissing(systemdMissing) + "), so container mode -- running persys-cloud's own " +
			"docker-compose.yml as-is -- is the simplest path on this host."
		return Recommendation{Mode: config.HostModeContainer, Ready: true, Reasoning: reasoning}
	}

	vmMissing := r.missingForVM()
	if len(vmMissing) == 0 {
		return Recommendation{
			Mode: config.HostModeVM, Ready: true,
			Reasoning: "Neither systemd mode nor container mode is fully usable directly on this host (" +
				joinMissing(systemdMissing) + "; " + joinMissing(containerMissing) + "), but hardware " +
				"virtualization, virt-install/genisoimage, and Ansible are all present -- vm mode will " +
				"provision an isolated VM and run the compose stack inside it. You'll still need to supply " +
				"a base cloud image (see docs/CONTROL_PLANE.md).",
		}
	}

	// Nothing is fully ready. Recommend container as the smallest lift to
	// prepare, but report is honest that it isn't ready yet.
	return Recommendation{
		Mode:      config.HostModeContainer,
		Ready:     false,
		Reasoning: "No host mode is fully ready yet. Container mode is usually the smallest lift to prepare -- see below for exactly what to install.",
		Missing:   containerMissing,
	}
}

func (r Report) missingForSystemd() []string {
	var m []string
	if !r.IsRoot {
		m = append(m, "not running as root (needed to manage systemd units)")
	}
	if !r.SystemdBooted {
		m = append(m, "host was not booted with systemd as PID 1")
	}
	if !r.HasSystemctl {
		m = append(m, "systemctl not found")
	}
	if !r.HasGo {
		m = append(m, "Go toolchain not found (needed to build the Go-authored services from source)")
	}
	if !r.HasDocker {
		m = append(m, "docker not found/usable (still needed to run backing services like Vault/etcd/Mongo/Redis/CoreDNS)")
	}
	return m
}

func (r Report) missingForContainer() []string {
	var m []string
	if !r.HasDocker {
		m = append(m, "docker not found/usable")
	}
	if !r.HasDockerCompose {
		m = append(m, "docker compose plugin (or docker-compose) not found")
	}
	return m
}

func (r Report) missingForVM() []string {
	var m []string
	if !r.HasKVM {
		m = append(m, "/dev/kvm not present (no hardware virtualization support or KVM module not loaded)")
	}
	if !r.HasVirtInstall {
		m = append(m, "virt-install not found")
	}
	if !r.HasGenisoimage {
		m = append(m, "genisoimage not found")
	}
	if !r.HasVirsh {
		m = append(m, "virsh not found")
	}
	if !r.HasAnsible {
		m = append(m, "ansible-playbook not found")
	}
	return m
}

func joinMissing(m []string) string {
	if len(m) == 0 {
		return "nothing missing"
	}
	s := m[0]
	for _, x := range m[1:] {
		s += "; " + x
	}
	return s
}
