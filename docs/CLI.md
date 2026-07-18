# CLI Reference

All subcommands accept `--config <path>` (default: `$IGNITE_CONFIG` or
`/etc/persys-ignite/ignite.yaml`) pointing at the local `ignite.yaml`
daemon config (see [CONFIGURATION.md](CONFIGURATION.md)).

Set `IGNITE_DEBUG=1` for debug-level logging on any subcommand.

## `ignite plan`

Preflight-checks this host (Docker, Docker Compose, the Go toolchain,
systemd, KVM/virt-install/genisoimage, Ansible) and recommends a
`spec.host.mode` for `ignite init` to use. Run it first, from the same
directory you'll run `init` in -- it writes `.ignite-plan.yaml` there,
which `init` reads automatically.

```
ignite plan [flags]

  --write bool    write .ignite-plan.yaml for `ignite init` to pick up (default true)
  --prep bool     print host-preparation instructions for the recommended mode,
                  generating .ignite-prep.yml if Ansible is available (default true)
```

If nothing is fully ready, it still recommends the mode with the smallest
lift to prepare (usually `container`) and tells you exactly what to
install -- either a generated Ansible playbook (`.ignite-prep.yml`, if
`ansible-playbook` is already on this host) or copy-pasteable `apt-get`
commands.

## `ignite init`

Scaffold a cluster manifest. Run it from wherever you want the checkout to
live -- by default it creates `./persys-cloud` there (cloning
`--repo-url` into it if nothing's checked out yet), rather than requiring
you to `cd` into an existing checkout first or specify a target directory.

```
ignite init [flags]

  --dir string                    directory (relative to the current directory unless
                                   absolute) to scaffold into (default "persys-cloud")
  --mode string                   aio | ha | distributed (default "aio")
  --name string                   cluster metadata.name (default "persys-cluster")
  --repo-url string                Git remote URL for persys-cloud (or your fork).
                                    Defaults to the public persys-dev/persys-cloud repo --
                                    fine for trying Ignite out, but you won't have push
                                    access to it, so point this at your own fork for a
                                    real deployment.
  --branch string                   branch to clone/track (default "main")
  --cluster-file string              filename to write the manifest as, relative to --dir
                                       (default "cluster.yaml")
  --baremetal-provider string     anvil-mock | ansible | anvil (default "anvil-mock")
  --host-mode string               systemd | container | vm | auto. If not given, uses
                                    the recommendation from `ignite plan` (if run first,
                                    in this same directory), else "auto".
  --write-ignite-config bool      also write a local ignite.yaml (default true)
  --force bool                     overwrite an existing cluster manifest at --dir/--cluster-file
                                     if one is already present (default false)
```

Behavior:

- **`--dir` is already a git checkout** — used as-is, nothing is cloned.
- **`--dir` doesn't exist or is empty, and `--repo-url` is given** — cloned
  into `--dir` (same clone logic the daemon itself uses).
- **`--dir` is non-empty and not a git checkout** — refuses to proceed
  (matching `git clone`'s own behavior) rather than writing files into an
  arbitrary directory.
- **Neither an existing checkout nor `--repo-url`** — fails with a clear
  message rather than silently scaffolding into a non-repo directory.
- **`cluster.yaml` already exists** — left alone unless `--force` is
  passed; re-running `init` is safe to do repeatedly.
- Warns (but doesn't fail) if the resulting checkout has no
  `infra/docker/docker-compose.yml` — a sign `--repo-url` isn't actually
  persys-cloud.
- Writes `ignite.yaml` with `repoDir` set to the exact checkout it just
  made/used, and `workDir` set to a sibling `.ignite/` directory next to
  it — so `ignite bootstrap`/`serve` later reuse this same checkout (at
  most a fetch) instead of cloning a second copy.

## `ignite bootstrap`

Run the initial cluster bootstrap. Idempotent — safe to re-run (e.g. after
a partial failure).

```
ignite bootstrap [--config path]
```

Prints a JSON status summary (same shape as `GET /status`) and exits
non-zero if any step failed.

## `ignite serve`

Run the reconciliation + webhook daemon. Blocks until `SIGINT`/`SIGTERM`.

```
ignite serve [flags]

  --config path
  --api-addr string          override ignite.yaml's apiAddr (host:port)
  --webhook-secret string    HMAC secret for webhook validation
                              (env: IGNITE_WEBHOOK_SECRET)
```

Also starts the scheduled backup loop (per `spec.recovery.backupInterval`).

## `ignite apply`

Run a single manual reconciliation pass and exit. Useful for scripting or
debugging without running the full daemon.

```
ignite apply [--config path]
```

## `ignite status`

Show desired vs actual state from the local state store, without needing a
running daemon or a fresh Git pull.

```
ignite status [flags]

  --config path
  --history bool           include recent reconciliation history (default false)
  --history-limit int       number of history events to show (default 20)
```

## `ignite restore`

Disaster recovery: restore from a backup archive.

```
ignite restore --from <path> [flags]

  --config path
  --from string        path to the backup archive (required)
  --reconcile bool      run a reconciliation pass immediately after restoring (default true)
```

## `ignite upgrade`

Pull the latest commit from the GitOps repo and, if it changed, apply it.
This is functionally similar to `apply`, but frames the operation as an
explicit upgrade check and supports `--check-only`.

```
ignite upgrade [flags]

  --config path
  --check-only bool    only report whether a new commit is available (default false)
```

## `ignite backup`

Take an on-demand state backup. `ignite serve` also does this automatically
on `spec.recovery.backupInterval`; use this for on-demand snapshots (e.g.
right before running `ignite upgrade`).

```
ignite backup [--config path]
```

## `ignite version`

Print version, commit, and build date (set via `-ldflags` at build time;
see the `Makefile`).
