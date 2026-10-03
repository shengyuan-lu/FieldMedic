# FieldMedic

On-box LLM agent that diagnoses and repairs a Linux machine: observe → diagnose → propose a command → safety check → execute → verify. Runs in an unprivileged container on a DigitalOcean droplet.

## Layout

- `main.go`: flags and wiring
- `checks/`: one probe per file, implementing `checks.Check`; register in `checks.All`. Alert limits live in `checks/thresholds.go`
- `agent/`: tick loop; records every step as an event
- `events/`: in-memory activity feed
- `web/`: `/healthz`, `/api/events`; dashboard in `web/static/`
- `scripts/deploy.sh` (runs on droplet), `scripts/bootstrap.sh` (provisions droplet)

## Commands

`make test`, `make run`, `make ship` (PR → merge → deploy), `make logs`, `make dashboard`, `make rollback SHA=…`, `make fill-disk GB=30` / `make clear-disk`.

## Rules

- Work on a personal branch; merge to `main` via PR. `main` auto-deploys after CI.
- Keep code minimal: no speculative abstractions, no dead code, comments only where the why isn't obvious.
- Keep docs short. Don't add docs nobody asked for.
- Anything the agent wants to do should become an event, so the dashboard shows it.
- The agent may only modify files under `/var/lib/fieldmedic/sandbox`. Every proposed command must pass the safety check before running.
- Droplet: `ssh lus20@157.230.175.5` (sudo + docker via the `developers` group). Never commit secrets; runtime config lives in `/home/fieldmedic/fieldmedic/.env`.
