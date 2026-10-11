# FieldMedic

On-box LLM agent that diagnoses and repairs a Linux machine: observe → investigate with read-only tools → propose one command → safety check → execute → verify, or escalate to an operator. Runs in a locked-down container on a DigitalOcean droplet as one binary, two processes: `fieldmedic agent` (the doctor) and `fieldmedic injector` (makes the machine sick, for demos and tests), beside a Docker socket proxy, Prometheus, Grafana, Node Exporter and Caddy (the public dashboard over HTTPS, `deploy/Caddyfile`; changing anything from the internet takes signing in, `web/auth.go`).

## Layout

- `cli/`: subcommands
- `agent/`: the doctor. `agent.go` tick loop (checks run concurrently); `repair.go` incidents: one at a time, opened once a check stays over its limit for its window and closed after 15s back under, fast model first with a stronger one's second opinion on risky or unsure decisions, two attempts then escalate, operator retry; `harness.go` model loop with step and token limits and the system prompt; `tools.go` read-only investigation tools (processes, files, disks, pressure, kernel log, network, schedules, containers); `history.go` metric history from Prometheus and past incidents from the store; `notify.go` operator webhook
- `checks/`: one probe per file; register in `checks.All`; alert limits and windows in `checks/thresholds.go`
- `host/`: the machine: /proc and disk parsers (fixture-tested), Docker API client (through the socket proxy), and the `Machine` interface the tools read: `Live` (host filesystem at `/host`) or `Snapshot` (evals, tests)
- `safety/`: `Policy`: `rm PATH` and `truncate -s 0 PATH` on any regular file; `kill [-9] PID`, `renice -n N -p PID` (only lowering), `ionice -c 3 -p PID` and `docker restart NAME` unless protected; runs allowed commands. Kept apart from `agent/` as the independent check
- `llm/`: OpenAI-compatible chat with tool calling (Groq), retries with backoff
- `events/`: activity feed and event kinds, SQLite history of decisions and incidents (`/var/log/fieldmedic/fieldmedic.db` on the droplet), Prometheus `/metrics` (incident outcomes, repair time, investigation failures)
- `web/`: agent HTTP API, dashboard in TypeScript (`web/src/`: `incidents.ts` folds events into incidents, `app.ts` renders pages; `make web` bundles them into `web/static/app.js`, which is committed so Go builds need no Node; light theme for projectors; `web/*.test.ts` run under node), API client
- `jsonhttp/`: JSON-over-HTTP helpers shared by the servers and clients
- `faults/`: one failure per file; register in `faults.Defaults`; CPU, memory, OOM and the clutter fault's log writer run as `fieldmedic fault` child processes; injector HTTP API + client
- `eval/`: recorded scenarios that score the model through the real harness (`make eval`)
- `deploy/`: Prometheus config and alert rules (`alerts.yml`, checked by `promtool` in CI), Grafana config
- `scripts/`: provision (new droplet, from a laptop), deploy, bootstrap, uninstall (keeps the history database), smoke (CI end-to-end), e2e (live repair check), `fieldmedic` (laptop CLI over SSH)

Tests sit next to the code (`foo_test.go`). Test new code thoroughly, including failure paths.

## Commands

`make test`, `make run`, `make smoke`, `make e2e [FAULT=cpu]` (live repair on the droplet), `make eval` (needs `GROQ_API_KEY`), `make ship` (rebase → PR → merge → deploy), `make provision IP=…` (new droplet, needs `GROQ_API_KEY`), `make dashboard`, `make install` (then `fieldmedic status|events|faults|inject cpu|recover cpu|ack N|retry N`), `make logs`, `make rollback SHA=…`.

## Rules

- Work only on the `shengyuan` or `angela` branch; never create other branches or worktrees. `main` is protected and auto-deploys after CI, so merge via PR.
- Before starting work: `git fetch origin`; if `main` moved, `git rebase origin/main` (and `git push --force-with-lease` if already pushed). `make ship` rebases automatically.
- The goal is a codebase that's easy to understand and maintain: plain, idiomatic Go over clever patterns; named constants instead of repeating string literals. It runs in production: weigh reliability, observability and safety, and still pick the simplest design that does the job.
- Keep code and docs minimal: no speculative abstractions, no dead code, comments only where the why isn't obvious, no unrequested docs.
- Everything the agent does becomes an event, so the dashboard shows it.
- The agent may delete or empty any regular file on the host, stop processes or lower their priority unless protected (systemd, sshd, Docker), and restart containers that aren't FieldMedic's own; the model judges whether an action is worth it and which files are safe to lose. Its investigation tools only read. Every proposed command must pass the safety check first.
- The prompt and tools stay general: never tune them to the injector's faults. `make eval` is a manual check, not a deploy gate; run it from a laptop, never on the droplet, since it spends the same Groq quota as the live agent.
- Droplet: address in `deploy/host` (`make ssh`; sudo + docker via `developers`). Never commit secrets; runtime config is in `/home/fieldmedic/fieldmedic/.env`.
