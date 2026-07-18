package main

import (
	"context"
	"flag"
	"fmt"

	"github.com/persys-dev/persys-ignite/internal/reconciler"
)

func runRestore(args []string) error {
	fs := flag.NewFlagSet("restore", flag.ExitOnError)
	cf := &commonFlags{}
	addCommonFlags(fs, cf)
	archive := fs.String("from", "", "path to the backup archive to restore (required)")
	reconcileAfter := fs.Bool("reconcile", true, "run a reconciliation pass immediately after restoring")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *archive == "" {
		return fmt.Errorf("--from is required (path to a backup archive produced by the recovery manager)")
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
	fmt.Printf("restoring from %s ...\n", *archive)
	if err := r.Recovery.Restore(ctx, *archive); err != nil {
		return fmt.Errorf("restore failed: %w", err)
	}
	fmt.Println("restore complete.")

	if *reconcileAfter {
		fmt.Println("running post-restore reconciliation pass ...")
		status, err := r.Apply(ctx)
		if status != nil {
			printStatus(status)
		}
		if err != nil {
			return fmt.Errorf("post-restore reconciliation failed (state was restored; investigate and re-run `ignite apply`): %w", err)
		}
	}
	return nil
}
