package config

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/goccy/go-yaml"
)

// LoadClusterFromBytes parses a Cluster manifest from raw YAML bytes.
func LoadClusterFromBytes(data []byte) (*Cluster, error) {
	var c Cluster
	if err := yaml.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("parsing cluster manifest: %w", err)
	}
	applyDefaults(&c)
	if err := Validate(&c); err != nil {
		return nil, err
	}
	return &c, nil
}

// LoadClusterFromFile reads and parses a Cluster manifest from disk.
func LoadClusterFromFile(path string) (*Cluster, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading cluster manifest %s: %w", path, err)
	}
	c, err := LoadClusterFromBytes(data)
	if err != nil {
		return nil, err
	}
	c.SourcePath = path
	return c, nil
}

// LoadIgniteConfig reads the local (non-GitOps) daemon configuration.
func LoadIgniteConfig(path string) (*IgniteConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading ignite config %s: %w", path, err)
	}
	var cfg IgniteConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parsing ignite config: %w", err)
	}
	applyIgniteConfigDefaults(&cfg)
	return &cfg, nil
}

func applyDefaults(c *Cluster) {
	if c.APIVersion == "" {
		c.APIVersion = "ignite.persys.dev/v1"
	}
	if c.Kind == "" {
		c.Kind = "Cluster"
	}
	if c.Spec.Host.Mode == "" {
		c.Spec.Host.Mode = HostModeAuto
	}
	if c.Spec.GitOps.ReconcileInterval == "" {
		c.Spec.GitOps.ReconcileInterval = "60s"
	}
	if c.Spec.Providers.Baremetal == "" {
		// No Persys Anvil deployment is assumed yet: default to the mock
		// provider so `ignite bootstrap` works out of the box for local/dev
		// use without requiring extra flags.
		c.Spec.Providers.Baremetal = "anvil-mock"
	}
	if c.Spec.Providers.Virtualization == "" {
		c.Spec.Providers.Virtualization = "libvirt"
	}
	if c.Spec.Recovery.BackupInterval == "" {
		c.Spec.Recovery.BackupInterval = "4h"
	}
	if c.Spec.Recovery.BackupDir == "" {
		c.Spec.Recovery.BackupDir = "/var/lib/persys-ignite/backups"
	}
}

func applyIgniteConfigDefaults(cfg *IgniteConfig) {
	if cfg.WorkDir == "" {
		cfg.WorkDir = "/var/lib/persys-ignite"
	}
	if cfg.RepoURL == "" {
		cfg.RepoURL = DefaultRepoURL
	}
	if cfg.RepoDir == "" {
		cfg.RepoDir = filepath.Join(cfg.WorkDir, "repo")
	}
	if cfg.Branch == "" {
		cfg.Branch = "main"
	}
	if cfg.ClusterFile == "" {
		cfg.ClusterFile = "cluster.yaml"
	}
	if cfg.APIAddr == "" {
		cfg.APIAddr = "127.0.0.1:9091"
	}
	if cfg.SecretBackend.Type == "" {
		cfg.SecretBackend.Type = "local"
	}
}
