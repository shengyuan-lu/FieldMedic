# FieldMedic

On-box LLM agent that diagnoses and repairs a Linux machine: observe → investigate with read-only tools → propose one command → safety check → execute → verify, or escalate to an operator. Runs in a locked-down container on a DigitalOcean droplet as one binary, two processes: `fieldmedic agent` (the doctor) and `fieldmedic injector` (makes the machine sick, for demos and tests), beside a Docker socket proxy, Prometheus, Grafana and Node Exporter.

## Layout

- `cli/`: subcommands
- `checks/`: one probe per file; register in `checks.All`; alert limits and windows in `checks/thresholds.go`
- `faults/`: one failure per file; register in `faults.Defaults`; injector HTTP API + client
- `sysinfo/`: /proc and disk stats parsers (fixture-tested)
- `host/`: the machine the model investigates, behind an interface: `Live` (/proc, host filesystem read-only at `/host`) and `Snapshot` (evals, tests)
- `containers/`: Docker Engine API client (list, logs, restart) used through the socket proxy
- `agent/`: tick loop; runs checks concurrently, hands every reading to `repair`
- `repair/`: one incident at a time, opened once a check stays over its limit for its window (`checks/thresholds.go`) and closed after 15s back under; investigations run in the background; two attempts then escalate; operator retry
- `harness/`: the agent loop: investigation tools (one per probe), `propose_repair` / `escalate`, step and token limits, system prompt
- `llm/`: OpenAI-compatible chat with tool calling (Groq), retries with backoff
- `safety/`: `Policy`: `rm PATH`, `truncate -s 0 PATH` in the sandbox; `kill PID` and `docker restart NAME` unless protected; runs allowed commands
- `notify/`: webhook to the operator on escalation
- `events/`: activity feed and event kinds; decisions go to a sink (readings stay out)
- `store/`: SQLite history of decisions, incidents and stats (`/var/log/fieldmedic/fieldmedic.db` on the droplet)
- `eval/`: recorded scenarios that score the model through the real harness (`make eval`)
- `metrics/`: Prometheus `/metrics`
- `jsonhttp/`: JSON-over-HTTP helpers shared by the servers and clients
- `web/`: agent HTTP API, dashboard (`web/static/`: `incidents.js` folds events into incidents, `app.js` renders pages; light theme for projectors; `web/*.test.js` run under node), API client
- `deploy/`: Prometheus and Grafana config
- `scripts/`: deploy, bootstrap, uninstall (keeps the history database), smoke (CI end-to-end), e2e (live repair check), `fieldmedic` (laptop CLI over SSH)

Tests sit next to the code (`foo_test.go`). Test new code thoroughly, including failure paths.

## Commands

`make test`, `make run`, `make smoke`, `make e2e [FAULT=cpu]` (live repair on the droplet), `make eval` (needs `GROQ_API_KEY`), `make ship` (rebase → PR → merge → deploy), `make dashboard`, `make install` (then `fieldmedic status|events|faults|inject cpu|recover cpu|ack N|retry N`), `make logs`, `make rollback SHA=…`.

## Rules

- Work on a personal branch; `main` is protected and auto-deploys after CI, so merge via PR.
- Before starting work: `git fetch origin`; if `main` moved, `git rebase origin/main` (and `git push --force-with-lease` if already pushed). `make ship` rebases automatically.
- The goal is a codebase that's easy to understand and maintain: plain, idiomatic Go over clever patterns; named constants instead of repeating string literals. It runs in production: weigh reliability, observability and safety, and still pick the simplest design that does the job.
- Keep code and docs minimal: no speculative abstractions, no dead code, comments only where the why isn't obvious, no unrequested docs.
- Everything the agent does becomes an event, so the dashboard shows it.
- The agent may only modify files under `/var/lib/fieldmedic/sandbox`, stop processes that aren't protected (systemd, sshd, Docker), and restart containers that aren't FieldMedic's own; the model judges whether an action is worth it. Everything else it reads is read-only. Every proposed command must pass the safety check first.
- The prompt and tools stay general: never tune them to the injector's faults. Check changes with `make eval`.
- Droplet: `ssh lus20@157.230.175.5` (sudo + docker via `developers`). Never commit secrets; runtime config is in `/home/fieldmedic/fieldmedic/.env`.
