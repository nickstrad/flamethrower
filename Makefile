# Flamethrower — build, test budgets, demos. CODING-APPROACH.md sections 8 and 9.
SHELL := /bin/bash
GO ?= go
BIN ?= bin
SQLC_VERSION := v1.30.0
FLAME_PG_PORT ?= 25432
FLAME_S3_PORT ?= 28333
# Integration settings: set only for test-int and the demos, so `make test` stays offline.
INT_ENV := FLAME_TEST_PG_URL='postgres://flame:flame-dev@127.0.0.1:$(FLAME_PG_PORT)/flame?sslmode=disable' \
  FLAME_TEST_S3_ENDPOINT=http://127.0.0.1:$(FLAME_S3_PORT) FLAME_TEST_S3_ACCESS_KEY=flamed \
  FLAME_TEST_S3_SECRET_KEY=flamed-dev-secret FLAME_TEST_S3_BUCKET=flamethrower-test

LDFLAGS := -s -w
CMDS := flame flamed flame-agent flame-init

.PHONY: all build cross test test-prop test-int test-seeds test-s3-restart test-vm deps-up deps-down vet fmt sqlc \
        images preflight demo-s0 demo-s1 demo-s2 demo-s3 demo-s4 demo-s5 demo-s6 demo-s7 demo-s8 probe-s8 demo-image gate clean

all: build

build:
	@mkdir -p $(BIN)
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN)/ ./cmd/...

# One static linux/amd64 artifact per command (slice 0): flame-linux-amd64, …
# The platform is x86_64 only (PLAN.md D26).
cross:
	@mkdir -p dist
	for c in $(CMDS); do \
	  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -trimpath -ldflags '$(LDFLAGS)' \
	    -o dist/$$c-linux-amd64 ./cmd/$$c || exit 1; \
	done

vet:
	$(GO) vet ./...

fmt:
	gofmt -l -w $$(git ls-files '*.go')

# Fast budget: no services, rapid's default checks.
test:
	$(GO) test ./...

# Property budget: 2,000 rapid checks for pure and model properties.
test-prop:
	$(GO) test ./internal/... -run 'Prop|RoundTrip|Rapid|Property|Model|Arbitrary|Family' -rapid.checks=2000 -timeout 60m

# Integration budget: Postgres and SeaweedFS from compose.yaml (make deps-up first).
# TESTFLAGS adds go test flags (the gate passes -v to see which tests skipped).
test-int:
	$(INT_ENV) FLAME_TEST_INT=1 $(GO) test -count=1 -p 1 -timeout 30m $(TESTFLAGS) ./...

# Seeds that once failed, rerun on the generator that found them (the gate runs this).
# The package comes first: go test hands everything after an unknown flag such as
# -rapid.seed to the test binary.
# The agent property's seed replays one of its groups (its coverage verdict judges only a
# run of all three). 13808450454844790303: the scenario's job waited behind a queue deeper
# than its 90 s deadline. 16375349014140196050: a VM granted while fenced on an action's
# last clock step, which the self-fence oracle once reported at the post-action check
# (a seed replays the draws, not the timing that made it fail in Actions).
test-seeds:
	$(INT_ENV) FLAME_TEST_INT=1 $(GO) test -count=1 -v ./internal/control/ \
	  -run '^TestRebuildAndGCProperty_I10_I14$$' -rapid.seed=9700381385910583831
	$(INT_ENV) FLAME_TEST_INT=1 $(GO) test -count=1 -v ./internal/agentprop/ \
	  -run '^TestAgentAgainstControlPlane$$/^drain$$' -rapid.seed=13808450454844790303 -rapid.nofailfile
	$(INT_ENV) FLAME_TEST_INT=1 $(GO) test -count=1 -v ./internal/agentprop/ \
	  -run '^TestAgentAgainstControlPlane$$/^drain$$' -rapid.seed=16375349014140196050 -rapid.nofailfile

# The acknowledged-write-survives-a-restart contract (slice 2). Restarts the shared
# SeaweedFS container, so it is not part of test-int; the gate runs it.
test-s3-restart:
	$(INT_ENV) FLAME_TEST_INT=1 FLAME_TEST_S3_RESTART=1 $(GO) test -count=1 -v -timeout 5m \
	  -run '^TestS3WriteSurvivesRestart$$' ./internal/objstore/

# VM budget: boots real microVMs through the host-wide slot locks.
test-vm: images
	FLAME_TEST_KVM=1 $(GO) test -count=1 -p 1 -timeout 30m ./internal/vmm/... ./internal/agent/...

deps-up:
	docker compose up -d --wait

deps-down:
	docker compose stop

sqlc:
	$(GO) run github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VERSION) generate -f internal/pgstore/sqlc.yaml

images:
	images/build-images.sh

preflight: build
	$(BIN)/flame preflight

demo-s0: build
	scripts/demo-s0.sh

demo-s1: build images
	scripts/demo-s1.sh

demo-s2: build images
	scripts/demo-s2.sh

demo-s3: build images
	scripts/demo-s3.sh

demo-s4: build images
	scripts/demo-s4.sh

demo-s5: build images
	scripts/demo-s5.sh

demo-s6: build images
	scripts/demo-s6.sh

demo-s7: build images
	scripts/demo-s7.sh

gate:
	agent_work/scripts/gate.sh $${BASE:-main}

clean:
	rm -rf $(BIN) dist

demo-s8: build images
	scripts/demo-s8.sh

# Images a user can make (PLAN.md 13.4, N4): flame image build from a directory, a docker
# export tar and a docker save archive; push, ls, one job per image; hostile archives.
demo-image: build images
	scripts/demo-image.sh

# Slice 8 boundary probes (x86_64; boots VMs, not part of the gate): the admission
# bucket's refill to the token, and the disk reserve to the 4 KiB block.
probe-s8: build images
	scripts/probe-s8.sh
