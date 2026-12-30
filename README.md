# Traefik Hosts File

A Traefik provider plugin that writes the hostnames of Traefik's routers to a
hosts file. Point CoreDNS, dnsmasq or Pi-hole at the file and every service
Traefik routes resolves to Traefik's address on your LAN or tailnet, with no
wildcard record and no DNS edits when you add or remove a service.

```
# Written by the Traefik hostsfile plugin (hostsfile). Changes are overwritten.
100.64.0.1 app.example.com
100.64.0.1 photos.example.com
```

## How it works

- Every `pollInterval` the plugin reads Traefik's own API
  (`/api/http/routers`, all pages), so it sees routers from every provider
  (Docker, file, ...) as Traefik does.
- It takes the literal hostnames in `Host()` matchers of enabled routers,
  filtered by entrypoint, provider and domain. `HostRegexp`, wildcards and
  negated matchers are skipped.
- It writes one `<address> <hostname>` line per address, through a temporary
  file and a rename, so readers never see a partial file. The file is only
  written when its content changes.
- New hostnames are written at once. Removed hostnames are taken out only
  after `settlePolls` polls in a row find the same list, so a partial list
  while Traefik is starting doesn't drop names. An empty list or an API error
  never changes the file.

The plugin adds no routing configuration of its own.

## Setup

Traefik's API must be reachable from Traefik itself, e.g. on a loopback
entrypoint:

```yaml
# traefik.yml (static configuration)
entryPoints:
  ops:
    address: 127.0.0.1:8082

api: {}

experimental:
  plugins:
    hostsfile:
      moduleName: github.com/crashoverride/traefik-plugin-hostsfile
      version: v0.1.0

providers:
  docker: {}
  plugin:
    hostsfile:
      path: /zones/example.com.hosts
      addresses: [100.64.0.1]
      entryPoints: [internal]
      domains: [example.com]
      traefikApi:
        url: http://127.0.0.1:8082/api
```

```yaml
# dynamic configuration: serve the API on the ops entrypoint
http:
  routers:
    api:
      rule: PathPrefix(`/api`)
      entryPoints: [ops]
      service: api@internal
```

Mount the directory holding the file into the Traefik container, and into the
DNS server, e.g. as a shared volume. With CoreDNS:

```
example.com {
    hosts /zones/example.com.hosts {
        reload 5s
        fallthrough
    }
    forward . 1.1.1.1
}
```

Start with `dryRun: true` to see in Traefik's log what would be written.

## Compatibility

The file uses the standard hosts format (`<address> <hostname>` per line), so
any DNS server that reads hosts files can serve it. What differs is whether the
server notices when the file changes.

Works, picks up changes by itself:

| Server | How |
| --- | --- |
| CoreDNS | `hosts <file> { reload 5s; fallthrough }`, as above |
| dnsmasq | `hostsdir=<directory>`: it watches the directory. Use the directory, not `addn-hosts=<file>`, which is only reread on `SIGHUP` |
| Pi-hole v6 | It is dnsmasq underneath: add `hostsdir=<directory>` to `misc.dnsmasq_lines` and mount the directory into the container |

Works, with a delay or a reload:

| Server | Why | Workaround |
| --- | --- | --- |
| dnsmasq with `addn-hosts=` | Reads the file at start and on `SIGHUP` only | Use `hostsdir=` instead |
| AdGuard Home | Reads it as a hosts-syntax filter list, refreshed on the filter update interval | Add the file as a local filter list and accept the delay, or put CoreDNS in front for the zone (below) |
| PowerDNS Recursor | `etc-hosts-file` + `export-etc-hosts` are read at start | Reload it after changes, or forward the zone (below) |

Not compatible: Unbound, BIND, Knot, PowerDNS Authoritative, Technitium,
Windows DNS. These don't read hosts files at all; they take zone files or
`local-data` lines in their own formats, or records through an API.
Workaround: run CoreDNS (or dnsmasq) next to them for just this zone, serving
the file, and forward the zone to it:

```
# Unbound
forward-zone:
    name: "example.com"
    forward-addr: 127.0.0.1@5353

# BIND
zone "example.com" { type forward; forward only; forwarders { 127.0.0.1 port 5353; }; };
```

Technitium and Windows DNS can do the same with a conditional forwarder.

Don't point `path` at `/etc/hosts` or any file that holds other entries: the
plugin owns the whole file and rewrites it.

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
| `settlePolls` | `3` | Polls with the same list before hostnames are removed |
| `dryRun` | `false` | Log what would be written instead of writing |
| `traefikApi.url` | `http://127.0.0.1:8080/api` | Traefik API base URL |
| `traefikApi.username` / `password` | — | Basic auth for the API |
| `traefikApi.insecureSkipVerify` | `false` | For an `https` API URL with a self-signed cert |
| `traefikApi.timeout` | `5s` | Per-request timeout |

## Notes

- Traefik loads plugins at startup only; configuration changes need a restart.
- The plugin runs in Traefik's default Yaegi runtime. Under the experimental
  Yaegi v2 runtime, file access is limited to `settings.mounts`, so add the
  file's directory there.
- The whole file is the plugin's: keep hand-written entries in a second file
  or `hosts` block.

## Development

```sh
go test -race ./...
GO111MODULE=off yaegi test .          # in a GOPATH layout, as Traefik loads it
.github/scripts/smoke.sh /path/to/traefik
```

The rule parser in `rule.go` is adapted from
[Traefik-plugin-cloudflare-ddns](https://github.com/KaHooli/Traefik-plugin-cloudflare-ddns)
(Apache-2.0).

## License

Apache-2.0
