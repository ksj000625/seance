#!/bin/sh
# Builds the macOS release binaries into dist/, next to a copy of install.sh.
set -eu
cd "$(dirname "$0")/.."
mkdir -p dist
for arch in arm64 amd64; do
	CGO_ENABLED=0 GOOS=darwin GOARCH=$arch go build -trimpath -ldflags "-s -w" -o "dist/seance-darwin-$arch" ./cmd/seance
	echo "built dist/seance-darwin-$arch"
done
cp scripts/install.sh dist/install.sh
