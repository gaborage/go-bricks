.PHONY: all help build test test-integration unit-leg integration-leg test-all test-alloc test-coverage test-coverage-integration test-coverage-combined coverage-report lint lint-md fmt update clean check check-tags lint-race docker-check vuln sec install-gosec verify-mod mutate mutate-baseline release release-cli
# verify-mod mutates go.mod/go.sum/go.work.sum via `go mod tidy` — under `make
# -j check` that would race lint/test reading the same module files. Force
# check's prerequisites to run serially regardless of -j.
.NOTPARALLEL: check

# Package selection for testing. Recursive `=`, so
# go list runs only in recipes that use them, not while parsing for every target.
PKGS = $(shell go list ./...)
INTEGRATION_PKGS = $(shell go list -tags=integration ./...)
# Keep in sync with the other module's Makefile.
# renovate: datasource=go depName=golang.org/x/vuln
GOVULNCHECK_VERSION := v1.11.0
# Keep in sync with the other module's Makefile.
# renovate: datasource=go depName=github.com/securego/gosec/v2
GOSEC_VERSION := v2.31.0
# gosec is INSTALLED, not `go run`, and the path carries the version so a pin
# bump cannot be served a stale binary. Why not `go run`: wiki/linting.md.
GOSEC_DIR := $(CURDIR)/.tools/gosec-$(GOSEC_VERSION)
GOSEC_BIN := $(GOSEC_DIR)/gosec
# Keep in sync with the other module's Makefile and CI (ci-v2.yml golangci-lint-action version).
# renovate: datasource=go depName=github.com/golangci/golangci-lint/v2
GOLANGCI_LINT_VERSION := v2.16.0
# renovate: datasource=go depName=github.com/go-gremlins/gremlins
GREMLINS_VERSION := v0.10.2
# renovate: datasource=npm depName=markdownlint-cli2
MARKDOWNLINT_VERSION := 0.25.0
# gremlins is INSTALLED, not `go run`, so the wrapper's cancel reaches it and its exit
# code is its own; the path carries the version so a pin bump cannot be served a stale binary.
GREMLINS_DIR := $(CURDIR)/.tools/gremlins-$(GREMLINS_VERSION)
GREMLINS_BIN := $(GREMLINS_DIR)/gremlins
GREMLINS_CMD := $(GREMLINS_BIN)
# Hosted runners are 4-vCPU/16GB; 2 workers bounds peak memory (each worker is a
# concurrent `go test`).
MUTATE_BASELINE_WORKERS ?= 2
# Delete the GOCACHE files each package's gremlins run adds, once it exits. On
# by default only on GitHub Actions: a shared GOCACHE also receives concurrent
# builds' files, which the prune would delete. Only 1, true, yes or on enable it.
MUTATE_BASELINE_PRUNE ?= $(GITHUB_ACTIONS)
# Mutate only, or all but, the packages whose directory matches this extended
# regular expression in full. Empty means no filter. The nightly workflow gives
# one pattern to both, in two jobs, so every package runs in exactly one.
export MUTATE_BASELINE_ONLY ?=
export MUTATE_BASELINE_SKIP ?=
# `make mutate` runs on a developer's machine and holds the CPU busy for the whole
# run, which is what heat-soaks a laptop. MUTATE_WORKERS alone never bounded that:
# each worker shells out a `go test`, which compiles at `-p=GOMAXPROCS` and runs its
# binary at GOMAXPROCS, both defaulting to the machine's core count — so 2 workers
# admit far more than 2 cores' worth of work.
#
# MUTATE_CPU is the cap on test execution, which is where the sustained load is;
# build phases are a best-effort target, not a hard bound. mutatediff divides it
# by MUTATE_WORKERS and pins
# GOMAXPROCS plus GOFLAGS -p on every child process, which bounds test execution
# exactly and build fan-out approximately (compile processes nest one level, so
# build phases can overshoot the budget, by more as MUTATE_CPU grows).
# Set MUTATE_CPU=0 to opt out and run at full speed.
MUTATE_CPU ?= 6
MUTATE_WORKERS ?= 2
# Pause after each mutated package so the chassis sheds heat before the next one.
# Any time.ParseDuration string; 0 disables. It does nothing inside a single long
# package — for those, speeding up the slowest tests is the lever.
MUTATE_COOLDOWN ?= 30s
# Set to any non-empty value to bypass the result cache and re-mutate every
# package in the diff. The cache only ever stores a package whose changed lines
# came back entirely clean, so this is a debugging lever, not a correctness one.
MUTATE_NO_CACHE ?=
# testcontainers derives one session id per `go test` parent process, so every
# integration binary shares one Ryuk reaper. Ryuk exits 10s after its last client
# disconnects, and the internal/* packages queued between inbox and messaging fill
# the -p run slots for about that long, so messaging could reuse a reaper that was
# already exiting (a 60s "wait for reaper" hang). 2m outlives any inter-package gap;
# ci-v2.yml sets the same.
export RYUK_RECONNECTION_TIMEOUT ?= 2m
# Default target
help: ## Show this help message
	@echo "Available targets:"
	@grep -E '^[a-zA-Z_-]+:.*## .*$$' $(MAKEFILE_LIST) | sort | awk 'BEGIN {FS = ":.*## "}; {printf "  %-18s %s\n", $$1, $$2}'

all: build test test-integration ## Build and test the project

build: ## Build the project
	go build ./...

test: ## Run unit tests only
	go test -race $(PKGS)

# Packages whose compiled test files mention AllocsStable: a superset of what
# -run 'AllocsStable' can select, so a new guard is picked up wherever it lands.
# Recursive `=`, so only test-alloc pays for the lookup.
ALLOC_PKGS = $(shell go list -f '{{$$p := .ImportPath}}{{$$d := .Dir}}{{range .TestGoFiles}}{{$$p}}{{"\t"}}{{$$d}}/{{.}}{{"\n"}}{{end}}{{range .XTestGoFiles}}{{$$p}}{{"\t"}}{{$$d}}/{{.}}{{"\n"}}{{end}}' $(PKGS) | awk -F'\t' '{ while ((getline l < $$2) > 0) if (index(l, "AllocsStable")) { print $$1; break }; close($$2) }' | sort -u)

test-alloc: ## Enforce ADR-026 alloc-stability guards WITHOUT -race (the detector inflates testing.AllocsPerRun counts; see internal/racedetect)
	go test $(or $(ALLOC_PKGS),$(error test-alloc: no AllocsStable guard found)) -run 'AllocsStable' -count=1 -v

test-integration: docker-check ## Run integration tests (requires Docker)
	@echo "Running integration tests with testcontainers..."
	go test -v -race -count=1 -tags=integration $(INTEGRATION_PKGS)

# ci-v2.yml splits each suite over machines. <SUITE>_LEGS names the legs that run
# a fixed package group, each listed in <SUITE>_LEG_<name> in the order go test
# starts them, slowest first; leg rest runs every other package, so a new package
# lands there. Moving a package between legs is an edit here; adding or renaming a
# leg also edits the workflow's matrix.leg lists, which must keep two or more legs
# (download-artifact extracts a lone pattern match flat, failing SonarCloud's
# proof; the workflow installs Flyway only in leg migration, for
# ./migration, and pre-pulls each leg's container images by leg name). SonarCloud then
# proves each package ran in exactly one leg. The Oracle-bound packages stay spread
# over legs migration and messaging: each boots its own container, and too many
# booting at once overrun the 120s startup wait.
HEAVY_PKGS := ./scripts/mutatediff ./auth ./config ./httpclient ./server ./observability ./websocket ./cmd/open-event ./jose ./scheduler
UNIT_LEGS := heavy
UNIT_LEG_heavy := ./messaging $(HEAVY_PKGS)
INTEGRATION_LEGS := migration messaging heavy
INTEGRATION_LEG_migration := ./migration ./inbox ./migration/provisioning ./database ./database/internal/builder
INTEGRATION_LEG_messaging := ./messaging ./outbox ./database/oracle ./database/postgresql
INTEGRATION_LEG_heavy := $(HEAVY_PKGS)

# Prints LEG's import paths, a named leg's in listed order. $(1) is the suite's
# variable prefix, $(2) its go list flags. Fails on a group named rest, a go list
# error, an unknown LEG, a directory that is not exactly one package of ./... or
# is listed in two legs, or an empty leg.
define print-leg
	@$(if $(filter rest,$($(1)_LEGS)),$(error $@: rest cannot be a $(1)_LEGS name))
	@all="$$(go list -e $(2) ./...)" && [ -n "$$all" ] \
		|| { echo "$@: go list -e $(2) ./... failed or found nothing" >&2; exit 1; }; \
	case " rest $(strip $($(1)_LEGS)) " in *" $(LEG) "*) ;; *) \
		echo "$@: unknown LEG '$(LEG)': rest or a $(1)_LEGS name" >&2; exit 1;; esac; \
	mod="$$(GOWORK=off go list -m)" || exit 1; \
	own=; out=; for e in $(foreach l,$($(1)_LEGS),$(addprefix $(l):,$($(1)_LEG_$(l)))); do \
		l="$${e%%:*}"; p="$${e#*:}"; \
		ip="$$mod/$${p#./}"; \
		[ "$$(printf '%s\n' "$$all" | grep -cxF -- "$$ip")" = 1 ] \
			|| { echo "$@: $$p is not exactly one package of ./..." >&2; exit 1; }; \
		case "$$own " in *" $$ip "*) echo "$@: $$p is listed twice across the legs" >&2; exit 1;; esac; \
		own="$$own $$ip"; \
		if [ "$$l" = "$(LEG)" ]; then out="$$out $$ip"; fi; \
	done; \
	if [ "$(LEG)" = rest ]; then \
		out="$$(printf '%s\n' "$$all" | awk -v own="$$own" 'BEGIN { n = split(own, o, " "); for (i = 1; i <= n; i++) skip[o[i]] } !($$0 in skip)')"; \
	fi; \
	[ -n "$$out" ] || { echo "$@: leg $(LEG) is empty" >&2; exit 1; }; \
	printf '%s\n' $$out
endef

unit-leg: ## Print one CI unit-test leg's import paths (LEG=rest or a UNIT_LEGS name)
	$(call print-leg,UNIT,)

integration-leg: ## Print one CI integration leg's import paths (LEG=rest or an INTEGRATION_LEGS name)
	$(call print-leg,INTEGRATION,-tags=integration)

test-all: test test-integration ## Run all tests (unit + integration)

test-coverage: ## Run unit tests with coverage
	go test -race -cover -covermode=atomic -coverprofile=coverage.out $(PKGS)
	@go tool cover -func=coverage.out | tail -1

test-coverage-integration: docker-check ## Run integration tests with coverage (requires Docker)
	@echo "Running integration tests with coverage..."
	go test -v -race -count=1 -tags=integration -covermode=atomic -coverprofile=coverage-integration.out $(INTEGRATION_PKGS)
	@go tool cover -func=coverage-integration.out | tail -1

test-coverage-combined: docker-check ## Run combined unit and integration tests with coverage
	@echo "Running all tests (unit + integration) with coverage..."
	@go test -v -race -tags=integration -covermode=atomic -coverpkg=./... -coverprofile=coverage.out ./...
	@echo ""
	@echo "=== Combined Coverage Summary ==="
	@go tool cover -func=coverage.out | tail -1
	@echo ""
	@echo "Generating function coverage report..."
	@go tool cover -func=coverage.out > coverage.func
	@echo "Coverage reports generated: coverage.out, coverage.func"
	@echo "Generate HTML report with: make coverage-report"

coverage-report: ## Generate HTML coverage report from coverage.out
	@if [ ! -f coverage.out ]; then echo "Error: coverage.out not found. Run 'make test-coverage-combined' first."; exit 1; fi
	@go tool cover -html=coverage.out -o coverage.html
	@echo "HTML coverage report generated: coverage.html"

docker-check: ## Check if Docker is available
	@docker info >/dev/null 2>&1 || (echo "Error: Docker is not running. Integration tests require Docker Desktop or Docker daemon." && echo "Install Docker: https://www.docker.com/products/docker-desktop" && exit 1)

lint: ## Run golangci-lint (pinned + GOWORK=off, mirroring CI; LINT_CLEAN=1 wipes the result cache first)
	@if [ "$(LINT_CLEAN)" = "1" ]; then \
		GOWORK=off go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) cache clean; \
	fi
	GOWORK=off go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) run --timeout=10m
	@$(MAKE) --no-print-directory lint-race

# The race side of the race/!race pair, which .golangci.yml cannot declare without
# blinding norace.go — the whole rationale, and why an empty package list is
# skipped rather than passed to golangci-lint, is in wiki/linting.md (#1757).
# An already-installed binary at the pinned version is preferred over `go run`:
# CI's lint jobs have one on PATH from golangci-lint-action, and building it from
# source there costs minutes that CI's Go build cache never warms. The
# comparison strips a leading `v` from both sides — `golangci-lint version` prints
# `has version 2.13.2`, unprefixed, so matching the pin literally never fires and
# the fast path is silently dead.
lint-race: ## Lint the race side of the race/!race pair (own target so CI calls the same definition)
	@pkgs="$$(./scripts/check-build-tags.sh --packages-for race)"; \
	if [ -z "$$pkgs" ]; then \
		echo "lint-race: no race-tagged packages — skipped"; \
		exit 0; \
	fi; \
	want="$(GOLANGCI_LINT_VERSION)"; want="$${want#v}"; \
	have="$$(golangci-lint version 2>/dev/null | sed -n 's/.*has version \([^ ]*\).*/\1/p')"; \
	if [ -n "$$have" ] && [ "$${have#v}" = "$$want" ]; then \
		gcl="golangci-lint"; src="installed $$(command -v golangci-lint)"; \
	else \
		gcl="go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)"; src="go run (pinned source)"; \
	fi; \
	echo "lint-race: via $$src, (integration,race) over $$pkgs"; \
	GOWORK=off $$gcl run --timeout=10m --build-tags=integration,race $$pkgs

# No globs on the command line: .markdownlint-cli2.jsonc owns both `globs` and
# `ignores`, so the file set has one definition that this target, CI, and an
# editor plugin all read. (A command-line glob would be ADDED to the configured
# ones, not substituted for them, and the ignores keep applying either way —
# it simply gives the file set a second home.)
# npx resolves and caches by package spec, so the version pin is the whole
# reproducibility story: `markdownlint-cli2` unpinned would silently follow upstream
# and a rule added in a later release would fail CI on a tree that lints clean here.
lint-md: ## Run markdownlint-cli2 on Markdown files (pinned; globs and ignores come from .markdownlint-cli2.jsonc)
	npx --yes markdownlint-cli2@$(MARKDOWNLINT_VERSION)

# `golangci-lint fmt`, not `go fmt`: .golangci.yml declares a formatters block
# (gofumpt + gci) and `golangci-lint run` reports its output as ordinary issues
# ("File is not properly formatted (gci)"). `go fmt` cannot fix either one, so
# with it here `make check` — which is `fmt lint ...` — would reformat and then
# fail lint anyway. Same pinned binary as the `lint` target so both agree on the
# rules, and — via .golangci.yml's `run.build-tags: [integration]` — on the file
# set too, so a drifted //go:build integration file fails `lint` like any other.
fmt: ## Format Go code (gofmt + gofumpt + gci, per .golangci.yml's formatters block)
	GOWORK=off go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) fmt

update: ## Update dependencies to latest versions
	go get -u ./...
	go mod tidy

# `go clean -cache` empties the MACHINE-WIDE build cache: every checkout and
# session on this machine pays the rebuild, so keep it out of routine targets
# (`make mutate` manages its own dedicated cache instead, retained across runs
# and pruned at the start of a run that finds it over MUTATE_GOCACHE_CAP; `0`
# disables the cap —
# scripts/mutatediff/sandbox.go).
clean: ## Clean build cache and test artifacts
	go clean -cache -testcache
	rm -f coverage.out coverage-integration.out coverage.html coverage.func
	rm -f *.test
	rm -rf .mutatediff-cache
	rm -rf .tools

# `sec` is not redundant with `lint`: golangci-lint's gosec runs under the
# common-false-positives preset, so classes like G304 are suppressed there and
# reported only by the standalone scanner CI runs. Leaving it out of `check` meant
# a clean local run could still fail lint-framework's gosec step.
check: check-tags fmt lint lint-md test test-alloc vuln sec verify-mod ## Run the build-tag guard, fmt, lint, markdownlint, test, alloc guards, vuln scan, gosec, and mod-tidy verification (pre-commit checks; mirrors CI)

check-tags: ## Fail when a //go:build tag appears that no lint or security pass reads (#1757)
	./scripts/check-build-tags.sh

verify-mod: ## Verify go.mod/go.sum are tidy and go.work.sum is settled (mirrors CI)
	go mod tidy
	git diff --exit-code go.mod go.sum go.work.sum

# GOWORK=off like `lint`, but here it decides what the gate can even see: in
# workspace mode go.work's own `go` line drives toolchain selection and go.mod's
# `toolchain` directive is ignored, so a developer whose local Go is older than
# that directive scans an older stdlib than CI, which installs the directive's
# version via setup-go's go-version-file. That made this gate silently blind —
# a toolchain bump remediating stdlib advisories still reported every one of them
# locally until GOWORK=off let the directive win. Nothing else about the verdict
# moves: only *called* vulnerabilities exit nonzero, and the reachable package set
# is identical in both modes (tools/migration is a separate module, excluded from
# ./... either way, and CI scans it in migrate-tool-build's govulncheck step).
vuln: ## Run govulncheck vulnerability scan (pinned + GOWORK=off, mirroring CI)
	GOWORK=off go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

# Three invocations, because no single one sees all three tag sides (#1757):
# see wiki/linting.md. The race scan skips an empty package list for the same
# reason the lint pass does.
sec: $(GOSEC_BIN) ## Run gosec security scanner (pinned; identical to CI)
	# gosec only accepts relative patterns — the previous PKGS import paths
	# silently scanned 0 files (a no-op gate). This now scans ./... as a backstop to
	# golangci-lint's gosec (make lint), which is the fine-grained gate that honors the
	# codebase's //#nosec annotations. G103 (unsafe audit) and G104 (unchecked cleanup
	# Close errors) are excluded to match make lint's stance: the .golangci.yml
	# common-false-positives + std-error-handling presets already treat both classes as
	# non-issues, so gating them only here would diverge from the repo's gosec policy.
	$(GOSEC_BIN) -exclude=G103,G104 -tags integration ./...
	@pkgs="$$(./scripts/check-build-tags.sh --packages-for race)"; \
	if [ -z "$$pkgs" ]; then \
		echo "sec: no race-tagged packages — race scan skipped"; \
	else \
		echo "sec: race scan (integration,race) over $$pkgs"; \
		$(GOSEC_BIN) -exclude=G103,G104 -tags integration,race $$pkgs; \
	fi
	GOOS=windows $(GOSEC_BIN) -exclude=G103,G104 -tags integration ./...

# CI retries this before `make sec`, which then finds the binary in place.
install-gosec: $(GOSEC_BIN) ## Install the pinned gosec binary (no-op when present)

$(GOSEC_BIN):
	GOBIN=$(GOSEC_DIR) go install github.com/securego/gosec/v2/cmd/gosec@$(GOSEC_VERSION)

$(GREMLINS_BIN):
	GOBIN=$(GREMLINS_DIR) go install github.com/go-gremlins/gremlins/cmd/gremlins@$(GREMLINS_VERSION)

# Mutation builds and temp trees are sandboxed away from the machine-shared
# GOCACHE and system temp, and cleaned by the gate itself; MUTATE_GOCACHE_CAP
# (MiB, env-only, 0 = uncapped) bounds what the dedicated cache may hold at run
# start, where an over-cap cache is pruned. See scripts/mutatediff/sandbox.go.
mutate: $(GREMLINS_BIN) ## Diff-scoped mutation gate: mutants on changed lines vs origin/main must die (see wiki/testing.md#mutation-gate)
	go run ./scripts/mutatediff -engine "$(GREMLINS_CMD)" -workers "$(MUTATE_WORKERS)" -cpu "$(MUTATE_CPU)" -cooldown "$(MUTATE_COOLDOWN)" $(if $(MUTATE_NO_CACHE),-no-cache,)

# One gremlins process per package: a single full-repo process with 4 workers
# exhausted a 4-vCPU/16GB hosted runner ~25 min in (runner shutdown signal).
# Per-package processes bound memory, let partial results survive an eviction,
# and the merge prefixes file_name with the package dir (gremlins emits paths
# relative to the package it was pointed at, which are ambiguous repo-wide).
# scripts/ stays out of the baseline only because the nightly job has no time
# budget left for it; the engine handles it (last checked on v0.8.0) and the diff
# gate judges it. gremlins walks the whole tree under its target,
# so each run excludes the listed packages nested under it (their own runs mutate
# them); unlisted subdirectories stay with their nearest listed ancestor.
#
# The per-mutant timeout flags come from `mutatediff -timeout-args`; see
# wiki/testing.md#timeout-ceiling.
#
# When pruning, the repo's test dependency closure is built once before the loop
# (the engine is already installed), so those objects predate every GOCACHE
# snapshot and survive the prune; only what each engine run adds is removed. A
# failed warm-up stays advisory and prints the first lines of its output that
# are not per-package results.
#
# An engine exit of 130 or 143 means it was interrupted: the recipe stops rather
# than moving on, and make fails, reporting that status in its error line. Any
# other non-zero exit is advisory.
mutate-baseline: $(GREMLINS_BIN) ## Full-repo mutation baseline, one engine process per package (advisory; consumed by the nightly workflow)
	@for re in "$$MUTATE_BASELINE_ONLY" "$$MUTATE_BASELINE_SKIP"; do \
		rc=0; grep -Eq -e "$$re" < /dev/null || rc=$$?; \
		[ "$$rc" -le 1 ] || { echo "ERROR: invalid package filter '$$re'"; exit 1; }; \
	done
	@rm -rf .gremlins-reports gremlins-report.json && mkdir -p .gremlins-reports
	@go list ./... > /dev/null   # fail fast on a broken tree — inside the dirs=$$(...) pipeline a go list failure would vanish into sort's exit status
	@for v in $$(env | sed -n 's/^\(GREMLINS_[A-Za-z0-9_]*\)=.*/\1/p'); do unset "$$v"; done; \
	dirs=$$(go list -f '{{.Dir}}' ./... | sed -e "s|^$$(pwd)/||" -e "s|^$$(pwd)$$|.|" | grep -v '^scripts/' | sort -u); \
	targs=$$(go run ./scripts/mutatediff -timeout-args) || { echo "ERROR: could not compute the engine timeout flags — stopping the baseline"; exit 1; }; \
	prune="$(MUTATE_BASELINE_PRUNE)"; case "$$prune" in 1|true|yes|on) ;; *) prune=;; esac; if [ -n "$$prune" ]; then gc=$$(go env GOCACHE); wout=$$(go test -count=1 -run '^$$' ./... 2>&1) \
		|| { echo "WARN: build cache warm-up failed — each package will rebuild its dependencies cold (advisory)"; printf '%s\n' "$$wout" | grep -Ev '^((ok|\?|FAIL)[[:space:]]|FAIL$$)' | head -n 20; }; fi; \
	i=0; for dir in $$dirs; do \
		i=$$((i+1)); \
		if [ -n "$$MUTATE_BASELINE_ONLY" ] && ! printf '%s\n' "$$dir" | grep -Eqx -e "$$MUTATE_BASELINE_ONLY"; then continue; fi; \
		if [ -n "$$MUTATE_BASELINE_SKIP" ] && printf '%s\n' "$$dir" | grep -Eqx -e "$$MUTATE_BASELINE_SKIP"; then continue; fi; \
		echo "== mutating ./$$dir"; \
		out=".gremlins-reports/$$i-$$(echo "$$dir" | tr / -).json"; \
		case "$$dir" in .) pre=;; *) pre="$$dir/";; esac; \
		alt=; for sub in $$dirs; do \
			case "$$sub" in "$$dir") ;; "$$pre"*) alt="$$alt$${alt:+|}$$(printf '%s\n' "$${sub#"$$pre"}" | sed 's/[][\\.^$$*+?(){}|]/\\&/g')";; esac; \
		done; \
		snap=; if [ -n "$$prune" ]; then snap=$$(mktemp) && find "$$gc" -type f > "$$snap" && LC_ALL=C sort -o "$$snap" "$$snap" && [ -s "$$snap" ] \
			|| { echo "WARN: GOCACHE snapshot failed for ./$$dir, prune skipped"; rm -f "$$snap"; snap=; }; fi; \
		rc=0; $(GREMLINS_CMD) --config "$(CURDIR)/.gremlins.yaml" unleash --workers $(MUTATE_BASELINE_WORKERS) $$targs --output "$$out" $${alt:+--exclude-files "^($$alt)/"} "./$$dir" || rc=$$?; \
		case "$$rc" in \
			0) ;; \
			130|143) echo "ERROR: gremlins was interrupted for ./$$dir — stopping the baseline"; [ -z "$$snap" ] || rm -f "$$snap"; exit "$$rc";; \
			*) echo "WARN: gremlins exited non-zero for ./$$dir (advisory)";; \
		esac; \
		if [ -n "$$snap" ]; then find "$$gc" -type f | LC_ALL=C sort | LC_ALL=C comm -13 "$$snap" - | tr '\n' '\0' | xargs -0 rm -f --; rm -f "$$snap"; fi; \
		if [ -f "$$out" ]; then \
			jq --arg d "$$dir" '.files = ((.files // []) | map(.file_name = ($$d + "/" + .file_name)))' "$$out" > "$$out.tmp" && mv "$$out.tmp" "$$out" \
				|| { echo "WARN: ./$$dir produced an unparsable report, dropped (advisory)"; rm -f "$$out" "$$out.tmp"; }; \
		fi; \
	done
# The merge lives in Go (scripts/mutatediff -merge), not inline jq: make's
# backslash continuations land literal backslashes inside a single-quoted jq
# program, which cost the first sharded run its entire report (jq compile
# error swallowed by the advisory guard, 0-byte artifact uploaded).
	@go run ./scripts/mutatediff -merge .gremlins-reports -out gremlins-report.json

release: ## Cut a signed release tag (usage: make release VERSION=v0.38.0). Run AFTER merging the release-please PR. Requires 1Password unlocked.
	@test -n "$(VERSION)" || { echo "Error: VERSION is required, e.g. 'make release VERSION=v0.38.0'"; exit 1; }
	@VERSION=$(VERSION) ./scripts/release.sh

release-cli: ## Cut a signed go-bricks-migrate CLI tag (usage: make release-cli VERSION=v0.53.0). Run AFTER the framework tag is on the module proxy. Requires 1Password unlocked.
	@test -n "$(VERSION)" || { echo "Error: VERSION is required, e.g. 'make release-cli VERSION=v0.53.0'"; exit 1; }
	@VERSION="$(VERSION)" ./scripts/release-cli.sh
