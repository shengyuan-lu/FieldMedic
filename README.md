# FieldMedic

On-box LLM agent that diagnoses and repairs Linux machines. CS 329M, Shengyuan Lu and Angela Hu.

```bash
make test       # vet + tests
make run        # run locally, dashboard at http://localhost:8080
make ship       # PR into main, merge when CI passes, auto-deploy
make dashboard  # tunnel to the droplet's dashboard
make logs       # tail the droplet container
make rollback SHA=abc1234
```

Config lives in `/home/fieldmedic/fieldmedic/.env` on the droplet (`ANTHROPIC_API_KEY`, `FIELDMEDIC_HEARTBEAT_URL`, `FIELDMEDIC_INTERVAL_SECONDS`). See `AGENTS.md` for layout and rules.
