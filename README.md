# FieldMedic

On-box LLM doctor for Linux machines. CS 329M project by Shengyuan Lu and Angela Hu.

## Develop

```bash
cd fieldmedic
go vet ./... && go test ./...
go run ./cmd/fieldmedic --once
```

## Deploy

Every push to `main` that passes CI is deployed to the droplet (`157.230.175.5`) by
`.github/workflows/deploy.yml`, which runs `scripts/deploy.sh` as the `fieldmedic` user.
API keys go in `/home/fieldmedic/fieldmedic/.env` on the droplet.
