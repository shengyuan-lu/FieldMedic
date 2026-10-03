# FieldMedic

On-box LLM doctor for Linux machines (CS 329M project — Shengyuan Lu, Angela Hu).

FieldMedic runs in an unprivileged Docker container on a Linux host. It collects local
metrics, asks an LLM to diagnose a problem and propose a command, checks that command
against an independent safety policy, executes it only if permitted, then verifies the
result. See [`docs/proposal-draft.pdf`](docs/proposal-draft.pdf).

## Layout

```
src/fieldmedic/      # agent package
tests/               # pytest
scripts/deploy.sh    # runs on the droplet: build image + restart container
.github/workflows/   # ci.yml (lint/test/docker build), deploy.yml (ssh deploy on green main)
```

## Local development

```bash
python3.12 -m venv .venv && source .venv/bin/activate
pip install -e ".[dev]"
ruff check . && ruff format --check . && pytest
python -m fieldmedic --once
```

## Deployment

Pushes to `main` that pass CI are deployed automatically to the droplet
(`157.230.175.5`) by `.github/workflows/deploy.yml`. It SSHes in as the `fieldmedic`
service user, resets `~/fieldmedic` to `origin/main`, and runs `scripts/deploy.sh`.
You can also trigger it manually from the Actions tab ("Deploy" → "Run workflow").

Required repository secrets: `DEPLOY_SSH_KEY`, `DEPLOY_HOST`, `DEPLOY_KNOWN_HOSTS`.
Runtime secrets (API keys) live in `~fieldmedic/fieldmedic/.env` on the droplet, never in git.

```bash
ssh root@157.230.175.5
sudo -iu fieldmedic docker logs -f fieldmedic
```
