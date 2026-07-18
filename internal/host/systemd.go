// Package host implements the "Host Adapter" component: materializing
// services as systemd units (the primary supported mode today) or, in
// future, container/VM runtimes.
package host

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

const unitDir = "/etc/systemd/system"

// Systemd manages local systemd units. When not running as root or when
// systemctl is unavailable (e.g. in a dev container), it degrades to a
// dry-run mode that logs the actions it would take instead of failing the
// whole reconciliation loop -- useful for `ignite bootstrap`/`apply` during
// local development.
type Systemd struct {
	DryRun bool
}

func NewSystemd() *Systemd {
	s := &Systemd{}
	if os.Geteuid() != 0 {
		s.DryRun = true
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		s.DryRun = true
	}
	return s
}

// WriteUnit renders a unit file to /etc/systemd/system/<name>.service.
func (s *Systemd) WriteUnit(name, content string) error {
	path := filepath.Join(unitDir, name+".service")
	if s.DryRun {
		fmt.Printf("[dry-run] would write %s:\n%s\n", path, content)
		return nil
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

func (s *Systemd) run(ctx context.Context, args ...string) error {
	if s.DryRun {
		fmt.Printf("[dry-run] would run: systemctl %v\n", args)
		return nil
	}
	cmd := exec.CommandContext(ctx, "systemctl", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %v: %w: %s", args, err, out)
	}
	return nil
}

func (s *Systemd) DaemonReload(ctx context.Context) error { return s.run(ctx, "daemon-reload") }
func (s *Systemd) EnableNow(ctx context.Context, name string) error {
	return s.run(ctx, "enable", "--now", name+".service")
}
func (s *Systemd) Restart(ctx context.Context, name string) error {
	return s.run(ctx, "restart", name+".service")
}
func (s *Systemd) IsActive(ctx context.Context, name string) bool {
	if s.DryRun {
		return true
	}
	err := exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", name+".service").Run()
	return err == nil
}
