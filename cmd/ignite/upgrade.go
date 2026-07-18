package main

import (
	"context"
	"flag"
	"fmt"

	"github.com/persys-dev/persys-ignite/internal/reconciler"
)

// runUpgrade pulls the latest commit from the GitOps repo and, if the
// commit or any version fields changed, runs a full reconciliation pass to
// apply the new versions (control plane, compute-agent). With --check-only
// it reports whether an upgrade is available without applying it.
func runUpgrade(args []string) error {
	fs := flag.NewFlagSet("upgrade", flag.ExitOnError)
	cf := &commonFlags{}
	addCommonFlags(fs, cf)
	checkOnly := fs.Bool("check-only", false, "only report whether a new commit is available; don't apply it")
	if err := fs.Parse(args); err != nil {
		return err
	}
	setupLogging()

	cfg, err := loadIgniteConfig(cf.configPath)
	if err != nil {
		return err
	}
	r, err := reconciler.New(cfg)
	if err != nil {
		return fmt.Errorf("initializing reconciler: %w", err)
	}
	defer r.Store.Close()

	ctx := context.Background()
	if err := r.Git.EnsureCloned(ctx); err != nil {
		return err
	}
	before, err := r.Git.CurrentCommit(ctx)
	if err != nil {
		return err
	}
	changed, after, usedLocal, err := r.Git.Pull(ctx)
	if err != nil {
		return fmt.Errorf("pulling upstream repo: %w", err)
	}

	if usedLocal {
		fmt.Println("local checkout has changes not yet on origin (uncommitted, or committed but not pushed) -- " +
			"using it as-is rather than pulling over it. Push your changes for `ignite upgrade` to compare against origin.")
		return nil
	}
	if !changed {
		fmt.Printf("already up to date at %s\n", before)
		return nil
	}
	fmt.Printf("new commit available: %s -> %s\n", before, after)
	if *checkOnly {
		fmt.Println("--check-only set: not applying. Run `ignite upgrade` (without --check-only) or `ignite apply` to converge.")
		return nil
	}

	status, err := r.Apply(ctx)
	if status != nil {
		printStatus(status)
	}
	return err
}
