#!/usr/bin/env bash
# Measures one server copy with each number of streams given, each time with
# a fresh server and database:
#
#   loadtest/run.sh 1000 10000 20000
#
# Prints a JSON object per run. Options for the generator go in LOADTEST_ARGS
# (see main.go) and the server's limits in SERVER_CPUS and SERVER_MEMORY.
# Needs Docker with a few more CPUs than the server gets, and jq.
set -euo pipefail
cd "$(dirname "$0")"
compose() { docker compose -f compose.yml --profile run "$@"; }
sampler=""
clean() { [ -z "$sampler" ] || kill "$sampler" 2>/dev/null || true; compose down -v >/dev/null 2>&1; }
trap clean EXIT

compose build --quiet >&2
for streams in "${@:-10000}"; do
  compose down -v >/dev/null 2>&1
  compose up -d --wait postgres >/dev/null 2>&1
  compose up -d server >/dev/null 2>&1
  server=$(compose ps -q server)
  # The container's memory, sockets included, is what its limit is about.
  samples=$(mktemp)
  (while docker stats --no-stream --format '{{.MemUsage}}' "$server" 2>/dev/null; do :; done) >"$samples" &
  sampler=$!
  # shellcheck disable=SC2086 # several options
  result=$(compose run --rm -T loadtest -streams "$streams" ${LOADTEST_ARGS:-}) || result='{"failed":true}'
  kill "$sampler" 2>/dev/null || true
  wait "$sampler" 2>/dev/null || true # quietly
  sampler=""
  peak=$(awk '{v=$1; m=1; if (v ~ /GiB/) m=1024; if (v ~ /KiB/) m=1/1024; sub(/[A-Za-z]+$/, "", v); if (v*m > p) p=v*m} END {printf "%.0f", p}' "$samples")
  rm -f "$samples"
  killed=$(docker inspect -f '{{.State.OOMKilled}}' "$server")
  jq -c --argjson n "$streams" --argjson peak "$peak" --argjson killed "$killed" \
    '{streams: $n} + . + {peak_container_mib: $peak, out_of_memory: $killed}' <<<"${result:-{\}}"
done
