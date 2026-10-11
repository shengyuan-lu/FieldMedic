#!/usr/bin/env bash
# End-to-end check of a built image: start agent + injector, drive them through the CLI.
#   scripts/smoke.sh fieldmedic:ci
set -euo pipefail
image=${1:-fieldmedic:dev}
net=fieldmedic-smoke
faults=$(mktemp -d) && chmod 777 "$faults"

cleanup() {
  docker rm -f smoke-agent smoke-injector &>/dev/null || true
  docker network rm "$net" &>/dev/null || true
}
trap 'cleanup; rm -rf "$faults"' EXIT
cleanup

docker network create "$net" >/dev/null
docker run -d --name smoke-injector --network "$net" -e FIELDMEDIC_ADDR=:7701 -v "$faults":/faults "$image" injector >/dev/null
docker run -d --name smoke-agent --network "$net" -e FIELDMEDIC_INJECTOR_URL=http://smoke-injector:7701 "$image" agent >/dev/null

fm() { docker exec smoke-agent /fieldmedic "$@"; }
for _ in $(seq 15); do fm status &>/dev/null && break; sleep 1; done

fm status
fm inject cpu
sleep 4
fm recover cpu
events=$(fm events -all -n 50)
echo "$events"
grep -q "Injected cpu fault" <<<"$events"
grep -q "Observe.*CPU" <<<"$events"
echo "smoke ok"
