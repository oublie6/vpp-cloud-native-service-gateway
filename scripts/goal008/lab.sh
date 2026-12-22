#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
: "${KUBEBUILDER_ASSETS:?envtest 1.36.2 required}"
[[ $EUID == 0 && -x $KUBEBUILDER_ASSETS/kube-apiserver ]]
[[ $(dpkg-query -W -f='${Version}' vpp) == 24.10* ]]
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
go test -c -tags goal008 -o "$tmp/lab" ./internal/controller
cd internal/controller
# 所有 TAP、路由和进程仅在临时 namespace 内存在。退出时由 PID namespace 兜底。
unshare --net --mount --pid --fork --kill-child --mount-proc bash -ec '
  mount -t tmpfs tmpfs /dev/shm
  ip link set lo up
  unset HTTP_PROXY HTTPS_PROXY ALL_PROXY http_proxy https_proxy all_proxy
  exec "$1" -test.v -test.timeout=4m -test.run "^TestGoal008VPP$"
' bash "$tmp/lab"
