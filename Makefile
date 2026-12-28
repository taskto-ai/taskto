.PHONY: check pre-push rebased lint-ci lint fmt bench build load load-recovery dev-server dev-web install agent-it dictation-e2e browser-handover-e2e web-e2e screens desktop desktop-panel

PNPM ?= pnpm
BENCH_ARGS ?= -run '^$$' -bench . -benchmem
BENCH_PACKAGES ?= ./...
# golangci-lint is pinned in tools/go.mod, apart from the app's dependencies.
GOLANGCI_LINT = go tool -modfile=tools/go.mod golangci-lint

# Runs Go and TypeScript lint, the Go tests, the translation check, and the web and agent
# builds and tests. CI also runs the reference scan, ShellCheck and a standalone Go build.
# It leaves out the separate CI jobs that need more than a checkout: the secret scan
# (gitleaks), the agent runtime integration tests (`make agent-it`), the CLI isolation tests
# (root, in a container), the worker network test (privileged Docker), the backup
# integration tests, and the agent browser's tests against a real Chromium
# (.github/workflows/browser.yml).
check: lint
	go test -tags dbguard ./...
	$(PNPM) --filter @taskto/web run i18n
	$(PNPM) --filter @taskto/web run css
	$(PNPM) run build
	$(PNPM) run test

# The Go, web and lint jobs of CI in one go, for a change that reaches across the code; before an
# ordinary push, the checks of what changed are enough (CONTRIBUTING.md, "Sending a change").
# Refuses a branch that doesn't contain origin/main's head, then runs `make check` and the Lint
# job's steps it leaves out. The separate jobs a change selects (`make agent-it`,
# `make web-e2e`, the root and Docker jobs) are run apart.
pre-push: rebased check lint-ci

rebased:
	git fetch --quiet origin main
	@git merge-base --is-ancestor origin/main HEAD || { echo "The branch is behind origin/main: run git rebase origin/main, then make pre-push again." >&2; exit 1; }

# The Lint job's steps beyond `make lint`. The linter is built for this machine first, since
# `go tool` with GOOS set would build it for the target. ShellCheck runs CI's own command,
# read from the workflow, so its list of scripts is kept in one place.
lint-ci:
	go build -modfile=tools/go.mod -o bin/golangci-lint github.com/golangci/golangci-lint/v2/cmd/golangci-lint
	GOOS=darwin GOARCH=arm64 bin/golangci-lint run ./...
	GOOS=windows GOARCH=amd64 bin/golangci-lint run ./...
	GOOS=darwin GOARCH=arm64 go build ./...
	GOOS=darwin GOARCH=arm64 go vet -structtag=false ./...
	GOOS=windows GOARCH=amd64 go build ./...
	GOOS=windows GOARCH=amd64 go vet -structtag=false ./...
	go run .github/scripts/refguard.go
	$$(sed -n 's/^ *run: \(shellcheck .*\)$$/\1/p' .github/workflows/ci.yml)
	gitleaks git --no-banner --redact --config .gitleaks.toml --log-opts="origin/main..HEAD" .

# Go: golangci-lint (go vet, staticcheck, errcheck, gosec, ..., and gofmt/goimports).
# TypeScript: Biome (lint and format).
# The second run is for the files that only the tests' connection guard builds.
lint:
	$(GOLANGCI_LINT) run ./...
	$(GOLANGCI_LINT) run --build-tags dbguard ./internal/db/... ./internal/knowledge ./internal/cliaccounts
	$(PNPM) run lint

# Fix formatting and the fixes the linters can make safely.
fmt:
	$(GOLANGCI_LINT) fmt ./...
	$(PNPM) run format

# Every Go benchmark (docs/benchmarks.md), after the hardware block that names the machine.
# BENCH_ARGS replaces the flags and BENCH_PACKAGES the packages, for example
# `make bench BENCH_ARGS='-run ^$$ -bench WriteContention -benchtime=5x'`: write the dollar sign
# doubled and the value in single quotes, since Make turns $$ into $ and a shell would turn it
# into its process number inside double quotes. Never in the check target: only a run on named
# hardware is a size.
bench:
	@.github/scripts/bench-env.sh
	go test $(BENCH_ARGS) $(BENCH_PACKAGES)

# Integration tests against the real agent sidecar (scripted model, fake OpenAI-compatible
# server), the providers file the server feeds it, and the server binary running it. GOFLAGS
# reaches the servers these tests build too, so they run with the connection guard as well.
agent-it: export GOFLAGS = -tags=dbguard
agent-it:
	$(PNPM) --filter @taskto/agent build
	TASKTO_AGENT_IT=1 go test -count=1 ./internal/agentrt/ ./internal/providers/ ./cmd/taskto/
	TASKTO_AGENT_IT=1 go test -count=1 -run '^TestRealAgent' ./internal/conversations/ ./internal/cliaccounts/ ./internal/routines/ ./internal/nodes/
	TASKTO_AGENT_IT=1 go test -count=1 -run '^TestChat' ./internal/loadtest/

# The web app's end to end tests (web/e2e/app/, docs/web-e2e.md): Playwright's Chromium against
# the built server on a fresh data directory, for each scenario. No model and no network beyond the
# browser's download (one scenario runs the agent sidecar with its scripted model, which needs
# TASKTO_UNSAFE_PRIVILEGED_AGENTS=true on a machine with passwordless sudo). See docs/web-e2e.md for when CI runs them. A failing scenario leaves
# its trace and a screenshot in web/e2e-results/ (`pnpm --filter @taskto/web exec playwright
# show-trace <trace.zip>`); TASKTO_WEB_E2E_BIN runs another binary than bin/taskto.
web-e2e: build
	$(PNPM) --filter @taskto/web exec playwright install chromium
	$(PNPM) --filter @taskto/web run e2e

# Dictation end to end (web/e2e/dictation.e2e.mjs): the server with the web app and the real
# local model (about 700 MB, downloaded on first use; TASKTO_DICTATION_IT_CACHE keeps it), and
# Playwright's Chromium with a WAV file as its microphone. Never run by CI. About 11 minutes,
# 10 of them recording the long clip in real time; TASKTO_DICTATION_E2E_LONG=0 skips it.
dictation-e2e: build
	$(PNPM) --filter @taskto/web exec playwright install chromium
	TASKTO_DICTATION_E2E=1 node --test --test-reporter=spec web/e2e/dictation.e2e.mjs

# Captures of every screen, for reviews of UI changes (web/e2e/screens.mjs, docs/design.md): the
# built server on an empty temporary data directory, sample data seeded through the API, and
# Playwright's Chromium at three sizes in a light and a dark theme, into web/screens/ (git ignores
# it). Never run by CI. About a minute. SCREENS_ARGS passes the script's flags, for example
# `make screens SCREENS_ARGS="--only desktop-light/boards"`; see the script's top for the rest.
screens: build
	$(PNPM) --filter @taskto/web exec playwright install chromium
	node web/e2e/screens.mjs $(SCREENS_ARGS)

# The agent browser's hand-over with a real model (docs/agent-browser.md): builds and runs the
# Compose stack in Docker, and needs TASKTO_HANDOVER_E2E_BASE_URL and _KEY_FILE. Never in CI.
browser-handover-e2e:
	$(PNPM) --filter @taskto/web exec playwright install chromium
	TASKTO_HANDOVER_E2E=1 node --test --test-reporter=spec web/e2e/browser-handover.e2e.mjs

install:
	$(PNPM) install

# The web app is copied into internal/webui/dist for go:embed (see internal/webui).
build:
	$(PNPM) run build
	find internal/webui/dist -mindepth 1 ! -name .gitkeep -delete
	cp -R web/dist/. internal/webui/dist/
	go build -o bin/taskto ./cmd/taskto

# The desktop app (docs/desktop-app.md) with its panel, into bin/taskto-desktop (.exe on Windows). It
# starts the taskto program beside it, which `make build` makes. GOOS and GOARCH are honoured; Linux
# and macOS need cgo and the system's webview.
DESKTOP_OS = $(shell go env GOOS)
DESKTOP_TAGS = $(if $(filter linux,$(DESKTOP_OS)),gtk3$(comma))production
DESKTOP_LDFLAGS = $(if $(filter windows,$(DESKTOP_OS)),-H=windowsgui)
comma := ,

desktop: desktop-panel
	cd desktop && go build -tags '$(DESKTOP_TAGS)' -ldflags '$(DESKTOP_LDFLAGS)' -o ../bin/taskto-desktop$(shell go env GOEXE) .

# Only the panel, a second Vite build of web/ (web/vite.panel.config.ts), into desktop/panel/dist for
# go:embed. Without it the app builds with a placeholder page. Never part of `make build`: the server
# doesn't have it.
desktop-panel:
	find desktop/panel/dist -mindepth 1 ! -name .gitkeep -delete
	$(PNPM) --filter @taskto/web run build:panel

# The load harness (docs/load-testing.md): builds the server without the web app and the tool into
# bin/load/, starts that server on a temporary data directory and loopback, fills it with synthetic
# data and measures. LOAD_ARGS passes the tool's flags, for example
# `make load LOAD_ARGS="-profile small -clients 1,8"`. Never run by CI against anything but a local server.
load:
	go build -o bin/load/taskto ./cmd/taskto
	go build -o bin/load/taskto-load ./cmd/taskto-load
	bin/load/taskto-load -bin bin/load/taskto -commit "$$(git rev-parse --short=12 HEAD)" $(LOAD_ARGS)

# The recovery scenarios (docs/load-testing.md#backup-and-restore): backup size and time, restore
# with verify, the RPO check and the RTO, with the real restic and a repository of its own in a
# temporary directory: `make load-recovery LOAD_ARGS="-data-gib 10"`. It skips with a line without restic.
load-recovery:
	go build -o bin/load/taskto ./cmd/taskto
	go build -o bin/load/taskto-load ./cmd/taskto-load
	bin/load/taskto-load recovery -bin bin/load/taskto -commit "$$(git rev-parse --short=12 HEAD)" $(LOAD_ARGS)

# With the agent runtime, so it needs Node and the agent's dependencies (make install).
dev-server:
	$(PNPM) --filter @taskto/agent build
	go run ./cmd/taskto -insecure-cookies -agent

dev-web:
	$(PNPM) --filter @taskto/web dev
