# Getting Started

This walks through standing up a single-host (AIO) Persys Cloud cluster
with Ignite, end to end.

## Prerequisites

- A Linux host (bare metal, VM, or cloud instance) you'll bootstrap on,
  with `git` installed. Nothing else needs to be pre-installed --
  `ignite plan` (step 2 below) tells you exactly what's missing for
  whichever `spec.host.mode` fits this host best.

## 1. Build or download `ignite`

```bash
git clone <this-repo>
cd persys-ignite
make build          # produces bin/ignite
```

## 2. Check the host and pick a deployment mode

From wherever you want the deployment to live (your home directory,
`/opt`, wherever):

```bash
cd ~/deployments   # or wherever
/path/to/bin/ignite plan
```

This checks for Docker, Docker Compose, the Go toolchain, systemd, and
KVM/virt-install/Ansible, and recommends a `spec.host.mode`
(`systemd`/`container`/`vm`) based on what's actually usable on this host
-- writing `.ignite-plan.yaml` here, which `ignite init` reads
automatically in the next step. If nothing's ready yet, it tells you
exactly what to install (and generates an Ansible playbook to do it, if
Ansible is already available):

```
Recommended: spec.host.mode: container (NOT ready yet -- see below)
  No host mode is fully ready yet. Container mode is usually the smallest lift to prepare.

To prepare this host for container mode, install:
  - docker.io
  - docker-compose-plugin
```

Install whatever it recommends, then continue.

## 3. Scaffold a cluster manifest

```bash
/path/to/bin/ignite init \
  --name my-first-cluster \
  --repo-url git@github.com:you/persys-cloud.git
```

By default this creates `./persys-cloud` right here (cloning
`--repo-url` into it, since nothing's checked out yet), writes
`cluster.yaml` at its root next to the existing
`infra/docker/docker-compose.yml`, and sets `spec.host.mode` in it to
whatever `ignite plan` recommended in step 2. (If you're running this
from inside a checkout you already have, pass `--dir` at it and nothing
gets re-cloned.)

`cluster.yaml` is the GitOps-managed cluster spec — edit it going forward
to change your cluster (switch host modes, scale a compute pool, etc.),
commit, and push; Ignite picks it up. `infra/docker/docker-compose.yml`
itself is not something you edit through Ignite — it's persys-cloud's own
file, and whatever services it declares are exactly what Ignite deploys
(see [CONTROL_PLANE.md](CONTROL_PLANE.md)).

Review `cluster.yaml`. Aside from `spec.host.mode` (set from your plan),
the defaults are a reasonable single-host starting point:

```yaml
spec:
  mode: aio
  host:
    mode: container    # (or systemd/vm -- whatever ignite plan recommended)
  computePools:
    - name: default
      replicas: 1
      agent:
        image: persys/compute-agent
        version: latest
  providers:
    baremetal: anvil-mock   # simulated; switch to `ansible` for additional real hosts
```

## 4. Commit and push it

```bash
git add cluster.yaml
git commit -m "add ignite cluster spec"
git push
```

## 5. Install on the bootstrap host

`ignite init` (step 3) already wrote a working `ignite.yaml` inside
`./persys-cloud`, with `repoDir` pointing at that exact checkout and
`workDir` set to a sibling `.ignite/` directory. Use it as-is:

```bash
sudo install -m 0755 bin/ignite /usr/local/bin/ignite
sudo mkdir -p /etc/persys-ignite
sudo cp persys-cloud/ignite.yaml /etc/persys-ignite/ignite.yaml
```

If you're installing on a *different* host than the one you ran
`ignite init` on, edit the copied `ignite.yaml` first: `repoDir` and
`workDir` are absolute paths from the machine `init` ran on, and won't
exist on a fresh target host -- point them at wherever you want the
checkout and state to live there instead (or just delete both lines and
let the defaults under `/var/lib/persys-ignite` apply). Also make sure
`repoURL` is reachable from this host (SSH keys / credential helpers set
up for whichever user runs `ignite`, exactly as for a normal
`git clone`).

## 6. Bootstrap

```bash
sudo ignite bootstrap
```

This runs the seven-step bootstrap process: fetches your repo (reusing the
checkout `ignite init` already made -- it won't re-clone, and won't
overwrite `cluster.yaml` if you haven't pushed it yet), generates a
bootstrap token, deploys the full control plane from persys-cloud's own
`infra/docker/docker-compose.yml` (systemd units, `docker compose`, or a
VM, depending on `spec.host.mode` — see
[CONTROL_PLANE.md](CONTROL_PLANE.md)), and prints a JSON status summary.
It's idempotent — safe to re-run.

## 7. Run the daemon

```bash
sudo ignite serve
```

This keeps reconciling on the interval set by `spec.gitops.reconcileInterval`
(default 60s), and immediately whenever `/webhook` receives a validated push
event. Check it's healthy:

```bash
curl http://127.0.0.1:9091/healthz
curl http://127.0.0.1:9091/readyz
curl http://127.0.0.1:9091/status
```

To run it persistently, install the provided systemd unit instead of
running it in a terminal:

```bash
sudo cp systemd/ignite.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now ignite
```

## 8. Wire up the GitOps webhook (optional but recommended)

Set a shared secret:

```bash
echo 'IGNITE_WEBHOOK_SECRET=some-long-random-value' | sudo tee /etc/persys-ignite/ignite.env
sudo systemctl restart ignite
```

Then add a webhook in your Git host pointing at
`http://<host>:9091/webhook` (GitHub: content type
`application/json`, secret = the value above). Pushes to your cluster repo
now trigger immediate reconciliation instead of waiting for the next
60-second tick.

## 9. Making changes

Edit `cluster.yaml`, commit, push. For example, to scale the default pool
to 3 replicas:

```yaml
computePools:
  - name: default
    replicas: 3
```

`ignite serve` picks this up on its next tick (or immediately via webhook)
and reconciles towards it.

## Using real hosts instead of the simulated provider

The single-host `compute-agent` on your control-plane host is deployed
automatically as part of the control plane itself (it's one of the
services in persys-cloud's `infra/docker/docker-compose.yml`) — you don't
configure that separately. `spec.computePools` and the Provider Engine
below are for **scaling `compute-agent` across additional nodes** beyond
that host.

The default `anvil-mock` provider is for development/demos only — it never
touches real infrastructure. For a real cluster, switch
`spec.providers.baremetal` to `ansible` and declare real hosts:

```yaml
spec:
  providers:
    baremetal: ansible
  computePools:
    - name: default
      replicas: 3
      nodes:
        - name: node-1
          host: 10.0.0.11
          user: ubuntu
        - name: node-2
          host: 10.0.0.12
          user: ubuntu
        - name: node-3
          host: 10.0.0.13
          user: ubuntu
```

See [ANSIBLE_PROVISIONING.md](ANSIBLE_PROVISIONING.md) for the full
workflow, prerequisites, and a fully-manual alternative if you'd rather not
use Ansible at all.

## Backups and disaster recovery

`ignite serve` automatically takes backups on `spec.recovery.backupInterval`
(default 4h) when `spec.recovery.enabled: true`. Take one on demand:

```bash
sudo ignite backup --config /etc/persys-ignite/ignite.yaml
# -> backup written to /var/lib/persys-ignite/backups/ignite-backup-<timestamp>.tar.gz
```

Restore (e.g. after rebuilding a lost bootstrap host):

```bash
sudo ignite restore --config /etc/persys-ignite/ignite.yaml \
  --from /var/lib/persys-ignite/backups/ignite-backup-20260101-120000.tar.gz
```

By default this also runs a reconciliation pass immediately afterwards
(`--reconcile=true`), so the cluster starts converging again right away.
