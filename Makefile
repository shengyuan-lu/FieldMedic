HOST := lus20@157.230.175.5
SANDBOX := /var/lib/fieldmedic/sandbox
GB ?= 30

.PHONY: test run ship deploy rollback logs dashboard ssh fill-disk clear-disk

test:
	gofmt -l . | (! grep .) && go vet ./... && go test -race ./...

run:
	FIELDMEDIC_INTERVAL_SECONDS=2 go run .

# Push the current branch, open a PR into main, merge once CI passes (which deploys).
ship: test
	git push -u origin HEAD
	[ -n "$$(gh pr list --head $$(git branch --show-current) --json number --jq '.[]')" ] || gh pr create --base main --fill
	sleep 10; gh pr checks --watch --interval 10
	gh pr merge --merge
	git pull --ff-only origin main

deploy:
	gh workflow run Deploy

rollback:
	gh workflow run Deploy -f ref=$(SHA)

logs:
	ssh $(HOST) docker logs -f --tail 50 fieldmedic

dashboard:
	(sleep 1; open http://localhost:8080) & ssh -N -L 8080:localhost:8080 $(HOST)

ssh:
	ssh $(HOST)

# Demo: push disk usage up with a large file in the sandbox, then remove it.
fill-disk:
	ssh $(HOST) 'sudo mkdir -p $(SANDBOX) && sudo fallocate -l $(GB)G $(SANDBOX)/big.log && df -h /'

clear-disk:
	ssh $(HOST) 'sudo rm -f $(SANDBOX)/*.log && df -h /'
