#!/usr/bin/env bash
# Starts the k8s-buddy at $1 without windows, presses "Update now" and waits for the new version.
set -euo pipefail
exe="$1"
data="${RUNNER_TEMP//\\//}/kb data"
instance="$data/instance.json"
mkdir -p "$data"
# No clusters: an empty kubeconfig, so the runner's own (if any) is never read.
printf 'apiVersion: v1\nkind: Config\nclusters: []\ncontexts: []\nusers: []\n' > "$data/kubeconfig"

# GitHub's own answer, asked for with the workflow's token and handed out from here.
mkdir -p "$data/www"
gh api repos/dlebee/k8s-buddy/releases/latest > "$data/www/latest"
py="$(command -v python3 || command -v python)"
(cd "$data/www" && exec "$py" -m http.server 8765 --bind 127.0.0.1 > /dev/null 2>&1) &

"$exe" --headless --data-dir "$data" --kubeconfig "$data/kubeconfig" > "$data/out.log" 2>&1 &

# Empty while there is none: it's gone between the old version and the new one.
field() { { jq -r ".$1 // empty" "$instance" 2>/dev/null || true; } | tr -d '\r'; }
buddy() { # buddy METHOD PATH: asks the k8s-buddy that is running now
  local url; url="$(field url)"
  curl -sS -X "$1" -H "X-Buddy-Token: ${url##*t=}" "${url%%/overview*}$2"
}
stop() { echo "::error::$1"; buddy GET /api/update || true; cat "$data/update-result.json" 2>/dev/null || true; tail -n 60 "$data/update-install.log" 2>/dev/null | tr -d '\000' || true; exit 1; }

for _ in $(seq 60); do [ -n "$(field pid)" ] && break; sleep 1; done
old="$(field pid)"
[ -n "$old" ] || stop "it didn't start"

for try in 1 2 3 4 5 6; do
  buddy POST /api/update/check
  sleep 3
  st="$(buddy GET /api/update)"
  [ "$(jq -r .canInstall <<<"$st" | tr -d '\r')" = true ] && break
  [ "$try" = 6 ] && stop "no update was offered"
done
latest="$(jq -r .latest <<<"$st" | tr -d '\r')"
echo "updating 0.0.1 to $latest"
buddy POST /api/update/install > /dev/null

for _ in $(seq 240); do
  now="$(field pid)"
  [ -n "$now" ] && [ "$now" != "$old" ] && break
  why="$(buddy GET /api/update 2>/dev/null | jq -r '.install.error // empty' 2>/dev/null || true)"
  [ -z "$why" ] || stop "$why"
  sleep 1
done
[ -n "$now" ] && [ "$now" != "$old" ] || stop "it didn't start again"
sleep 2
got="$(buddy GET /api/update | jq -r .current | tr -d '\r')"
[ "$got" = "$latest" ] || stop "it came back as $got"
says="$("$exe" -version | tr -d '\r')"
[ "$says" = "k8s-buddy $latest" ] || stop "the program says '$says'"
echo "updated: $says is running"
