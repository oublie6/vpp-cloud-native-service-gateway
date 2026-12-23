#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
tmp=$(mktemp -d)
trap 'rm -r -- "$tmp"' EXIT
go build -o "$tmp/scale" ./scripts/goal009/scale
for n in 1000 10000 100000; do
  for workers in 1 4; do
    for model in true false; do
      GOMAXPROCS=4 "$tmp/scale" -n "$n" -workers "$workers" -model="$model"
    done
  done
done
