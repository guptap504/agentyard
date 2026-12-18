#!/bin/sh
# L2: Node on top of L1.
set -eux
curl -fsSL https://nodejs.org/dist/v26.15.1/node-v26.15.1-linux-arm64.tar.gz | tar -C /usr/local --strip-components=1 --exclude='*.md' --exclude=LICENSE -xz
echo node > /etc/layer-l2
