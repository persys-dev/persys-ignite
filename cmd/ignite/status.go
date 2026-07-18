package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/persys-dev/persys-ignite/internal/state"
)

func runStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	cf := &commonFlags{}
	addCommonFlags(fs, cf)
	showHistory := fs.Bool("history", false, "include recent reconciliation history")
	historyLimit := fs.Int("history-limit", 20, "number of history events to show")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := loadIgniteConfig(cf.configPath)
	if err != nil {
		return err
	}

	st, err := state.Open(cfg.WorkDir + "/state")
	if err != nil {
		return fmt.Errorf("opening state store: %w", err)
	}
	defer st.Close()

	var actual map[string]any
	hasActual, err := st.LoadActual(&actual)
	if err != nil {
		return fmt.Errorf("loading actual state: %w", err)
	}
	if !hasActual {
		fmt.Println("no reconciliation has run yet on this host. Run `ignite bootstrap` or `ignite apply`.")
		return nil
	}

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	fmt.Println("Actual state (last reconciliation):")
	_ = enc.Encode(actual)

	if *showHistory {
		events, err := st.History(*historyLimit)
		if err != nil {
			return fmt.Errorf("loading history: %w", err)
		}
		fmt.Printf("\nLast %d history events:\n", len(events))
		_ = enc.Encode(events)
	}

	return nil
}
