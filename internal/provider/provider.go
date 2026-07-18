// Package provider defines the "Provider Engine" abstraction from the
// Ignite design doc: a pluggable backend for turning declarative
// ComputePool/HardwareClass specs into real (or, today, real-enough) nodes.
//
// Three implementations ship in this repository:
//
//   - anvilmock: an in-memory simulated Anvil, useful for local development
//     and CI without any real infrastructure.
//   - ansible:   drives statically-declared hosts (spec.computePools[].nodes)
//     with an Ansible playbook to install/configure compute-agent. This is
//     the recommended path for real clusters until Persys Anvil ships.
//   - libvirt:   a stub for control-plane VM provisioning, structured for a
//     future implementation.
package provider

import (
	"context"

	"github.com/persys-dev/persys-ignite/internal/config"
)

// NodeState mirrors Anvil's node lifecycle state machine.
type NodeState string

const (
	NodeDiscovered   NodeState = "Discovered"
	NodeProvisioning NodeState = "Provisioning"
	NodeReady        NodeState = "Ready"
	NodeUnreachable  NodeState = "Unreachable"
	NodeFailed       NodeState = "Failed"
)

// Node is a compute host, whether simulated, statically declared, or (in
// the future) discovered by real Anvil hardware discovery.
type Node struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Pool          string            `json:"pool"`
	Address       string            `json:"address"`
	HardwareClass string            `json:"hardwareClass"`
	State         NodeState         `json:"state"`
	AgentVersion  string            `json:"agentVersion,omitempty"`
	Labels        map[string]string `json:"labels,omitempty"`
	Message       string            `json:"message,omitempty"`
}

// Provider is the abstract infrastructure backend. Reconciler calls it once
// per ComputePool on every pass.
type Provider interface {
	// Name identifies the provider for logging/status output.
	Name() string

	// DiscoverNodes returns the actual, currently-known nodes for a pool.
	// For anvilmock/ansible this reflects in-memory or on-disk state; for a
	// future real Anvil integration this would query Anvil's API.
	DiscoverNodes(ctx context.Context, pool config.ComputePool) ([]Node, error)

	// EnsureCapacity reconciles the pool towards pool.Replicas. Implementations
	// should be idempotent: calling it repeatedly with no drift should be a
	// cheap no-op. It returns the resulting node set.
	EnsureCapacity(ctx context.Context, pool config.ComputePool) ([]Node, error)
}

// Registry resolves a provider by name as declared in
// spec.providers.baremetal / spec.providers.virtualization.
type Registry struct {
	providers map[string]Provider
}

func NewRegistry() *Registry {
	return &Registry{providers: map[string]Provider{}}
}

func (r *Registry) Register(p Provider) {
	r.providers[p.Name()] = p
}

func (r *Registry) Get(name string) (Provider, bool) {
	p, ok := r.providers[name]
	return p, ok
}
