package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/persys-dev/persys-ignite/internal/reconciler"
)

func runBootstrap(args []string) error {
	fs := flag.NewFlagSet("bootstrap", flag.ExitOnError)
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

	status, err := r.Bootstrap(context.Background())
	if status != nil {
		printStatus(status)
	}
	if err != nil {
		return err
	}
	fmt.Println("\nbootstrap complete. Run `ignite serve` to keep the cluster reconciled from Git.")
	return nil
}

func printStatus(status *reconciler.Status) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(status)
}
