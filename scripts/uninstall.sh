#!/usr/bin/env bash
# Removes FieldMedic from a droplet: containers, images, volumes, network, fault files,
# the fieldmedic service account, the host CLI, and log rotation. The history in
# /var/log/fieldmedic is kept. Developer accounts are left alone. Run as root:
#   ssh root@HOST 'bash -s' < scripts/uninstall.sh
set -euo pipefail

docker rm -f fieldmedic fieldmedic-injector fieldmedic-docker-proxy fieldmedic-node-exporter fieldmedic-prometheus fieldmedic-grafana fieldmedic-caddy shop-web &>/dev/null || true
docker volume rm fieldmedic-prometheus fieldmedic-grafana fieldmedic-caddy &>/dev/null || true
docker network rm fieldmedic &>/dev/null || true
docker images --format '{{.Repository}}:{{.Tag}}' |
  grep -E '^(fieldmedic|prom/prometheus|prom/node-exporter|grafana/grafana-oss|tecnativa/docker-socket-proxy|busybox):' |
  xargs -r docker rmi -f >/dev/null

rm -rf /var/lib/fieldmedic
rm -f /usr/local/bin/fieldmedic /etc/logrotate.d/fieldmedic
if id fieldmedic &>/dev/null; then
  userdel -r fieldmedic
fi

echo "FieldMedic removed. Audit log kept in /var/log/fieldmedic."
