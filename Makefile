# From a change to a release:
#   check    make vet test desktop-check   (canvas-check, results-check, it and e2e need more: see each)
#   build    make                          the command: host and guest
#            make linux windows            the builds `agentyard host add` copies
#            make desktop                  the app, to run from here (desktop-run)
#   package  cd desktop && go run ./packaging build -version 0.9.0   (desktop/README.md)
#   update   make update                   newest Go, Go modules and actions, tested:
#            once a month or so, then a release
#   release  push a tag v<version>: .github/workflows/release.yml packages
#            every platform, signs, tests the Windows setup and publishes
#
# bin/agentyard is the host binary; bin/linux-arm64/agentyard is the static guest
# build the daemon mounts read-only at /opt/agentyard in every agent VM.
# bin/linux-{arm64,amd64}/agentyard are also what agentyard host add copies to
# a Linux machine (a Linux agentyard is its own guest), and
# bin/windows-amd64/agentyard.exe what it copies to a Windows one.
VERSION ?= $(shell date -u +%Y%m%d)-dev
LDFLAGS := -X github.com/guptap504/agentyard/internal/cli.Version=$(VERSION)

.PHONY: all host guest linux windows desktop desktop-run desktop-down desktop-check browser-check canvas canvas-check results-check update harnesses test vet it e2e e2e-down clean FORCE

all: host guest

host: bin/agentyard
guest: bin/linux-arm64/agentyard
linux: bin/linux-arm64/agentyard bin/linux-amd64/agentyard
windows: bin/windows-amd64/agentyard.exe

# Build beside the target, then rename: a running daemon keeps its old binary.
bin/agentyard: FORCE
	go build -ldflags '$(LDFLAGS)' -o $@.new ./cmd/agentyard && mv -f $@.new $@

bin/linux-%/agentyard: FORCE
	CGO_ENABLED=0 GOOS=linux GOARCH=$* go build -trimpath -ldflags '-s -w $(LDFLAGS)' -o $@.new ./cmd/agentyard && mv -f $@.new $@

bin/windows-%/agentyard.exe: FORCE
	CGO_ENABLED=0 GOOS=windows GOARCH=$* go build -trimpath -ldflags '-s -w $(LDFLAGS)' -o $@.new ./cmd/agentyard && mv -f $@.new $@

# The desktop app (desktop/, on MyGo): its own Go module, no cgo, and Node
# (npm) only for the canvas's page (canvas, below). bin/agentyard-desktop
# finds bin/agentyard beside it. desktop-run runs it on a mesh of its own in
# DESK_HOME, apart from ~/.agentyard; stop that mesh's daemon with
# `make desktop-down`. On macOS notifications need the packaged app: run from
# here, toasts show.
DESK_HOME ?= $(HOME)/.cache/agentyard-desktop-dev
DESK_ENV = AGENTYARD_HOME=$(DESK_HOME)/mesh SMOLVM_DATA_DIR=$(DESK_HOME)/smolvm AGENTYARD_APP_DIR=$(DESK_HOME)/app AGENTYARD_BIN=$(CURDIR)/bin/agentyard
desktop: host guest canvas
	cd desktop && CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o ../bin/agentyard-desktop .
	@# The browser pane's engine program. Windows' is built with Zig, which that
	@# downloads (or ZIG=<one of yours>).
	cd desktop && go run ./packaging browser ../bin

desktop-run: desktop
	mkdir -p $(DESK_HOME)/mesh $(DESK_HOME)/smolvm $(DESK_HOME)/app
	$(DESK_ENV) bin/agentyard-desktop

desktop-down:
	$(DESK_ENV) bin/agentyard down

# The canvas's page: Excalidraw, built into desktop/ui/canvas/built, which the
# app embeds. Without it the app builds too, and its canvas says so.
CANVAS := desktop/ui/canvas
canvas: $(CANVAS)/built/canvas.html
$(CANVAS)/built/canvas.html: $(wildcard $(CANVAS)/page/src/*) $(addprefix $(CANVAS)/page/,build.mjs canvas.html package.json package-lock.json tsconfig.json)
	cd $(CANVAS)/page && npm ci --no-audit --no-fund && npm run build
	touch $@

# The canvas in this system's real web view, on a fake daemon. Its window
# takes no focus.
canvas-check: canvas
	cd desktop && go run -tags e2e ./ui/canvas/check

# Pages and a PDF as agents publish them, the same way.
results-check:
	cd desktop && go run -tags e2e ./ui/results/check

# Vet, tests, and a build for each platform (Windows without a console).
# The browser's pages in a real window, against a site of its own: needs a
# desktop, and CEF as FRAMEWORK=<"Chromium Embedded Framework.framework", or on
# Windows and Linux the folder Chromium, of agentyard's runtime/browser/VERSION>.
# Linux has one window at a time: one that's behind another isn't drawn.
browser-check: desktop
	cd desktop && CGO_ENABLED=0 go build -trimpath -tags e2e -o ../bin/browser-check ./browser/check
	@d=$$(mktemp -d); b=bin/agentyard-browser; parts="links text rest gestures profiles $(if $(ADS),ads)"; each=:; \
	case "$$(go env GOOS)" in windows) b=$$b.dll; parts="$$parts system";; linux) parts="$$parts system"; each=wait;; esac; for p in $$parts; do mkdir -p $$d/$$p; \
	  (CHECK_ADS="$(ADS)" CHECK_PART=$$p bin/browser-check $$b "$(FRAMEWORK)" $$d/$$p >$$d/$$p.txt 2>&1 || touch $$d/failed) & $$each; done; wait; \
	  cat $$d/*.txt; echo "pictures in $$d"; test ! -e $$d/failed

# The second build has the tags of a packaged app (mygo build).
desktop-check: canvas
	cd desktop && go vet ./... && go vet -tags e2e . ./ui/canvas/check && go test ./...
	cd desktop && for t in darwin/arm64 linux/amd64 windows/amd64; do \
	  CGO_ENABLED=0 GOOS=$${t%/*} GOARCH=$${t#*/} go build -o /dev/null ./... && \
	  CGO_ENABLED=0 GOOS=$${t%/*} GOARCH=$${t#*/} go build -tags mygo_noinspector,mygo_nodownload -o /dev/null . && \
	  CGO_ENABLED=0 GOOS=$${t%/*} GOARCH=$${t#*/} go vet . ./ui/shell ./native && echo "$$t ok" || exit 1; done

# What agentyard is built from, at its newest, and tested. The rest (coding
# agents, smolvm, gVisor, Rex, the devcontainer CLI) looks after itself on each
# machine. It leaves changed files, to look at and commit.
update:
	cd desktop && go run ./packaging update
	$(MAKE) vet test desktop-check
	git status --short

# agentyard's own copy of the coding agents' plugins (internal/harness/scripts),
# from those that are published, or FROM=<a clone of agentyard-harnesses>.
harnesses:
	go run ./internal/harness/publish -copy internal/harness/scripts '$(FROM)'
	git status --short internal/harness/scripts

vet:
	go vet ./...

test:
	go test ./...

# The guest against a real broker socket inside a smolvm VM (needs smolvm and
# the P5 template; see internal/guest/it_test.go).
it: guest
	AGENTYARD_IT=1 go test -count=1 -v -run IT ./internal/guest

# Scenario 1 end to end, for real: two agents (haiku), a throwaway Rex server
# and AGENTYARD_HOME=/tmp/e2e-sm. Uses your Claude subscription (~25 turns a
# run). E2E_RUNS=3 by default; logs in e2e/logs/.
E2E_RUNS ?= 3
e2e: host guest
	e2e/setup.sh && e2e/series.sh run $(E2E_RUNS)

e2e-down:
	e2e/down.sh

clean:
	rm -rf bin

FORCE:
