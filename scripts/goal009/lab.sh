#!/usr/bin/env bash
# 仅使用已加载的节点镜像，实验集群和其 dockerd 运行于临时 namespace。
set -euo pipefail
cd "$(dirname "$0")/../.."
export PATH="$HOME/go/bin:$PATH" GOTOOLCHAIN=go1.26.9
[[ $EUID == 0 && -c /dev/net/tun && -c /dev/vhost-net ]]
docker image inspect kindest/node:v1.33.1 >/dev/null
go list -deps -test ./... >/dev/null
d=$(mktemp -d /tmp/g9.XXXXXXXX)
cleanup(){
  touch "$d/stop"
  if [[ -n ${child:-} ]]; then
    wait "$child" || { cat "$d/cluster.log" >&2; echo "inspect $d" >&2; return 1; }
  fi
  if [[ -e $d/pid && -d /proc/$(cat "$d/pid") ]]; then
    echo "sandbox still running: $d" >&2
    return 1
  fi
  rm -r --one-file-system -- "$d"
}
trap cleanup EXIT
docker save kindest/node:v1.33.1 -o "$d/node.tar"
unshare -nm bash -s -- "$d" <scripts/goal009/sandbox.sh >"$d/cluster.log" 2>&1 &
child=$!
for i in {1..600}; do
  [[ -f $d/ready ]] && break
  kill -0 "$child"
  sleep 1
done
[[ -f $d/ready ]]
inside(){ bash scripts/goal009/enter.sh "$d" "$@"; }
inside kubectl wait --for=condition=Ready nodes --all --timeout=180s
inside bash scripts/goal009/build.sh
inside bash scripts/goal009/prepare.sh
inside python3 -Bu scripts/goal009/demo.py
inside python3 -Bu scripts/goal009/outage.py
if [[ ${COMPARE:-0} == 1 ]]; then inside python3 -Bu scripts/goal009/compare.py; fi
remaining=$(inside kubectl get vppservices -A -o name)
[[ -z $remaining ]]
for result in "$d"/*.json; do
  case "$result" in */flows.json|*/outage.json|*/comparison.json) cat "$result"; echo;; esac
done
[[ ! -e $d/device/api.sock ]]
