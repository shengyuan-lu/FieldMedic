# FieldMedic

On-box LLM agent that diagnoses and repairs a Linux machine: observe → diagnose → propose a command → safety check → execute → verify. Runs in an unprivileged container on a DigitalOcean droplet as one binary, two processes: `fieldmedic agent` (the doctor) and `fieldmedic injector` (makes the machine sick, for demos and tests), beside Prometheus, Grafana and Node Exporter.

## Layout

- `cli/`: subcommands
- `checks/`: one probe per file; register in `checks.All`; alert limits in `checks/thresholds.go`
- `faults/`: one failure per file; register in `faults.Defaults`; injector HTTP API + client
- `sysinfo/`: /proc and disk stats parsers (fixture-tested)
- `agent/`: tick loop; hands every reading to `repair`
- `repair/`: one incident at a time, opened after 3 readings over a limit: evidence (alert, top processes, sandbox files) → model → safety check → run → verify, two attempts then escalate
- `llm/`: asks Groq for one repair action as strict JSON, reports token usage
- `safety/`: allowlist (`rm PATH`, `truncate -s 0 PATH` in the sandbox; `kill PID` for any process not on the protected list), runs allowed commands
- `events/`: activity feed, event kinds, JSONL audit log of decisions (readings stay out) (`/var/log/fieldmedic/events.jsonl` on the droplet)
- `metrics/`: Prometheus `/metrics`
- `jsonhttp/`: JSON-over-HTTP helpers shared by the servers and clients
- `web/`: agent HTTP API, dashboard (`web/static/`: `incidents.js` folds events into incidents, `app.js` renders; light theme for projectors), API client
- `deploy/`: Prometheus and Grafana config
- `scripts/`: deploy, bootstrap, uninstall (keeps audit log), smoke (CI end-to-end), e2e (live repair check), `fieldmedic` (laptop CLI over SSH)

Tests sit next to the code (`foo_test.go`).

## Commands

`make test`, `make run`, `make smoke`, `make e2e [FAULT=cpu]` (live repair on the droplet), `make ship` (rebase → PR → merge → deploy), `make dashboard`, `make install` (then `fieldmedic status|events|faults|inject cpu|recover cpu`), `make logs`, `make rollback SHA=…`.

## Rules

- Work on a personal branch; `main` is protected and auto-deploys after CI, so merge via PR.
- Before starting work: `git fetch origin`; if `main` moved, `git rebase origin/main` (and `git push --force-with-lease` if already pushed). `make ship` rebases automatically.
- The goal is a codebase that's easy to understand and maintain: plain, idiomatic Go over clever patterns; named constants instead of repeating string literals. It is a school project, so pick the simplest thing that works.
- Keep code and docs minimal: no speculative abstractions, no dead code, comments only where the why isn't obvious, no unrequested docs.
- Everything the agent does becomes an event, so the dashboard shows it.
- The agent may only modify files under `/var/lib/fieldmedic/sandbox` and stop processes that aren't protected (systemd, sshd, Docker); the model judges whether stopping one is worth it. Every proposed command must pass the safety check first.
- Droplet: `ssh lus20@157.230.175.5` (sudo + docker via `developers`). Never commit secrets; runtime config is in `/home/fieldmedic/fieldmedic/.env`.
