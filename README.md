# FieldMedic

On-box LLM agent that diagnoses and repairs Linux machines. CS 329M, Shengyuan Lu and Angela Hu.

```bash
make test               # vet + unit tests
make ship               # rebase on main, PR, merge when CI passes, auto-deploy
make e2e FAULT=cpu      # live check: inject a fault (disk by default), expect a repair
make dashboard          # open the dashboard (inject faults from there) and Grafana
make install            # add the `fieldmedic` command to this machine
fieldmedic status       # agent health and faults
fieldmedic inject disk  # or cpu, memory; `fieldmedic recover disk` to undo
fieldmedic events       # recent activity
make rollback SHA=abc1234
```

Config lives in `/home/fieldmedic/fieldmedic/.env` on the droplet (`GROQ_API_KEY` turns on repairs, `FIELDMEDIC_MODEL` defaults to `openai/gpt-oss-20b`, `FIELDMEDIC_HEARTBEAT_URL`, `FIELDMEDIC_INTERVAL_SECONDS`). The audit log is `/var/log/fieldmedic/events.jsonl`. Remove everything but the audit log with `ssh root@HOST 'bash -s' < scripts/uninstall.sh`. See `AGENTS.md` for layout and rules.
