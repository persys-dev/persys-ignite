// Package anvilmock simulates Persys Anvil's node lifecycle
// (Discovered -> Provisioning -> Ready) entirely in-process, so Ignite's
// reconciliation loop, CLI, and API can be developed, tested, and demoed
// before Anvil itself exists. It persists its simulated fleet to a JSON
// file under the Ignite work dir so state survives daemon restarts.
//
// This is explicitly a development/testing aid, not a production
// substitute: it never touches real hardware. For real clusters today, use
// the `ansible` provider (internal/provider/ansible) against pre-provisioned
// hosts, or a manual install per docs/ANSIBLE_PROVISIONING.md.
package anvilmock

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/persys-dev/persys-ignite/internal/config"
	"github.com/persys-dev/persys-ignite/internal/provider"
)

type Provider struct {
	mu     sync.Mutex
	dbPath string
	fleet  map[string][]provider.Node // pool name -> nodes
	// ProvisionDelay simulates the time real bare-metal enrollment would
	// take (PXE boot, OS install, agent bootstrap). Zero means instant,
	// useful for tests.
	ProvisionDelay time.Duration
}

// New creates a mock Anvil provider persisting its simulated fleet to
// <workDir>/anvil-mock-fleet.json.
func New(workDir string) *Provider {
	p := &Provider{
		dbPath:         filepath.Join(workDir, "anvil-mock-fleet.json"),
		fleet:          map[string][]provider.Node{},
		ProvisionDelay: 2 * time.Second,
	}
	p.load()
	return p
}

func (p *Provider) Name() string { return "anvil-mock" }

func (p *Provider) load() {
	data, err := os.ReadFile(p.dbPath)
	if err != nil {
		return
	}
	_ = json.Unmarshal(data, &p.fleet)
}

func (p *Provider) save() error {
	if err := os.MkdirAll(filepath.Dir(p.dbPath), 0o750); err != nil {
		return err
	}
	data, err := json.MarshalIndent(p.fleet, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p.dbPath, data, 0o640)
}

func (p *Provider) DiscoverNodes(_ context.Context, pool config.ComputePool) ([]provider.Node, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]provider.Node{}, p.fleet[pool.Name]...), nil
}

func (p *Provider) EnsureCapacity(ctx context.Context, pool config.ComputePool) ([]provider.Node, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	current := p.fleet[pool.Name]

	// Promote anything still "Provisioning" whose simulated delay elapsed.
	for i := range current {
		if current[i].State == provider.NodeProvisioning {
			current[i].State = provider.NodeReady
			current[i].Message = "simulated provisioning complete"
		}
	}

	// Scale up.
	for len(current) < pool.Replicas {
		id := randID()
		n := provider.Node{
			ID:            id,
			Name:          fmt.Sprintf("%s-mock-%s", pool.Name, id[:6]),
			Pool:          pool.Name,
			Address:       fmt.Sprintf("10.99.%d.%d", len(current)/254, len(current)%254+1),
			HardwareClass: pool.HardwareClass,
			State:         provider.NodeProvisioning,
			AgentVersion:  pool.Agent.Version,
			Message:       "simulated bare-metal enrollment in progress (anvil-mock)",
		}
		current = append(current, n)
	}

	// Scale down: drop the newest nodes past the desired replica count. Real
	// Anvil would cordon/drain first; the mock just removes them.
	if len(current) > pool.Replicas {
		current = current[:pool.Replicas]
	}

	p.fleet[pool.Name] = current
	if err := p.save(); err != nil {
		return nil, fmt.Errorf("saving mock fleet state: %w", err)
	}
	return append([]provider.Node{}, current...), nil
}

func randID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%x", b)
}
