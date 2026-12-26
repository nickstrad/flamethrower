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

# Versions (PLAN.md D38): `git describe` and the commit, stamped with -X. Outside a git
# tree (or where git cannot read it) they are empty and internal/version falls back to
# "devel"/"unknown". -buildvcs=false: the stamp comes from here, and Go's own VCS query
# fails in some linked worktrees (agent_work/pain-points/2026-12-23-go-vcs-stamp-fails-in-scratch-worktree.md).
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null)
COMMIT ?= $(shell git rev-parse HEAD 2>/dev/null)
VERSION_PKG := github.com/nickstrad/flamethrower/internal/version
LDFLAGS := -s -w -X $(VERSION_PKG).version=$(VERSION) -X $(VERSION_PKG).commit=$(COMMIT)
GOBUILD := CGO_ENABLED=0 $(GO) build -trimpath -buildvcs=false
CMDS := flame flamed flame-agent flame-init

.PHONY: all build cross test test-prop test-int test-seeds test-s3-restart test-vm deps-up deps-down vet fmt sqlc \
        release images preflight demo-install demo-cluster demo-cluster-lab-agent demo-s0 demo-s1 demo-s2 demo-s3 demo-s4 demo-s5 demo-s6 demo-s7 demo-s8 probe-s8 gate clean

all: build

build:
	@mkdir -p $(BIN)
	$(GOBUILD) -ldflags '$(LDFLAGS)' -o $(BIN)/ ./cmd/...

# One static linux/amd64 artifact per command (slice 0): flame-linux-amd64, …
# The platform is x86_64 only (PLAN.md D26).
cross:
	@mkdir -p dist
	for c in $(CMDS); do \
	  GOOS=linux GOARCH=amd64 $(GOBUILD) -ldflags '$(LDFLAGS)' \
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
test-seeds:
	$(INT_ENV) FLAME_TEST_INT=1 $(GO) test -count=1 -v ./internal/control/ \
	  -run '^TestRebuildAndGCProperty_I10_I14$$' -rapid.seed=9700381385910583831

# The acknowledged-write-survives-a-restart contract (slice 2). Restarts the shared
# SeaweedFS container, so it is not part of test-int; the gate runs it.
test-s3-restart:
	$(INT_ENV) FLAME_TEST_INT=1 FLAME_TEST_S3_RESTART=1 $(GO) test -count=1 -v -timeout 5m \
	  -run '^TestS3WriteSurvivesRestart$$' ./internal/objstore/

# VM budget: boots real microVMs through the host-wide slot locks.
test-vm: images
	FLAME_TEST_KVM=1 $(GO) test -count=1 -p 1 -timeout 30m ./internal/vmm/... ./internal/agent/...

deps-up:
	scripts/deps-up.sh

deps-down:
	docker compose stop

sqlc:
	$(GO) run github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VERSION) generate -f internal/pgstore/sqlc.yaml

images:
	images/build-images.sh

# A release directory and tarball under dist/ (PLAN.md D35, D39): the four static binaries
# with their versions stamped, pins.env, the units, the environment-file examples, the
# production compose file, the install scripts and the runbook. scripts/build-release.sh.
release: images
	VERSION='$(VERSION)' COMMIT='$(COMMIT)' scripts/build-release.sh

# Install a control plane (--user, as an unprivileged user) and a node from a release, run
# a job, lose the lock, upgrade, uninstall (scripts/demo-install.sh; root; boots VMs).
demo-install: build images
	scripts/demo-install.sh

# Flamethrower on two hosts (PLAN.md D40): the control plane installed on CLUSTER_CTL_SSH
# as an unprivileged user, two agents installed on this host as root, everything across
# CLUSTER_CTL_ADDR (scripts/demo-cluster.sh; root; boots VMs). It needs the second host, so
# the gate and CI do not run it. A run that dies before its teardown is finished by
# scripts/demo-cluster-recover.sh. demo-cluster-lab-agent is the staged leg, an agent on the
# control host: a read-only probe that always prints VERDICT: PENDING. It has no runnable
# half (no part of that leg has ever executed); the node install there is the host owner's.
CLUSTER_CTL_SSH ?= nick@100.70.66.48
CLUSTER_CTL_ADDR ?= 100.70.66.48
demo-cluster: build images
	DEMO_CTL_SSH='$(CLUSTER_CTL_SSH)' DEMO_CTL_ADDR='$(CLUSTER_CTL_ADDR)' scripts/demo-cluster.sh

demo-cluster-lab-agent:
	DEMO_CTL_SSH='$(CLUSTER_CTL_SSH)' DEMO_CTL_ADDR='$(CLUSTER_CTL_ADDR)' scripts/demo-cluster-lab-agent.sh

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

# Slice 8 boundary probes (x86_64; boots VMs, not part of the gate): the admission
# bucket's refill to the token, and the disk reserve to the 4 KiB block.
probe-s8: build images
	scripts/probe-s8.sh
