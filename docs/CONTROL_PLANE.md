# Control Plane Deployment

Ignite deploys the Persys Cloud control plane by reading persys-cloud's
own **`infra/docker/docker-compose.yml`** from the cloned repository and
treating it as a **dynamic service catalog** — not a hardcoded list.
Whatever services that file declares (`persys-gateway`, `persys-scheduler`,
`compute-agent`, `vault`, `vault-manager`, `etcd`, `redis`, `mongodb`,
`coredns`, or anything added to it later) get deployed automatically.
**Adding a service to persys-cloud never requires an Ignite code change.**

This is implemented by `internal/catalog`, a minimal compose-file parser
that extracts, per service: whether it's built from source (`build:`) or a
third-party image (`image:`), ports, environment (with `${VAR:-default}`
interpolation resolved), `depends_on` (used to compute correct start
order), volumes, and command overrides.

`spec.host.mode` in `cluster.yaml` selects **how** that catalog gets
deployed. The three modes are strictly separate — picking one never mixes
in another's mechanism.

## `systemd` mode

Every service in the catalog becomes its own systemd unit. No
docker-compose is involved anywhere in this mode.

- **Source-built services** (`persys-gateway`, `persys-scheduler`,
  `compute-agent`, `vault-manager`, ...): Ignite runs `go build` against
  the service's source directory (resolved from the compose file's
  `build.context`/`dockerfile`, e.g. `persys-gateway/Dockerfile` → source
  lives in `persys-gateway/`), producing a binary at
  `<workDir>/bin/<service>`, and writes a native systemd unit
  (`ExecStart=<workDir>/bin/<service>`).
- **Third-party image services** (`vault`, `etcd`, `redis`, `mongodb`,
  `coredns`): Ignite still uses Docker as the container runtime (there's no
  reasonable "install Vault as an OS package" story), but the unit's
  `ExecStart` runs `docker run` **in the foreground** (no `-d`), so systemd
  supervises that process directly. `systemctl status/start/stop/restart`
  work exactly the same for these as for the native Go binaries — there is
  no docker-compose layer, no separate lifecycle to reconcile against
  systemd's view of the world.
- **Cross-service addresses are rewritten to `localhost`.** Compose's
  `${VAR:-http://vault:8200}`-style defaults assume every service shares a
  compose network and can resolve each other by container name. There's no
  such shared network in systemd mode, so Ignite rewrites any env value
  referencing another catalog service's name-as-hostname (followed by a
  numeric port, e.g. `vault:8200`, `...@mongodb:27017`) to
  `localhost:<port>` — since every service, native or containerized, ends
  up with its port bound on the host itself. URL schemes that happen to
  share a service's name (`mongodb://...`) are left alone; only the actual
  host portion is rewritten.
- **Start order** follows the compose file's `depends_on` graph
  (topologically sorted), encoded as `After=`/`Wants=` in each unit.
- **Health**: `ignite status` and `GET /status` report real
  `systemctl is-active` state per service.

## `container` mode

Exactly this, and nothing more:

```bash
docker compose -f infra/docker/docker-compose.yml up -d --build
```

Run from the repo root, using persys-cloud's compose file completely
unmodified — no re-templating, no filtering, no Ignite-specific overrides.
Whatever `docker compose ps` reports for each service is what
`ignite status` reports too.

## `vm` mode

Provisions a local VM (via `virt-install` + a cloud-init NoCloud seed),
waits for it to come up and become SSH-reachable, then deploys the
**same** unmodified compose file *inside* that VM — reusing the existing
Ansible plumbing (`ansible/playbook-control-plane.yml`) rather than a
bespoke remote-exec mechanism:

1. `internal/host.VM.EnsureRunning` creates the VM if it doesn't exist
   (`virsh dominfo` check first, so this is idempotent) and waits for a
   DHCP lease + open SSH port.
2. A generated single-host Ansible inventory targets that VM's IP.
3. `ansible/playbook-control-plane.yml` installs Docker + the Compose
   plugin (redundant with cloud-init's own package list, but idempotent),
   clones persys-cloud at the configured ref, and runs
   `docker compose -f infra/docker/docker-compose.yml up -d --build`
   inside the VM.

Configure via `ignite.yaml`:

```yaml
vm:
  uri: qemu:///system          # default
  name: persys-control-plane    # default
  imagePath: /var/lib/libvirt/images/ubuntu-22.04-cloud.qcow2  # required
  sshUser: ubuntu                # default
  sshPubKeyPath: /home/ops/.ssh/persys_ed25519.pub   # injected via cloud-init
  sshKeyPath: /home/ops/.ssh/persys_ed25519           # used for the Ansible run
```

Like every other host adapter, this degrades to a clearly-logged dry-run
when `virt-install`/`genisoimage` aren't installed, rather than failing
opaquely.

## `auto` mode

Prefers `systemd` if it looks usable (running as root, `systemctl`
present); falls back to `container` if Docker Compose is usable instead.
Never silently picks `vm` — that mode has real prerequisites (a base cloud
image) that shouldn't be assumed.

## Relationship to compute pool scaling

`compute-agent` is itself one of the catalog services, so on an AIO host
it's deployed automatically as part of control-plane deployment above —
you don't configure it separately. **Scaling `compute-agent` across many
additional bare-metal/VM nodes** (beyond the single AIO host) is a
different concern, handled by `spec.computePools` and the Provider Engine
(`anvil-mock` or `ansible`; see
[ANSIBLE_PROVISIONING.md](ANSIBLE_PROVISIONING.md)). Both mechanisms can be
in play at once: one control-plane host running the full catalog, plus N
additional compute-only nodes running just `compute-agent` via the
`ansible` provider.

## Where `cluster.yaml` and the compose file live

Ignite clones a single repository (`ignite.yaml`'s `repoURL`) and reads
two things from that same checkout:

- The Cluster manifest, at `clusterFile` (default `cluster.yaml`).
- The service catalog, always at the fixed path
  `infra/docker/docker-compose.yml`.

In practice this means **`repoURL` should point at persys-cloud itself**
(or your fork/branch of it) — the repository that already contains
`infra/docker/docker-compose.yml` — with `cluster.yaml` added somewhere in
that same repo (repo root is simplest; point `clusterFile` at wherever you
put it). `ignite init` scaffolds a standalone example `cluster.yaml` for
reference, but for a real deployment, commit it into your persys-cloud
checkout rather than a separate empty repo.
