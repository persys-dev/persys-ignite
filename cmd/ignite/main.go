// Command ignite is the single binary described in the Persys Ignite design
// doc: it bootstraps a new Persys Cloud cluster from Git, then keeps it
// reconciled, healthy, and up to date.
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}

	cmd := os.Args[1]
	args := os.Args[2:]

	var err error
	switch cmd {
	case "init":
		err = runInit(args)
	case "plan":
		err = runPlan(args)
	case "bootstrap":
		err = runBootstrap(args)
	case "serve":
		err = runServe(args)
	case "apply":
		err = runApply(args)
	case "status":
		err = runStatus(args)
	case "restore":
		err = runRestore(args)
	case "upgrade":
		err = runUpgrade(args)
	case "backup":
		err = runBackup(args)
	case "version", "-v", "--version":
		runVersion()
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "ignite: unknown command %q\n\n", cmd)
		usage()
		os.Exit(1)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "ignite %s: error: %v\n", cmd, err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `ignite - Persys Ignite: bootstrap and reconciliation engine for Persys Cloud

Usage:
  ignite <command> [flags]

Commands:
  plan        Preflight-check this host and recommend a spec.host.mode
  init        Scaffold a new Git repo with example Cluster/IgniteConfig manifests
  bootstrap   Run the initial cluster bootstrap (idempotent)
  serve       Run the reconciliation + webhook daemon
  apply       Run a single manual reconciliation pass
  status      Show desired vs actual state
  restore     Disaster recovery: restore from a backup archive
  upgrade     Trigger a GitOps-driven component upgrade check
  backup      Take an on-demand state backup (also runs automatically in 'serve')
  version     Print version information

Run 'ignite <command> -h' for command-specific flags.
`)
}

func runVersion() {
	fmt.Println(versionString())
}
