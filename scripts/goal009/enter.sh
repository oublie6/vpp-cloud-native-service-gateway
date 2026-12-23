#!/usr/bin/env bash
set -euo pipefail
d=${1:?sandbox directory}
shift
[[ $d =~ ^/tmp/g9\.[A-Za-z0-9]+$ && ! -L $d && -f $d/ready ]]
pid=$(cat "$d/pid")
[[ -d /proc/$pid && $(readlink /proc/"$pid"/ns/net) != "$(readlink /proc/self/ns/net)" && -S /proc/$pid/root/run/docker.sock ]]
export KUBECONFIG="$d/kube" DOCKER_HOST=unix:///run/docker.sock LAB="$d"
unset DOCKER_CONTEXT DOCKER_TLS_VERIFY DOCKER_CERT_PATH HTTP_PROXY HTTPS_PROXY ALL_PROXY http_proxy https_proxy all_proxy
exec nsenter -t "$pid" -m -n --wd="$PWD" -- "$@"
