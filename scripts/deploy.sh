#!/usr/bin/env bash
# Starts the container for the current checkout and waits until it is healthy. Runs on the droplet.
set -euo pipefail
cd ~/fieldmedic

rev=$(git rev-parse --short HEAD)
image="fieldmedic:$rev"
docker image inspect "$image" &>/dev/null || docker build --build-arg VERSION="$rev" -t "$image" .
docker rm -f fieldmedic &>/dev/null || true

env_args=()
[[ -f .env ]] && env_args=(--env-file .env)

# The sandbox is the only writable path the agent gets.
docker run -d --name fieldmedic --restart unless-stopped \
  --read-only --cap-drop ALL --security-opt no-new-privileges \
  --memory 256m --cpus 0.5 --pids-limit 100 \
  -v /var/lib/fieldmedic/sandbox:/sandbox:Z \
  -p 127.0.0.1:8080:8080 "${env_args[@]}" "$image" >/dev/null

health() { docker inspect -f '{{.State.Health.Status}}' fieldmedic; }
for _ in $(seq 30); do
  [[ $(health) == starting ]] || break
  sleep 2
done
[[ $(health) == healthy ]] || { docker logs --tail 20 fieldmedic; exit 1; }
curl -fsS localhost:8080/healthz | grep -q "\"version\":\"$rev\""

# Keep the five newest images around for rollback.
docker images fieldmedic --format '{{.Tag}}' | grep -vx "$rev" | tail -n +5 |
  xargs -r -I{} docker rmi fieldmedic:{} >/dev/null
echo "deployed $rev"
