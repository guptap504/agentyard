#!/bin/sh
# Builds host and guest binaries into ./bin
set -eu
cd "$(dirname "$0")"
mkdir -p bin
rm -f bin/*  # unlink, so running copies keep their inode
go build -o bin/shim-darwin ./cmd/shim
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o bin/shim-linux-arm64 ./cmd/shim
go build -o bin/brokerstub ./cmd/brokerstub
go build -o bin/mcpclient ./cmd/mcpclient
ls -l bin
