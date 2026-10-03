#!/usr/bin/env bash
# Starts the agent and fault injector for the current checkout and waits until both are healthy.
# Runs on the droplet.
set -euo pipefail
cd ~/fieldmedic

rev=$(git rev-parse --short HEAD)
image="fieldmedic:$rev"
docker image inspect "$image" &>/dev/null || docker build --build-arg VERSION="$rev" -t "$image" .
docker network inspect fieldmedic &>/dev/null || docker network create fieldmedic >/dev/null

for c in fieldmedic fieldmedic-injector; do
  docker stop -t 10 "$c" &>/dev/null || true
  docker rm "$c" &>/dev/null || true
done

env_args=()
[[ -f .env ]] && env_args=(--env-file .env)
common=(--restart unless-stopped --network fieldmedic --read-only --cap-drop ALL
  --security-opt no-new-privileges --pids-limit 100 -v /var/lib/fieldmedic/sandbox:/sandbox:z)

# The injector's job is to make the machine sick, so it gets far more room than the agent.
docker run -d --name fieldmedic-injector "${common[@]}" --memory 1200m --cpus 0.95 \
  -e FIELDMEDIC_ADDR=:8081 "$image" injector >/dev/null

docker run -d --name fieldmedic "${common[@]}" --memory 256m --cpus 0.5 \
  -e FIELDMEDIC_INJECTOR_URL=http://fieldmedic-injector:8081 "${env_args[@]}" \
  -p 127.0.0.1:8080:8080 "$image" agent >/dev/null

wait_healthy() {
  local status
  for _ in $(seq 30); do
    status=$(docker inspect -f '{{.State.Health.Status}}' "$1")
    [[ $status == starting ]] || break
    sleep 2
  done
  [[ $status == healthy ]] || { docker logs --tail 20 "$1"; echo "$1 is $status"; exit 1; }
}
wait_healthy fieldmedic-injector
wait_healthy fieldmedic
curl -fsS localhost:8080/healthz | grep -q "\"version\":\"$rev\""

# Keep the five newest images around for rollback.
docker images fieldmedic --format '{{.Tag}}' | grep -vx "$rev" | tail -n +5 |
  xargs -r -I{} docker rmi fieldmedic:{} >/dev/null
echo "deployed $rev"
