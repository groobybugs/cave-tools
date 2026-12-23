#!/usr/bin/env sh
# Build the release Blood binary at blood/bin/cave-tools-blood. Downloads nothing
# except what the compiler itself needs for the locked packages.
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
if [ -n "${BLOOD_BIN:-}" ]; then
  compiler=$BLOOD_BIN
elif command -v blood >/dev/null 2>&1; then
  compiler=$(command -v blood)
else
  compiler=$HOME/.local/blood/blood
fi
if [ ! -x "$compiler" ]; then
  echo "error: Blood compiler not found (set BLOOD_BIN, see https://github.com/anomalyco/blood)" >&2
  exit 1
fi

out=$ROOT/blood/bin/cave-tools-blood
mkdir -p "$ROOT/blood/bin"
trap 'rm -f "$out.new"' EXIT
cd "$ROOT/blood/cave"
"$compiler" build --release -o "$out.new"
# Rename, never overwrite: running servers keep using the old file.
mv -f "$out.new" "$out"
echo "built: $out"
