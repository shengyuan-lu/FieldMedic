# FieldMedic

An LLM agent that lives on a Linux server, notices when something breaks, and fixes it. CS 329M, Shengyuan Lu and Angela Hu.

Live dashboard: https://157-230-175-5.sslip.io (anyone can watch; sign in to make changes).

## How it works

- **Detect.** Checks run every second. A check that stays over its limit opens an incident.
- **Repair.** A model on Groq investigates with read-only tools, then runs one command or asks a person. A fix counts once the check stays under its limit for 15s; two failed attempts go to a person.
- **Stay safe.** A safety check, separate from the model, allows only `rm`, `truncate`, `kill`, `renice`, `ionice` and `docker restart`, and never touches systemd, sshd, Docker or FieldMedic itself.
- **Show everything.** Every step is an event on the dashboard, in Prometheus and in SQLite. Each incident is drawn as a repair tree:

![Repair tree of a CPU incident: two commands blocked by the safety check, a kill that didn't help, then kill -9 fixed it](docs/repair-tree.png)

Code layout and rules are in `AGENTS.md`.

## Commands

`<fault>` is `cpu`, `memory`, `oom`, `disk`, `clutter`, `unhealthy`, `injection` or `respawn`. `<incident>` is an incident number.

| When | Command | What it does |
|---|---|---|
| Coding | `make test` | Go and dashboard tests, gofmt, vet |
| | `make run` | Agent and injector on your laptop at :7700; observes only |
| | `make smoke` | Builds the Docker image and tests it, as CI does |
| | `make eval [RUNS=<n>]` | Scores the model on recorded scenarios (default 3 runs); spends Groq quota |
| Shipping | `make ship` | Rebase, test, PR, wait for CI, merge; merging deploys |
| | `make deploy` | Redeploys `main` |
| | `make rollback SHA=<sha>` | Deploys an older commit |
| | `make provision IP=<ip>` | Sets up a new droplet (needs `GROQ_API_KEY`) |
| Droplet | `make e2e [FAULT=<fault>]` | Injects a fault (default `disk`); passes if it's fixed within 120s |
| | `make dashboard` | Dashboard at :7700 and Prometheus at :9090 over SSH |
| | `make logs` / `make ssh` | Agent logs / a shell on the droplet |
| | `make install` | Adds the `fieldmedic` command below to your laptop |

| Command | What it does |
|---|---|
| `fieldmedic status` | Health, version and running faults |
| `fieldmedic events [-n <count>] [-all]` | Recent decisions (default 20); `-all` adds readings |
| `fieldmedic faults` | Faults and whether each is running |
| `fieldmedic inject <fault>...` | Starts faults |
| `fieldmedic recover <fault>...` | Stops faults and cleans up |
| `fieldmedic ack <incident>` | Marks an escalated incident as handled |
| `fieldmedic retry <incident>` | Lets the agent try an escalated incident again |

Without installing, use `make status`, `make inject F=<fault>` and so on. Droplet commands target `deploy/host`, or `FIELDMEDIC_HOST=<user>@<ip>`.

## Configuration

In `/home/fieldmedic/fieldmedic/.env` on the droplet:

| Variable | Effect |
|---|---|
| `GROQ_API_KEY` | Turns on repairs; without it the agent only watches |
| `FIELDMEDIC_MODELS` | Models in fallback order (default `openai/gpt-oss-120b,openai/gpt-oss-20b,qwen/qwen3.8-27b`) |
| `FIELDMEDIC_FAST_MODEL` | Investigates first; a stronger model reviews risky or unsure decisions (default `openai/gpt-oss-20b`; `none` turns it off) |
| `FIELDMEDIC_ROUTING` | `risk` routes on each command's risk as FieldMedic assesses it from the machine, instead of the model's own rating (off by default) |
| `FIELDMEDIC_REASONING_EFFORT` | `low` (default), `medium` or `high` |
| `FIELDMEDIC_DASHBOARD_USERS` | Who may make changes, as `<name>:<password>,…`; sessions last 30 days |
| `FIELDMEDIC_RESEND_KEY`, `FIELDMEDIC_EMAIL_TO` | Emails escalations through Resend; `FIELDMEDIC_EMAIL_FROM` defaults to `onboarding@resend.dev`, which only reaches the Resend account's own address |
| `FIELDMEDIC_ALERT_WEBHOOK` | Slack, Discord or any URL, told about escalations |
| `FIELDMEDIC_DASHBOARD_URL` | Linked from escalation messages |
| `FIELDMEDIC_HEARTBEAT_URL` | Pinged every minute while healthy |
| `FIELDMEDIC_INTERVAL_SECONDS` | Seconds between checks (default 1) |

History is kept 90 days in `/var/log/fieldmedic/fieldmedic.db`. To uninstall but keep it: `ssh root@<ip> 'bash -s' < scripts/uninstall.sh`.
