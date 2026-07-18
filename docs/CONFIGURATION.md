# Configuration Reference

Ignite has two separate configuration surfaces. Don't confuse them:

- **`cluster.yaml`** — the GitOps-managed desired state, committed to your
  fleet repo. Editing and pushing this is how you change your cluster.
- **`ignite.yaml`** — local, per-host daemon configuration. NOT tracked via
  GitOps. Lives at `/etc/persys-ignite/ignite.yaml` (or wherever you point
  `--config`) on every host running the `ignite` daemon.

## `cluster.yaml` (Cluster spec)

```yaml
apiVersion: ignite.persys.dev/v1
kind: Cluster
metadata:
  name: string                    # required, cluster identifier

spec:
  mode: aio | ha | distributed    # required

  host:
    mode: auto | systemd | container | vm   # default: auto
    resources:
      controlPlane:
        cpu: int                            # default: 4
        memory: string (e.g. "8Gi")          # default: "8Gi"

  controlPlane:
    replicas: int      # must be 1 for aio; should be >=3 for ha/distributed
    version: string    # control-plane component version tag
    storageClass: string

  computePools:
    - name: string                 # required, unique within the cluster
      replicas: int                # desired node count for this pool
      hardwareClass: string        # informational; matched against Anvil HardwareClass in future
      agent:
        image: string              # compute-agent image (container mode) or binary source
        version: string
        config: {}                 # free-form, passed through to compute-agent config rendering
      nodes:                       # OPTIONAL. Required (len >= replicas) when
                                    # providers.baremetal == "ansible" and replicas > 0.
        - name: string
          host: string             # IP or DNS name, used for SSH
          user: string              # default: root
          port: int                 # default: 22
          sshKeyPath: string         # optional, overrides default SSH key
          labels: {string: string}

  providers:
    virtualization: libvirt                       # only 'libvirt' today (stub)
    baremetal: anvil-mock | ansible | anvil        # default: anvil-mock

  gitops:
    reconcileInterval: duration string   # default: "60s", e.g. "30s", "5m"
    autoUpgrade: bool
    upstreamRepo: string                  # informational; the persys-cloud repo this cluster tracks
    webhook:
      enabled: bool
      port: int                           # required if enabled
      secretRef: string                    # informational reference to where the secret lives;
                                            # the actual secret is passed to `ignite serve --webhook-secret`
                                            # or IGNITE_WEBHOOK_SECRET, not read from this field

  recovery:
    enabled: bool
    backupInterval: duration string    # default: "4h"
    backupDir: string                   # default: "/var/lib/persys-ignite/backups"
```

### Validation rules

- `kind` must be `Cluster`.
- `metadata.name` is required.
- `spec.mode` must be `aio`, `ha`, or `distributed`.
- `spec.host.mode` must be `auto`, `systemd`, `container`, or `vm`.
- `spec.controlPlane.replicas` must be `1` for `aio`; `>= 3` recommended for
  `ha`/`distributed` (warns, doesn't hard-fail, if lower — quorum-losing
  configurations are your call).
- `spec.computePools` must have at least one entry; pool names must be
  unique and non-empty.
- If `spec.providers.baremetal: ansible`, every pool with `replicas > 0`
  must declare at least `replicas` entries under `nodes`.
- If `spec.gitops.webhook.enabled: true`, `port` is required.

## `ignite.yaml` (local daemon config)

**Repo layout note:** `repoDir` is the actual persys-cloud checkout Ignite
reads two things from: the Cluster manifest at `clusterFile`, and the
fixed path `infra/docker/docker-compose.yml` (the dynamic service catalog
— see [CONTROL_PLANE.md](CONTROL_PLANE.md)). `ignite init` sets `repoDir`
to the exact checkout it created/used, so `ignite bootstrap`/`serve` reuse
it as-is (at most a `git fetch`) rather than cloning a second copy. If
you write `ignite.yaml` by hand without `repoDir`, it defaults to
`<workDir>/repo` and gets cloned fresh there on first use.

```yaml
workDir: string          # default: /var/lib/persys-ignite (ignite init instead defaults
                          # this to a `.ignite` directory next to repoDir)
repoDir: string            # the persys-cloud checkout to use; default: <workDir>/repo
repoURL: string              # git remote URL to clone/pull (SSH or HTTPS); default: https://github.com/persys-dev/persys-cloud
                             # (the public repo -- override with your own fork for a real deployment, since
                             # you won't have push access to push cluster.yaml changes back to it)
branch: string                # default: main
clusterFile: string             # path within repoDir to the Cluster manifest; default: cluster.yaml
apiAddr: string                  # default: 127.0.0.1:9091 (host:port for the HTTP API)
secretBackend:
  type: local | vault      # default: local
  vaultAddr: string          # required if type: vault
vm:                          # only consulted when spec.host.mode: vm
  uri: string                 # libvirt connection URI, default qemu:///system
  name: string                  # domain name, default "persys-control-plane"
  imagePath: string              # path to a base cloud .qcow2 image (required for vm mode)
  sshUser: string                  # default "ubuntu"
  sshPubKeyPath: string              # injected via cloud-init for the created VM
  sshKeyPath: string                  # private key path, used for the Ansible deployment run
```

**Unpushed local changes are never overwritten.** Every command that reads
`repoDir` (`bootstrap`, `apply`, `serve`, `upgrade`) fetches from origin,
but only fast-forwards the local checkout to match it when that's safe --
i.e. the working tree is clean AND the local branch has no commits origin
doesn't have. If `cluster.yaml` was just created by `ignite init` and
hasn't been committed yet, or was committed but not pushed, it's used
exactly as it sits on disk instead of being reset away. A log line
("using local repo state as-is...") tells you when this happened.

Environment variables also honored:

- `IGNITE_CONFIG` — default path for `--config` if not passed explicitly.
- `IGNITE_WEBHOOK_SECRET` — default for `ignite serve --webhook-secret`.
- `IGNITE_DEBUG` — set (any value) to enable debug-level logging.

### Directory layout

```
<repoDir>/                    # the persys-cloud checkout (git-tracked; cluster.yaml lives here)
  cluster.yaml
  infra/docker/docker-compose.yml
  ...

<workDir>/                    # Ignite's own runtime state (never git-tracked)
  state/                      # desired.json, actual.json, history.jsonl
  secrets/                    # local secret backend files (0600)
  backups/                    # tar.gz snapshots
  bin/                         # binaries built from source for systemd host mode (one per catalog service)
  ansible-run/                # generated Ansible inventories (ansible provider + vm host mode)
  cloud-init/<vm-name>/        # generated cloud-init seed ISO for vm host mode
  anvil-mock-fleet.json        # simulated fleet state (anvil-mock provider)
  repo/                        # only used if repoDir wasn't set explicitly (hand-written ignite.yaml)
```
