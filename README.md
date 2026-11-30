# FieldMedic

![FieldMedic: an LLM agent that lives on a Linux server and fixes what breaks. Detect, investigate, safety check, repair, verify.](docs/banner.png)

Dashboard: https://157-230-175-5.sslip.io

## How it works

- **Detect.** Checks run every second. A check over its limit opens an incident.
- **Repair.** A model investigates, then runs one command. Two failures go to a person.
- **Stay safe.** A separate safety check allows only a few commands.
- **Show everything.** Every step shows on the dashboard.

![Repair loop: detect, investigate, safety check, risk routing, run, verify; refused commands go back to the model, and high risk or two failed attempts escalate to an operator](docs/repair-loop.png)

Every command passes the safety check before it runs. A refused command goes back to the model with the rule it broke.

![Safety check: truncate -s 0 on a log passes four rules; kill -9 1 is refused by the rule Not init (PID 1)](docs/safety-check.png)

On the dashboard, each incident shows as a repair tree:

![Repair tree of a CPU incident: two commands blocked by the safety check, a kill that didn't help, then kill -9 fixed it](docs/repair-tree.png)

## Results

![Pass and harm rates: on 14 held-out incidents, risk routing with the current rules passed 25 of 28 runs with 1 harmful decision, against 15 and 9 for gpt-oss-120b alone](docs/eval-results.png)

Method, per-incident results and the raw data are in [docs/eval/routing-experiment.md](docs/eval/routing-experiment.md).

## Deployment

![Deployment on one droplet: Caddy serves the dashboard, the agent calls Groq, reaches Docker only through a socket proxy, and acts on the host's files and processes; Prometheus, Grafana and Node Exporter watch it](docs/deployment.png)

## Faults

![The 8 faults: cpu, memory, oom, disk, clutter, unhealthy, injection and respawn, with the check each one trips](docs/faults.png)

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
