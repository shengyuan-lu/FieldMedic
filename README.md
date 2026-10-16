# FieldMedic

An LLM agent that lives on a Linux server and fixes what breaks. CS 329M, Shengyuan Lu and Angela Hu.

Dashboard: https://157-230-175-5.sslip.io (sign in to make changes)

## How it works

- **Detect.** Checks run every second; one that stays over its limit opens an incident.
- **Repair.** A Groq model investigates with read-only tools, then runs one command. It's fixed once the check stays under its limit for 15s; two failures go to a person.
- **Stay safe.** A separate safety check allows only `rm`, `truncate`, `kill`, `renice`, `ionice` and `docker restart`, never against systemd, sshd, Docker or FieldMedic.
- **Show everything.** Every step is an event on the dashboard, in Prometheus and in SQLite (kept 90 days):

![Repair tree of a CPU incident: two commands blocked by the safety check, a kill that didn't help, then kill -9 fixed it](docs/repair-tree.png)

Code layout and rules: `AGENTS.md`.

## Commands

`<fault>` is `cpu`, `memory`, `oom`, `disk`, `clutter`, `unhealthy`, `injection` or `respawn`.

| When | Command | What it does |
|---|---|---|
| Coding | `make test` | All tests and linters |
| | `make run` | Runs on your laptop at :7700; observes only |
| | `make smoke` | Builds and tests the Docker image |
| | `make eval [RUNS=<n>]` | Scores the model (default 3 runs); spends Groq quota |
| Shipping | `make ship` | Tests, opens a PR, merges after CI; merging deploys |
| | `make deploy` | Redeploys `main` |
| | `make rollback SHA=<sha>` | Deploys an older commit |
| | `make provision IP=<ip>` | Sets up a new droplet (needs `GROQ_API_KEY`) |
| Droplet | `make e2e [FAULT=<fault>]` | Injects a fault (default `disk`); passes if fixed in 120s |
| | `make dashboard` | Dashboard at :7700, Prometheus at :9090, over SSH |
| | `make logs` / `make ssh` | Agent logs / a shell |
| | `ssh root@<ip> 'bash -s' < scripts/uninstall.sh` | Uninstalls; keeps history |
| | `make install` | Installs the `fieldmedic` command below |

| Command | What it does |
|---|---|
| `fieldmedic status` | Health, version, running faults |
| `fieldmedic events [-n <count>] [-all]` | Recent decisions (default 20); `-all` adds readings |
| `fieldmedic faults` | Faults and which are running |
| `fieldmedic inject <fault>...` | Starts faults |
| `fieldmedic recover <fault>...` | Stops faults and cleans up |
| `fieldmedic ack <incident>` | Marks an escalation handled |
| `fieldmedic retry <incident>` | Retries an escalation |

Without installing: `make status`, `make inject F=<fault>` and so on. Droplet commands go to `deploy/host`, or `FIELDMEDIC_HOST=<user>@<ip>`.

## Configuration

In `/home/fieldmedic/fieldmedic/.env` on the droplet:

| Variable | Effect | Default |
|---|---|---|
| `GROQ_API_KEY` | Turns on repairs; without it, watch only | |
| `FIELDMEDIC_MODELS` | Models, in fallback order | `openai/gpt-oss-120b,openai/gpt-oss-20b,qwen/qwen3.8-27b` |
| `FIELDMEDIC_FAST_MODEL` | Answers first; the stronger model reviews risky calls. `none` skips it | `openai/gpt-oss-20b` |
| `FIELDMEDIC_ROUTING` | `risk`: FieldMedic, not the model, decides what's risky | off |
| `FIELDMEDIC_REASONING_EFFORT` | `low`, `medium` or `high` | `low` |
| `FIELDMEDIC_DASHBOARD_USERS` | Who may make changes: `<name>:<password>,…` | |
| `FIELDMEDIC_RESEND_KEY`, `FIELDMEDIC_EMAIL_TO` | Emails escalations via Resend | |
| `FIELDMEDIC_EMAIL_FROM` | Email sender; the default only reaches the Resend account owner | `onboarding@resend.dev` |
| `FIELDMEDIC_ALERT_WEBHOOK` | URL told of escalations (Slack, Discord, …) | |
| `FIELDMEDIC_DASHBOARD_URL` | Linked from escalations | |
| `FIELDMEDIC_HEARTBEAT_URL` | Pinged every minute while healthy | |
| `FIELDMEDIC_INTERVAL_SECONDS` | Seconds between checks | `1` |
