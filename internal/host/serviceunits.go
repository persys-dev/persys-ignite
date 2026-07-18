package host

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/persys-dev/persys-ignite/internal/catalog"
)

// DeployCatalog builds (for source-based services) and installs a systemd
// unit for every service in cat, in dependency order, then enables and
// starts each one.
//
// This is systemd mode's equivalent of `docker compose up`, with one rule
// enforced strictly: no docker-compose involved anywhere. Persys-authored
// Go services (build: in the compose file) are built from source and run
// as native systemd processes. Third-party backing services (image: in
// the compose file -- Vault, etcd, MongoDB, Redis, CoreDNS) are still run
// via `docker run` since reinstalling those as OS packages isn't
// reasonable, but each one's ExecStart runs `docker run` in the
// foreground (no `-d`), so systemd owns that process directly: the same
// `systemctl status/start/stop/restart` and the same is-active check used
// for native services work identically for these, with no docker-compose
// layer in between.
func (s *Systemd) DeployCatalog(ctx context.Context, workDir string, cat *catalog.Catalog) error {
	rewrite := localhostRewriter(cat)

	for _, svc := range cat.Services {
		unit, err := s.renderUnit(workDir, svc, cat, rewrite)
		if err != nil {
			return fmt.Errorf("preparing unit for %s: %w", svc.Name, err)
		}
		if err := s.WriteUnit(svc.Name, unit); err != nil {
			return fmt.Errorf("writing unit for %s: %w", svc.Name, err)
		}
	}
	if err := s.DaemonReload(ctx); err != nil {
		return err
	}
	// Services were topo-sorted by the catalog parser, so starting them in
	// this order means dependencies are already started (After=/Wants=
	// also encodes this for subsequent boots).
	for _, svc := range cat.Services {
		if err := s.EnableNow(ctx, svc.Name); err != nil {
			return fmt.Errorf("starting %s (see `journalctl -u %s` for details): %w", svc.Name, svc.Name, err)
		}
	}
	return nil
}

// StatusCatalog reports systemd's is-active state for every service in
// cat, keyed by service name, for `ignite status` and the HTTP API.
func (s *Systemd) StatusCatalog(ctx context.Context, cat *catalog.Catalog) map[string]string {
	out := make(map[string]string, len(cat.Services))
	for _, svc := range cat.Services {
		if s.IsActive(ctx, svc.Name) {
			out[svc.Name] = "active"
		} else {
			out[svc.Name] = "inactive"
		}
	}
	return out
}

func (s *Systemd) renderUnit(workDir string, svc catalog.Service, cat *catalog.Catalog, rewrite func(map[string]string) map[string]string) (string, error) {
	env := rewrite(svc.Env)

	var execStart string
	if svc.IsBuilt() {
		binPath, err := s.buildBinary(workDir, svc, cat)
		if err != nil {
			return "", err
		}
		execStart = binPath
		if len(svc.Command) > 0 {
			execStart += " " + strings.Join(svc.Command, " ")
		}
	} else {
		execStart = dockerRunCommand(svc, env)
	}

	var after []string
	for _, d := range svc.DependsOn {
		after = append(after, d+".service")
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "[Unit]\nDescription=Persys %s (managed by Ignite)\n", svc.Name)
	fmt.Fprintf(&sb, "After=network-online.target%s\n", prefixJoin(" ", after))
	if len(after) > 0 {
		fmt.Fprintf(&sb, "Wants=%s\n", strings.Join(after, " "))
	}
	sb.WriteString("\n[Service]\nType=simple\n")
	// Env vars are set on the systemd unit (not baked into the docker run
	// command line) so bare `-e KEY` forwarding works uniformly for
	// image-based services -- see dockerRunCommand.
	for k, v := range env {
		fmt.Fprintf(&sb, "Environment=%s=%s\n", k, escapeUnitValue(v))
	}
	fmt.Fprintf(&sb, "ExecStart=%s\n", escapeUnitValue(execStart))
	if !svc.IsBuilt() {
		fmt.Fprintf(&sb, "ExecStop=-/usr/bin/docker stop ignite-%s\n", svc.Name)
		fmt.Fprintf(&sb, "ExecStartPre=-/usr/bin/docker rm -f ignite-%s\n", svc.Name)
	}
	sb.WriteString("Restart=on-failure\nRestartSec=5\n")
	if svc.IsBuilt() && svc.User != "" {
		fmt.Fprintf(&sb, "User=%s\n", strings.SplitN(svc.User, ":", 2)[0])
	}
	sb.WriteString("\n[Install]\nWantedBy=multi-user.target\n")
	return sb.String(), nil
}

// buildBinary compiles a source-based service with `go build`, matching
// what its Dockerfile would otherwise have done inside a container. The
// resulting binary is cached at <workDir>/bin/<service>; rebuilt every
// deploy so `spec.gitops.autoUpgrade` picking up a new commit actually
// takes effect.
func (s *Systemd) buildBinary(workDir string, svc catalog.Service, cat *catalog.Catalog) (string, error) {
	srcDir, err := svc.SourceDir(cat.ComposeDir)
	if err != nil {
		return "", err
	}
	binDir := filepath.Join(workDir, "bin")
	binPath := filepath.Join(binDir, svc.Name)

	if s.DryRun {
		fmt.Printf("[dry-run] would run: go build -o %s . (in %s)\n", binPath, srcDir)
		return binPath, nil
	}
	if _, err := os.Stat(srcDir); err != nil {
		return "", fmt.Errorf("source dir %s not found (build context misresolved?): %w", srcDir, err)
	}
	if _, err := exec.LookPath("go"); err != nil {
		return "", fmt.Errorf(
			"'go' not found in PATH; install the Go toolchain to build %s from source, "+
				"or place a pre-built binary at %s yourself", svc.Name, binPath)
	}
	if err := os.MkdirAll(binDir, 0o750); err != nil {
		return "", err
	}
	cmd := exec.Command("go", "build", "-o", binPath, ".")
	cmd.Dir = srcDir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("go build failed for %s: %w: %s", svc.Name, err, out)
	}
	return binPath, nil
}

// dockerRunCommand builds a foreground `docker run` invocation for an
// image-based (third-party) service, so systemd can supervise it directly.
// Env vars are forwarded bare (`-e KEY` with no value), which tells docker
// to pull KEY from the calling process's environment -- i.e. from the
// `Environment=` lines systemd already set on this same unit -- rather
// than being duplicated onto the command line.
func dockerRunCommand(svc catalog.Service, env map[string]string) string {
	args := []string{"/usr/bin/docker", "run", "--rm", "--name", "ignite-" + svc.Name}
	for _, p := range svc.Ports {
		args = append(args, "-p", p)
	}
	for _, v := range svc.Volumes {
		args = append(args, "-v", v)
	}
	for _, c := range svc.CapAdd {
		args = append(args, "--cap-add", c)
	}
	if svc.User != "" {
		args = append(args, "--user", svc.User)
	}
	for k := range env {
		args = append(args, "-e", k)
	}
	args = append(args, svc.Image)
	args = append(args, svc.Command...)
	return strings.Join(args, " ")
}

// localhostRewriter rewrites env var values that reference another
// catalog service by its compose network hostname (e.g. "vault:8200",
// "mongodb:27017") to "localhost:<port>". In compose/VM mode, services
// resolve each other via Docker's per-network DNS; in systemd mode there's
// no shared compose network, so every service -- native or
// docker-run-as-systemd-unit -- ends up reachable via ports published on
// the host itself. Without this rewrite, natively-run services would try
// to resolve hostnames like "vault" that simply don't exist outside a
// compose network.
func localhostRewriter(cat *catalog.Catalog) func(map[string]string) map[string]string {
	// Match "<serviceName>:<port digits>" specifically -- i.e. the service
	// name used as a hostname immediately followed by a numeric port, as in
	// "vault:8200" or "...@mongodb:27017". This deliberately does NOT match
	// a service name used as a URL scheme, e.g. the "mongodb" in
	// "mongodb://user:pass@mongodb:27017/db" -- there the name is followed
	// by "//", not a digit, so it's left alone; only the second occurrence
	// (the actual host) gets rewritten.
	res := make([]*regexp.Regexp, 0, len(cat.Services))
	for _, s := range cat.Services {
		res = append(res, regexp.MustCompile(`\b`+regexp.QuoteMeta(s.Name)+`:(\d)`))
	}
	return func(env map[string]string) map[string]string {
		out := make(map[string]string, len(env))
		for k, v := range env {
			for _, re := range res {
				v = re.ReplaceAllString(v, "localhost:$1")
			}
			out[k] = v
		}
		return out
	}
}

func prefixJoin(sep string, items []string) string {
	if len(items) == 0 {
		return ""
	}
	return sep + strings.Join(items, sep)
}

// escapeUnitValue escapes '%', which systemd unit files treat as a
// specifier prefix.
func escapeUnitValue(v string) string {
	return strings.ReplaceAll(v, "%", "%%")
}
