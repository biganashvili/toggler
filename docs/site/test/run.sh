#!/usr/bin/env bash
# Runs the commands the docs tell people to run, against the released image:
# the quickstart, then backup and restore, then a stream through each proxy
# configuration. Needs Docker and a free port 8080. Everything it starts is
# removed at the end.
set -euo pipefail
site=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
export COMPOSE_PROJECT_NAME=toggler-docs-test
proxies=(docker compose -p toggler-docs-proxies -f "$site/test/proxies.yml")
cleanup() {
  code=$?
  if [ $code -ne 0 ]; then
    docker compose -f "$site/public/docker-compose.yml" logs --tail 50 || true
    "${proxies[@]}" logs --tail 50 || true
  fi
  "${proxies[@]}" down -v >/dev/null 2>&1 || true
  docker compose -f "$site/public/docker-compose.yml" down -v >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT

# blocks FILE [N]: the file's ```sh blocks, or only the Nth.
blocks() { awk -v want="${2:-0}" '/^```sh$/{p=1;n++;next} /^```$/{p=0} p&&(!want||n==want)' "$1"; }
fail() { echo "FAIL: $*" >&2; exit 1; }
served() { curl -fsS localhost:8080/sdk/v1/flags -H "Authorization: Bearer $TOGGLER_SDK_KEY"; }
expect() { # expect VALUE: new-checkout is served as VALUE within 5s
  for _ in $(seq 25); do
    if served | grep -q "\"new-checkout\":{\"type\":\"boolean\",\"value\":$1}"; then return; fi
    sleep 0.2
  done
  fail "new-checkout is not $1: $(served)"
}

echo "== quickstart"
cd "$work"
url=https://biganashvili.github.io/toggler/docker-compose.yml
steps=$(blocks "$site/quickstart.md")
[[ $steps == *"curl -fsSLO $url"* ]] || fail "the quickstart no longer downloads $url"
SECONDS=0
# This commit's compose file, not the published one.
eval "${steps/curl -fsSLO $url/cp \"$site/public/docker-compose.yml\" .}"
echo; echo "quickstart commands took ${SECONDS}s"
expect true

echo "== backup and restore"
page=$site/operate/upgrade-backup.md
eval "$(blocks "$page" 1)"
api -X PUT localhost:8080/api/v1/projects/shop/flags/new-checkout/values/dev -d '{"value":false,"expected_revision":2}'
expect false
eval "$(blocks "$page" 2)"
expect true # the value from the backup

echo "== streaming through the proxies"
"${proxies[@]}" up -d
for proxy in nginx:8081 traefik:8082; do
  name=${proxy%:*} at=localhost:${proxy#*:}
  proxied() { curl -sS -H "Host: toggler.example.com" "$@"; }
  # Ready once both copies are: requests alternate between the two.
  ready=0
  for _ in $(seq 120); do
    if [ "$(proxied -o /dev/null -w '%{http_code}' "$at/readyz" 2>/dev/null)" = 200 ]; then ready=$((ready + 1)); else ready=0; fi
    [ $ready -ge 6 ] && break
    sleep 0.5
  done
  [ $ready -ge 6 ] || fail "$name: the copies behind it never got ready"
  # The event must arrive while the stream is still open: -m ends it.
  got=$(proxied -N -m 3 "$at/sdk/v1/stream" -H "Authorization: Bearer $TOGGLER_SDK_KEY" 2>/dev/null || true)
  [[ $got == *"event: snapshot"* ]] || fail "$name: no snapshot on the stream, got: $got"
  code=$(proxied -o /dev/null -w '%{http_code}' "$at/metrics")
  [ "$code" = 404 ] || fail "$name: /metrics answered $code, not 404"
  echo "$name ok"
done
echo PASS
