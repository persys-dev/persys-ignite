# Bare-Metal Provisioning Without Persys Anvil

Persys Anvil — the component that will eventually own hardware discovery
(DHCP + Redfish/IPMI), zero-touch PXE/OS installation, power management, and
node enrollment — doesn't exist yet. This document covers what to do in the
meantime.

**The short version:** provision the machine yourself (bare metal, cloud
VM, whatever you already use), then let Ignite's `ansible` provider install
and manage `compute-agent` on it.

## Why Ansible, and why this design

Three options were on the table for "how does `compute-agent` get onto a
real machine without Anvil":

1. **A fully manual runbook** (SSH in, download/build the binary, write a
   systemd unit by hand). Zero tooling dependency, but doesn't scale past a
   handful of machines and isn't idempotent.
2. **A mock Anvil that pretends to provision hardware.** Useful for
   testing the reconciler's logic in isolation (this ships too, as
   `anvil-mock`), but it would be actively misleading to use for real
   clusters — it never touches real infrastructure, so "Ready" wouldn't
   mean what it's supposed to mean.
3. **Ansible against a static, operator-declared inventory.** Real,
   idempotent, well-understood tooling; the closest thing to what Anvil
   will eventually automate (declare desired capacity, something converges
   it), minus the hardware-discovery part.

This implementation ships **both** (1) and (3): Ansible as the primary
path, with the fully-manual runbook below as a fallback for anyone who
doesn't want an Ansible dependency at all. (2) — `anvil-mock` — remains
available too, but is documented as dev/test-only, not a production
substitute.

## Workflow

### 1. Provision the machine(s)

However you normally do this — bare metal with your own OS install
process, a cloud provider's VM API, Terraform, whatever. Ignite doesn't
help with this step; that's the gap Anvil will eventually fill. End state:
a Linux host reachable over SSH with a sudo-capable (or root) user.

### 2. Declare the hosts in `cluster.yaml`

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
          sshKeyPath: /home/ops/.ssh/persys_ed25519   # optional override
```

Validation requires at least `replicas` entries under `nodes` for any pool
with `replicas > 0` when `baremetal: ansible` is selected — Ignite won't
let you declare desired capacity it has no path to fulfill.

### 3. Make sure SSH access works

Ansible needs to be able to SSH into each host as the declared user, either
via SSH agent forwarding, a default key Ansible already knows about, or the
per-node `sshKeyPath` override. Test it manually first:

```bash
ssh ubuntu@10.0.0.11 'echo ok'
```

### 4. Install Ansible on the Ignite host

```bash
# Debian/Ubuntu
sudo apt-get install -y ansible-core

# or via pip
pip install --user ansible-core
```

`ignite apply` / `ignite bootstrap` will tell you clearly if
`ansible-playbook` isn't on `PATH`.

### 5. Run reconciliation

```bash
sudo ignite apply
```

For each pool using the `ansible` provider, Ignite:

1. TCP-dials each declared node's SSH port to determine
   `Ready`/`Unreachable` — this becomes the pool's actual state.
2. Generates an Ansible inventory from the reachable nodes at
   `<workDir>/ansible-run/inventory-<pool>.ini`.
3. Runs `ansible-playbook -i <that inventory> ansible/playbook-compute-agent.yml`
   with `--extra-vars "agent_image=... agent_version=... pool_name=..."`.

The bundled playbook (`ansible/playbook-compute-agent.yml`) builds
`compute-agent` from source on the Ansible control node (since
`persys-cloud` has no published release binaries yet — see below), copies
it to each target, creates a `persys` system user, renders a config file
and systemd unit, and starts the service.

### 6. Scaling

Add more entries to `nodes` and bump `replicas`; push; `ignite apply` (or
the next `serve` tick, or a webhook) will roll `compute-agent` out to the
new hosts. Ignite does not remove machines or decommission hosts you delete
from the list — that's left as an explicit operator action for now (no
automatic destructive behavior on a YAML edit).

## Binary installation strategy

`github.com/persys-dev/persys-cloud` does not currently publish GitHub
Releases, and `compute-agent` lives as a submodule at
`github.com/persys-dev/compute-agent`. The playbook therefore **builds from
source by default**:

- A `localhost`-targeted play in `playbook-compute-agent.yml` clones/updates
  `persys-cloud` (with submodules) and runs `go build` to produce a static
  Linux/amd64 binary, once, on the Ansible control node.
- That binary is then copied to every target host in the role.

Two alternatives, both supported via extra-vars:

- **Pre-built binary:** `--extra-vars "agent_local_binary=/path/to/compute-agent"`
  skips the build step and copies your binary instead (useful if you build
  in CI, or need a different architecture).
- **Future release artifacts:** once `persys-cloud` starts publishing
  release binaries, pass `--extra-vars "agent_download_release=true"` to
  use the `get_url`-based download tasks instead of building from source.

## Fully manual alternative (no Ansible)

If you'd rather not run Ansible at all, set `spec.providers.baremetal` to
`ansible` anyway (so Ignite tracks the nodes and reports reachability), but
install `compute-agent` yourself once per host:

```bash
# On the Ignite control node, build the binary:
git clone --recursive https://github.com/persys-dev/persys-cloud.git
cd persys-cloud/compute-agent && go build -o compute-agent .

# Copy it to the target host:
scp compute-agent ubuntu@10.0.0.11:/tmp/
ssh ubuntu@10.0.0.11 'sudo mv /tmp/compute-agent /usr/local/bin/ && sudo chmod 755 /usr/local/bin/compute-agent'

# Create config + systemd unit (see ansible/roles/compute-agent/templates/
# for reference file contents), then:
ssh ubuntu@10.0.0.11 'sudo systemctl daemon-reload && sudo systemctl enable --now compute-agent'
```

`ignite apply` will still report the node as `Ready` (it's just reachable
over SSH — the "actual state" check doesn't distinguish who installed the
agent) but will then also attempt to run `ansible-playbook` for that pool
and fail if Ansible isn't installed. To avoid that, don't set
`baremetal: ansible` at all in this fully-manual case — leave nodes
undeclared and manage this pool entirely outside Ignite's reconciliation,
tracking it informationally only.
