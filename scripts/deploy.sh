#!/usr/bin/env bash
# Rebuilds and restarts the container from the current checkout. Runs on the droplet.
set -euo pipefail
cd ~/fieldmedic

rev=$(git rev-parse --short HEAD)
docker build --build-arg VERSION="$rev" -t fieldmedic:latest .
docker rm -f fieldmedic 2>/dev/null || true

env_args=()
[[ -f .env ]] && env_args=(--env-file .env)

docker run -d --name fieldmedic --restart unless-stopped \
  --read-only --cap-drop ALL --security-opt no-new-privileges \
  "${env_args[@]}" fieldmedic:latest

sleep 3
docker ps --filter name=fieldmedic --filter status=running -q | grep -q .
docker logs fieldmedic 2>&1 | grep -q "\"version\":\"$rev\""
echo "deployed $rev"
