#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
export GOTOOLCHAIN=go1.26.9
ctx=$(mktemp -d)
trap 'rm -r -- "$ctx"' EXIT
mkdir "$ctx/src" "$ctx/tmp"
cp Dockerfile "$ctx"
cp -r go.mod go.sum api internal cmd "$ctx/src/"
cp -r "$(go env GOROOT)" "$ctx/sdk"
go mod vendor -o "$ctx/src/vendor"
docker build --network none -t "${IMAGE:-goal009/operator:dev}" "$ctx"
