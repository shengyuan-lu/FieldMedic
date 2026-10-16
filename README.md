# FieldMedic

An LLM agent that lives on a Linux server and fixes what breaks.

Dashboard: https://157-230-175-5.sslip.io

## How it works

- **Detect.** Checks run every second. A check over its limit opens an incident.
- **Repair.** A model investigates, then runs one command. Two failures go to a person.
- **Stay safe.** A separate safety check allows only a few commands.
- **Show everything.** Every step shows on the dashboard.

![Repair tree of a CPU incident: two commands blocked by the safety check, a kill that didn't help, then kill -9 fixed it](docs/repair-tree.png)

## Commands

`<fault>` is `cpu`, `memory`, `oom`, `disk`, `clutter`, `unhealthy`, `injection` or `respawn`.

| When | Command | What it does |
|---|---|---|
| Coding | `make test` | All tests and linters |
| | `make run` | Runs on your laptop at :7700, observe only |
| | `make smoke` | Builds and tests the Docker image |
| | `make eval [RUNS=<n>]` | Scores the model, spends Groq quota |
| Shipping | `make ship` | Tests, opens a PR, merges after CI |
| | `make deploy` | Redeploys `main` |
| | `make rollback SHA=<sha>` | Deploys an older commit |
| | `make provision IP=<ip>` | Sets up a new droplet |
| Droplet | `make e2e [FAULT=<fault>]` | Injects a fault, passes if fixed in 120s |
| | `make dashboard` | Dashboard and Prometheus over SSH |
| | `make logs` | Agent logs |
| | `make ssh` | A shell on the droplet |
| | `ssh root@<ip> 'bash -s' < scripts/uninstall.sh` | Uninstalls, keeps history |
| | `make install` | Installs the `fieldmedic` command |

| Command | What it does |
|---|---|
| `fieldmedic status` | Health, version, running faults |
| `fieldmedic events [-n <count>] [-all]` | Recent decisions, `-all` adds readings |
| `fieldmedic faults` | Faults and which are running |
| `fieldmedic inject <fault>...` | Starts faults |
| `fieldmedic recover <fault>...` | Stops faults and cleans up |
| `fieldmedic ack <incident>` | Marks an escalation handled |
| `fieldmedic retry <incident>` | Retries an escalation |

## Configuration

Set in `/home/fieldmedic/fieldmedic/.env` on the droplet.

| Variable | Effect |
|---|---|
| `GROQ_API_KEY` | Turns on repairs |
| `FIELDMEDIC_MODELS` | Models, in fallback order |
| `FIELDMEDIC_FAST_MODEL` | Model that answers first, `none` turns it off |
| `FIELDMEDIC_ROUTING` | `risk` lets FieldMedic judge risk, not the model |
| `FIELDMEDIC_REASONING_EFFORT` | `low`, `medium` or `high` |
| `FIELDMEDIC_DASHBOARD_USERS` | Who may make changes, as `<name>:<password>,…` |
| `FIELDMEDIC_RESEND_KEY` | Emails escalations via Resend |
| `FIELDMEDIC_EMAIL_TO` | Escalation email recipient |
| `FIELDMEDIC_EMAIL_FROM` | Escalation email sender |
| `FIELDMEDIC_ALERT_WEBHOOK` | URL told of escalations |
| `FIELDMEDIC_DASHBOARD_URL` | Linked from escalations |
| `FIELDMEDIC_HEARTBEAT_URL` | Pinged every minute while healthy |
| `FIELDMEDIC_INTERVAL_SECONDS` | Seconds between checks |
