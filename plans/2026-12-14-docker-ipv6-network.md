# Plan - IPv6 egress on the default Docker Compose network

> Task: review the IPv6 solution implemented in `ivancarlosti/domainsolutions`
> and apply it to Up so monitors and registry look-ups can reach IPv6-only
> targets without `network_mode: host`.

## 1. Context

`domainsolutions` commit `11c04f4` (`feat(docker): support configurable HTTP port
and host networking`) enables IPv6 on the default Compose network with
`enable_ipv6: true` and a ULA subnet (`fd00:646f:6d61:696e::/64`), keeping the
host-network file as an optional alternative. Up previously enabled an IPv6
network in `fc73867`, removed it in `44bc8d8`, and pointed users at
`docker-compose-host*.yml` as the only fix.

Docker creates an IPv6-enabled bridge with a container IPv6 address, default
route, and masquerading to the host's IPv6 when the host has IPv6 connectivity.
The IPv4 subnet is still allocated automatically, so hosts without IPv6 keep
working over IPv4.

## 2. Changes

1. `docker/docker-compose.yml`: attach `up` to an explicit `up` network with
   `enable_ipv6: true` and subnet `fd00:7570::/64` (disjoint from the
   daemon-level `fd00::/80` example). Keep the host-network file as an
   alternative.
2. `docker/docker-compose-bundle.yml`: attach both `up` and `mariadb` to the
   same IPv6-enabled `up` network, preserving service-name database resolution.
3. Update the host-network compose headers and docs (`README.md`,
   `docker/.env.example`, `docs/development.md`, `docs/architecture.md`,
   `docs/database.md`, `docs/api.md`, `docs/monitors.md`) to describe the
   default IPv6-enabled network and the host-network variants as optional.
4. Update the expiry dial diagnostic in `internal/expiry/netdial.go` (plus
   related comments) so a missing IPv6 route points at both the IPv6-enabled
   compose network and the host-network alternative.

## 3. Verification

- `docker compose -f docker/docker-compose.yml config` and the other three
  compose files parse successfully; both default files show the `up` network with
  `enable_ipv6: true` and `subnet: fd00:7570::/64` attached to the services.
- Live check on a temporary Docker network with `--ipv6 --subnet fd00:7570::/64`:
  the container received `fd00:7570::2/64` and `default via fd00:7570::1`, and a
  TCP connection to Cloudflare DNS over IPv6 (`[2606:4700:4700::1111]:53`)
  succeeded, confirming masqueraded IPv6 egress without host networking.
- `go test ./internal/expiry ./internal/models ./internal/scheduler ./internal/checkers`
  passes.
