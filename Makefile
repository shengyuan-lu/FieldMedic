HOST := $(or $(FIELDMEDIC_HOST),lus20@$(shell cat deploy/host))

.PHONY: test run smoke e2e eval ship provision deploy rollback install logs dashboard ssh status events faults inject recover

test:
	gofmt -l . | (! grep .) && go vet ./... && go test -race ./...
	node --test web/*.test.js

# Local agent + injector; dashboard at http://localhost:7700.
run:
	go run . injector & go run . agent; kill %1

smoke:
	docker build -t fieldmedic:dev . && scripts/smoke.sh fieldmedic:dev

# Live repair on the droplet: inject a fault (default disk), expect a verified fix.
e2e:
	scripts/e2e.sh $(FAULT)

# Score the model on recorded incidents (needs GROQ_API_KEY): make eval [RUNS=3] [FAST=openai/gpt-oss-20b]
eval:
	go run . eval -runs $(or $(RUNS),3) $(if $(FAST),-fast $(FAST))

# Rebase onto main, push the current branch, open a PR into main, merge once CI passes (which deploys).
ship:
	git fetch origin
	git rebase origin/main
	$(MAKE) test
	git push --force-with-lease -u origin HEAD
	[ -n "$$(gh pr list --head $$(git branch --show-current) --json number --jq '.[]')" ] || gh pr create --base main --fill
	sleep 10; gh pr checks --watch --interval 10
	gh pr merge --merge
	git pull --ff-only origin main

# Set up a fresh droplet and make it the deploy target (needs GROQ_API_KEY): make provision IP=…
provision:
	scripts/provision.sh $(IP)

deploy:
	gh workflow run Deploy

rollback:
	gh workflow run Deploy -f ref=$(SHA)

logs:
	ssh $(HOST) docker logs -f --tail 50 fieldmedic

# Install the `fieldmedic` command on this machine; it runs the CLI on the droplet over SSH.
install:
	mkdir -p ~/.local/bin && ln -sf "$(CURDIR)/scripts/fieldmedic" ~/.local/bin/fieldmedic

# Tunnel to the droplet: FieldMedic dashboard on :7700, Prometheus on :9090.
dashboard:
	(sleep 1; open http://localhost:7700) & \
	  ssh -N -L 7700:localhost:7700 -L 9090:localhost:9090 $(HOST)

ssh:
	ssh $(HOST)

# Droplet CLI without installing: make status | events | faults | inject F=disk | recover F=disk
status events faults:
	scripts/fieldmedic $@

inject recover:
	scripts/fieldmedic $@ $(F)
