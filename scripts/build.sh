#!/bin/sh
# Builds the macOS release binaries into dist/, next to a copy of install.sh,
# and packs them as dist/seance-macos.tar.gz (a seance/ folder) with dist/SHA256SUMS.
# VERSION (for example v0.1.0) is stamped into the binaries; `seance version` prints it.
set -eu
cd "$(dirname "$0")/.."
mkdir -p dist
for arch in arm64 amd64; do
	CGO_ENABLED=0 GOOS=darwin GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=${VERSION:-}" -o "dist/seance-darwin-$arch" ./cmd/seance
	echo "built dist/seance-darwin-$arch"
done
cp scripts/install.sh dist/install.sh
# -s puts the files under seance/ in the archive (bsdtar, as shipped with macOS); no macOS metadata goes in.
COPYFILE_DISABLE=1 tar --no-xattrs -czf dist/seance-macos.tar.gz -C dist -s ',^,seance/,' install.sh seance-darwin-arm64 seance-darwin-amd64
(cd dist && shasum -a 256 seance-macos.tar.gz >SHA256SUMS)
echo "packed dist/seance-macos.tar.gz and dist/SHA256SUMS"
