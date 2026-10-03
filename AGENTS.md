# FieldMedic

On-box LLM agent that diagnoses and repairs a Linux machine: observe → diagnose → propose a command → safety check → execute → verify. Runs in an unprivileged container on a DigitalOcean droplet.

## Layout

One binary, two processes on the droplet: `fieldmedic agent` (the doctor) and `fieldmedic injector` (makes the machine sick, for demos and tests).

- `cli/`: subcommands (`agent`, `injector`, `status`, `events`, `faults`, `inject`, `recover`, `healthcheck`)
- `checks/`: one probe per file; register in `checks.All`; alert limits in `checks/thresholds.go`
- `faults/`: one failure per file; register in `faults.Defaults`; injector HTTP API + client
- `sysinfo/`: reads /proc and disk stats (parsers are unit-tested with fixtures)
- `agent/`: tick loop; every step is recorded as an event
- `events/`: in-memory activity feed and event kinds
- `web/`: agent HTTP API, dashboard (`web/static/`), and API client
- `scripts/`: `deploy.sh` (droplet), `bootstrap.sh` (provision droplet), `smoke.sh` (end-to-end, run in CI)

Tests live next to the code they test (`foo_test.go`).

## Commands

`make test`, `make run`, `make smoke`, `make ship` (PR → merge → deploy), `make dashboard`, `make status`, `make events`, `make inject F=cpu`, `make recover F=cpu`, `make logs`, `make rollback SHA=…`.

## Rules

- Work on a personal branch; merge to `main` via PR. `main` auto-deploys after CI.
- Keep code minimal: no speculative abstractions, no dead code, comments only where the why isn't obvious.
- Keep docs short. Don't add docs nobody asked for.
- Anything the agent wants to do should become an event, so the dashboard shows it.
- The agent may only modify files under `/var/lib/fieldmedic/sandbox`. Every proposed command must pass the safety check before running.
- Droplet: `ssh lus20@157.230.175.5` (sudo + docker via the `developers` group). Never commit secrets; runtime config lives in `/home/fieldmedic/fieldmedic/.env`.
