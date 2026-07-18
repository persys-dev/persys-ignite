package main

import (
	"context"
	"flag"
	"fmt"

	"github.com/persys-dev/persys-ignite/internal/reconciler"
)

// runBackup takes an on-demand snapshot. This supplements the automatic
// scheduled backups `ignite serve` runs per spec.recovery.backupInterval;
// it's useful before risky changes (e.g. right before `ignite upgrade`).
func runBackup(args []string) error {
	fs := flag.NewFlagSet("backup", flag.ExitOnError)
	cf := &commonFlags{}
	addCommonFlags(fs, cf)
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

	path, err := r.Recovery.Backup(context.Background())
	if err != nil {
		return fmt.Errorf("backup failed: %w", err)
	}
	fmt.Printf("backup written to %s\n", path)
	return nil
}
