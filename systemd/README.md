Only `ignite.service` (running the Ignite daemon itself) is a static
reference file here.

Unit files for the control plane and its backing services (compute-agent,
persys-gateway, persys-scheduler, vault, etcd, redis, mongodb, coredns,
...) are NOT static templates -- they're generated dynamically by Ignite
at `/etc/systemd/system/<service>.service` from persys-cloud's own
`infra/docker/docker-compose.yml`, one per catalog entry, when
`spec.host.mode: systemd` is selected. See ../docs/CONTROL_PLANE.md for
exactly how those are constructed.
