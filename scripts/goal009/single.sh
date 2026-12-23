#!/usr/bin/env bash
set -euo pipefail
export GOMAXPROCS=4
d=$(mktemp -d)
trap 'rm -r -- "$d"' EXIT
go build -o "$d/scale" ./scripts/goal009/scale
for n in 64 256 1024 4096; do
  for w in 1 4; do "$d/scale" -single -n "$n" -workers "$w"; done
done
