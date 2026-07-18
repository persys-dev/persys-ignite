package main

import (
	"context"
	"flag"
	"fmt"

	"github.com/persys-dev/persys-ignite/internal/reconciler"
)

func runApply(args []string) error {
	fs := flag.NewFlagSet("apply", flag.ExitOnError)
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

	status, err := r.Apply(context.Background())
	if status != nil {
		printStatus(status)
	}
	return err
}
