# FieldMedic

On-box LLM agent that diagnoses and repairs Linux machines. CS 329M, Shengyuan Lu and Angela Hu.

```bash
make test            # vet + unit tests
make ship            # PR into main, merge when CI passes, auto-deploy
make dashboard       # open the droplet's dashboard (inject faults from there)
make inject F=disk   # or cpu, memory; `make recover F=disk` to undo
make status          # agent health and active faults
make events          # recent activity
make rollback SHA=abc1234
```

Config lives in `/home/fieldmedic/fieldmedic/.env` on the droplet (`ANTHROPIC_API_KEY`, `FIELDMEDIC_HEARTBEAT_URL`, `FIELDMEDIC_INTERVAL_SECONDS`). See `AGENTS.md` for layout and rules.
