# Goal009 — Operator 部署、可靠性、规模与 v0.2 实验版评审

2026-12-22 从 0235c18 启动。用户授权 Codex 开发与自验。目标是验证从 Kubernetes 声明到 CNAT 转发的完整生命周期，量化控制面成本与恢复边界。

- A 使用静态非 root 镜像，planning-only 默认部署，实验设备固定节点、目录挂载、单副本 Recreate 与进程锁。
- B 对实际 Reconcile 先测再改，保留身份复核与删除回读。
- C/D 在隔离集群、独立 VPP 和临时网络验证故障、双节点与新流回包。
- E 对 1k、10k、100k 逻辑 Service 逐项核对，模拟地址与真实写路径隔离。
- F 附加 kube-proxy 对照，记录模式、拓扑、流量和限制。
- G 指标与 CI，H 审查、证据与实验版材料。

验收必须同时满足真实部署与最小权限、独占恢复、Goal007/008 回归、真实 TCP/UDP 与双节点证据、三档规模及优化对照、无核心遗留缺陷、最终 SHA CI 成功、文档和清理完整。附加研究单列。禁止修改现有集群、宿主网络、在线 VPP 或归档，禁止发布。

## 进度

A/G 已建立离线构建、Kustomize 和私有 dockerd 双节点 kind。B 仪表基线为真实 envtest API、内存索引和 fake session。100 次稳态协调共 600 GET、200 LIST，0 PUT/PATCH，串行区合计 3.5482 秒。后续按同一 TestSteadyCost 对照。

B 优化保留副作用前复核，最终复核移出锁，审计间隔加入 ±0.5 秒抖动。100 次稳态协调共 400 GET、100 LIST，锁内合计 0.896 毫秒。E 三档规模、两种模型、1/4 workers 共 132 行已逐项验证。A 镜像已真实启动，双节点 Ready，planning RBAC、命名空间和重复 writer 拒绝通过。C/D 发行版一 worker 首个 UDP 回包复现未经改写，限定 Goal006 候选和显式 input feature 的单 worker 本地、跨节点、双后端、缩容已通过。后续证据见 results/goal009。

## 2026-12-23 实施记录

- A 完成 scratch 非 root 镜像、三套 overlay 渲染、私有 kind 中默认和设备两种实际部署。允许 socket 缺席时启动，稳定目录锁跨 Pod 排他。详见[演示及环境](../../results/goal009/README.md)。
- B/E 通过 [API 基线和规模矩阵](../benchmark.md)。减少稳态直接读和锁内等待，未消除大单设备全量扫描。尾延迟未改善。
- C/D 已在单机双节点 kind 完成故障、实际 GoVPP 回读和 TCP/UDP 回归。单 worker、双 worker 均限定 IPv4 候选路径。VPP 重启期间有中断。两台独立云主机未测。
- F 附加对照完成。iptables 在所有串行回显组速率较高。未测硬件或单核饱和能力。
- G 完成固定位数的操作/结果指标和非特权 CI。H 完成[风险与验收矩阵](../../results/goal009/acceptance.md)、[封版材料](../RELEASE-v0.2.0.md)及实验回收。复现命令、版本及细分测试见上述链接。

本轮由 Codex 开发自验，没有独立 ChatGPT 验收结论。以最终推送对应 verify 为最后一道检查。不发布或开新 Goal。

## Round 2 进度

用户授权同一 Goal 的专项修复、隔离测量和封版评审。实际起点 18b40a39effb6766e54d067c81188221af2ccfe9。Round 1 的上文与原始证据保留。

- A 将应用成功窗口分协议重置，拆分离线感知与固定时间重启。checkout 使用 Node 24 的 v6。
- B 先运行四档真实 Manager + 单 fake device，再引入按排队时间共享观察、复用匹配桶及健康任务。保留强制删除回读。Goal008 专用 VPP 回归最终空表。
- C 增加有界并发负载和服务端独立计数。D～G 的最终结论、失败记录、运行条件与复现见 [Round 2](../../results/goal009/round2/README.md)。
- D 完成 Linux、iptables、TAP 纯路由和 CNAT 四路径，保留双向 trace、队列及实际回程证据。原始问题和调试失败逐项记录。
- E/F 实测 vhost 亲和性、双队列和第二 worker，累计 75 个样本。没有满足稳定收益和正确性的默认优化。保留混合 UDP 反例与 9375 次超时。
- G 于 2026-12-24 复核 18fb212 的全程实验与代码 CI。[开发自验](../../results/goal009/round2/acceptance.md) FAIL。停在封版评审，未发布，未开启下一 Goal。尚无独立 ChatGPT 验收结论。
