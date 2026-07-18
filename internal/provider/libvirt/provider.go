// Package libvirt is a structural stub for the "virtualization" Provider
// Engine backend. Real control-plane VM provisioning via libvirt requires
// cgo bindings (or shelling out to `virsh`); this stub wires up the
// interface and a `virsh`-based reachability check so the rest of Ignite
// (reconciler, API, CLI) can be built and tested against the real shape of
// this component today. EnsureCapacity intentionally returns a clear error
// rather than silently no-op'ing, so operators are never left thinking VMs
// were provisioned when they weren't.
package libvirt

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/persys-dev/persys-ignite/internal/config"
	"github.com/persys-dev/persys-ignite/internal/provider"
)

type Provider struct {
	// URI is the libvirt connection URI, e.g. "qemu:///system".
	URI string
}

func New(uri string) *Provider {
	if uri == "" {
		uri = "qemu:///system"
	}
	return &Provider{URI: uri}
}

func (p *Provider) Name() string { return "libvirt" }

// DiscoverNodes shells out to `virsh list` to report currently running
// domains whose name is prefixed with the pool name (naming convention:
// <pool>-<n>). This works today wherever virsh/libvirtd is installed, ahead
// of a full domain-XML-templated implementation.
func (p *Provider) DiscoverNodes(ctx context.Context, pool config.ComputePool) ([]provider.Node, error) {
	out, err := exec.CommandContext(ctx, "virsh", "-c", p.URI, "list", "--name", "--state-running").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("virsh list (is libvirtd running and %s reachable?): %w: %s", p.URI, err, out)
	}
	var nodes []provider.Node
	for _, name := range strings.Fields(string(out)) {
		if strings.HasPrefix(name, pool.Name+"-") {
			nodes = append(nodes, provider.Node{
				ID:    name,
				Name:  name,
				Pool:  pool.Name,
				State: provider.NodeReady,
			})
		}
	}
	return nodes, nil
}

// EnsureCapacity is not yet implemented: creating control-plane VMs requires
// a domain XML template, a chosen storage pool/network, and cloud-init seed
// generation, none of which are wired up yet. It fails loudly rather than
// pretending to succeed.
func (p *Provider) EnsureCapacity(_ context.Context, pool config.ComputePool) ([]provider.Node, error) {
	return nil, fmt.Errorf(
		"libvirt provider: VM provisioning for pool %q is not implemented in this release; "+
			"use spec.host.mode: systemd (AIO) for now, or provision control-plane VMs manually "+
			"and point Ignite's --cluster-file at them", pool.Name)
}
