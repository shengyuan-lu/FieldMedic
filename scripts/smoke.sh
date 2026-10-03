#!/usr/bin/env bash
# End-to-end check of a built image: start agent + injector, drive them through the CLI.
#   scripts/smoke.sh fieldmedic:ci
set -euo pipefail
image=${1:-fieldmedic:dev}
net=fieldmedic-smoke
sandbox=$(mktemp -d) && chmod 777 "$sandbox"

cleanup() {
  docker rm -f smoke-agent smoke-injector &>/dev/null || true
  docker network rm "$net" &>/dev/null || true
}
trap 'cleanup; rm -rf "$sandbox"' EXIT
cleanup

docker network create "$net" >/dev/null
docker run -d --name smoke-injector --network "$net" -e FIELDMEDIC_ADDR=:8081 -v "$sandbox":/sandbox "$image" injector >/dev/null
docker run -d --name smoke-agent --network "$net" -e FIELDMEDIC_INJECTOR_URL=http://smoke-injector:8081 \
  -e FIELDMEDIC_INTERVAL_SECONDS=2 "$image" agent >/dev/null

fm() { docker exec smoke-agent /fieldmedic "$@"; }
for _ in $(seq 15); do fm status &>/dev/null && break; sleep 1; done

fm status
fm inject cpu
sleep 4
fm recover cpu
events=$(fm events -n 50)
echo "$events"
grep -q "injected cpu failure" <<<"$events"
grep -q "observe.*cpu" <<<"$events"
echo "smoke ok"
