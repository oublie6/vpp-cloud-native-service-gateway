#!/usr/bin/env bash
set -euo pipefail
[[ $LAB == /tmp/g9.* && $(kubectl config current-context) == kind-g9 ]]
[[ $(docker info --format '{{.DockerRootDir}}') == "$LAB/docker" ]]
mkdir -p "$LAB/echo"
CGO_ENABLED=0 go build -o "$LAB/echo/server" ./scripts/goal009/echo
go build -o "$LAB/load" ./scripts/goal009/load
go build -o "$LAB/probe" ./scripts/goal009/probe
printf 'FROM scratch\nCOPY server /server\nUSER 65532:65532\nENTRYPOINT ["/server"]\n' >"$LAB/echo/Dockerfile"
docker build --network none -t goal009/echo:dev "$LAB/echo"
kind load docker-image goal009/echo:dev goal009/operator:dev --name g9
kubectl apply -k config/default
kubectl rollout restart -n vpp-system deployment/vpp-operator
kubectl rollout status -n vpp-system deployment/vpp-operator --timeout=150s
