# FieldMedic

On-box LLM agent that diagnoses and repairs Linux machines. CS 329M, Shengyuan Lu and Angela Hu.

```bash
go test ./...
go run . --once
```

- `checks/`: one file per probe; add a check by implementing `checks.Check` and listing it in `checks.All`
- `agent/`: the tick loop
- `events/`: the activity feed shown on the dashboard
- `web/`: `/healthz` and the dashboard

## Deploy

Merges to `main` deploy to the droplet once CI passes. To roll back, run the Deploy workflow with an older SHA.

- Dashboard: `ssh -L 8080:localhost:8080 lus20@157.230.175.5`, then open http://localhost:8080
- Config: `/home/fieldmedic/fieldmedic/.env` (`ANTHROPIC_API_KEY`, `FIELDMEDIC_HEARTBEAT_URL`, `FIELDMEDIC_INTERVAL_SECONDS`)
- New droplet: `ssh root@HOST 'bash -s' < scripts/bootstrap.sh`
