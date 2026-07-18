package main

import (
	"flag"
	"fmt"
	"log/slog"
	"os"

	"github.com/persys-dev/persys-ignite/internal/config"
	"github.com/persys-dev/persys-ignite/internal/version"
)

func versionString() string {
	return "persys-ignite " + version.String()
}

// commonFlags are accepted by every subcommand that talks to a cluster.
type commonFlags struct {
	configPath string
}

func addCommonFlags(fs *flag.FlagSet, cf *commonFlags) {
	fs.StringVar(&cf.configPath, "config", envOr("IGNITE_CONFIG", "/etc/persys-ignite/ignite.yaml"),
		"path to the local IgniteConfig file (env: IGNITE_CONFIG)")
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func loadIgniteConfig(path string) (*config.IgniteConfig, error) {
	cfg, err := config.LoadIgniteConfig(path)
	if err != nil {
		return nil, fmt.Errorf(
			"loading IgniteConfig from %s (run `ignite init` to scaffold one, or pass --config): %w", path, err)
	}
	return cfg, nil
}

func setupLogging() {
	level := slog.LevelInfo
	if os.Getenv("IGNITE_DEBUG") != "" {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))
}
