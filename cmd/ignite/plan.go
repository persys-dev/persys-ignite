package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/persys-dev/persys-ignite/internal/preflight"
)

// runPlan probes this host's capabilities and recommends a spec.host.mode
// for `ignite init` to use. Run it before `init` (from the same directory
// you'll run `init` in): it writes .ignite-plan.yaml there, which `init`
// picks up automatically.
func runPlan(args []string) error {
	fs := flag.NewFlagSet("plan", flag.ExitOnError)
	writePlan := fs.Bool("write", true, "write "+preflight.PlanFileName+" to the current directory for `ignite init` to pick up")
	generatePrep := fs.Bool("prep", true, "print (and, if Ansible is available, generate) host-preparation instructions for the recommended mode")
	if err := fs.Parse(args); err != nil {
		return err
	}

	ctx := context.Background()
	report := preflight.Check(ctx)
	rec := report.Recommend()

	fmt.Print(preflight.FormatReport(report, rec))

	if *writePlan {
		if err := preflight.SavePlan(preflight.PlanFileName, rec); err != nil {
			return fmt.Errorf("writing %s: %w", preflight.PlanFileName, err)
		}
		fmt.Printf("\nwrote %s -- `ignite init` (run from this same directory) will use it.\n", preflight.PlanFileName)
	}

	if *generatePrep && !rec.Ready {
		fmt.Println()
		if report.HasAnsible {
			playbook := preflight.AnsiblePrepPlaybook(rec.Mode)
			if err := os.WriteFile(".ignite-prep.yml", []byte(playbook), 0o640); err != nil {
				return fmt.Errorf("writing .ignite-prep.yml: %w", err)
			}
			fmt.Println("Ansible is available -- wrote .ignite-prep.yml. Run it with:")
			fmt.Println("  ansible-playbook -i localhost, -c local .ignite-prep.yml")
		} else {
			fmt.Println("Manual steps to prepare this host:")
			fmt.Print(preflight.ManualInstructions(rec.Mode))
		}
	}

	return nil
}
