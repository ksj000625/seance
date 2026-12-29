#!/bin/sh
# Installs seance from the binary next to this script into ~/.local/bin, then runs `seance install`.
set -eu
here=$(cd "$(dirname "$0")" && pwd)

arch=$(uname -m)
# A shell under Rosetta reports x86_64 on Apple silicon; install the native binary anyway.
if [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || echo 0)" = 1 ]; then
	arch=arm64
fi
case $arch in
arm64) ;;
x86_64) arch=amd64 ;;
*)
	echo "install: unsupported architecture: $arch" >&2
	exit 1
	;;
esac

src=$here/seance-darwin-$arch
if [ ! -f "$src" ]; then
	echo "install: $src not found (run scripts/build.sh, then dist/install.sh)" >&2
	exit 1
fi

bin=$HOME/.local/bin
mkdir -p "$bin"
# Copy then rename, so a sync that launchd starts meanwhile never runs a half-written binary.
cp "$src" "$bin/.seance.tmp"
chmod +x "$bin/.seance.tmp"
xattr -d com.apple.quarantine "$bin/.seance.tmp" 2>/dev/null || true
mv -f "$bin/.seance.tmp" "$bin/seance"
echo "copied $src to $bin/seance"

"$bin/seance" install "$@"

case ":$PATH:" in
*":$bin:"*) ;;
*) echo "note: $bin is not on PATH. Add it with: echo 'export PATH=\"\$HOME/.local/bin:\$PATH\"' >> ~/.zshrc" ;;
esac
