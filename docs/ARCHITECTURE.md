# Architecture

This document maps the components in the Ignite design doc to their actual
implementation in this repository, and explains every place this
implementation deviates from a hypothetical "build everything as described,
assume unlimited dependencies" version — and why.

```
Git Repository (source of truth: cluster.yaml + infra/docker/docker-compose.yml)
        │
        ▼
Persys Ignite (external)
   ├── Git Controller           internal/gitctl        (shells out to `git`)
   ├── State Manager            internal/state         (embedded JSON store)
   ├── Declarative Config Parser internal/config        (goccy/go-yaml + validation)
   ├── Service Catalog           internal/catalog       (parses infra/docker/docker-compose.yml)
   ├── Reconciler Engine         internal/reconciler
   ├── Provider Engine           internal/provider/{anvilmock,ansible,libvirt}  (compute-pool scaling)
   ├── Secret Manager + Bootstrap internal/secret       (local + Vault HTTP client)
   ├── Recovery Manager          internal/recovery      (tar+gzip, or `backupeer` if present)
   ├── Agent Manager             internal/agent         (dispatches catalog by host.mode)
   └── Host Adapters             internal/host/{serviceunits,compose,vm}.go
        │
        ├─► Control Plane (systemd units | docker compose | VM+compose, per spec.host.mode)
        └─► Additional Compute Nodes via anvil-mock (dev) or ansible (real hosts) or a future real Anvil
```

## Preflight checks (`internal/preflight`) + `ignite plan`

Before `ignite init` picks a `spec.host.mode`, `ignite plan` probes the
local host for what's actually usable: Docker + `docker info` actually
succeeding (not just the binary being on `PATH`), the Docker Compose
plugin or standalone `docker-compose`, the Go toolchain, whether this host
was genuinely booted with systemd as PID 1 (checked via
`/run/systemd/system`, the same signal tools like
`systemd-detect-virt` rely on -- far more reliable than "is `systemctl`
on `PATH`", which is true even inside plenty of non-systemd containers),
`/dev/kvm` + `virt-install`/`genisoimage`/`virsh`, and `ansible-playbook`.

`Report.Recommend()` picks a mode in priority order --
`systemd` (root + systemd + Go + Docker) > `container` (Docker + Compose)
> `vm` (KVM + virt-install/genisoimage/virsh + Ansible) -- and, if nothing
is fully ready, still recommends the smallest lift to prepare (normally
`container`) rather than refusing to answer. The result is written to
`.ignite-plan.yaml` in the current directory, which `ignite init` reads
automatically to set `spec.host.mode` in the manifest it generates,
without the operator needing to pass `--host-mode` explicitly. If
Ansible is available, `ignite plan` also generates a ready-to-run
localhost-targeted prep playbook (`.ignite-prep.yml`) installing exactly
what's missing; otherwise it prints the equivalent `apt-get` commands.

## Git Controller (`internal/gitctl`)

Implemented by shelling out to the system `git` binary rather than
embedding a Go git library (`go-git`). Two reasons:

1. **Dependency footprint.** `go-git` pulls in a large transitive
   dependency tree including several `golang.org/x/*` packages, which some
   locked-down build/CI environments (including the one this was built in)
   cannot fetch. Shelling out to `git` needs zero extra Go dependencies.
2. **Operational parity.** Using the real `git` binary means your existing
   SSH keys, credential helpers, `.gitconfig`, and `git verify-commit`/GPG
   setup all work unmodified — there's no separate auth configuration to
   maintain for Ignite.

`Controller.Pull` fetches, then fast-forwards the local checkout to
`origin/<branch>` **only when that's safe** -- specifically, only if the
working tree is clean and the local branch has no commits origin doesn't
have. If either is false (uncommitted changes present, or commits made
locally but not yet pushed -- including the common case of `ignite init`
having just written a `cluster.yaml` nobody's pushed yet), Pull leaves the
checkout untouched and reports that back to the caller (`usedLocal`),
rather than blindly running `reset --hard` and destroying work that only
exists locally. `reconciler.loadCluster` logs a clear message when this
happens and reads the cluster manifest from the local file exactly as it
sits on disk. `VerifySignature` wraps `git verify-commit`; the reconciler
does not currently hard-fail on an unsigned commit (that's a policy choice
left to operators/future work), but the plumbing is there to build that
policy on top of.

## State Manager (`internal/state`)

The design doc specifies **SQLite (initial), etcd (future)**. This
implementation uses an **embedded, dependency-free JSON store** instead of
SQLite for v1:

- Desired state, actual state, and reconciliation history are each
  persisted to disk under `<workDir>/state/` (`desired.json`, `actual.json`,
  `history.jsonl`).
- Writes are atomic (write-to-temp-file + `os.Rename`) and guarded by an
  in-process mutex — sufficient because Ignite's reconciliation loop is a
  single writer.
- The `state.Store` interface is intentionally narrow (`SaveDesired`,
  `LoadDesired`, `SaveActual`, `LoadActual`, `AppendHistory`, `History`,
  `Close`), so a SQLite- or etcd-backed implementation can be dropped in
  later — e.g. for HA/distributed mode, where multiple Ignite instances
  might eventually need to coordinate — without touching any caller.

Why not SQLite now: a pure-Go SQLite driver (e.g. `modernc.org/sqlite`) or
a cgo-based one (`mattn/go-sqlite3`) both add real weight (compile time,
binary size, or a cgo toolchain requirement) for a workload — a handful of
small JSON blobs, single writer, no concurrent multi-process access — that
doesn't need a relational engine yet. Revisit if/when HA mode needs
multiple Ignite processes coordinating over shared state.

## Declarative Config Parser (`internal/config`)

Full Go types matching the YAML schema in the design doc
(`apiVersion: ignite.persys.dev/v1`, `kind: Cluster`), parsed with
`github.com/goccy/go-yaml` (chosen because it's a plain `github.com/...`
import path with no vanity-domain redirects, unlike `gopkg.in/yaml.v3` or
`sigs.k8s.io/yaml`, which some build environments can't resolve).

`Validate()` catches:
- Missing/invalid `mode`, `host.mode`
- Replica counts inconsistent with mode (e.g. AIO must be 1 control-plane
  replica; HA/distributed should be ≥3 for quorum tolerance)
- Duplicate or empty compute pool names
- The `ansible` provider being selected without enough (or any) static
  nodes declared for a pool with `replicas > 0`
- Webhook enabled without a port

## Reconciler (`internal/reconciler`)

Implements the convergence loop: pull Git → parse Cluster spec → for each
compute pool, ask the configured Provider to `EnsureCapacity` → deploy/
refresh the local agent (AIO) → persist desired/actual state → append a
history event. `Run` re-checks `spec.gitops.reconcileInterval` every cycle
so interval changes take effect without restarting the daemon, and also
reacts immediately to webhook-triggered signals via a channel.

`Bootstrap` walks the seven-step process from the design doc. Steps that
depend on components not implemented in this release (VM control-plane
provisioning via libvirt, full Vault/etcd cluster bootstrap, reinstalling
`persys-scheduler`/`persys-gateway`) are logged as explicit steps with
comments explaining what's deferred to the operator's existing tooling or
future work, rather than silently skipped.

## Provider Engine (`internal/provider/...`)

The design doc lists `libvirt, anvil, vmware` as Provider Engine
implementations. **Persys Anvil does not exist yet**, so this release ships:

- **`anvilmock`** — an in-memory simulated Anvil with a persisted JSON fleet
  file, so restarting the daemon doesn't lose simulated node state. Nodes
  move `Discovered → Provisioning → Ready` on a configurable delay. This is
  a development/testing aid only — it never touches real infrastructure.
- **`ansible`** — the recommended real-cluster path until Anvil ships. See
  [ANSIBLE_PROVISIONING.md](ANSIBLE_PROVISIONING.md) for the full design
  rationale and workflow.
- **`libvirt`** — a structural stub, and **distinct from
  `spec.host.mode: vm`** (which is fully implemented — see the Service
  Catalog section below). This provider is about provisioning VMs as
  *compute pool* members (`spec.providers.virtualization: libvirt`), not
  the control-plane VM host mode. `DiscoverNodes` works today (shells out
  to `virsh list`), but `EnsureCapacity` (creating pool VMs on demand)
  returns a clear "not implemented" error rather than silently no-op'ing,
  because a fake success here would be actively misleading.

## Service catalog (`internal/catalog`) + Agent Manager (`internal/agent`) + Host Adapters (`internal/host`)

This is the part of the design doc most reworked from a naive
implementation, based directly on operator feedback while building this:
the original version hardcoded `persys-gateway`/`persys-scheduler`/
`compute-agent` as Go structs and templates. That's wrong for a project
whose service list will keep growing — every new service would have
required an Ignite code change. Instead:

- **`internal/catalog`** parses persys-cloud's own
  `infra/docker/docker-compose.yml` (fixed path, not configurable) into a
  dependency-ordered list of services, each tagged as either
  source-built (`build:`) or a third-party image (`image:`). This is the
  **single source of truth** for what exists — Ignite never hardcodes a
  service list anywhere.
- **`internal/agent.Manager.DeployControlPlane`** dispatches that catalog
  to exactly one of three Host Adapters based on `spec.host.mode`, with no
  mixing between them:
  - **`systemd`** (`internal/host/serviceunits.go`) — builds source-based
    services with `go build` and runs them as native systemd units;
    image-based services still run via Docker (there's no reasonable
    native-package story for Vault/etcd/Mongo), but each one's `ExecStart`
    is a foreground `docker run`, so systemd supervises it exactly like a
    native process — no docker-compose anywhere in this mode. Cross-service
    addresses baked into the compose file's env defaults (e.g.
    `vault:8200`) are rewritten to `localhost:<port>`, since there's no
    shared compose network in this mode.
  - **`container`** (`internal/host/compose.go`) — runs
    `docker compose -f infra/docker/docker-compose.yml up -d --build`
    exactly as persys-cloud's own compose file specifies it. No
    re-templating, no service filtering.
  - **`vm`** (`internal/host/vm.go`) — provisions a libvirt VM via
    cloud-init, then deploys the *same* compose file inside that VM,
    reusing the existing Ansible plumbing
    (`ansible/playbook-control-plane.yml`) to install Docker and run it
    remotely, rather than inventing a bespoke remote-exec mechanism.

Full detail, including exactly how env-var rewriting and start ordering
work: [CONTROL_PLANE.md](CONTROL_PLANE.md).

**Compute pool scaling is a separate mechanism.** `compute-agent` is one
of the catalog services, so it's deployed automatically as part of the
above on the control-plane host. Scaling it across *additional* bare-metal
or VM nodes beyond that host is `spec.computePools` + the Provider Engine
below — unrelated to which host mode the control plane itself uses.

## Secret Manager (`internal/secret`)

Two implementations behind a small `Manager` interface:

- **`LocalManager`** — 0600 files under `<workDir>/secrets`. Used for AIO/
  dev and as the bootstrap-token mechanism before Vault is necessarily up.
- **`VaultManager`** — talks directly to Vault's HTTP KV-v2 API using
  `net/http`, rather than importing `github.com/hashicorp/vault/api` (which
  drags in a very large dependency tree). This keeps Ignite's Vault
  integration to ~100 lines with zero extra dependencies, at the cost of
  not supporting more exotic Vault features (dynamic secrets engines,
  leases, renewal) — which Ignite doesn't need for its own bootstrap-token
  use case anyway.

## Recovery Manager (`internal/recovery`)

Backs up `<workDir>/state` (and any operator-configured extra paths, e.g. a
future etcd/Vault data directory) into a timestamped `tar.gz`. If the
`backupeer` binary (`github.com/persys-dev/backupeer`, part of the wider
Persys Cloud toolchain) is present in `PATH`, it's used instead, so Ignite
stays consistent with whatever backup semantics that tool implements
cluster-wide. Otherwise, a built-in `archive/tar` + `compress/gzip`
implementation is used — zero extra dependencies, works out of the box.

Restores extract to the **original absolute paths** captured at backup
time (this is disaster-recovery semantics: restoring the same host/paths
after data loss), not to an arbitrary target directory.

## Webhook Server (`internal/gitctl/webhook.go`)

HMAC-SHA256 validated (GitHub's `X-Hub-Signature-256` header format;
GitLab's `X-Gitlab-Token` header also accepted). Any signature/method
mismatch is rejected with `401`/`405` before the reconciliation trigger
fires — the trigger only runs after validation succeeds.

## HTTP API (`internal/api`)

- `/healthz` — liveness only; never depends on convergence state.
- `/readyz` — readiness; `200` only once at least one reconciliation has
  completed with no errors.
- `/status`, `/desired`, `/actual`, `/history` — JSON introspection.
- `/metrics` — hand-rolled Prometheus text-exposition format (no
  `client_golang` dependency) covering uptime, reconcile counts/errors, and
  per-pool ready-node gauges.
- `/webhook` — the GitOps webhook receiver.

## What's genuinely not done yet

Being direct about the gaps, beyond what's covered above:

- No real Persys Anvil integration (by definition — it doesn't exist yet).
- No libvirt-based *compute pool* VM provisioning for HA/distributed mode
  scaling (control-plane VM deployment via `spec.host.mode: vm` is
  implemented; scaling a multi-node pool with VMs is a different, still-stub
  code path).
- No etcd/Vault *cluster* bootstrap automation for HA/distributed
  (multi-replica Vault unseal, etcd cluster membership) — the catalog
  approach deploys single instances of each backing service, matching
  persys-cloud's current AIO-oriented compose file.
- No remote health polling for `vm` host mode — `ignite status` reports
  `"unknown"` per service in that mode rather than SSHing in to run
  `docker compose ps`; check the VM directly for now.
- No commit-signature enforcement policy (verification plumbing exists;
  a fail-closed policy is left as a follow-up).
