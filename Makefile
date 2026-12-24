# bin/agentyard is the host binary; bin/linux-arm64/agentyard is the static guest
# build the daemon mounts read-only at /opt/agentyard in every agent VM.
# bin/linux-{arm64,amd64}/agentyard are also what agentyard host add copies to
# a Linux machine (a Linux agentyard is its own guest), and
# bin/windows-amd64/agentyard.exe what it copies to a Windows one.
VERSION ?= $(shell date -u +%Y%m%d)-dev
LDFLAGS := -X github.com/guptap504/agentyard/internal/cli.Version=$(VERSION)

.PHONY: all host guest linux windows gui test vet it e2e e2e-down clean FORCE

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

# The desktop app. gui/ is its own Go module, so cgo and Wails stay out of
# the CLI; it needs Node (npm) for its frontend. On macOS it's
# bin/agentyard.app, with the CLI inside (the app starts the daemon with it)
# and the guest binary in Resources (the daemon mounts it into every VM),
# with the Windows build Add a machine copies to a Windows PC;
# elsewhere bin/agentyard-gui, which finds bin/agentyard beside it.
# The wails3 CLI, at the version gui/go.mod's Wails is: a stamp per
# version, so a checkout that had an older one installs it again.
WAILS_VERSION := v3.2.0
WAILS := gui/.bin/.wails3-$(WAILS_VERSION)
GUI_APP := bin/agentyard.app
gui: host linux windows $(WAILS)
	cd gui && .bin/wails3 generate bindings -clean=true -ts -i >/dev/null
	cd gui/frontend && { test -d node_modules || npm ci --no-audit --no-fund; } && npm run build
	cd gui && go build -tags production -trimpath -ldflags '-w -s $(LDFLAGS)' -o ../bin/agentyard-gui.new . && mv -f ../bin/agentyard-gui.new ../bin/agentyard-gui
ifeq ($(shell uname -s),Darwin)
	rm -rf $(GUI_APP) && mkdir -p $(GUI_APP)/Contents/MacOS $(GUI_APP)/Contents/Resources
	cp gui/build/darwin/Info.plist $(GUI_APP)/Contents/
	cp gui/build/darwin/icons.icns $(GUI_APP)/Contents/Resources/
	cp bin/agentyard-gui bin/agentyard $(GUI_APP)/Contents/MacOS/
	for a in arm64 amd64; do mkdir -p $(GUI_APP)/Contents/Resources/linux-$$a && cp bin/linux-$$a/agentyard $(GUI_APP)/Contents/Resources/linux-$$a/; done
	mkdir -p $(GUI_APP)/Contents/Resources/windows-amd64 && cp bin/windows-amd64/agentyard.exe $(GUI_APP)/Contents/Resources/windows-amd64/
	codesign --force --deep --sign - $(GUI_APP)
	@echo "built $(GUI_APP) (open it, or drag it to /Applications)"
endif

$(WAILS):
	cd gui && GOBIN=$(CURDIR)/gui/.bin go install github.com/wailsapp/wails/v3/cmd/wails3@$(WAILS_VERSION)
	rm -f gui/.bin/.wails3-* && touch $@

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
