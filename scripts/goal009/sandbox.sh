#!/usr/bin/env bash
# 只从 unshare 后的子进程运行，隔离 dockerd 的桥、路由、防火墙和运行目录。
set -euo pipefail
d=${1:?private directory}
[[ $(readlink /proc/self/ns/net) != "$(readlink /proc/1/ns/net)" && $(readlink /proc/self/ns/mnt) != "$(readlink /proc/1/ns/mnt)" ]]
mount --make-rprivate /
mount -t tmpfs tmpfs /run
mount -t tmpfs tmpfs /dev/shm
ip link set lo up
echo $$ >"$d/pid"
export DOCKER_HOST=unix:///run/docker.sock KUBECONFIG="$d/kube"
unset XDG_RUNTIME_DIR HTTP_PROXY HTTPS_PROXY ALL_PROXY http_proxy https_proxy all_proxy
echo '{}' >"$d/daemon.json"
dockerd --config-file "$d/daemon.json" --data-root "$d/docker" --exec-opt native.cgroupdriver=cgroupfs >"$d/daemon.log" 2>&1 &
daemon=$!
cleanup(){
 if [[ -f $d/started ]];then kind delete cluster --name g9;fi
 kill "$daemon" || true
 wait "$daemon" || true
}
trap cleanup EXIT
for i in {1..60}; do docker info >/dev/null 2>&1 && break; sleep 1; done
docker image inspect kindest/node:v1.33.1 >/dev/null 2>&1 || docker load -i "$d/node.tar"
mkdir -p "$d/device"
cat >"$d/cluster.yaml" <<YAML
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
networking:
  ipFamily: ipv4
  kubeProxyMode: iptables
nodes:
- role: control-plane
  extraMounts:
  - hostPath: $d/device
    containerPath: /var/local/goal009
- role: worker
YAML
touch "$d/started"
kind create cluster --name g9 --image kindest/node:v1.33.1 --config "$d/cluster.yaml" --wait 120s --retain
kubectl get nodes
touch "$d/ready"
while [[ ! -e $d/stop ]]; do sleep 2; done
