# Goal009 实验手册与设备证据

2026-12-23 UTC。目标是把 Service 的后端变化送到单个独占的 IPv4 网关，并在进程失效后从声明和实际回读重新建立规则。[验收矩阵](acceptance.md) · [架构](../../docs/architecture-v0.2.md) · [性能](../../docs/benchmark.md)

## 最小演示

只在专用实验机从仓库根运行。需要 root、可创建 mount/net namespace、TAP、/dev/vhost-net、可用 CPU 3～6、iproute2、ping、Python 3、Docker/dockerd、kind、kubectl、Go 缓存与本地 kindest/node:v1.33.1。预留数 GiB 临时空间。未准备这些条件时只运行非特权测试。不要在已有集群直接 apply 设备清单。

本机 Ubuntu 20.04.4、5.15.0-139-generic、amd64，Go 1.26.9，GoVPP v0.13.0，VPP 24.10，controller-runtime v0.24.1、Kubernetes Go 模块 v0.36.4，Docker 26.1.3，[kind v0.29.0](https://github.com/kubernetes-sigs/kind/releases/tag/v0.29.0)、节点 v1.33.1、containerd 2.1.1、kubectl v1.36.4、Kustomize v5.8.1。这里客户端比节点新三个次版本，只记录实测组合。envtest 控制面独立使用 v1.36.2。

实验依赖 [Goal006 候选](../goal006/README.md)。脚本只读 /var/lib/vpp-goal006/plugins/cnat_plugin.so，校验上层 active.sha256，本机为 d532c86af0805f0150ea9c5fa6b9cf81cec596fe13d4c941ea2e700f8816621b。新实验机可用 bash scripts/goal006/build-cnat-patch.sh 在临时目录构建，核对版本、补丁和输出后仅在空白实验机准备上述独立目录及摘要文件（单行十六进制）。禁止覆盖既有候选或系统文件，不运行部署切换脚本。每次独立启动都用 GoVPP 在 tap102 的 ip4-unicast 启用 cnat-input-ip4，现场 retval=0。

```bash
# 完整演示含连续故障采样。加 COMPARE=1 另跑 16 组对照
bash scripts/goal009/lab.sh
```

1. lab.sh 从本地只读导出节点镜像，在私有网络和挂载空间创建 dockerd、独立 kubeconfig 及两节点 g9。先等两个 Node Ready。以下命令说明内部顺序，均由脚本在 sandbox 执行。
2. bash scripts/goal009/build.sh 将 SDK 和 vendor 放入临时构建上下文，docker build --network none，scratch 成品 33,431,714 B。prepare.sh 构建 echo 并运行 `kind load docker-image goal009/echo:dev goal009/operator:dev --name g9`、`kubectl apply -k config/default`，等 rollout。Deployment 请求 100m/96Mi、上限 1 CPU/512Mi，45 秒终止宽限，SIGTERM 由 controller-runtime 处理。
3. demo.py 使用 `kubectl apply -f config/samples`。显式 CR vip-198-19-0-20 处于 Planned。gateway-demo 中带 vpp-gateway.example/test-vip 的 Service 自动得到 .31，删除后回收；default 中 .32 不被自动接管。更新 echo 的 EndpointSlice 为实际 Pod IP。
4. 独立 VPP 准备好后 `kubectl apply -k config/device`，等实际 dump 符合 TCP/UDP 18080→8080。用随机 payload 访问 198.19.0.20，核对源 VIP、端口、后端字母及内容。切换 A→B→AB→A，删除重建 B，清空再恢复。第二 VIP .21 独立指向 B。
5. 依次重启 Operator、杀掉其容器进程、中断实验 API、快速改 Slice、重建 VPP 和 socket、切换双 worker。最后停设备并删除 CR，确认 Finalizer 保留。恢复后等待 .20 消失、复查 .21 再删除，必须得到空 dump。outage.py 重新创建主 VIP 并在新流采样中注入故障，删除后再次检查。
6. lab.sh 输出 JSON，检查全局 CR 和 API socket，退出时通知 sandbox 删除集群，停止私有 daemon 并回收目录。异常退出见[排障](../../docs/troubleshooting.md)。本轮按上述步骤分段执行。第一次采集 FIB 时命令中的斜杠被当成文件路径，修正文件名后重建独立实例、重采 trace 并从缩容继续。[flows.json](flows.json) 合并两段时间戳，未再整套重跑最终包装脚本。

## 数据面抽样

单机两个 kind Node。VPP 进程进入 g9-control-plane 的网络空间，独立 runtime，不在 Operator 容器内。客户端 192.0.3.2 经 tap101 到 VIP，VPP 经 tap102 到 Linux 192.0.2.2，Pod 网段 10.244.0.0/16 走 VRF 0。A 为本节点 10.244.0.5，B 经 kindnet/bridge 到 worker 10.244.1.4，重建后为 10.244.1.7。临时返回路由将 192.0.3.0/24 送回网关。kube-proxy 保留自己的 ClusterIP。

- 发行版插件配单独 vpp_wk_0 时首次 UDP 四次中失败一次。邻居已解析，trace 中请求经 ip4-cnat-tx、tap102-tx，后端记录 64 B，请求的回包从 10.244.0.5 经 ip4-lookup、ip4-rewrite 到 tap101-tx，未恢复 VIP。没有据此推断所有版本或所有 worker 都失败。
- 换用已核验的候选及显式 input 后，双后端 GoVPP dump 和 CLI 均显示 Maglev，TCP ID 0 指向 A/B 的 8080，UDP 同后端。采样见 24 个 active session elements。正向 ip4-cnat-tx → tap102-tx，返回 cnat-input-ip4 显示 found session，源变为 198.19.0.20，目标 192.0.3.2，经 tap101-tx。后端日志摘录 `udp from 192.0.3.2:36442 bytes=64`。依据为本机 cnat.api.json、[匹配源码](https://github.com/FDio/vpp/tree/cfa0953251cbab435307baf3dcd249fd95afaf1f/src/plugins/cnat) 的 cnat_node_vip.c、cnat_node.h 与实际 trace。
- 续测采样的 tap101 RX/TX/drop 为 54/33/9，tap102 为 39/45/7。show errors 中 null-node blackholed 14、ip4-glean 请求 1。包含控制流量及非测试包，不能与应用请求逐一对应，也不能宣称全图无丢包。
- 双 worker 时 tap101 queue 0 在 vpp_wk_0，tap102 queue 0 在 vpp_wk_1。100 个新 UDP socket 各发一次，后端不加人为延迟，100 个首次回包均来自 VIP，未检出重复。没有跳过首个服务请求。事前 ping 仅用于 TAP 邻居解析。
