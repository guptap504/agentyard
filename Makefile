# bin/smolmesh is the host binary; bin/linux-arm64/smolmesh is the static guest
# build the daemon mounts read-only at /opt/smolmesh in every agent VM.
VERSION ?= $(shell date -u +%Y%m%d)-dev
LDFLAGS := -X github.com/smolmesh/smolmesh/internal/cli.Version=$(VERSION)

.PHONY: all host guest test vet it clean FORCE

all: host guest

host: bin/smolmesh
guest: bin/linux-arm64/smolmesh

# Build beside the target, then rename: a running daemon keeps its old binary.
bin/smolmesh: FORCE
	go build -ldflags '$(LDFLAGS)' -o $@.new ./cmd/smolmesh && mv -f $@.new $@

bin/linux-arm64/smolmesh: FORCE
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags '-s -w $(LDFLAGS)' -o $@.new ./cmd/smolmesh && mv -f $@.new $@

vet:
	go vet ./...

test:
	go test ./...

# The guest against a real broker socket inside a smolvm VM (needs smolvm and
# the P5 template; see internal/guest/it_test.go).
it: guest
	SMOLMESH_IT=1 go test -count=1 -v -run IT ./internal/guest

clean:
	rm -rf bin

FORCE:
