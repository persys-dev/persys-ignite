// Package catalog parses persys-cloud's own docker-compose.yml
// (infra/docker/docker-compose.yml) into a service catalog. This is the
// single source of truth for what control-plane and backing services
// exist: Ignite does not hardcode a list of services anywhere. When
// persys-cloud adds, removes, or reconfigures a service in that compose
// file, Ignite picks it up on the next `git pull` with zero code changes.
//
// Deliberately minimal: this is not a general docker-compose spec
// implementation. It supports the short-form syntax persys-cloud's compose
// file actually uses (string ports/volumes/depends_on lists, map or list
// environment) and ignores fields Ignite doesn't need (networks, restart
// policies, etc.) rather than trying to model the entire compose schema.
package catalog

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/goccy/go-yaml"
)

// Build describes a service built from source within the repo, as opposed
// to a third-party image pulled as-is.
type Build struct {
	Context    string // relative to the compose file's directory
	Dockerfile string // relative to Context; defaults to "Dockerfile"
}

// Service is one entry under `services:` in the compose file.
type Service struct {
	Name        string
	Build       *Build   // non-nil if this service builds from source
	Image       string   // set when Build is nil
	Ports       []string // "host:container" short syntax, as-is
	Env         map[string]string
	DependsOn   []string
	Volumes     []string
	Command     []string
	User        string
	CapAdd      []string
	NetworkMode string
	Privileged  bool
}

// IsBuilt reports whether this service is a Persys-authored binary built
// from source, versus a third-party image.
func (s Service) IsBuilt() bool { return s.Build != nil }

// SourceDir resolves the directory (relative to repoRoot) containing this
// service's Go source, by convention the Dockerfile's directory -- this
// matches every service in persys-cloud's compose file today (e.g.
// persys-gateway/Dockerfile -> source lives in persys-gateway/).
func (s Service) SourceDir(composeFileDir string) (string, error) {
	if s.Build == nil {
		return "", fmt.Errorf("service %q has no build context (image-based service)", s.Name)
	}
	ctx := filepath.Clean(filepath.Join(composeFileDir, s.Build.Context))
	dockerfile := s.Build.Dockerfile
	if dockerfile == "" {
		dockerfile = "Dockerfile"
	}
	return filepath.Dir(filepath.Join(ctx, dockerfile)), nil
}

// Catalog is the parsed compose file, with services in dependency order
// (a service never appears before something it depends_on).
type Catalog struct {
	Services   []Service
	ComposeDir string // directory containing the compose file, for resolving build contexts
}

// Parse reads and parses a docker-compose.yml at path.
func Parse(path string) (*Catalog, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading compose file %s: %w", path, err)
	}
	var doc struct {
		Services map[string]map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parsing compose file %s: %w", path, err)
	}

	byName := map[string]Service{}
	for name, raw := range doc.Services {
		svc := Service{Name: name}

		if b, ok := raw["build"]; ok {
			svc.Build = parseBuild(b)
		}
		if img, ok := raw["image"].(string); ok {
			svc.Image = img
		}
		svc.Ports = toStringList(raw["ports"])
		svc.Volumes = toStringList(raw["volumes"])
		svc.CapAdd = toStringList(raw["cap_add"])
		svc.DependsOn = parseDependsOn(raw["depends_on"])
		svc.Env = parseEnv(raw["environment"])
		svc.Command = toStringList(raw["command"])
		if u, ok := raw["user"].(string); ok {
			svc.User = u
		}
		if nm, ok := raw["network_mode"].(string); ok {
			svc.NetworkMode = nm
		}
		if p, ok := raw["privileged"].(bool); ok {
			svc.Privileged = p
		}

		if svc.Build == nil && svc.Image == "" {
			return nil, fmt.Errorf("service %q has neither build nor image", name)
		}
		byName[name] = svc
	}

	ordered, err := topoSort(byName)
	if err != nil {
		return nil, err
	}
	return &Catalog{Services: ordered, ComposeDir: filepath.Dir(path)}, nil
}

// Get looks up a service by name.
func (c *Catalog) Get(name string) (Service, bool) {
	for _, s := range c.Services {
		if s.Name == name {
			return s, true
		}
	}
	return Service{}, false
}

func parseBuild(v any) *Build {
	switch b := v.(type) {
	case string:
		return &Build{Context: b}
	case map[string]any:
		build := &Build{}
		if ctx, ok := b["context"].(string); ok {
			build.Context = ctx
		}
		if df, ok := b["dockerfile"].(string); ok {
			build.Dockerfile = df
		}
		return build
	default:
		return &Build{Context: "."}
	}
}

// parseEnv supports both compose environment styles:
//
//	environment:
//	  - KEY=value
//	  - KEY=${VAR:-default}
//
//	environment:
//	  KEY: value
//
// `${VAR}` / `${VAR:-default}` references are resolved against the current
// process environment (matching what `docker compose` itself does when
// invoked without a separate .env file), falling back to the declared
// default, or "" if neither is set.
func parseEnv(v any) map[string]string {
	out := map[string]string{}
	switch e := v.(type) {
	case []any:
		for _, item := range e {
			s, ok := item.(string)
			if !ok {
				continue
			}
			k, val, ok := splitKV(s)
			if ok {
				out[k] = resolveInterpolation(val)
			}
		}
	case map[string]any:
		for k, v := range e {
			out[k] = resolveInterpolation(fmt.Sprint(v))
		}
	}
	return out
}

func splitKV(s string) (key, val string, ok bool) {
	for i := 0; i < len(s); i++ {
		if s[i] == '=' {
			return s[:i], s[i+1:], true
		}
	}
	return "", "", false
}

// resolveInterpolation resolves a single `${VAR}` or `${VAR:-default}`
// expression. Compose values that are entirely one such expression (the
// overwhelmingly common case in persys-cloud's compose file) resolve
// cleanly; literal values pass through unchanged.
func resolveInterpolation(raw string) string {
	if len(raw) < 4 || raw[0] != '$' || raw[1] != '{' || raw[len(raw)-1] != '}' {
		return raw
	}
	inner := raw[2 : len(raw)-1]
	varName, def, hasDefault := splitDefault(inner)
	if v, ok := os.LookupEnv(varName); ok && v != "" {
		return v
	}
	if hasDefault {
		return def
	}
	return ""
}

func splitDefault(s string) (name, def string, hasDefault bool) {
	for i := 0; i+1 < len(s); i++ {
		if s[i] == ':' && s[i+1] == '-' {
			return s[:i], s[i+2:], true
		}
	}
	return s, "", false
}

func parseDependsOn(v any) []string {
	switch d := v.(type) {
	case []any:
		return toStringList(d)
	case map[string]any:
		names := make([]string, 0, len(d))
		for k := range d {
			names = append(names, k)
		}
		sort.Strings(names)
		return names
	default:
		return nil
	}
}

func toStringList(v any) []string {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		out = append(out, fmt.Sprint(item))
	}
	return out
}

// topoSort orders services so every dependency appears before its
// dependents (Kahn's algorithm), needed so systemd unit start order and
// container startup order are correct. Falls back to appending anything
// left over (e.g. a dependency cycle, or a depends_on referencing a
// service outside this file) rather than failing the whole catalog load.
func topoSort(byName map[string]Service) ([]Service, error) {
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	sort.Strings(names) // stable base order before topo adjustment

	visited := map[string]bool{}
	var order []Service
	var visit func(n string, stack map[string]bool) error
	visit = func(n string, stack map[string]bool) error {
		if visited[n] {
			return nil
		}
		if stack[n] {
			return nil // cycle: skip re-entering rather than failing the whole load
		}
		svc, ok := byName[n]
		if !ok {
			return nil // depends_on referencing something not in this file
		}
		stack[n] = true
		for _, dep := range svc.DependsOn {
			if err := visit(dep, stack); err != nil {
				return err
			}
		}
		visited[n] = true
		order = append(order, svc)
		return nil
	}
	for _, n := range names {
		if err := visit(n, map[string]bool{}); err != nil {
			return nil, err
		}
	}
	return order, nil
}
