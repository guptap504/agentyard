#!/bin/sh
# P16 setup on the Linux test host, as the ssh user, no root. Run from the Mac:
#   (cd spikes/16-gvisor && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o bin/g16-arm64 ./g16)
#   ssh orb mkdir -p agentyard-spikes/gvisor/bin
#   scp bin/g16-arm64 orb:agentyard-spikes/gvisor/bin/g16
#   scp *.sh mkbundle.py orb:agentyard-spikes/gvisor/
#   ssh orb agentyard-spikes/gvisor/setup.sh
# Fills: bin/runsc (+ gvisor-bin/), images/golang (rootfs), layers/{claude,node,rex},
# gomodcache, ws/proj/{agentyard,prom,hello,npmtest}, g16bin/. Every download is checksum-verified.
set -eu
cd "$(dirname "$0")"
mkdir -p dl bin layers g16bin ws/proj ws/other logs
cp bin/g16 g16bin/g16

# 1. gVisor: the release is a tarball now (runsc + gvisor-bin/), there is no bare runsc object.
U=https://storage.googleapis.com/gvisor/releases/release/latest/$(uname -m)
curl -fsSL -o dl/gvisor.tar.zstd $U/gvisor.tar.zstd
curl -fsSL -o dl/gvisor.tar.zstd.sha512 $U/gvisor.tar.zstd.sha512
(cd dl && sha512sum -c gvisor.tar.zstd.sha512)
# No zstd binary on orb: Python 3.14's compression.zstd unpacks it (the product would do this in Go).
python3 -I -c '
import tarfile
from compression import zstd
with zstd.open("dl/gvisor.tar.zstd") as f, tarfile.open(fileobj=f, mode="r|") as t:
    t.extractall("bin", filter="data")'
bin/runsc --version

# 2. A Debian trixie rootfs with Go 1.27.5, git and curl, pulled with no docker and no root.
bin/g16 pull golang:1.27-trixie images/golang

# 3. Claude Code native binary (the installer's own manifest and checksum, without running the installer).
B=https://downloads.claude.ai/claude-code-releases
v=$(curl -fsSL $B/latest)
curl -fsSL -o dl/claude-manifest.json $B/$v/manifest.json
sum=$(python3 -I -c 'import json;print(json.load(open("dl/claude-manifest.json"))["platforms"]["linux-arm64"]["checksum"])')
mkdir -p layers/claude && curl -fsSL -o layers/claude/claude $B/$v/linux-arm64/claude
echo "$sum  layers/claude/claude" | sha256sum -c - && chmod +x layers/claude/claude

# 4. Node LTS (for the npm workload).
nv=$(curl -fsSL https://nodejs.org/dist/index.json | python3 -I -c 'import json,sys; print([r for r in json.load(sys.stdin) if r["lts"]][0]["version"])')
mkdir -p dl/node && (cd dl/node && curl -fsSLO https://nodejs.org/dist/$nv/node-$nv-linux-arm64.tar.xz -fsSLO https://nodejs.org/dist/$nv/SHASUMS256.txt \
  && grep " node-$nv-linux-arm64.tar.xz\$" SHASUMS256.txt | sha256sum -c -)
python3 -I -c "import tarfile; tarfile.open('dl/node/node-$nv-linux-arm64.tar.xz').extractall('layers/nodetmp', filter='tar')"
rm -rf layers/node && mv layers/nodetmp/node-$nv-linux-arm64 layers/node && rmdir layers/nodetmp

# 5. Rex 1.0.1 (the version and sha internal/spec/template.go pins), unpacked, not installed.
mkdir -p dl/rex && curl -fsSL -o dl/rex/rex_1.0.1_arm64.deb https://pkgs.superlogical.com/rex/apt/pool/main/r/rex/rex_1.0.1_arm64.deb
echo "17e27134ab9568cac696ab0661597b4d7789d606fb035dc684b6e2d9e86f280a  dl/rex/rex_1.0.1_arm64.deb" | sha256sum -c -
rm -rf layers/rex && dpkg-deb -x dl/rex/rex_1.0.1_arm64.deb layers/rex

# 6. Workloads. agentyard's source comes from the Mac:
#   git archive --format=tar HEAD -- go.mod go.sum cmd internal | ssh orb 'mkdir -p ~/agentyard-spikes/gvisor/ws/proj/agentyard && tar -C ~/agentyard-spikes/gvisor/ws/proj/agentyard -xf -'
echo "hello from proj" > ws/proj/README; echo "other project" > ws/other/NOTE
if [ -d ws/proj/agentyard ]; then
  (export PATH=$PWD/images/golang/usr/local/go/bin:$PATH GOROOT=$PWD/images/golang/usr/local/go GOMODCACHE=$PWD/gomodcache GOTOOLCHAIN=local GOFLAGS=-mod=mod
   cd ws/proj/agentyard && go mod download)
fi
mkdir -p ws/proj/hello ws/proj/npmtest
cat > ws/proj/hello/main.go <<'EOF'
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
)

func main() {
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"hello": r.URL.Path})
	})
	fmt.Println("listening")
	_ = http.ListenAndServe("127.0.0.1:0", nil)
}
EOF
printf 'module hello\n\ngo 1.27\n' > ws/proj/hello/go.mod
cat > ws/proj/npmtest/package.json <<'EOF'
{"name":"npmtest","version":"1.0.0","private":true,
 "dependencies":{"express":"^5.1.0","lodash":"^4.17.21","typescript":"^5.9.0","eslint":"^9.30.0","zod":"^4.0.0"}}
EOF
[ -d ws/proj/prom ] || ./nat.sh bash -c "cd /workspace && time git clone -q https://github.com/prometheus/prometheus.git prom"
echo "setup done"
