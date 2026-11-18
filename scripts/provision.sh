#!/usr/bin/env bash
# Sets up FieldMedic on a fresh CentOS Stream 10 droplet from your laptop and makes it
# the deploy target: bootstrap, repo deploy key, runtime config, GitHub secrets,
# first deploy. Idempotent. Needs gh (logged in, repo admin), root SSH to the droplet,
# and GROQ_API_KEY; FIELDMEDIC_ALERT_WEBHOOK and FIELDMEDIC_HEARTBEAT_URL are passed on if set.
#   make provision IP=203.0.113.7
set -euo pipefail
ip=${1:?usage: scripts/provision.sh IP}
: "${GROQ_API_KEY:?set GROQ_API_KEY: without it the agent only observes}"
cd "$(dirname "$0")/.."
root="root@$ip"

ssh -o StrictHostKeyChecking=accept-new "$root" true

echo "== bootstrap"
ssh "$root" 'bash -s' <scripts/bootstrap.sh >/dev/null

echo "== repo deploy key"
pub=$(ssh "$root" cat /home/fieldmedic/.ssh/github_deploy.pub)
if ! gh repo deploy-key list | grep -qF "$(cut -d' ' -f2 <<<"$pub")"; then
  gh repo deploy-key add - --title "droplet $ip (read-only)" <<<"$pub"
fi
ssh "$root" 'bash -s' <scripts/bootstrap.sh | tail -1 # clones the repo now that the key works

echo "== runtime config"
{
  echo "GROQ_API_KEY=$GROQ_API_KEY"
  echo "FIELDMEDIC_ROUTING=risk"
  for v in FIELDMEDIC_ALERT_WEBHOOK FIELDMEDIC_HEARTBEAT_URL; do
    if [[ -n ${!v:-} ]]; then echo "$v=${!v}"; fi
  done
} | ssh "$root" 'umask 077 && cat >/home/fieldmedic/fieldmedic/.env && chown fieldmedic:fieldmedic /home/fieldmedic/fieldmedic/.env'

echo "== deploy target"
gh secret set DEPLOY_HOST --body "$ip"
gh secret set DEPLOY_KNOWN_HOSTS --body "$ip $(ssh "$root" cut -d' ' -f1,2 /etc/ssh/ssh_host_ed25519_key.pub)"
echo "$ip" >deploy/host

echo "== first deploy"
gh workflow run Deploy
sleep 10
gh run watch "$(gh run list --workflow Deploy --event workflow_dispatch --limit 1 --json databaseId --jq '.[0].databaseId')" --exit-status >/dev/null
health=$(ssh "$root" curl -fsS localhost:7700/healthz)
echo "$health"
grep -q '"model"' <<<"$health" || { echo "the agent is up but not repairing: check .env"; exit 1; }
echo "FieldMedic is up on $ip. Commit deploy/host so make and the CLI point at it."
