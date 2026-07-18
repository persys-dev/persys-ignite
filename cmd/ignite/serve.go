package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/persys-dev/persys-ignite/internal/api"
	"github.com/persys-dev/persys-ignite/internal/reconciler"
)

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	cf := &commonFlags{}
	addCommonFlags(fs, cf)
	apiAddr := fs.String("api-addr", "", "override the API/webhook listen address from ignite.yaml (host:port)")
	webhookSecret := fs.String("webhook-secret", envOr("IGNITE_WEBHOOK_SECRET", ""),
		"HMAC secret for validating GitOps webhook deliveries (env: IGNITE_WEBHOOK_SECRET)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	setupLogging()

	cfg, err := loadIgniteConfig(cf.configPath)
	if err != nil {
		return err
	}
	if *apiAddr != "" {
		cfg.APIAddr = *apiAddr
	}

	r, err := reconciler.New(cfg)
	if err != nil {
		return fmt.Errorf("initializing reconciler: %w", err)
	}
	defer r.Store.Close()

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	srv := api.NewServer(cfg.APIAddr, r)

	go r.Run(ctx, srv.TriggerCh, srv.RecordResult)
	go r.RunBackupSchedule(ctx)

	fmt.Printf("persys-ignite serving on %s (webhook: %v)\n", cfg.APIAddr, *webhookSecret != "")
	return srv.ListenAndServe(ctx, *webhookSecret)
}
