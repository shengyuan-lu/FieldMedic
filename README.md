# FieldMedic

On-box LLM agent that diagnoses and repairs Linux machines. CS 329M, Shengyuan Lu and Angela Hu.

```bash
make test               # vet + unit tests
make ship               # rebase on main, PR, merge when CI passes, auto-deploy
make e2e FAULT=cpu      # live check: inject a fault (disk by default), expect a repair
make eval               # score the model on recorded incidents (needs GROQ_API_KEY)
make dashboard          # open the dashboard (inject faults from there)
make install            # add the `fieldmedic` command to this machine
fieldmedic status       # agent health and faults
fieldmedic inject disk  # or cpu, memory; `fieldmedic recover disk` to undo
fieldmedic events       # recent activity
fieldmedic ack 7        # acknowledge an escalated incident; `fieldmedic retry 7` to try again
make rollback SHA=abc1234
```

Config lives in `/home/fieldmedic/fieldmedic/.env` on the droplet:

- `GROQ_API_KEY` turns on repairs; `FIELDMEDIC_MODEL` defaults to `openai/gpt-oss-20b`, `FIELDMEDIC_REASONING_EFFORT` (`low`, `medium`, `high`) to `low`
- `FIELDMEDIC_ALERT_WEBHOOK` (Slack, Discord or any URL) is told about escalations; `FIELDMEDIC_DASHBOARD_URL` is linked from those messages
- `FIELDMEDIC_HEARTBEAT_URL`, `FIELDMEDIC_INTERVAL_SECONDS`

History is in `/var/log/fieldmedic/fieldmedic.db` (SQLite, 90 days). Remove everything but the history with `ssh root@HOST 'bash -s' < scripts/uninstall.sh`. See `AGENTS.md` for layout and rules.
