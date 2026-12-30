#!/bin/sh
# Starts Traefik with this plugin as a local plugin, configured with the
# manifest's testData, and checks that it loads and reads the API.
# Usage: smoke.sh <traefik-binary>
set -eu

traefik=$(realpath "$1")
root=$(cd "$(dirname "$0")/../.." && pwd)
module=$(sed -n 's/^module //p' "$root/go.mod")
work=$(mktemp -d)
trap 'kill "$pid" 2>/dev/null || true; rm -rf "$work"' EXIT

mkdir -p "$work/plugins-local/src/$(dirname "$module")"
cp -r "$root" "$work/plugins-local/src/$module"
rm -rf "$work/plugins-local/src/$module/.git"

{
  echo 'entryPoints: {traefik: {address: "127.0.0.1:8080"}, web: {address: "127.0.0.1:8081"}}'
  echo 'api: {insecure: true}'
  echo 'log: {level: INFO}'
  echo 'experimental: {localPlugins: {hostsfile: {moduleName: "'"$module"'"}}}'
  echo 'providers:'
  echo '  file: {filename: '"$work"'/dynamic.yml}'
  echo '  plugin:'
  echo '    hostsfile:'
  sed -n '/^testData:/,$p' "$root/.traefik.yml" | tail -n +2 | sed 's/^/    /'
} > "$work/traefik.yml"
sed -i 's/dryRun: true/dryRun: false/' "$work/traefik.yml"
cat > "$work/dynamic.yml" <<'YAML'
http:
  routers:
    smoke:
      rule: Host(`smoke.example.com`)
      entryPoints: [web]
      service: noop@internal
YAML
hosts=$(sed -n 's/^ *path: //p' "$work/traefik.yml")
rm -f "$hosts"

cd "$work"
"$traefik" --configFile="$work/traefik.yml" > "$work/log" 2>&1 &
pid=$!

for _ in $(seq 1 60); do
  if grep -q 'smoke.example.com' "$hosts" 2>/dev/null; then
    echo "OK: plugin wrote $hosts"
    cat "$hosts"
    exit 0
  fi
  if ! kill -0 "$pid" 2>/dev/null; then break; fi
  sleep 1
done
echo "FAIL: no hosts file written"
cat "$work/log"
exit 1
