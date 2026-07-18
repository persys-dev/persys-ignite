package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/goccy/go-yaml"

	"github.com/persys-dev/persys-ignite/internal/config"
	"github.com/persys-dev/persys-ignite/internal/gitctl"
	"github.com/persys-dev/persys-ignite/internal/preflight"
)

func runInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	dir := fs.String("dir", "persys-cloud", "directory (relative to the current directory, unless "+
		"absolute) to scaffold cluster.yaml into: an existing persys-cloud checkout, or a path to clone "+
		"one into. You normally don't need to set this -- run `ignite init` from wherever you want the "+
		"checkout to live and it creates ./persys-cloud there.")
	mode := fs.String("mode", "aio", "cluster mode to scaffold: aio|ha|distributed")
	name := fs.String("name", "persys-cluster", "cluster metadata.name")
	repoURL := fs.String("repo-url", config.DefaultRepoURL, "Git remote URL for persys-cloud (or your fork). "+
		"Defaults to the public persys-dev/persys-cloud repo -- fine for trying Ignite out, but you'll "+
		"want your own fork/remote for a real deployment, since you won't have push access to push "+
		"cluster.yaml changes back to the upstream project.")
	branch := fs.String("branch", "main", "branch to clone/track")
	clusterFileName := fs.String("cluster-file", "cluster.yaml", "filename to write the cluster manifest as, relative to --dir")
	baremetal := fs.String("baremetal-provider", "anvil-mock", "baremetal provider to scaffold: anvil-mock|ansible|anvil")
	hostMode := fs.String("host-mode", "", "spec.host.mode to scaffold: systemd|container|vm|auto. "+
		"If not given, uses the recommendation from `ignite plan` (if you ran it in this same directory "+
		"first), else defaults to \"auto\".")
	writeIgniteConfig := fs.Bool("write-ignite-config", true, "also write a local ignite.yaml (daemon config, not part of GitOps)")
	force := fs.Bool("force", false, "overwrite an existing cluster manifest at --dir/--cluster-file if one is already present")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx := context.Background()

	resolvedHostMode, hostModeSource, err := resolveHostMode(*hostMode)
	if err != nil {
		return err
	}
	if hostModeSource != "" {
		fmt.Printf("using spec.host.mode: %s (%s)\n", resolvedHostMode, hostModeSource)
	}

	alreadyCloned := isGitRepo(*dir)
	switch {
	case alreadyCloned:
		fmt.Printf("using existing git checkout at %s\n", *dir)

	case *repoURL != "":
		// Nothing cloned at --dir yet: this is very likely a fresh
		// bootstrap host with no persys-cloud checkout on it at all, so
		// clone it -- the same clone the daemon would otherwise only do
		// later, on first `ignite bootstrap`/`serve`.
		if err := os.MkdirAll(*dir, 0o750); err != nil {
			return fmt.Errorf("creating %s: %w", *dir, err)
		}
		empty, err := dirIsEmpty(*dir)
		if err != nil {
			return err
		}
		if !empty {
			return fmt.Errorf(
				"%s exists, is not empty, and is not a git checkout -- `git clone` refuses to clone into it. "+
					"Point --dir at an empty directory (or an existing persys-cloud checkout) and retry", *dir)
		}
		fmt.Printf("cloning %s (branch %s) into %s ...\n", *repoURL, *branch, *dir)
		gc := gitctl.New(*repoURL, *branch, *dir)
		if err := gc.EnsureCloned(ctx); err != nil {
			return fmt.Errorf("cloning %s: %w", *repoURL, err)
		}
		fmt.Printf("cloned %s\n", *dir)

	default:
		return fmt.Errorf(
			"%s is not an existing git checkout and no --repo-url was given to clone one. "+
				"Either run this from inside an existing persys-cloud checkout, or pass "+
				"--repo-url so `ignite init` can clone it for you", *dir)
	}

	absDir, err := filepath.Abs(*dir)
	if err != nil {
		return fmt.Errorf("resolving absolute path for %s: %w", *dir, err)
	}

	if _, err := os.Stat(filepath.Join(absDir, "infra", "docker", "docker-compose.yml")); err != nil {
		fmt.Printf("\nwarning: %s has no infra/docker/docker-compose.yml -- this doesn't look like a "+
			"persys-cloud checkout. Ignite deploys whatever that file declares (see docs/CONTROL_PLANE.md), "+
			"so bootstrap will fail until it's present.\n\n", absDir)
	}

	clusterPath := filepath.Join(absDir, *clusterFileName)
	if _, err := os.Stat(clusterPath); err == nil && !*force {
		fmt.Printf("%s already exists; leaving it as-is (pass --force to overwrite)\n", clusterPath)
	} else {
		cluster := exampleCluster(*name, config.Mode(*mode), *baremetal, resolvedHostMode)
		data, err := yaml.Marshal(cluster)
		if err != nil {
			return fmt.Errorf("marshaling example cluster manifest: %w", err)
		}
		header := "# Managed by Persys Ignite. This file is the GitOps source of truth:\n" +
			"# commit changes here and Ignite will reconcile the running cluster to match.\n" +
			"# Schema reference: docs/CONFIGURATION.md in github.com/persys-dev/persys-ignite.\n\n"
		if err := os.WriteFile(clusterPath, append([]byte(header), data...), 0o640); err != nil {
			return fmt.Errorf("writing %s: %w", clusterPath, err)
		}
		fmt.Printf("wrote %s\n", clusterPath)
	}

	if *baremetal == "ansible" {
		fmt.Println("\nnote: baremetal provider 'ansible' requires spec.computePools[].nodes to be filled " +
			"in with real hosts before `ignite bootstrap` will succeed. See docs/ANSIBLE_PROVISIONING.md.")
	}

	if *writeIgniteConfig {
		// workDir holds Ignite's own runtime state (build cache, secrets,
		// backups, generated inventories/seeds) -- deliberately a sibling
		// of the repo checkout, not inside it, so none of that ends up
		// accidentally tracked by git. repoDir is set explicitly to the
		// exact checkout above: `ignite bootstrap`/`serve` will reuse it
		// as-is (a fetch at most) rather than cloning a second copy.
		workDir := filepath.Join(filepath.Dir(absDir), ".ignite")
		igniteCfg := &config.IgniteConfig{
			WorkDir:     workDir,
			RepoDir:     absDir,
			RepoURL:     *repoURL,
			Branch:      *branch,
			ClusterFile: *clusterFileName,
			APIAddr:     "0.0.0.0:9091",
		}
		icData, err := yaml.Marshal(igniteCfg)
		if err != nil {
			return fmt.Errorf("marshaling ignite.yaml: %w", err)
		}
		icPath := filepath.Join(absDir, "ignite.yaml")
		icHeader := "# Local daemon config (NOT tracked via GitOps). Install this to\n" +
			"# /etc/persys-ignite/ignite.yaml on each host running the ignite daemon.\n\n"
		if err := os.WriteFile(icPath, append([]byte(icHeader), icData...), 0o640); err != nil {
			return fmt.Errorf("writing %s: %w", icPath, err)
		}
		fmt.Printf("wrote %s\n", icPath)
		if *repoURL == config.DefaultRepoURL {
			fmt.Println("note: using the public persys-dev/persys-cloud repo as repoURL -- you won't have " +
				"push access to it. For a real deployment, fork it and pass --repo-url pointing at your fork " +
				"(or edit repoURL in ignite.yaml before running `ignite bootstrap`).")
		}
	}

	fmt.Printf("\nNext steps:\n" +
		"  1. Review and customize " + clusterPath + "\n" +
		"  2. cd " + absDir + " && git add " + *clusterFileName + " && git commit -m 'add ignite cluster spec' && git push\n" +
		"  3. Install the ignite binary on your bootstrap host, place ignite.yaml at /etc/persys-ignite/ignite.yaml\n" +
		"  4. Run: sudo ignite bootstrap\n" +
		"  5. Run: sudo ignite serve   # keeps reconciling from Git going forward\n")

	return nil
}

// resolveHostMode picks spec.host.mode for the generated cluster.yaml:
// the explicit --host-mode flag if given, else the recommendation from a
// `.ignite-plan.yaml` in the current directory if `ignite plan` was run
// first, else "auto".
func resolveHostMode(flagValue string) (config.HostMode, string, error) {
	if flagValue != "" {
		switch config.HostMode(flagValue) {
		case config.HostModeSystemd, config.HostModeContainer, config.HostModeVM, config.HostModeAuto:
			return config.HostMode(flagValue), "from --host-mode", nil
		default:
			return "", "", fmt.Errorf("--host-mode must be one of systemd|container|vm|auto, got %q", flagValue)
		}
	}
	pf, err := preflight.LoadPlan(preflight.PlanFileName)
	if err != nil {
		return "", "", err
	}
	if pf != nil {
		return pf.HostMode, fmt.Sprintf("from %s, generated %s", preflight.PlanFileName, pf.GeneratedAt.Format("2006-01-02 15:04 MST")), nil
	}
	return config.HostModeAuto, "", nil
}

func isGitRepo(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

func dirIsEmpty(dir string) (bool, error) {
	f, err := os.Open(dir)
	if err != nil {
		return false, err
	}
	defer f.Close()
	_, err = f.Readdirnames(1)
	if err == nil {
		return false, nil
	}
	return true, nil
}

func exampleCluster(name string, mode config.Mode, baremetal string, hostMode config.HostMode) *config.Cluster {
	c := &config.Cluster{
		APIVersion: "ignite.persys.dev/v1",
		Kind:       "Cluster",
		Metadata:   config.Metadata{Name: name},
		Spec: config.ClusterSpec{
			Mode: mode,
			Host: config.HostSpec{
				Mode: hostMode,
				Resources: config.HostResources{
					ControlPlane: config.ResourceSpec{CPU: 4, Memory: "8Gi"},
				},
			},
			ControlPlane: config.ControlPlaneSpec{
				Replicas:     1,
				Version:      "v0.2.0",
				StorageClass: "local-path",
			},
			ComputePools: []config.ComputePool{
				{
					Name:          "default",
					Replicas:      1,
					HardwareClass: "standard",
					Agent: config.AgentSpec{
						Image:   "persys/compute-agent",
						Version: "latest",
					},
				},
			},
			Providers: config.ProvidersSpec{
				Virtualization: "libvirt",
				Baremetal:      baremetal,
			},
			GitOps: config.GitOpsSpec{
				ReconcileInterval: "60s",
				AutoUpgrade:       true,
				UpstreamRepo:      config.DefaultRepoURL,
				Webhook: config.WebhookSpec{
					Enabled:   true,
					Port:      8080,
					SecretRef: "vault:secret/ignite/webhook",
				},
			},
			Recovery: config.RecoverySpec{
				Enabled:        true,
				BackupInterval: "4h",
			},
		},
	}

	if mode != config.ModeAIO {
		c.Spec.ControlPlane.Replicas = 3
		c.Spec.ComputePools = []config.ComputePool{
			{
				Name:          "default",
				Replicas:      3,
				HardwareClass: "standard",
				Agent:         config.AgentSpec{Image: "persys/compute-agent", Version: "latest"},
			},
			{
				Name:          "gpu",
				Replicas:      0,
				HardwareClass: "nvidia-a100",
				Agent:         config.AgentSpec{Image: "persys/compute-agent", Version: "latest"},
			},
		}
		if baremetal == "ansible" {
			for i := range c.Spec.ComputePools {
				c.Spec.ComputePools[i].Nodes = []config.StaticNode{
					{Name: "node-1", Host: "10.0.0.11", User: "ubuntu"},
					{Name: "node-2", Host: "10.0.0.12", User: "ubuntu"},
					{Name: "node-3", Host: "10.0.0.13", User: "ubuntu"},
				}
			}
		}
	}

	return c
}
