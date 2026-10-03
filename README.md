# FieldMedic

On-box LLM doctor for Linux machines. CS 329M project by Shengyuan Lu and Angela Hu.

## Develop

Work on your own branch and open a PR into `main`.

```bash
go vet ./... && go test ./...
go run . --once
```

## Deploy

Every merge to `main` that passes CI is deployed to the droplet (`157.230.175.5`). The deploy
fails unless the new container reports healthy with the new version. To roll back, run the
**Deploy** workflow manually with an older commit SHA.

- Dashboard: `ssh -L 8080:localhost:8080 lus20@157.230.175.5`, then open http://localhost:8080
- Runtime config (`/home/fieldmedic/fieldmedic/.env` on the droplet): `ANTHROPIC_API_KEY`,
  `FIELDMEDIC_HEARTBEAT_URL` (off-box monitor, e.g. healthchecks.io), `FIELDMEDIC_INTERVAL_SECONDS`
- New droplet: `ssh root@HOST 'bash -s' < scripts/bootstrap.sh`
