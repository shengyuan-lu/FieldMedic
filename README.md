# FieldMedic

On-box LLM agent that diagnoses and repairs Linux machines. CS 329M, Shengyuan Lu and Angela Hu.

## How it works

**Observe, investigate, repair, verify.** Every second the agent runs its checks: CPU, memory, disk, load, swap, inodes, OOM kills and containers. When one stays over its limit long enough, an incident opens. The model (on Groq) investigates with read-only tools such as processes, files, logs and disk activity. It then either proposes one command or escalates. A fix counts as verified once the check stays under its limit for 15 seconds. After two failed attempts, FieldMedic escalates to an operator.

**Safety is separate from the model.** Every proposed command passes an allowlist before it runs: `rm` or `truncate` a file, `kill`, `renice` or `ionice` a process, or `docker restart` a container. Init, systemd, sshd, Docker and FieldMedic itself are off limits. The model judges whether an action is worth taking; the safety check decides what it is allowed to do.

**One binary, a few containers.** `fieldmedic agent` is the doctor. `fieldmedic injector` makes the machine sick for demos and tests. Both run in locked-down containers on a DigitalOcean droplet, next to a Docker socket proxy, Prometheus, Grafana and Node Exporter. Every decision becomes an event: it shows on the dashboard, goes to Prometheus metrics and is stored in SQLite. `AGENTS.md` has the code layout and rules.

## Commands

Placeholders:

- `<fault>` is one of `cpu` (spins every core), `memory` (holds memory until the host is at 90%) or `disk` (fills the disk to 90%)
- `<incident>` is an incident number, as shown by `fieldmedic events` or the dashboard
- `<sha>` is a commit on `main`
- `<ip>` is a droplet's IP address

Commands that reach the droplet use `deploy/host`. Set `FIELDMEDIC_HOST=user@ip` to point them at another machine.

### Develop

`make test`
Checks formatting (gofmt), runs `go vet` and the Go tests with the race detector, then runs the dashboard's JavaScript tests under node. CI runs the same.

`make run`
Runs the agent and the fault injector on your laptop. The dashboard is at http://localhost:8080. The agent only observes here: it repairs only on a host whose filesystem is mounted for it.

`make smoke`
Builds the Docker image and starts the agent and injector from it, then drives them through the CLI. CI runs this on every PR.

`make eval [RUNS=<n>]`
Scores the model on the recorded incidents in `eval/scenarios.json` through the real harness, against snapshots, never the live machine. `RUNS` is how many times each scenario runs (default 3). Needs `GROQ_API_KEY` and spends the same Groq quota as the live agent, so run it from your laptop and only when you mean to. For more options, run it directly:

`go run . eval [-runs <n>] [-scenario <text>] [-model <model>] [-effort low|medium|high]`
`-scenario` runs only scenarios whose name contains `<text>`; `-model` and `-effort` try a different model or reasoning effort.

### Ship and deploy

`make ship`
Rebases your branch on `main`, runs `make test`, pushes, opens a PR (or reuses the open one), waits for CI and merges. Merging to `main` deploys to the droplet automatically.

`make deploy`
Redeploys the current `main` without a new commit.

`make rollback SHA=<sha>`
Deploys an older commit. The next merge to `main` deploys forward again.

`make provision IP=<ip>`
Sets up a fresh CentOS Stream 10 droplet and makes it the deploy target: installs everything, adds the repo deploy key and GitHub secrets, writes the runtime config and deploys. Safe to run again. Needs `GROQ_API_KEY`, root SSH to the droplet, and `gh` logged in as a repo admin. `FIELDMEDIC_ALERT_WEBHOOK` and `FIELDMEDIC_HEARTBEAT_URL` are passed on if you set them.

### Operate the droplet

`make dashboard`
Opens the dashboard in your browser through an SSH tunnel: FieldMedic on http://localhost:8080, Prometheus on http://localhost:9090. You can inject and clear faults from there. Stop the tunnel with Ctrl-C.

`make e2e [FAULT=<fault>]`
Live repair check: injects the fault (default `disk`) and waits up to 120 seconds. It passes when FieldMedic verifies a fix, and fails if it escalates or nothing happens. Costs one or two model calls. Run it before a demo.

`make logs`
Follows the agent container's logs on the droplet. Stop with Ctrl-C.

`make ssh`
Opens a shell on the droplet.

`make install`
Adds a `fieldmedic` command to your laptop that runs the CLI on the droplet over SSH. Every `fieldmedic` command below also works without installing, as `make status`, `make inject F=<fault>` and so on.

### The `fieldmedic` command

`fieldmedic status`
Agent health, version, model, and which faults are active.

`fieldmedic events [-n <count>] [-all]`
Recent decisions, newest last. `-n` sets how many (default 20). `-all` adds every check reading, several per second.

`fieldmedic faults`
Lists the faults the injector knows and whether each is active.

`fieldmedic inject <fault>`
Starts a fault, to make the machine sick on purpose.

`fieldmedic recover <fault>`
Stops a fault and cleans up after it.

`fieldmedic ack <incident>`
Acknowledges an escalated incident, so the dashboard shows that someone is on it.

`fieldmedic retry <incident>`
Gives an escalated incident a fresh round of repair attempts. The earlier attempts stay in the model's briefing.

## Configuration

Runtime config lives in `/home/fieldmedic/fieldmedic/.env` on the droplet:

- `GROQ_API_KEY`: turns on repairs; without it the agent only observes
- `FIELDMEDIC_MODEL`: the model (default `openai/gpt-oss-20b`)
- `FIELDMEDIC_REASONING_EFFORT`: `low` (default), `medium` or `high`
- `FIELDMEDIC_ALERT_WEBHOOK`: Slack, Discord or any URL, told about escalations
- `FIELDMEDIC_DASHBOARD_URL`: linked from those messages
- `FIELDMEDIC_HEARTBEAT_URL`: pinged every minute while the agent is healthy, so an outside monitor notices if it stops
- `FIELDMEDIC_INTERVAL_SECONDS`: seconds between checks (default 1)

History of decisions and incidents is in `/var/log/fieldmedic/fieldmedic.db` (SQLite, kept 90 days). To remove FieldMedic from a droplet but keep that history:

`ssh root@<ip> 'bash -s' < scripts/uninstall.sh`
