# FieldMedic

On-box LLM agent that diagnoses and repairs Linux machines. CS 329M, Shengyuan Lu and Angela Hu.

## How it works

- **Observe → investigate → repair → verify.** Checks run every second. A check that stays over its limit opens an incident: the model (on Groq) investigates with read-only tools, then proposes one command or escalates. A fix counts once the check stays under for 15s; two failed attempts escalate to an operator.
- **Safety is separate from the model.** Every command passes an allowlist first (`rm`, `truncate`, `kill`, `renice`, `ionice`, `docker restart`). Init, systemd, sshd, Docker and FieldMedic itself are off limits.
- **One binary, a few containers.** `fieldmedic agent` (the doctor) and `fieldmedic injector` (makes the machine sick) run on a DigitalOcean droplet beside a Docker socket proxy, Prometheus, Grafana, Node Exporter and Caddy, which serves the dashboard over HTTPS: anyone may look, and changing anything takes signing in. Every decision is an event: on the dashboard, in metrics, in SQLite.
- **Every incident is a repair tree.** The dashboard draws each incident as the loop it ran: read-only probes, each command the model generated, the safety check's verdict on it (a rejection goes back to the model with the reason), then the run and the check that followed. Each command in the timeline lists the rules it passed or broke.

![Repair tree of a CPU incident: two commands rejected by the safety check, a kill that didn't help, then kill -9 fixed it](docs/repair-tree.png)

See `AGENTS.md` for the code layout and rules.

## Commands

`<fault>` is `cpu`, `memory`, `oom`, `disk`, `clutter` or `unhealthy`; `inject` and `recover` take several at once. `<incident>` is an incident number from `fieldmedic events` or the dashboard.

| When | Command | What it does |
|---|---|---|
| Coding | `make test` | gofmt, vet, Go tests with the race detector, dashboard JS tests |
| | `make run` | Agent + injector on your laptop (dashboard at :7700); observes only, never repairs |
| | `make smoke` | Builds the Docker image and drives it through the CLI, as CI does |
| | `make eval [RUNS=<n>]` | Scores the model on recorded scenarios (default 3 runs each); spends Groq quota |
| Shipping | `make ship` | Rebase, test, push, PR, wait for CI, merge; merging deploys |
| | `make deploy` | Redeploys the current `main` |
| | `make rollback SHA=<sha>` | Deploys an older commit |
| | `make provision IP=<ip>` | Sets up a brand-new droplet (needs `GROQ_API_KEY`) |
| Droplet | https://157-230-175-5.sslip.io | Dashboard, open to view; the first change asks you to sign in as one of `FIELDMEDIC_DASHBOARD_USERS` (`name:password,…` in the droplet's `.env`) and keeps you signed in for 30 days |
| | `make dashboard` | Dashboard via SSH tunnel at :7700, Prometheus at :9090 |
| | `make e2e [FAULT=<fault>]` | Injects a fault (default `disk`); passes if FieldMedic verifies a fix within 120s |
| | `make logs` / `make ssh` | Follow the agent's logs / open a shell on the droplet |
| | `make install` | Adds the `fieldmedic` command to your laptop |

| Command | What it does |
|---|---|
| `fieldmedic status` | Agent health, version, and which faults are on |
| `fieldmedic events [-n <count>] [-all]` | Recent decisions (default 20); `-all` adds every reading |
| `fieldmedic faults` | Lists faults and whether each is on |
| `fieldmedic inject <fault>...` | Starts faults |
| `fieldmedic recover <fault>...` | Stops faults and cleans up |
| `fieldmedic ack <incident>` | Marks an escalated incident as handled by someone |
| `fieldmedic retry <incident>` | Gives an escalated incident another round of repair attempts |

Each `fieldmedic` command also works without installing, as `make status`, `make inject F=<fault>` and so on. Droplet commands use `deploy/host`; set `FIELDMEDIC_HOST=user@ip` to target another machine.

## Configuration

In `/home/fieldmedic/fieldmedic/.env` on the droplet:

| Variable | Effect |
|---|---|
| `GROQ_API_KEY` | Turns on repairs; without it the agent only observes |
| `FIELDMEDIC_MODELS` | Models, comma-separated in order of preference (default `openai/gpt-oss-120b,openai/gpt-oss-20b,qwen/qwen3.8-27b`) |
| `FIELDMEDIC_FAST_MODEL` | Investigates first; unless it proposes a confident, low-risk repair, the first available of the models gives a second opinion (default `openai/gpt-oss-20b`; `none` turns this off) |
| `FIELDMEDIC_REASONING_EFFORT` | `low` (default), `medium` or `high` |
| `FIELDMEDIC_ALERT_WEBHOOK` | Slack, Discord or any URL, told about escalations |
| `FIELDMEDIC_RESEND_KEY`, `FIELDMEDIC_EMAIL_TO` | Email escalations through Resend (outbound SMTP is blocked on the droplet); `FIELDMEDIC_EMAIL_FROM` defaults to `onboarding@resend.dev`, which only delivers to the Resend account's own address |
| `FIELDMEDIC_DASHBOARD_URL` | Linked from escalation messages |
| `FIELDMEDIC_HEARTBEAT_URL` | Pinged every minute while healthy |
| `FIELDMEDIC_INTERVAL_SECONDS` | Seconds between checks (default 1) |

History lives in `/var/log/fieldmedic/fieldmedic.db` (SQLite, 90 days). Uninstall but keep it: `ssh root@<ip> 'bash -s' < scripts/uninstall.sh`.
