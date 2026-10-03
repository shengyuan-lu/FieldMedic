#!/usr/bin/env bash
# Runs ON the droplet (invoked by the deploy workflow, or manually).
# Rebuilds the image from the current checkout and restarts the container.
# The caller is responsible for updating the checkout first.
set -euo pipefail

APP_DIR="${APP_DIR:-$HOME/fieldmedic}"
cd "$APP_DIR"

docker build --build-arg VERSION="$(git rev-parse --short HEAD)" -t fieldmedic:latest fieldmedic
docker rm -f fieldmedic 2>/dev/null || true

ENV_ARGS=()
[[ -f "$APP_DIR/.env" ]] && ENV_ARGS=(--env-file "$APP_DIR/.env")

docker run -d --name fieldmedic --restart unless-stopped \
  --read-only --cap-drop ALL --security-opt no-new-privileges \
  "${ENV_ARGS[@]}" \
  -v fieldmedic-logs:/var/log/fieldmedic \
  fieldmedic:latest

sleep 3
docker ps --filter name=fieldmedic --filter status=running --format '{{.Names}} {{.Status}}' | grep -q fieldmedic
docker logs --tail 5 fieldmedic
echo "deploy ok: $(git rev-parse --short HEAD)"
