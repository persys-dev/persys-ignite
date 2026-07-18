package config

import (
	"fmt"
	"strings"
)

// Validate performs structural and semantic validation of a Cluster
// manifest, catching mistakes before they ever reach the reconciler.
func Validate(c *Cluster) error {
	var errs []string

	if c.Kind != "Cluster" {
		errs = append(errs, fmt.Sprintf("kind must be 'Cluster', got %q", c.Kind))
	}
	if c.Metadata.Name == "" {
		errs = append(errs, "metadata.name is required")
	}

	switch c.Spec.Mode {
	case ModeAIO, ModeHA, ModeDistributed:
	default:
		errs = append(errs, fmt.Sprintf("spec.mode must be one of aio|ha|distributed, got %q", c.Spec.Mode))
	}

	switch c.Spec.Host.Mode {
	case HostModeAuto, HostModeSystemd, HostModeContainer, HostModeVM:
	default:
		errs = append(errs, fmt.Sprintf("spec.host.mode must be one of auto|systemd|container|vm, got %q", c.Spec.Host.Mode))
	}

	if c.Spec.ControlPlane.Replicas < 1 {
		errs = append(errs, "spec.controlPlane.replicas must be >= 1")
	}
	if c.Spec.Mode == ModeAIO && c.Spec.ControlPlane.Replicas != 1 {
		errs = append(errs, "spec.controlPlane.replicas must be 1 when spec.mode is 'aio'")
	}
	if (c.Spec.Mode == ModeHA || c.Spec.Mode == ModeDistributed) && c.Spec.ControlPlane.Replicas < 3 {
		errs = append(errs, "spec.controlPlane.replicas should be >= 3 for ha/distributed modes to tolerate quorum loss")
	}

	if len(c.Spec.ComputePools) == 0 {
		errs = append(errs, "spec.computePools must declare at least one pool")
	}
	seen := map[string]bool{}
	for i, pool := range c.Spec.ComputePools {
		if pool.Name == "" {
			errs = append(errs, fmt.Sprintf("spec.computePools[%d].name is required", i))
		}
		if seen[pool.Name] {
			errs = append(errs, fmt.Sprintf("spec.computePools[%d].name %q is duplicated", i, pool.Name))
		}
		seen[pool.Name] = true
		if pool.Replicas < 0 {
			errs = append(errs, fmt.Sprintf("spec.computePools[%d].replicas must be >= 0", i))
		}
		if len(pool.Nodes) > 0 && len(pool.Nodes) < pool.Replicas {
			errs = append(errs, fmt.Sprintf(
				"spec.computePools[%d] (%s) declares %d static nodes but replicas=%d; "+
					"add more nodes to spec.computePools[%d].nodes or lower replicas "+
					"(no Anvil deployment is configured to auto-provision the difference)",
				i, pool.Name, len(pool.Nodes), pool.Replicas, i))
		}
		for j, n := range pool.Nodes {
			if n.Host == "" {
				errs = append(errs, fmt.Sprintf("spec.computePools[%d].nodes[%d].host is required", i, j))
			}
		}
	}

	switch c.Spec.Providers.Baremetal {
	case "anvil", "anvil-mock", "ansible", "":
	default:
		errs = append(errs, fmt.Sprintf(
			"spec.providers.baremetal must be one of anvil|anvil-mock|ansible, got %q", c.Spec.Providers.Baremetal))
	}
	if c.Spec.Providers.Baremetal == "ansible" {
		for i, pool := range c.Spec.ComputePools {
			if pool.Replicas > 0 && len(pool.Nodes) == 0 {
				errs = append(errs, fmt.Sprintf(
					"spec.computePools[%d] (%s) has no static nodes; the 'ansible' baremetal "+
						"provider requires spec.computePools[].nodes since no Anvil discovery is available",
					i, pool.Name))
			}
		}
	}

	if c.Spec.GitOps.Webhook.Enabled && c.Spec.GitOps.Webhook.Port == 0 {
		errs = append(errs, "spec.gitops.webhook.port is required when webhook.enabled is true")
	}

	if len(errs) > 0 {
		return fmt.Errorf("cluster manifest validation failed:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return nil
}
