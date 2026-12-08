# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: Apache-2.0

VERSION ?= dev
BIN     := bin/lemano

# Pinned tool versions, run without being added to go.mod.
GOVULNCHECK_VERSION := v1.9.0
# The golangci-lint that CI runs (its workflow reads this line). make lint
# runs the one installed and warns when it is another version.
GOLANGCI_LINT_VERSION := v2.15.0

# The address the website is built for: make site SITE_URL=https://example.org/
SITE_URL ?= http://localhost:1313/

.PHONY: help deps build test test-collection test-collection-docker test-collection-tarball test-install docs-check test-integration test-e2e test-e2e-full test-e2e-select test-e2e-changed test-e2e-docker test-e2e-ansible-docker lab-up lab-up-shard lab-down test-e2e-shards test-e2e-shard lint fmt-check tidy-check verify vuln shellcheck headers docs site site-serve site-skills check clean

help: ## Show the available targets
	@grep -E '^[a-z0-9-]+:.*## ' $(MAKEFILE_LIST) | awk -F ':.*## ' '{printf "  %-12s %s\n", $$1, $$2}'

deps: ## Download Go modules into the module cache
	go mod download

build: ## Build the static binaries into bin/ (lemano and the programs installed beside it)
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o $(BIN) ./cmd/lemano
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/lemano-ansible ./cmd/lemano-ansible

test: ## Run unit tests with the race detector (needs cgo and a C compiler)
	CGO_ENABLED=1 go test -race ./...

lab-up: ## Build and start the test lab (needs Docker), and write its target files
	sh lab/up.sh

lab-up-shard: ## Build and start only the hosts of one shard of the suite, SHARD=name (needs Docker)
	@test -n "$(SHARD)" || { echo "set SHARD to one of: $$(go run ./test/e2e/selection -shards | tr '\n' ' ')" >&2; exit 1; }
	LEMANO_LAB_HOSTS="$$(go run ./test/e2e/selection -shard "$(SHARD)" -o hosts)" sh lab/up.sh

lab-down: ## Stop the test lab and delete its state
	sh lab/down.sh

test-integration: ## Run the integration tests against the running lab
	@test -d "$${LEMANO_LAB_STATE:-lab/.state}" || { echo "the lab is not running: run 'make lab-up' first" >&2; exit 1; }
	CGO_ENABLED=1 go test -race -count=1 -tags integration ./test/integration/...

test-e2e: ## Run the fast end-to-end tests of the binary against the running lab (-short)
	@test -d "$${LEMANO_LAB_STATE:-lab/.state}" || { echo "the lab is not running: run 'make lab-up' first" >&2; exit 1; }
	CGO_ENABLED=1 go test -race -count=1 -short -timeout 20m -tags e2e ./test/e2e/...

test-e2e-full: ## Run every end-to-end test, the slow hand-change scenarios too
	@test -d "$${LEMANO_LAB_STATE:-lab/.state}" || { echo "the lab is not running: run 'make lab-up' first" >&2; exit 1; }
	CGO_ENABLED=1 go test -race -count=1 -timeout 45m -tags e2e ./test/e2e/...

# BASE is the branch the changes are compared with: the files that differ
# from its merge base with HEAD, committed or not, and new files.
BASE ?= main

test-e2e-shards: ## List the shards that the whole end-to-end suite is split into, and what each runs
	@for s in $$(go run ./test/e2e/selection -shards); do go run ./test/e2e/selection -shard $$s; done

test-e2e-shard: ## Run the end-to-end tests of one shard, SHARD=name (only the tests of the -run pattern LEMANO_E2E_RUN, if set), against the lab that lab-up-shard started
	@test -d "$${LEMANO_LAB_STATE:-lab/.state}" || { echo "the lab is not running: run 'make lab-up-shard SHARD=$(SHARD)' first" >&2; exit 1; }
	@run="$${LEMANO_E2E_RUN:-}"; \
	if [ -z "$$run" ]; then run=$$(go run ./test/e2e/selection -shard "$(SHARD)" -o run) || exit 1; fi; \
	CGO_ENABLED=1 go test -race -count=1 -timeout 40m -tags e2e -run "$$run" ./test/e2e/...

test-e2e-select: ## Print the end-to-end tests that the changes since BASE reach, and why
	go run ./test/e2e/selection -base "$(BASE)"

test-e2e-changed: ## Run the end-to-end tests that the changes since BASE reach (all of them when a change reaches code no test claims)
	@test -d "$${LEMANO_LAB_STATE:-lab/.state}" || { echo "the lab is not running: run 'make lab-up' first" >&2; exit 1; }
	@go run ./test/e2e/selection -base "$(BASE)"
	@run=$$(go run ./test/e2e/selection -base "$(BASE)" -o run) || exit 1; \
	if [ -z "$$run" ]; then echo "no end-to-end test to run"; exit 0; fi; \
	CGO_ENABLED=1 go test -race -count=1 -timeout 45m -tags e2e -run "$$run" ./test/e2e/...

test-e2e-docker: ## Run the end-to-end tests in a container on the lab's network (needs Docker)
	docker volume create lemano-e2e-gomod >/dev/null
	docker volume create lemano-e2e-gocache >/dev/null
	docker compose --file lab/compose.yaml --profile test run --rm tests

test-e2e-ansible-docker: ## Run every end-to-end test in a container that has ansible-core too (needs Docker)
	docker volume create lemano-e2e-gomod >/dev/null
	docker volume create lemano-e2e-gocache >/dev/null
	docker compose --file lab/compose.yaml --profile test build tests-ansible
	docker compose --file lab/compose.yaml --profile test run --rm tests-ansible

lint: ## Run golangci-lint with .golangci.yml (needs golangci-lint, the version in GOLANGCI_LINT_VERSION)
	@have=$$(golangci-lint --version 2>/dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -n 1); \
	if [ "v$$have" != "$(GOLANGCI_LINT_VERSION)" ]; then \
		echo "warning: golangci-lint is $${have:+v}$${have:-not installed}; CI runs $(GOLANGCI_LINT_VERSION), whose findings may differ"; \
		echo "  to install that version: https://golangci-lint.run/docs/welcome/install/"; \
	fi
	golangci-lint config verify
	golangci-lint run ./...

fmt-check: ## Fail if any Go file is not gofmt-formatted
	@out=$$(gofmt -l $$(go list -f '{{.Dir}}' ./...)); \
	if [ -n "$$out" ]; then echo "not formatted:"; echo "$$out"; exit 1; fi

tidy-check: ## Fail if go mod tidy would change go.mod or go.sum
	go mod tidy -diff

verify: ## Check the module cache against go.sum
	go mod verify

vuln: ## Scan for known vulnerabilities with govulncheck
	go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

shellcheck: ## Check every shell script with ShellCheck, as POSIX sh (needs shellcheck)
	shellcheck --shell=sh $$(find . \( -path ./.git -o -path ./lab/.state \) -prune -o -name '*.sh' -print | sort)

headers: ## Check that source files carry the licence header
	sh scripts/validate-license.sh

docs: ## Write the reference page of every command under docs/reference/cli
	go run ./cmd/gendocs

docs-check: ## Fail if a reference page under docs/reference/cli is out of date (run make docs to update them)
	go run ./cmd/gendocs -check

# Each page's Markdown version is copied so that it is at both NAME.md
# and NAME/index.md, the page's address with index.md appended, where a
# request for the page that asks for Markdown is sent.
site: site-skills ## Build the website into site/public (needs Hugo extended and Go); fails on any warning or broken link
	cd site && hugo --gc --minify --panicOnWarning --printPathWarnings --baseURL "$(SITE_URL)"
	cd site/public && find . -mindepth 2 -name index.md | while read -r f; do \
		d=$${f%/index.md}; test -e "$$d.md" || cp "$$f" "$$d.md"; \
	done
	cd site/public && find . -mindepth 2 -name index.html | while read -r f; do \
		d=$${f%/index.html}; if test -e "$$d.md" && ! test -e "$$d/index.md"; then cp "$$d.md" "$$d/index.md"; fi; \
	done

site-serve: site-skills ## Serve the website at http://localhost:1313 and rebuild it on every change
	cd site && hugo server --panicOnWarning

site-skills: ## Write the website's agent skills indexes and archives into site/.build
	cd site && go run ./tools/agentskills ../skills .build/well-known

test-collection: ## Run the unit tests of the Ansible collection's plugin (needs python3 and ansible-core)
	python3 -m py_compile integrations/ansible/collection/plugins/callback/record.py internal/integrations/ansible/scan.py
	python3 integrations/ansible/collection/tests/unit/plugins/callback/test_record.py
	python3 integrations/ansible/collection/tests/unit/test_scan_errors.py

test-collection-docker: ## Run the collection's unit tests in a container that has python3 and ansible-core (needs Docker)
	docker build --tag lemano-ansible-runner:dev lab/images/ansible-runner
	docker run --rm --network none --user "$$(id -u):$$(id -g)" \
		--volume "$(CURDIR):/src" --workdir /src \
		--env HOME=/tmp --env GOTOOLCHAIN=local \
		lemano-ansible-runner:dev make test-collection

test-collection-tarball: ## Build the collection's tarball, install it and find its callback (needs ansible-core)
	sh scripts/test-collection-tarball.sh

test-install: ## Test the install script against stand-in archives (DIST=dist: against a snapshot release's real ones)
	sh scripts/test-install.sh $(DIST)

check: build test test-install lint fmt-check tidy-check verify vuln headers docs-check ## Run every check

clean: ## Remove build outputs
	rm -rf bin
