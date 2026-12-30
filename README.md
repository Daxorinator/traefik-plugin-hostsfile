# Traefik Hosts File

A Traefik provider plugin that writes Traefik router hostnames to a `hosts` file.
Point CoreDNS, dnsmasq, Pi-Hole, etc. to the file, and it will resolve all applicable Traefik-managed services to a specified internal IP address.

This plugin avoids manually updating DNS entries or using wildcard records on internal DNS resolvers when deploying services in split-horizon DNS configurations.
It is most useful when used alongside other plugins such as [traefik-plugin-cloudflare-ddns](https://github.com/KaHooli/traefik-plugin-cloudflare-ddns), which push records to external DNS providers.
This allows sysadmins to easily configure both external services and internal services which should only be resolvable via, e.g. Company VPN or Tailscale.

By tagging external-facing services as both `[external, internal]`, internal traffic bound for externally accessible services can be routed over the private network too, and Traefik can be used to allow access to privileged areas, e.g. `/admin` or similar for those connected via the private network.

```
# Written by traefik-plugin-hostsfile. Changes will be overwritten.
100.64.0.1 supersecretservice.override.online
100.64.0.1 traefik.override.online
```

## How it works

- Every `pollInterval` the plugin reads the Traefik API (`/api/http/routers`) to find all routers
- It finds the hostnames in the `Host()` matchers of enabled routers, filtered by entrypoint (e.g. `internal`), provider (e.g. `docker`) and domain
- It writes one `<address> <hostname>` line per address to the `hosts` file

The plugin adds no routing configuration of its own.

## Setup

Traefik's API must be reachable from Traefik itself, e.g. on a loopback entrypoint:
```yaml
# traefik.yml
entryPoints:
  ops:
    address: 127.0.0.1:8082

api: {}

experimental:
  plugins:
    hostsfile:
      moduleName: github.com/Daxorinator/traefik-plugin-hostsfile
      version: v0.1.0

providers:
  docker: {}
  plugin:
    hostsfile:
      path: /zones/override.online.hosts
      addresses: [100.64.0.1]
      entryPoints: [internal]
      domains: [override.online]
      traefikApi:
        url: http://127.0.0.1:8082/api
```

```yaml
# dynamic.yml
http:
  routers:
    api:
      rule: PathPrefix(`/api`)
      entryPoints: [ops]
      service: api@internal
```

Mount the directory holding the file into the Traefik container, and into the DNS server, e.g. as a shared volume.
With CoreDNS:
```
example.com {
    hosts /zones/example.com.hosts {
        reload 5s
        fallthrough
    }
    forward . 1.1.1.1
}
```

Start with `dryRun: true` to see in Traefik's log what would be written to the `hosts` file.

## Compatibility

The file uses the standard `hosts` format (`<address> <hostname>`, one per line), so any DNS server that reads hosts files can serve it.

These DNS servers are known to work out of the box:

| DNS Server | How |
| --- | --- |
| CoreDNS | `hosts <file> { reload 5s; fallthrough }` |
| dnsmasq | `hostsdir=<directory>` |
| Pi-hole | Uses `dnsmasq` internally |
| AdGuard Home | Add the file as a `hosts-syntax` filter list, refreshes on the filter update interval |

The following DNS servers do not accept the `hosts` format and are thus incompatible:

- Unbound, BIND, Knot, PowerDNS, Technitium

## Configuration

| Option | Default | Meaning |
| --- | --- | --- |
| `path` | — | Absolute path of the hosts file. Required |
| `addresses` | — | IPv4 and/or IPv6 addresses every hostname points at. Required |
| `entryPoints` | all | Only routers on these entrypoints |
| `providers` | all | Only routers from these providers (`docker`, `file`, ...) |
| `domains` | all | Only hostnames in these domains (subdomains included) |
| `exclude` | — | Hostnames never written; `*` matches any characters |
| `pollInterval` | `10s` | Time between polls (at least `2s`) |
| `settlePolls` | `3` | Minimum polls before hostnames missing from Traefik are removed from `hosts` |
| `dryRun` | `false` | Log what would be written via Traefik logs, instead of writing `hosts` |
| `traefikApi.url` | `http://127.0.0.1:8080/api` | Traefik API base URL |
| `traefikApi.username` / `password` | — | Basic auth for the API |
| `traefikApi.insecureSkipVerify` | `false` | For an `https` API URL with a self-signed cert |
| `traefikApi.timeout` | `5s` | Per-request timeout |

## Development

```sh
go test -race ./...
GO111MODULE=off yaegi test .
.github/scripts/smoke.sh /path/to/traefik
```

The rule parser in `rule.go` was adapted from [Traefik-plugin-cloudflare-ddns](https://github.com/KaHooli/Traefik-plugin-cloudflare-ddns) (Apache-2.0). Many thanks to KaHooli for building and maintaining.

## License
Apache-2.0
