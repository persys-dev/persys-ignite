// Compose implements the "container" Host Adapter mode: it runs
// persys-cloud's own docker-compose.yml (infra/docker/docker-compose.yml
// in the cloned repo) directly via the `docker compose` CLI. Ignite does
// not re-template or filter this file -- whatever services exist in it get
// deployed, so adding a service to persys-cloud requires zero Ignite code
// changes.
package host

import (
	"context"
	"fmt"
	"os/exec"
)

// Compose manages a docker-compose based deployment via the real `docker
// compose` (or standalone `docker-compose`) CLI. Like Systemd, it degrades
// to a dry-run mode when Docker/Compose isn't available so local
// development and CI never hard-fail on a missing runtime.
type Compose struct {
	// bin is either []string{"docker", "compose"} or []string{"docker-compose"}.
	bin    []string
	DryRun bool
}

func NewCompose() *Compose {
	c := &Compose{}
	switch {
	case exec.Command("docker", "compose", "version").Run() == nil:
		c.bin = []string{"docker", "compose"}
	case func() bool { _, err := exec.LookPath("docker-compose"); return err == nil }():
		c.bin = []string{"docker-compose"}
	default:
		c.DryRun = true
		c.bin = []string{"docker", "compose"} // used only in dry-run log lines
	}
	return c
}

func (c *Compose) run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	if c.DryRun {
		fmt.Printf("[dry-run] would run: %s %v (in %s)\n", c.bin[0], append(c.bin[1:], args...), dir)
		return nil, nil
	}
	full := append(append([]string{}, c.bin[1:]...), args...)
	cmd := exec.CommandContext(ctx, c.bin[0], full...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("%s %v: %w: %s", c.bin[0], args, err, out)
	}
	return out, nil
}

// Up runs `docker compose -f <composeFile> up -d --build` exactly, from
// repoDir. composeFile is relative to repoDir (e.g. "infra/docker/docker-compose.yml").
func (c *Compose) Up(ctx context.Context, repoDir, composeFile string) error {
	_, err := c.run(ctx, repoDir, "-f", composeFile, "up", "-d", "--build")
	return err
}

func (c *Compose) Down(ctx context.Context, repoDir, composeFile string) error {
	_, err := c.run(ctx, repoDir, "-f", composeFile, "down")
	return err
}

// Ps returns, per service, whether `docker compose ps` reports it running.
// Used for status/health reporting in container mode.
func (c *Compose) Ps(ctx context.Context, repoDir, composeFile string) (map[string]string, error) {
	if c.DryRun {
		return nil, nil
	}
	out, err := c.run(ctx, repoDir, "-f", composeFile, "ps", "--format", "{{.Service}} {{.State}}")
	if err != nil {
		return nil, err
	}
	states := map[string]string{}
	for _, line := range splitLines(string(out)) {
		if line == "" {
			continue
		}
		var svc, state string
		if _, err := fmt.Sscanf(line, "%s %s", &svc, &state); err == nil {
			states[svc] = state
		}
	}
	return states, nil
}

func splitLines(s string) []string {
	var lines []string
	start := 0
	for i, r := range s {
		if r == '\n' {
			lines = append(lines, s[start:i])
			start = i + 1
		}
	}
	if start < len(s) {
		lines = append(lines, s[start:])
	}
	return lines
}
