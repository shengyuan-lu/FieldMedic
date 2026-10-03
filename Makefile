HOST := lus20@157.230.175.5
FM := ssh $(HOST) docker exec fieldmedic /fieldmedic

.PHONY: test run smoke ship deploy rollback logs dashboard ssh status events faults inject recover

test:
	gofmt -l . | (! grep .) && go vet ./... && go test -race ./...

# Local agent + injector; dashboard at http://localhost:8080.
run:
	go run . injector & FIELDMEDIC_INTERVAL_SECONDS=2 go run . agent; kill %1

smoke:
	docker build -t fieldmedic:dev . && scripts/smoke.sh fieldmedic:dev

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

# Droplet CLI: make status | events | faults | inject F=disk | recover F=disk
status events faults:
	$(FM) $@

inject recover:
	$(FM) $@ $(F)
