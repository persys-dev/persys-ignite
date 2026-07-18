#!/usr/bin/env sh
# Builds persys-ignite from source and installs it to /usr/local/bin.
#
# Usage (from a clone of this repo):
#   ./scripts/install.sh
#
# No prebuilt releases are published yet, so this always builds from
# source -- it's the one-command equivalent of `make build` +
# `sudo install -m 0755 bin/ignite /usr/local/bin/ignite`, with basic
# sanity checks so failures are clear instead of a raw Go error.
set -eu

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$REPO_ROOT"

if [ ! -f go.mod ] || ! grep -q "module github.com/persys-dev/persys-ignite" go.mod 2>/dev/null; then
	echo "error: run this from a clone of the persys-ignite repo (go.mod not found here)" >&2
	exit 1
fi

if ! command -v go >/dev/null 2>&1; then
	echo "error: Go toolchain not found. Install Go (e.g. 'sudo apt-get install -y golang-go') and re-run." >&2
	exit 1
fi

echo "Building ignite..."
make build

DEST=/usr/local/bin/ignite
if [ -w "$(dirname "$DEST")" ]; then
	install -m 0755 bin/ignite "$DEST"
elif command -v sudo >/dev/null 2>&1; then
	sudo install -m 0755 bin/ignite "$DEST"
else
	echo "error: no write access to $(dirname "$DEST") and no sudo available." >&2
	echo "Run as root, or copy bin/ignite to a directory on your PATH yourself." >&2
	exit 1
fi

echo ""
echo "Installed to $DEST"
"$DEST" version
echo ""
echo "Next: ignite plan   (checks this host and recommends a deployment mode)"
