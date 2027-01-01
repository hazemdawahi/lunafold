# Lunafold build and test targets (contracts/architecture.md §4.1). The commands come from the components' build
# reports (docs/build/*.md); docs/integration/ci.md lists what each target runs and its last results.
#
#   make test          every test target: contracts app router web providers machine setup e2e
#   make chaos         the chaos suite (e2e/chaos, e2e/stress, docs/chaos/REPORT.md); not part of make test. With
#                      SESSIONS=on the files about Lunafold's own sessions
#   make e2e-part      the end to end tests that E2E_TESTS names, with SESSIONS=on those about Lunafold's own sessions
#   make lane-clock    one lane of the nightly run (docs/integration/nightly.md), also lane-full, lane-last-release
#                      and lane-real; not part of make test
#   make hostile       a hub that lies to the machines (e2e/hostile), about 20 minutes; not part of make test. With RED=1 the
#                      attacks that still get through (e2e/hostile/red.ts) fail as they stand
#   make ordinary      ordinary files without an agent, Git or a project (e2e/ordinary), a few minutes; not part of make test
#   make binaries      lunafold for linux/arm64 and linux/amd64 (machine/dist/linux-<arch>/lunafold, where
#                      machine/Dockerfile reads them) and, on a macOS host, darwin/arm64 and darwin/amd64
#                      (dist/darwin-<arch>/lunafold); the fake ACP agent for this host (bin/fake-acp-agent)
#   make web-build     the web page (router/web/dist)
#   make demo          the app to try in a browser, with the tests' hub inside the page (site/demo/, not in git)
#   make demo-check    the demo built into router/web/dist-demo and tried in Chromium and WebKit. CI runs it; make test
#                      does not
#   make image         the local machine image $(IMAGE) with the real linux binary
#   make docs          the website's docs (site/docs/, site/llms.txt, site/llms-full.txt) from docs/guide/
#   make docs-check    writes nothing; fails when a generated file is stale, a link is broken or a page breaks a
#                      writing rule (tools/docs/build.mjs). CI runs it; make test does not
#   make agents        the next list of agents from the registry and the results in $(AGENTS) (docs/integration/agents.md)
#   make agents-check  the test of every agent of the list, in containers on this computer
#   make agents-test   the tests of the programs that make the list (tools/agents/); part of make contracts
#
# Variables: VERSION (main.version of the binaries, version label of the image), IMAGE, LUNAFOLD_TEST_IMAGE and
# LUNAFOLD_TEST_PREFIX (Docker names the machine and deploy tests use), LUNAFOLD_TEST_OWN_SERVER (1, the default, runs
# the own-server tests with the image tests; 0 leaves them out), GO, GOFMT, NPM, DOCKER.
# There is no router bundle target: wrangler bundles only through `wrangler deploy --dry-run` (`wrangler build` runs
# the same command), which release.yml's package job runs.

GO ?= go
GOFMT ?= gofmt
NPM ?= npm
DOCKER ?= docker
VERSION ?= 0.0.0-dev
IMAGE ?= lunafold-machine:dev
LUNAFOLD_TEST_IMAGE ?= lunafold-machine:test
LUNAFOLD_TEST_PREFIX ?= lunafold-test-
LUNAFOLD_TEST_OWN_SERVER ?= 1
# A server whose sh and tools are busybox, for install.sh.
BUSYBOX_TEST_IMAGE ?= alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f
# The servers whose shells run the host's own pieces, and what reads the shell scripts (deploy/test).
PIECE_TEST_IMAGES ?= $(BUSYBOX_TEST_IMAGE) debian:trixie-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979
SHELLCHECK_TEST_IMAGE ?= koalaman/shellcheck:stable@sha256:c9a9cafadb136460fb5a362f6d111427486be1762adb3493d80a56a53c1cc00f
export LUNAFOLD_TEST_IMAGE LUNAFOLD_TEST_PREFIX LUNAFOLD_TEST_OWN_SERVER

HOST_OS := $(shell uname -s)

# app/cmd/lunafold kept a stub behind the build tag lunafold_wire until the wiring landed (docs/build/A3.md). No file
# there carries the constraint now, so WIRE_TAG is empty and no tag is passed; machine/Dockerfile and
# machine/test/run.sh make the same check.
WIRE_TAG := $(if $(shell grep -l '^//go:build lunafold_wire$$' app/cmd/lunafold/*.go 2>/dev/null),lunafold_wire)
GO_TAGS := $(if $(WIRE_TAG),-tags $(WIRE_TAG))
# Darwin builds also carry the menu bar item (cgo; docs/integration/decisions-machine.md #55).
TRAY_TAGS := $(strip $(WIRE_TAG) lunafold_tray)
GO_LDFLAGS := -s -w -X main.version=$(VERSION)

# gofmt -l over a directory; fails listing the files that need formatting.
gofmt_check = files=$$($(GOFMT) -l $(1)) && \
	if [ -n "$$files" ]; then printf 'gofmt: not formatted:\n%s\n' "$$files" >&2; exit 1; fi

NODE_PACKAGES := contracts/ts router router/web providers setup e2e tools/docs

.PHONY: test contracts contracts-go contracts-ts app app-fmt app-vet app-vet-windows app-test app-build router web \
	web-build demo demo-check providers machine machine-image-test machine-server-test deploy-test setup e2e e2e-part \
	chaos lane-clock lane-full lane-last-release lane-real lane-list-storm hostile ordinary \
	binaries binaries-darwin binaries-linux binaries-windows fake-acp-agent image docs docs-check agents agents-check agents-test

test: contracts app router web providers machine setup e2e

# npm ci only when node_modules is missing or older than the lockfile (npm ci rewrites node_modules/.package-lock.json).
$(NODE_PACKAGES:%=%/node_modules/.package-lock.json): %/node_modules/.package-lock.json: %/package-lock.json
	cd $* && $(NPM) ci $(if $(filter setup,$*),--ignore-scripts)

contracts: contracts-go contracts-ts agents-test

# Go wire types, seam interfaces and fakes (app/internal/contract). -count=1: the tests read files outside the Go module,
# and Go's cache of test results does not see a change there.
contracts-go:
	cd app && $(GO) vet ./internal/contract/... && $(GO) test -count=1 ./internal/contract/...

# JSON Schemas, examples, TypeScript types and the FilesService fake (contracts/ts).
contracts-ts: contracts/ts/node_modules/.package-lock.json
	cd contracts/ts && $(NPM) test

# A1 sync, A2 agent state and Claude adapter, A3 runtime and CLI.
app: app-fmt app-vet app-vet-windows app-test app-build

app-fmt:
	@cd app && $(call gofmt_check,.)

# go vet for darwin and linux, each also with the tags that swap files (the wiring, the menu bar item). Cross-OS vet
# runs without cgo, so a Linux host leaves the darwin menu bar item (cgo only) to the macOS job.
DARWIN_VET_TAGS := $(if $(filter Darwin,$(HOST_OS)),$(TRAY_TAGS),$(WIRE_TAG))

app-vet:
	cd app && GOOS=darwin $(GO) vet ./... && GOOS=darwin $(GO) vet -tags '$(DARWIN_VET_TAGS)' ./...
	cd app && GOOS=linux $(GO) vet ./... && GOOS=linux $(GO) vet -tags '$(TRAY_TAGS)' ./...

# The code and the tests type-checked for a Windows PC (DECISIONS D-420). Nothing here runs on Windows.
app-vet-windows:
	cd app && for arch in amd64 arm64; do \
		GOOS=windows GOARCH=$$arch $(GO) vet ./... && \
			GOOS=windows GOARCH=$$arch $(GO) vet -tags '$(TRAY_TAGS)' ./... || exit 1; \
	done

# Two rounds: the packages of the second one write gigabytes, and beside them every small save of the others waits for
# the disk. RACE= leaves the race detector out, for a slow machine beside one that has it on.
# APP_PART=files is the file sync and that second round, APP_PART=projects what works with git and gets projects ready, and
# APP_PART=rest all others. files-1 to files-4 share files by the names of the file sync's tests: like APP_ONE with that second
# round (tools/windows/tests.ps1 has the same cut), like APP_TWO, all others, and like APP_FOUR, which start git most of the
# time. So slow machines share the work. APP_PART=others is all but files, for two machines.
RACE ?= -race
APP_PART ?=
APP_TIMEOUT ?= 25m
# Go 1.27.5 can stand still for up to a minute at a garbage collection (app/internal/proc/awake.go). With this setting its
# watcher never sleeps, so a test program does not. It would print a line every 24 days. It goes with Go 1.27.6.
APP_TEST := env GODEBUG=schedtrace=2147483647 $(GO) test $(RACE) -count=1 -timeout $(APP_TIMEOUT)
APP_DISK := /internal/data$$|/internal/data/|/internal/runtime/datapipe$$
APP_PROJECTS := /internal/(copies|gitwork|cowcopy|projectenv)($$|/)
APP_ONE := Test[SW]
APP_TWO := Test[A-F]
APP_FOUR := TestG

app-test:
ifneq ($(filter files files-1 files-2 files-3 files-4,$(APP_PART)),)
	cd app && $(APP_TEST) $(if $(filter files-1,$(APP_PART)),-run '$(APP_ONE)') $(if $(filter files-2,$(APP_PART)),-run '$(APP_TWO)') $(if $(filter files-3,$(APP_PART)),-skip '$(APP_ONE)|$(APP_TWO)|$(APP_FOUR)') $(if $(filter files-4,$(APP_PART)),-run '$(APP_FOUR)') ./internal/sync/
else ifeq ($(APP_PART),projects)
	cd app && $(GO) list ./... | grep -E '$(APP_PROJECTS)' | xargs $(APP_TEST)
else
	cd app && $(GO) list ./... | grep -vE '$(APP_DISK)$(if $(filter rest,$(APP_PART)),|$(APP_PROJECTS))$(if $(filter rest others,$(APP_PART)),|/internal/sync$$)' | xargs $(APP_TEST)
	$(if $(WIRE_TAG),cd app && $(APP_TEST) $(GO_TAGS) ./cmd/lunafold/)
endif
ifeq ($(filter files-2 files-3 files-4 rest projects others,$(APP_PART)),)
	cd app && $(GO) list ./... | grep -E '$(APP_DISK)' | xargs $(APP_TEST)
endif

app-build:
	cd app && $(GO) build $(GO_TAGS) ./...

# B1 router and B3 WebDAV (router/src/webdav): typecheck, then every vitest file.
router: router/node_modules/.package-lock.json
	cd router && $(NPM) run typecheck && $(NPM) test

# B2 web page: xlsx source check, typecheck, unit tests, build, then the browser tests against the build.
web: router/web/node_modules/.package-lock.json
	cd router/web && $(NPM) run check:xlsx && $(NPM) run typecheck && $(NPM) test && $(NPM) run build
	cd router/web && ./node_modules/.bin/playwright install chromium webkit && $(NPM) run e2e

web-build: router/web/node_modules/.package-lock.json
	cd router/web && $(NPM) run build

# The app with the browser tests' hub in the page (router/web/demo/, contracts/DECISIONS.md section 87).
demo: router/web/node_modules/.package-lock.json
	cd router/web && node demo/build.mjs && node demo/check.mjs

demo-check: router/web/node_modules/.package-lock.json
	cd router/web && node demo/build.mjs --check && node demo/check.mjs --check
	cd router/web && ./node_modules/.bin/playwright install chromium webkit && \
		./node_modules/.bin/playwright test --config demo/playwright.config.ts

# C1 fly, own and local providers.
providers: providers/node_modules/.package-lock.json
	cd providers && $(NPM) test

# C1 machine image and deploy files.
machine: machine-image-test deploy-test

# Builds the image with the real runner (linux binaries from app/) for this host's architecture as
# $(LUNAFOLD_TEST_IMAGE), then runs the image tests; their router fixture runs router/'s wrangler through the e2e
# harness library (machine/test/router/fixture.ts), on LUNAFOLD_TEST_ROUTER_PORT (default 18960) and the next port.
# With LUNAFOLD_TEST_OWN_SERVER=1 they include the own-server tests (TestAddServer,
# TestOwnServerLatePaths and TestOwnServer, each with a hub on the two ports after those): setup's own code installs the
# machine over SSH on a local Linux server in Docker with its own Docker daemon (machine/test/serverbox), about half an
# hour more. They need ssh, ssh-keygen and
# either Docker Desktop or the Docker engine of this Linux computer, with the containerd image store (as deploy-test's
# live install); with another Docker they skip themselves and say why. The server is as people get it: without sessions of
# our own it fetches no agent. LUNAFOLD_TEST_SESSIONS=on has them, and only then the tests of an agent on it run.
machine-image-test: router/node_modules/.package-lock.json e2e/node_modules/.package-lock.json setup/node_modules/.package-lock.json
	sh machine/test/run.sh

# The own-server tests alone, after the same builds.
machine-server-test: router/node_modules/.package-lock.json e2e/node_modules/.package-lock.json setup/node_modules/.package-lock.json
	sh machine/test/run.sh --own-server

# install.sh tests, with the dash variants in the test image, those of an add in Alpine too, and a live install of the
# test image. The live install pins the image as <name>:<tag>@<image id>, which only the containerd image store resolves;
# elsewhere TestLiveInstall skips.
deploy-test: machine-image-test
	@cd deploy/test && $(call gofmt_check,.)
	cd deploy/test && $(GO) vet ./...
	cd deploy/test && id=$$($(DOCKER) image inspect --format '{{.Id}}' '$(LUNAFOLD_TEST_IMAGE)') && \
		live='$(LUNAFOLD_TEST_IMAGE)'"@$$id" && \
		if ! $(DOCKER) image inspect "$$live" >/dev/null 2>&1; then \
			echo "deploy-test: this Docker image store does not resolve $$live; TestLiveInstall skips" >&2; live=; fi && \
		DEPLOY_TEST_SHELL_IMAGE='$(LUNAFOLD_TEST_IMAGE)' DEPLOY_TEST_BUSYBOX_IMAGE='$(BUSYBOX_TEST_IMAGE)' \
		DEPLOY_TEST_PIECE_IMAGES='$(PIECE_TEST_IMAGES)' DEPLOY_TEST_SHELLCHECK_IMAGE='$(SHELLCHECK_TEST_IMAGE)' \
		DEPLOY_TEST_LIVE_IMAGE="$$live" $(GO) test -race -count=1 -timeout 30m ./...

# C2 setup CLI (npm package lunafold): typecheck and tests, then the bundle (setup/dist/).
setup: setup/node_modules/.package-lock.json
	cd setup && $(NPM) test && $(NPM) run build

# End-to-end harness (e2e/, docs/integration/harness.md). It runs router/'s wrangler with the built web page as the
# router's assets, and builds its own lunafold and fake ACP agent from app/ unless LUNAFOLD_E2E_BIN_DIR names them.
# A computer that joins runs setup's own code. First as people get it, then what sleeps in this version, then sessions of our
# own (e2e/src/position.ts).
e2e: e2e/node_modules/.package-lock.json router/node_modules/.package-lock.json setup/node_modules/.package-lock.json web-build
	cd e2e && ./node_modules/.bin/playwright-core install chromium webkit && \
		LUNAFOLD_E2E_SESSIONS=off $(NPM) test && LUNAFOLD_E2E_SESSIONS=awake $(NPM) test && \
		LUNAFOLD_E2E_SESSIONS=on $(NPM) test

# A part of it, and the chaos suite, run in one position: as people get it, with SESSIONS=awake the files about what sleeps
# in this version (contracts/launch.md), or with SESSIONS=on those about sessions of our own. E2E_TESTS and CHAOS_TESTS are
# what stands behind `npm test --`: names of files, and options of vitest.
e2e-part chaos hostile: SESSIONS ?= $(or $(LUNAFOLD_E2E_SESSIONS),off)
# With BIG_FILES=on the files about the separate way for very large files, which people do not get.
e2e-part chaos: BIG_FILES ?= $(or $(LUNAFOLD_E2E_BIG_FILES),off)
e2e-part chaos: e2e/node_modules/.package-lock.json router/node_modules/.package-lock.json setup/node_modules/.package-lock.json web-build

e2e-part:
	cd e2e && LUNAFOLD_E2E_BIG_FILES=$(BIG_FILES) LUNAFOLD_E2E_SESSIONS=$(SESSIONS) $(NPM) test -- $(E2E_TESTS)

# Chaos suite (e2e/chaos, e2e/stress, docs/chaos/REPORT.md): faults injected into the same harness's stacks (sleep,
# network loss, frozen and killed processes, a TCP fault proxy, failed machine starts), and the storm with its fixed
# seed. Its files run one after another for about 75 minutes, so make test leaves it out. Same ports and variables as e2e.
chaos:
	cd e2e && LUNAFOLD_E2E_BIG_FILES=$(BIG_FILES) LUNAFOLD_E2E_SESSIONS=$(SESSIONS) $(NPM) run test:chaos -- $(CHAOS_TESTS)

# The hostile hub (e2e/hostile): the real programs behind a hub that changes, repeats, hides and invents what it says. Same
# ports and variables as e2e. HOSTILE_TESTS names files, and options of vitest. With SESSIONS=awake the attacks on what sleeps.
hostile: e2e/node_modules/.package-lock.json router/node_modules/.package-lock.json setup/node_modules/.package-lock.json web-build
	cd e2e && LUNAFOLD_E2E_RED=$(RED) LUNAFOLD_E2E_SESSIONS=$(SESSIONS) $(NPM) run test:hostile -- $(HOSTILE_TESTS)

# The lanes of the nightly run beside the chaos suite (e2e/lanes, docs/integration/nightly.md): a device with a wrong
# clock; a full disk (on Linux it needs sudo without a password) and a full router; the newest release beside this tree
# (it needs the tags); the scripts for real machines (e2e/real) against stand-ins. Same ports and variables as e2e.
lane-clock lane-full lane-last-release lane-real: e2e/node_modules/.package-lock.json router/node_modules/.package-lock.json \
	setup/node_modules/.package-lock.json web-build

lane-clock:
	cd e2e && LUNAFOLD_E2E_SESSIONS=off $(NPM) run test:lanes -- lanes/clock.test.ts && \
		LUNAFOLD_E2E_SESSIONS=on $(NPM) run test:lanes -- lanes/clock.test.ts

# Vitest says nothing about a file that is gone while it finds the other one: ls does.
lane-full:
	cd e2e && ls lanes/full-disk.test.ts lanes/full-router.test.ts && \
		LUNAFOLD_E2E_SESSIONS=off $(NPM) run test:lanes -- lanes/full-disk.test.ts lanes/full-router.test.ts

lane-last-release:
	cd e2e && LUNAFOLD_E2E_SESSIONS=off $(NPM) run test:lanes -- lanes/last-release.test.ts && \
		LUNAFOLD_E2E_SESSIONS=on $(NPM) run test:lanes -- lanes/last-release.test.ts

lane-real:
	cd e2e && LUNAFOLD_E2E_SESSIONS=off $(NPM) run test:real

# A server with a list of projects, which nobody has at the launch (DECISIONS D-1369). Each night has seeds of its own.
lane-list-storm:
	cd app && LUNAFOLD_TEST_LIST_STORM=1 LUNAFOLD_TEST_STORM=10m LUNAFOLD_TEST_SEED=$(or $(LUNAFOLD_LANE_SEED),1)00000 \
		$(GO) test -count=1 -v -timeout 30m -run '^TestServerProjectsListStorm$$' ./internal/sync/

# Ordinary files (e2e/ordinary): a computer without Git and without an agent, a new one while the old one is off, and the two
# limits. About four minutes. Same ports and variables as e2e. ORDINARY_TESTS names files, and options of vitest.
ordinary: e2e/node_modules/.package-lock.json router/node_modules/.package-lock.json setup/node_modules/.package-lock.json web-build
	cd e2e && LUNAFOLD_E2E_SESSIONS=off LUNAFOLD_E2E_RED=$(RED) $(NPM) run test:ordinary -- $(ORDINARY_TESTS)

# The website's docs, generated from docs/guide/ by tools/docs/build.mjs (one pinned dependency, marked).
docs: tools/docs/node_modules/.package-lock.json
	node tools/docs/build.mjs

docs-check: tools/docs/node_modules/.package-lock.json
	node tools/docs/build.mjs --check

# The list of agents (contracts/agent-profiles.md §11). AGENTS is a folder with candidate/, made here when it is missing,
# results/, and when there are any before/, the results of the night before, and job/, what the real job saw. No agent starts
# in `agents`.
AGENTS ?= dist/agents

agents:
	@mkdir -p '$(AGENTS)/results'
	@[ -d '$(AGENTS)/candidate' ] || node tools/agents/refresh.mjs --out '$(AGENTS)/candidate' >&2
	@node tools/agents/merge.mjs --candidate '$(AGENTS)/candidate' --results '$(AGENTS)/results' \
		$(foreach more,before job,$(if $(wildcard $(AGENTS)/$(more)),--$(more) '$(AGENTS)/$(more)')) --write

agents-check:
	@mkdir -p '$(AGENTS)/results'
	sh tools/agents/box.sh --out '$(AGENTS)/results/here.json'

agents-test:
	node --test 'tools/agents/*.test.mjs'

ifeq ($(HOST_OS),Darwin)
binaries: binaries-darwin binaries-linux fake-acp-agent

# Darwin builds use cgo (A1's FSEvents watcher, A3's IOKit power events, the menu bar item) and release.yml's
# deployment target.
binaries-darwin:
	cd app && for arch in arm64 amd64; do \
		CGO_ENABLED=1 GOOS=darwin GOARCH=$$arch MACOSX_DEPLOYMENT_TARGET=13.0 $(GO) build -trimpath -tags '$(TRAY_TAGS)' \
			-ldflags '$(GO_LDFLAGS)' -o ../dist/darwin-$$arch/lunafold ./cmd/lunafold || exit 1; \
	done
else
binaries: binaries-linux fake-acp-agent
	@echo "binaries: darwin/arm64 and darwin/amd64 need a macOS host (cgo); not built here"

binaries-darwin:
	@echo "binaries-darwin: needs a macOS host (cgo)" >&2; exit 1
endif

binaries-linux:
	cd app && for arch in arm64 amd64; do \
		CGO_ENABLED=0 GOOS=linux GOARCH=$$arch $(GO) build -trimpath $(GO_TAGS) \
			-ldflags '$(GO_LDFLAGS)' -o ../machine/dist/linux-$$arch/lunafold ./cmd/lunafold || exit 1; \
	done

# Both programs of a PC, as release.yml builds them, but not signed: to try on a PC of one's own.
binaries-windows:
	cd app && for arch in arm64 amd64; do \
		for name in lunafold lunafoldw; do \
			quiet=; if [ $$name = lunafoldw ]; then quiet=-H=windowsgui; fi; \
			CGO_ENABLED=0 GOOS=windows GOARCH=$$arch $(GO) build -trimpath -tags '$(TRAY_TAGS)' \
				-ldflags "$(GO_LDFLAGS) $$quiet" -o ../dist/windows-$$arch/$$name.exe ./cmd/lunafold || exit 1; \
		done; \
	done

# A2's fake ACP agent for this host: LUNAFOLD_ACP_AGENT_COMMAND='["<repo>/bin/fake-acp-agent"]'.
fake-acp-agent:
	cd app && $(GO) build -trimpath -o ../bin/fake-acp-agent ./cmd/fake-acp-agent

# The machine image with the real linux binary for the Docker host's architecture; checks that the image runs it.
image: binaries-linux
	arch=$$($(DOCKER) version --format '{{.Server.Arch}}') && \
		$(DOCKER) buildx build -f machine/Dockerfile --platform "linux/$$arch" --build-arg LUNAFOLD_VERSION='$(VERSION)' \
			--load -t '$(IMAGE)' .
	out=$$($(DOCKER) run --rm --name '$(LUNAFOLD_TEST_PREFIX)image-version' --entrypoint lunafold '$(IMAGE)' version) && \
		[ "$$out" = 'lunafold $(VERSION)' ] || { echo "image: $(IMAGE) printed '$$out', want 'lunafold $(VERSION)'" >&2; exit 1; }
