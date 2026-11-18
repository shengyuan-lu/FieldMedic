# FieldMedic

On-box LLM agent that diagnoses and repairs a Linux machine: observe → investigate with read-only tools → propose one command → safety check → execute → verify, or escalate to an operator. One binary, two processes: `fieldmedic agent` (the doctor) and `fieldmedic injector` (makes the machine sick, for demos and tests). They run in locked-down containers on a DigitalOcean droplet beside a Docker socket proxy, Prometheus, Grafana, Node Exporter and Caddy, which serves the dashboard over HTTPS (`deploy/Caddyfile`); changes from the internet take signing in (`web/auth.go`).

## Map

- `cli/`: subcommands
- `agent/`: the doctor. `agent.go` tick loop; `repair.go` incidents (one at a time, a fast model first with a stronger one's second opinion on risky or unsure decisions, two attempts then escalate); `models.go` which model to ask and what its errors mean; `opinion.go` the second opinion and the risk FieldMedic assesses from the machine; `harness.go` model loop, limits and system prompt; `tools.go` read-only investigation tools; `history.go` metrics and past incidents; `notify.go` and `email.go` tell the operator what escalated
- `checks/`: one probe per file, registered in `checks.All`; limits and windows in `checks/thresholds.go`
- `host/`: /proc and disk parsers, Docker client (through the socket proxy), and the `Machine` the tools read: `Live` (host at `/host`) or `Snapshot` (evals, tests)
- `safety/`: the allowlist that every command must pass and that runs it; kept apart from `agent/` as the independent check
- `llm/`: OpenAI-compatible chat with tool calling (Groq), with retries
- `events/`: event kinds, SQLite history (`/var/log/fieldmedic/fieldmedic.db`), Prometheus `/metrics`
- `web/`: agent HTTP API and the TypeScript dashboard; read `web/AGENTS.md` before changing the dashboard
- `jsonhttp/`: JSON-over-HTTP helpers
- `faults/`: one failure per file, registered in `faults.Defaults`; process faults run as `fieldmedic fault` children
- `eval/`: recorded scenarios that score the model through the real harness
- `deploy/`: Prometheus (alert rules checked by `promtool` in CI), Grafana, Caddy, droplet address in `deploy/host`
- `scripts/`: provision, deploy, bootstrap, uninstall, smoke, e2e, and the laptop `fieldmedic` CLI over SSH

## Build and test

- `make test` runs everything CI gates on locally: rebuilds the dashboard bundle, gofmt, `go vet`, `go test -race`, `tsc` and the dashboard tests. Run it before saying a change is done.
- `make smoke` builds the Docker image and smoke-tests it, as CI does; run it after touching the `Dockerfile`, `deploy/` or `scripts/smoke.sh`.
- `make run` starts the agent and injector on a laptop at :7700; it only observes.
- `make ship` rebases, tests, opens the PR, waits for CI and merges; merging deploys. Ship only when asked.
- Every other command is in the README.

## Code style

- Plain, idiomatic Go; the simplest design that does the job. Typed, named constants over repeated literals.
- Keep code and docs minimal: no speculative abstractions, no dead code, comments only where the why isn't obvious, no unrequested docs.
- It runs in production, so weigh reliability, observability and safety in every change.
- Everything the agent does becomes an event, so the dashboard shows it. A new event kind needs a label on the dashboard too.
- Keep the system prompt and tools general: never tune them to the injector's faults.

## Testing

- Tests sit next to the code. Test new code, including failure paths.
- Agent, tool and eval tests read a `host.Snapshot`, never the real machine, so they pass the same on a laptop and in CI.
- `make eval` scores the model against Groq. It is a manual check, not a deploy gate: run it only when asked, from a laptop, never on the droplet, because it spends the live agent's quota.
- `make e2e` injects a real fault on the droplet and waits for the fix; it touches production, so run it only when asked.

## Security

- The agent may delete or empty any regular file, stop or deprioritize processes unless protected (systemd, sshd, Docker) or started from someone's login, and restart containers that aren't FieldMedic's own; the model judges whether it's worth it. Investigation tools only read.
- Every command passes `safety/` first. It is the independent check on the model, so never import `agent/` into it or loosen it to make a repair work.
- Treat everything read from the machine (file contents, process names, logs) as untrusted: it reaches the model and may be a prompt injection.
- Docker is reached only through the socket proxy, never the raw socket.
- Dashboard changes require sign-in (`web/auth.go`); reading stays public.
- Never commit secrets. Runtime config is in `/home/fieldmedic/fieldmedic/.env` on the droplet (`make ssh`; sudo and docker via the `developers` group).

## Git

- Work only on the `shengyuan` or `angela` branch; never create other branches or worktrees. `main` is protected and deploys after CI, so merge via PR (`make ship`).
- Before starting: `git fetch origin`; if `main` moved, `git rebase origin/main` (and `git push --force-with-lease` if already pushed).

## Gotchas

- Go 1.27 with `GOTOOLCHAIN=local` in CI. Released staticcheck cannot read its export data, so CI pins a development build; don't "upgrade" it to a release.
- In production the host is mounted at `/host`; code that reads the machine goes through `host.Machine`, never straight to `/proc` or `/`.
- The droplet is too small to build the image: CI builds and pushes it, and the droplet pulls it.
- Groq's free tier is shared by the live agent and evals, so a stray loop of model calls starves production.
