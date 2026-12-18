#!/bin/sh
# L2: Go on top of L1.
set -eux
curl -fsSL https://go.dev/dl/go1.27.5.linux-arm64.tar.gz | tar -C /usr/local -xz
ln -sf /usr/local/go/bin/go /usr/local/bin/go && ln -sf /usr/local/go/bin/gofmt /usr/local/bin/gofmt
echo go > /etc/layer-l2
