// Package reconciler implements Ignite's main convergence loop: pull Git,
// parse the Cluster spec, compare Desired vs Actual state as reported by
// Provider Engines, and apply the minimal changes needed to converge —
// idempotent, retryable, and checkpointed via the state Store.
package reconciler

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/persys-dev/persys-ignite/internal/agent"
	"github.com/persys-dev/persys-ignite/internal/config"
	"github.com/persys-dev/persys-ignite/internal/gitctl"
	"github.com/persys-dev/persys-ignite/internal/host"
	"github.com/persys-dev/persys-ignite/internal/provider"
	"github.com/persys-dev/persys-ignite/internal/provider/ansible"
	"github.com/persys-dev/persys-ignite/internal/provider/anvilmock"
	"github.com/persys-dev/persys-ignite/internal/provider/libvirt"
	"github.com/persys-dev/persys-ignite/internal/recovery"
	"github.com/persys-dev/persys-ignite/internal/secret"
	"github.com/persys-dev/persys-ignite/internal/state"
)

type Reconciler struct {
	IgniteCfg *config.IgniteConfig
	Git       *gitctl.Controller
	Store     state.Store
	Agent     *agent.Manager
	Secrets   secret.Manager
	Recovery  *recovery.Manager
	Providers *provider.Registry

	// LastStatus caches the most recent reconciliation result for the API.
	LastStatus *Status
}

// Status summarizes the outcome of a reconciliation pass for `ignite
// status` and the /status API endpoint.
type Status struct {
	Timestamp   time.Time                  `json:"timestamp"`
	Commit      string                     `json:"commit"`
	ClusterName string                     `json:"clusterName"`
	Mode        config.Mode                `json:"mode"`
	HostMode    config.HostMode            `json:"hostMode"`
	Services    []agent.ServiceStatus      `json:"services,omitempty"`
	Pools       map[string][]provider.Node `json:"pools"`
	Errors      []string                   `json:"errors,omitempty"`
}

// New wires up a Reconciler from a fully-loaded IgniteConfig. It registers
// the default set of providers (anvil-mock, ansible, libvirt).
func New(cfg *config.IgniteConfig) (*Reconciler, error) {
	repoDir := cfg.RepoDir // set by `ignite init`, or defaulted to <workDir>/repo by config.LoadIgniteConfig
	git := gitctl.New(cfg.RepoURL, cfg.Branch, repoDir)

	st, err := state.Open(cfg.WorkDir + "/state")
	if err != nil {
		return nil, err
	}

	sysd := host.NewSystemd()
	compose := host.NewCompose()
	var sshPubKey string
	if cfg.VM.SSHPubKeyPath != "" {
		if data, err := os.ReadFile(cfg.VM.SSHPubKeyPath); err == nil {
			sshPubKey = strings.TrimSpace(string(data))
		} else {
			slog.Warn("could not read VM SSH public key, VM host mode will be unable to provision", "path", cfg.VM.SSHPubKeyPath, "err", err)
		}
	}
	vm := host.NewVM(cfg.VM.URI, cfg.VM.Name, cfg.VM.ImagePath, cfg.VM.SSHUser, sshPubKey, cfg.VM.SSHKeyPath)
	agentMgr := agent.NewManager(sysd, compose, vm, cfg.WorkDir)

	var secrets secret.Manager
	if cfg.SecretBackend.Type == "vault" {
		secrets = secret.NewVaultManager(cfg.SecretBackend.VaultAddr, "", "")
	} else {
		lm, err := secret.NewLocalManager(cfg.WorkDir + "/secrets")
		if err != nil {
			return nil, err
		}
		secrets = lm
	}

	rec := recovery.NewManager(cfg.WorkDir+"/backups", cfg.WorkDir+"/state", nil)

	registry := provider.NewRegistry()
	registry.Register(anvilmock.New(cfg.WorkDir))
	registry.Register(ansible.New(cfg.WorkDir+"/ansible-run", ""))
	registry.Register(libvirt.New(""))

	return &Reconciler{
		IgniteCfg: cfg,
		Git:       git,
		Store:     st,
		Agent:     agentMgr,
		Secrets:   secrets,
		Recovery:  rec,
		Providers: registry,
	}, nil
}

// loadCluster ensures the repo is cloned/up to date and parses the cluster
// manifest from it. If the local checkout has changes that don't exist
// upstream yet (uncommitted, or committed-but-unpushed -- e.g. a
// cluster.yaml `ignite init` just created), it deliberately does NOT pull
// over them; the local file is used as-is.
func (r *Reconciler) loadCluster(ctx context.Context) (*config.Cluster, bool, error) {
	if err := r.Git.EnsureCloned(ctx); err != nil {
		return nil, false, fmt.Errorf("cloning repo: %w", err)
	}
	changed, commit, usedLocal, err := r.Git.Pull(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("pulling repo: %w", err)
	}
	if usedLocal {
		slog.Info("using local repo state as-is: it has changes not yet on origin " +
			"(uncommitted, or committed but not pushed) -- not overwriting them")
	}
	manifestPath := r.Git.FilePath(r.IgniteCfg.ClusterFile)
	cluster, err := config.LoadClusterFromFile(manifestPath)
	if err != nil {
		if usedLocal {
			return nil, changed, fmt.Errorf(
				"loading cluster manifest from local checkout at %s (not yet pushed to origin): %w", manifestPath, err)
		}
		return nil, changed, fmt.Errorf("loading cluster manifest: %w", err)
	}
	cluster.SourceCommit = commit
	return cluster, changed, nil
}

// Bootstrap runs the seven-step idempotent bootstrap process described in
// the design doc. Steps 3/4 (Vault+etcd bootstrap, core Persys services
// installation) are delegated to the secret manager and, for now, to the
// operator's existing install tooling for persys-scheduler/persys-gateway;
// Ignite's job here is to create the bootstrap tokens and get compute
// agents up, which is the piece it fully owns today.
func (r *Reconciler) Bootstrap(ctx context.Context) (*Status, error) {
	cluster, _, err := r.loadCluster(ctx)
	if err != nil {
		r.record(ctx, "bootstrap", false, err.Error())
		return nil, err
	}
	slog.Info("bootstrap: networks & storage", "mode", cluster.Spec.Mode)
	// Step 1: networks & storage -- for AIO this is a no-op (uses host
	// networking); HA/distributed VM networking is owned by the libvirt
	// provider once implemented.

	slog.Info("bootstrap: control plane provisioning")
	// Step 2: control plane provisioning. AIO runs control plane services as
	// systemd units on the local host (assumed already installed via the
	// persys-cloud release packages); HA/distributed requires the libvirt
	// provider (not yet implemented -- see internal/provider/libvirt).

	slog.Info("bootstrap: vault + bootstrap tokens")
	// Step 3: Vault + bootstrap tokens.
	if _, err := r.Secrets.GenerateBootstrapToken("cluster-bootstrap"); err != nil {
		r.record(ctx, "bootstrap", false, err.Error())
		return nil, fmt.Errorf("generating bootstrap token: %w", err)
	}

	slog.Info("bootstrap: core persys services")
	// Step 4: core Persys services (persys-scheduler, persys-gateway) --
	// installed via the operator's existing systemd units / release
	// packages from github.com/persys-dev/persys-cloud; Ignite does not
	// reinstall these itself in this release.

	slog.Info("bootstrap: compute agent deployment")
	if err := r.Store.SaveDesired(cluster); err != nil {
		slog.Warn("failed to persist desired state", "err", err)
	}
	status, err := r.applyComputePools(ctx, cluster)
	if err != nil {
		r.record(ctx, "bootstrap", false, err.Error())
		if serr := r.Store.SaveActual(status); serr != nil {
			slog.Warn("failed to persist actual state", "err", serr)
		}
		return status, err
	}
	if cluster.Spec.Mode == config.ModeAIO {
		svcStatus, err := r.Agent.DeployControlPlane(ctx, r.Git.Dir, cluster)
		status.Services = svcStatus
		if err != nil {
			r.record(ctx, "bootstrap", false, err.Error())
			if serr := r.Store.SaveActual(status); serr != nil {
				slog.Warn("failed to persist actual state", "err", serr)
			}
			return status, fmt.Errorf("deploying control plane: %w", err)
		}
	}

	slog.Info("bootstrap: quorum & health verification")
	// Step 6: quorum/health verification -- covered by `ignite status` /
	// the API's /readyz endpoint, which callers should check post-bootstrap.

	if err := r.Store.SaveActual(status); err != nil {
		slog.Warn("failed to persist actual state", "err", err)
	}
	slog.Info("bootstrap: continuous reconciliation enabled")
	r.record(ctx, "bootstrap", true, "bootstrap completed")
	r.LastStatus = status
	return status, nil
}

// Apply runs a single reconciliation pass: pull, diff, converge.
func (r *Reconciler) Apply(ctx context.Context) (*Status, error) {
	cluster, _, err := r.loadCluster(ctx)
	if err != nil {
		r.record(ctx, "reconcile", false, err.Error())
		return nil, err
	}
	if err := r.Store.SaveDesired(cluster); err != nil {
		slog.Warn("failed to persist desired state", "err", err)
	}

	status, err := r.applyComputePools(ctx, cluster)
	if cluster.Spec.Mode == config.ModeAIO {
		svcStatus, aerr := r.Agent.DeployControlPlane(ctx, r.Git.Dir, cluster)
		status.Services = svcStatus
		if aerr != nil {
			status.Errors = append(status.Errors, aerr.Error())
			if err == nil {
				err = aerr
			}
		}
	}

	if serr := r.Store.SaveActual(status); serr != nil {
		slog.Warn("failed to persist actual state", "err", serr)
	}
	r.record(ctx, "reconcile", err == nil, summarize(status, err))
	r.LastStatus = status
	return status, err
}

func (r *Reconciler) applyComputePools(ctx context.Context, cluster *config.Cluster) (*Status, error) {
	status := &Status{
		Timestamp:   time.Now().UTC(),
		Commit:      cluster.SourceCommit,
		ClusterName: cluster.Metadata.Name,
		Mode:        cluster.Spec.Mode,
		HostMode:    cluster.Spec.Host.Mode,
		Pools:       map[string][]provider.Node{},
	}

	var firstErr error
	for _, pool := range cluster.Spec.ComputePools {
		providerName := cluster.Spec.Providers.Baremetal
		p, ok := r.Providers.Get(providerName)
		if !ok {
			err := fmt.Errorf("unknown baremetal provider %q for pool %q", providerName, pool.Name)
			status.Errors = append(status.Errors, err.Error())
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		nodes, err := r.Agent.DeployPool(ctx, p, pool)
		status.Pools[pool.Name] = nodes
		if err != nil {
			status.Errors = append(status.Errors, err.Error())
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return status, firstErr
}

// Run starts the continuous reconciliation loop honoring
// spec.gitops.reconcileInterval, re-checked on every pass so interval
// changes in Git take effect without a daemon restart. It blocks until ctx
// is cancelled. onResult, if non-nil, is called after every pass with
// whether it succeeded, so callers (e.g. the API server) can expose
// reconciliation health without this package importing them.
func (r *Reconciler) Run(ctx context.Context, triggerCh <-chan struct{}, onResult func(success bool)) {
	interval := 60 * time.Second
	timer := time.NewTimer(0) // fire immediately on start
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			slog.Info("reconciler stopping")
			return
		case <-triggerCh:
			slog.Info("reconciliation triggered by webhook")
		case <-timer.C:
		}

		status, err := r.Apply(ctx)
		if err != nil {
			slog.Error("reconciliation pass failed", "err", err)
		} else {
			slog.Info("reconciliation pass complete", "commit", status.Commit)
		}
		if onResult != nil {
			onResult(err == nil)
		}

		if cluster, _, cerr := r.peekInterval(ctx); cerr == nil {
			if d, perr := time.ParseDuration(cluster); perr == nil {
				interval = d
			}
		}
		timer.Reset(interval)
	}
}

// peekInterval re-reads just the reconcileInterval field, cheaply, from the
// last-loaded manifest on disk without a fresh git pull (Apply already did
// that this cycle).
func (r *Reconciler) peekInterval(_ context.Context) (string, bool, error) {
	manifestPath := r.Git.FilePath(r.IgniteCfg.ClusterFile)
	cluster, err := config.LoadClusterFromFile(manifestPath)
	if err != nil {
		return "60s", false, err
	}
	return cluster.Spec.GitOps.ReconcileInterval, true, nil
}

// RunBackupSchedule runs spec.recovery-driven periodic backups until ctx is
// cancelled. It re-reads the recovery interval/enabled flag from the local
// manifest checkout on each cycle so GitOps changes to backupInterval take
// effect without a daemon restart, mirroring Run's interval handling.
func (r *Reconciler) RunBackupSchedule(ctx context.Context) {
	interval := 4 * time.Hour
	timer := time.NewTimer(interval)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		manifestPath := r.Git.FilePath(r.IgniteCfg.ClusterFile)
		cluster, err := config.LoadClusterFromFile(manifestPath)
		if err != nil {
			slog.Warn("backup schedule: could not read cluster manifest, using previous interval", "err", err)
			timer.Reset(interval)
			continue
		}

		if cluster.Spec.Recovery.Enabled {
			if path, err := r.Recovery.Backup(ctx); err != nil {
				slog.Error("scheduled backup failed", "err", err)
				r.record(ctx, "backup", false, err.Error())
			} else {
				slog.Info("scheduled backup complete", "path", path)
				r.record(ctx, "backup", true, path)
			}
		}

		if d, err := time.ParseDuration(cluster.Spec.Recovery.BackupInterval); err == nil {
			interval = d
		}
		timer.Reset(interval)
	}
}

func (r *Reconciler) record(ctx context.Context, action string, success bool, msg string) {
	commit, _ := r.Git.CurrentCommit(ctx)
	if err := r.Store.AppendHistory(state.HistoryEvent{
		Commit:  commit,
		Action:  action,
		Success: success,
		Message: msg,
	}); err != nil {
		slog.Warn("failed to append history", "err", err)
	}
}

func summarize(status *Status, err error) string {
	if err == nil {
		return "ok"
	}
	if len(status.Errors) > 0 {
		return status.Errors[0]
	}
	return err.Error()
}
