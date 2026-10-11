#!/usr/bin/env bash
# Starts FieldMedic (agent + fault injector) and its monitoring stack for the current
# checkout, then waits until the agent and injector are healthy. Runs on the droplet.
set -euo pipefail
cd ~/fieldmedic

# CI builds the image for every commit on main; the droplet only pulls it.
rev=$(git rev-parse HEAD)
version=${rev:0:7}
repo=ghcr.io/shengyuan-lu/fieldmedic
image="$repo:$rev"
# The revision running now, to go back to if this one never becomes healthy.
running=$(docker inspect -f '{{.Config.Image}}' fieldmedic 2>/dev/null || true)
prev=${running##*:}
docker image inspect "$image" &>/dev/null || docker pull -q "$image" >/dev/null
docker network inspect fieldmedic &>/dev/null || docker network create fieldmedic >/dev/null

# Files the containers read; a change to any of them counts as a config change.
# Pulling images and restarting containers load the machine for a minute; ask
# the running agent not to treat that as an incident.
curl -fsS -m 5 -X POST -H 'X-FieldMedic: 1' 'localhost:7700/api/quiet?minutes=3&why=deploying' >/dev/null || true

files_hash=$({ cat deploy/prometheus.yml deploy/alerts.yml deploy/grafana/* deploy/Caddyfile .env 2>/dev/null || true; } | sha256sum | cut -c1-16) # .env is optional

# run NAME ARGS...: (re)create container NAME, attached to the fieldmedic network, logs
# capped at 30 MB. A running container with the same image and settings is left
# alone, so a deploy restarts only what changed.
run() {
  local name=$1
  shift
  local hash
  hash=$(printf '%s\n' "$files_hash" "$@" | sha256sum | cut -c1-16)
  if [[ $(docker inspect -f '{{index .Config.Labels "fieldmedic.config"}} {{.State.Running}}' "$name" 2>/dev/null) == "$hash true" ]]; then
    echo "$name unchanged"
    return
  fi
  docker stop -t 10 "$name" &>/dev/null || true
  docker rm "$name" &>/dev/null || true
  docker run -d --name "$name" --restart unless-stopped --network fieldmedic --label fieldmedic.config="$hash" \
    --log-opt max-size=10m --log-opt max-file=3 "$@" >/dev/null
  echo "$name started"
}

locked=(--read-only --cap-drop ALL --security-opt no-new-privileges --pids-limit 100)
env_args=()
[[ -f .env ]] && env_args=(--env-file .env)

# The injector's job is to make the machine sick, so it gets far more room than the agent.
# No swap for it, so the oom fault meets its memory limit, not the host's.
run fieldmedic-injector "${locked[@]}" --memory 1200m --memory-swap 1200m --cpus 0.95 \
  -v /var/lib/fieldmedic/faults:/faults:z -e FIELDMEDIC_ADDR=:7701 "$image" injector

# An app for FieldMedic to look after. The unhealthy fault creates shop-web.hung in the
# faults directory to fail its health check; it deletes the file when it starts.
run shop-web "${locked[@]}" --memory 32m --user 65532 -v /var/lib/fieldmedic/faults:/state:z \
  --health-cmd 'test ! -e /state/shop-web.hung' --health-interval 2s --health-retries 2 \
  busybox:1.37 sh -c 'rm -f /state/shop-web.hung; exec httpd -f -p 8000 -h /tmp'

# The Docker socket is root on the host, so the agent never gets it. This proxy passes
# on only container reads (list, inspect, logs) and restarts, inside the fieldmedic network.
run fieldmedic-docker-proxy --memory 64m --read-only --tmpfs /run --tmpfs /tmp --security-opt label=disable \
  -v /var/run/docker.sock:/var/run/docker.sock:ro -e CONTAINERS=1 -e ALLOW_RESTARTS=1 \
  tecnativa/docker-socket-proxy:v0.5.0

# --pid host lets the agent see host processes; CAP_KILL lets it stop them (safety/ decides which).
# The host's filesystem is at /host, writable so repairs can delete or empty any file: DAC_OVERRIDE
# and FOWNER (sticky directories such as /tmp) override file permissions, and SELinux labelling
# is off for this container since relabelling / is not an option. SYS_NICE lowers a process's
# priority. SYS_PTRACE lets the read tools see other processes' open files and I/O counters in
# /proc, and SYSLOG with /dev/kmsg lets them read the kernel log.
run fieldmedic "${locked[@]}" --memory 256m --cpus 0.5 --pid host \
  --cap-add KILL --cap-add SYS_NICE --cap-add DAC_OVERRIDE --cap-add FOWNER --cap-add SYS_PTRACE --cap-add SYSLOG \
  --device /dev/kmsg:/dev/kmsg:r --security-opt label=disable --entrypoint /fieldmedic-agent \
  -v /:/host:rslave -e FIELDMEDIC_HOST_ROOT=/host \
  -v /var/log/fieldmedic:/var/log/fieldmedic:z -e FIELDMEDIC_DB=/var/log/fieldmedic/fieldmedic.db \
  -e FIELDMEDIC_INJECTOR_URL=http://fieldmedic-injector:7701 -e FIELDMEDIC_DOCKER_URL=http://fieldmedic-docker-proxy:2375 \
  -e FIELDMEDIC_PROMETHEUS_URL=http://fieldmedic-prometheus:9090 \
  "${env_args[@]}" \
  -p 127.0.0.1:7700:7700 "$image" agent

# Monitoring. Node Exporter reads the host's /proc and filesystems, read-only.
run fieldmedic-node-exporter --memory 64m --pid host --security-opt label=disable \
  -v /:/host:ro,rslave prom/node-exporter:v1.12.1 --path.rootfs=/host

run fieldmedic-prometheus --memory 256m -p 127.0.0.1:9090:9090 \
  -v "$PWD/deploy/prometheus.yml:/etc/prometheus/prometheus.yml:ro,z" \
  -v "$PWD/deploy/alerts.yml:/etc/prometheus/alerts.yml:ro,z" \
  -v fieldmedic-prometheus:/prometheus prom/prometheus:v3.15.0 \
  --config.file=/etc/prometheus/prometheus.yml --storage.tsdb.retention.time=7d --storage.tsdb.retention.size=1GB

# The public dashboard, once .env has its password: Caddy serves HTTPS on the
# droplet's sslip.io name (its IP with dashes), which needs no domain of our own.
if grep -q '^FIELDMEDIC_DASHBOARD_PASSWORD=' .env 2>/dev/null; then
  run fieldmedic-caddy --memory 64m -p 80:80 -p 443:443 \
    -e FIELDMEDIC_SITE="$(tr . - < deploy/host).sslip.io" \
    -v "$PWD/deploy/Caddyfile:/etc/caddy/Caddyfile:ro,z" -v fieldmedic-caddy:/data caddy:2.11.4
fi

grafana=/etc/grafana/provisioning
run fieldmedic-grafana --memory 384m -p 127.0.0.1:3000:3000 \
  -e GF_AUTH_ANONYMOUS_ENABLED=true -e GF_AUTH_ANONYMOUS_ORG_ROLE=Admin -e GF_AUTH_DISABLE_LOGIN_FORM=true \
  -e GF_PLUGINS_PREINSTALL_DISABLED=true -e GF_ANALYTICS_REPORTING_ENABLED=false -e GF_ANALYTICS_CHECK_FOR_UPDATES=false \
  -e GF_DASHBOARDS_DEFAULT_HOME_DASHBOARD_PATH=$grafana/dashboards/fieldmedic.json \
  -v "$PWD/deploy/grafana/datasources.yml:$grafana/datasources/datasources.yml:ro,z" \
  -v "$PWD/deploy/grafana/dashboards.yml:$grafana/dashboards/dashboards.yml:ro,z" \
  -v "$PWD/deploy/grafana/fieldmedic.json:$grafana/dashboards/fieldmedic.json:ro,z" \
  -v fieldmedic-grafana:/var/lib/grafana grafana/grafana-oss:13.0.2

wait_healthy() {
  local status
  for _ in $(seq 30); do
    status=$(docker inspect -f '{{.State.Health.Status}}' "$1")
    [[ $status == starting ]] || break
    sleep 2
  done
  [[ $status == healthy ]] || { docker logs --tail 20 "$1"; echo "$1 is $status"; return 1; }
}
# One compound command, so bash has read all of it before the rollback rewrites this file.
if ! { wait_healthy fieldmedic-injector && wait_healthy fieldmedic &&
  curl -fsS localhost:7700/healthz | grep -q "\"version\":\"$version\""; }; then
  if [[ -n $prev && $prev != "$rev" && -z ${FIELDMEDIC_ROLLBACK:-} ]]; then
    echo "$version is unhealthy; rolling back to ${prev:0:7}"
    git reset -q --hard "$prev"
    FIELDMEDIC_ROLLBACK=1 bash scripts/deploy.sh || echo "rollback failed too"
  fi
  exit 1
fi

# Warn rather than roll back: a Groq outage or a bad key isn't this revision's fault,
# and the agent still observes without the model. The check spends no quota.
docker exec fieldmedic /fieldmedic healthcheck -model ||
  echo "warning: the model API check failed; repairs won't work until it passes"

# Keep only the running image: a rollback pulls its image from the registry again.
# fieldmedic:* are the images built here before CI built them.
docker images "$repo" --format '{{.Tag}}' | { grep -vx "$rev" || true; } | xargs -r -I{} docker rmi "$repo:{}" >/dev/null
docker images fieldmedic --format '{{.Tag}}' | xargs -r -I{} docker rmi "fieldmedic:{}" >/dev/null
echo "deployed $version"
