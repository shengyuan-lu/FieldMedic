# FieldMedic

On-box LLM agent that diagnoses and repairs a Linux machine: observe → investigate with read-only tools → propose one command → safety check → execute → verify, or escalate to an operator. One binary, two processes: `fieldmedic agent` (the doctor) and `fieldmedic injector` (makes the machine sick, for demos and tests). They run in locked-down containers on a DigitalOcean droplet beside a Docker socket proxy, Prometheus, Grafana, Node Exporter and Caddy, which serves the dashboard over HTTPS (`deploy/Caddyfile`); changes from the internet take signing in (`web/auth.go`).

## Layout

- `cli/`: subcommands
- `agent/`: the doctor. `agent.go` tick loop; `repair.go` incidents (one at a time, a fast model first with a stronger one's second opinion on risky or unsure decisions, two attempts then escalate); `models.go` which model to ask and what its errors mean; `opinion.go` the second opinion; `harness.go` model loop, limits and system prompt; `tools.go` read-only investigation tools; `history.go` metrics and past incidents; `notify.go` and `email.go` tell the operator what escalated
- `checks/`: one probe per file, registered in `checks.All`; limits and windows in `checks/thresholds.go`
- `host/`: /proc and disk parsers, Docker client (through the socket proxy), and the `Machine` the tools read: `Live` (host at `/host`) or `Snapshot` (evals, tests)
- `safety/`: the allowlist that every command must pass and that runs it; kept apart from `agent/` as the independent check
- `llm/`: OpenAI-compatible chat with tool calling (Groq), with retries
- `events/`: event kinds, SQLite history (`/var/log/fieldmedic/fieldmedic.db`), Prometheus `/metrics`
- `web/`: agent HTTP API and dashboard. TypeScript in `web/src/` (`incidents.ts` folds events into incidents, `incident-view.ts` draws one, `api.ts` requests and sign-in, `app.ts` the pages), bundled by `make web` into the committed `web/static/app.js` so Go builds need no Node; light theme for projectors
- `jsonhttp/`: JSON-over-HTTP helpers
- `faults/`: one failure per file, registered in `faults.Defaults`; process faults run as `fieldmedic fault` children
- `eval/`: recorded scenarios that score the model through the real harness
- `deploy/`: Prometheus (alert rules checked by `promtool` in CI), Grafana, Caddy, droplet address in `deploy/host`
- `scripts/`: provision, deploy, bootstrap, uninstall, smoke, e2e, and the laptop `fieldmedic` CLI over SSH

Tests sit next to the code. Commands are in the README; `make test` runs them all.

## Rules

- Work only on the `shengyuan` or `angela` branch; never create other branches or worktrees. `main` is protected and deploys after CI, so merge via PR (`make ship`).
- Before starting: `git fetch origin`; if `main` moved, `git rebase origin/main` (and `git push --force-with-lease` if already pushed).
- Aim for code that's easy to understand: plain, idiomatic Go, named constants over repeated literals, the simplest design that does the job. It runs in production, so weigh reliability, observability and safety.
- Keep code and docs minimal: no speculative abstractions, no dead code, comments only where the why isn't obvious, no unrequested docs. Test new code, including failure paths.
- Everything the agent does becomes an event, so the dashboard shows it.
- The agent may delete or empty any regular file, stop or deprioritize processes unless protected (systemd, sshd, Docker), and restart containers that aren't FieldMedic's own; the model judges whether it's worth it. Investigation tools only read. Every command passes the safety check first.
- Keep the prompt and tools general: never tune them to the injector's faults.
- `make eval` is a manual check, not a deploy gate. Run it from a laptop, never on the droplet: it spends the live agent's Groq quota.
- Never commit secrets; runtime config is in `/home/fieldmedic/fieldmedic/.env` on the droplet (`make ssh`; sudo and docker via the `developers` group).
