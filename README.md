# FieldMedic

On-box LLM doctor for Linux machines (CS 329M project — Shengyuan Lu, Angela Hu).

FieldMedic runs in an unprivileged Docker container on a Linux host. It collects local
metrics, asks an LLM to diagnose a problem and propose a command, checks that command
against an independent safety policy, executes it only if permitted, then verifies the
result. See [`docs/proposal-draft.pdf`](docs/proposal-draft.pdf).

## Layout

```
fieldmedic/          # the agent (Go module + Dockerfile)
  cmd/fieldmedic/    #   entrypoint (main package)
  internal/          #   metrics, llm, safety, ... (added as we go)
docs/                # proposal, reports
scripts/deploy.sh    # runs on the droplet: build image + restart container
.github/workflows/   # ci.yml (lint/test/docker build), deploy.yml (ssh deploy on green main)
```

## Local development

Requires Go 1.24+ (the `go` command auto-downloads the 1.27 toolchain pinned in `go.mod`).

```bash
cd fieldmedic
gofmt -l . && go vet ./... && go test -race ./...
go run ./cmd/fieldmedic --once
```

The image is a static binary on `distroless/static:nonroot` (no shell, runs as uid 65532).
Evaluation/analysis scripts may be written in Python under a top-level `eval/`.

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
