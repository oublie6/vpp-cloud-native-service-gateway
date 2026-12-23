# Goal009 开发自验记录

2026-12-23 UTC，Codex 开发及复核。起点 0235c18636a0817521499cad18c8c80344f9737c，部署和基线 520ba81，优化与规模 e981cf5，实验和 CI bf4883f8e0ed19cfd65a237e60bcd11ad074bf3c。[代码 verify](https://github.com/oublie6/vpp-cloud-native-service-gateway/actions/runs/51207893877)。文档提交需另核对相同 HEAD 的 [main verify](https://github.com/oublie6/vpp-cloud-native-service-gateway/actions/workflows/verify.yml?query=branch%3Amain)。本记录没有第三方验收签字。

## A、G 分层回归

以下从仓库根运行。完整 CI 定义见 [verify.yml](../../.github/workflows/verify.yml)。本机已执行基础测试、真实 envtest、race、生成一致性及三个 overlay 渲染，额外检查 goal008 build tag。envtest shuffle seed 1797985039518481663，关键用例实际 PASS。普通 go test 不替代有资产的运行。

```bash
set -euo pipefail
export GOTOOLCHAIN=go1.26.9
go mod tidy
git diff --exit-code -- go.mod go.sum
test -z "$(gofmt -l $(git ls-files '*.go'))"
go test ./...
go vet ./...
go vet -tags goal008 ./internal/controller
export KUBEBUILDER_ASSETS="$(setup-envtest use -p path 1.36.2)"
go test -count=1 -shuffle=on -v ./internal/controller ./results/goal007/acceptance
go test -count=1 -race ./internal/controller ./results/goal007/acceptance ./internal/dataplane ./cmd/operator
make generate manifests
git diff --exit-code -- api config/crd
for k in default device leader-election; do kubectl kustomize config/$k >/dev/null; done
find scripts -name '*.sh' -print0 | xargs -0 -n1 bash -n
find scripts -name '*.py' -print0 | xargs -0 python3 -m py_compile
go run ./scripts/goal009/scale -n 1000 | python3 scripts/goal009/check_scale.py smoke
git diff --check
```

独立特权实验单列。执行 bash scripts/goal008/lab.sh，TestGoal008VPP 57.24 s PASS，17 次写、21 次 dump、终态空。Goal009 [运行环境与步骤](README.md) 包括离线构建与启动、实际安装 CRD、Deployment Ready、RBAC 允许 get services、list EndpointSlices、update VPPServices，拒绝 get secrets 和 delete services。planning 未宣称 Ready，显式和允许 namespace 自动资源均通过。

实际 Pod 指标快照有 workqueue_depth=0，session epoch 1，观察到后端路径 2，dump 3、upsert 6、等待和持锁各 13 次。controller-runtime 提供队列、重试和协调时延。自定义 RPC 仅按动作及成功/错误区分，另有连接、最后成功 dump、变更及 Finalizer 失败指标。没有按 VIP、UID 或 epoch 值生成标签。

## B、E、F 测量

[方法、成本和结果](../../docs/benchmark.md) · [132 组规模 CSV](scale.csv) · [16 组对照](comparison.json)。真实 API 稳态读取 8→5 次，锁外最终复核通过 TestReadbackValidationDoesNotHoldDeviceGate。模拟规模逐键核对，10 万键分多个模拟网关。附加研究已完成应用路径实测，iptables 各组回显速率更高。无法等价隔离 Linux 内核 CPU，未测单核饱和能力。

## C、D 故障与恢复

[新流记录](flows.json) 的毫秒值从每阶段动作开始累计，先等独立 GoVPP dump 核对完整协议、端口及后端，再发请求，最后查 Ready。采样为观察上界。Ready 可能沿用之前的值，不能据此反推首次成功时间。重复 UDP 只检查收到回复后 1 ms 内另一个可读报文，TCP 只校验应用回显，不测传输层重传。

|序号|注入与层级|实际核对|
|---|---|---|
|1|kind rollout|Pod UID 变化，锁重新获取，已有 TCP 仍回 B，新 TCP/UDP 均到 B|
|2|kind SIGKILL|核对进程名后杀容器进程，containerID 变化并 Ready，随后新流成功|
|3–5|停 VPP、GoVPP 断开、同路径新 socket|观测 CR Ready=False 后重启，实际规则重建，两个 VIP 可用。B 原 TCP 本次仍回显，不能证明旧 session 被恢复|
|6–7|实验 apiserver 停止、Watch 断开|00:16:57.842 开始，00:17:00.360 确认不可用且 TCP/UDP 仍回 B，00:17:09.568 readyz 恢复。改 Slice 后从起点 12.363/12.378 s 首次 UDP/TCP 回 A。验证最终收敛，未区分 watch 续接和重新 LIST|
|8|连续 20 次 Slice patch|最终 B，约 6.65 s 后实际 dump 匹配并验证新流|
|9|envtest 同名 Service 新 UID|TestDeviceStaleEndpointsAndRecreatedService、TestManagerIntegration，旧来源不能静默换绑|
|10|kind 离线删除|00:18:36.906 即删除后 0.359 s 仍有 Finalizer、CleanupFailed。恢复后 .20 释放，.21 恢复且报文成功，再删 .21，5.778 s 观察空 dump|
|11–13|fake 部分提交、丢 ACK 和 ID 复用|TestPartialCommitDeleteTimeoutAndIDReuse、TestRestartAndDriftUseCurrentIDs，丢弃旧索引，重新观察|
|14–15|真实独立 Goal008 回归和 fake|实际漂移恢复、未知归属保留，TestScopedRecoveryAndUnknownOwnership 检查隔离|
|16|多 VIP|fake 4 workers 并发 burst 逐键验证。kind 重建网关后两 VIP 一起恢复，主 VIP 变化时抽查 .21，不推断物理同时写入|
|17|额外 Pod 挂同一目录|竞争者 Failed，日志 device writer lock，原 writer 继续运行|
|18|envtest Status/RV 冲突|TestDeviceFinalizerLifecycle、TestRound2StatusConflictRecovers，冲突重读后恢复|

单 worker 本地、远端分别 4 TCP 和 4 UDP 全通。替换 A→B 后原 TCP 超时。AB 的 32 次 TCP 分别命中 18/14，UDP 为 15/17。缩容后新流只到 A，重建 B 后只到新 B，零后端各 2 次失败符合预期，恢复后各 4 次通过。双 worker 100/100 首次 UDP 正确。候选依赖、发行版反例、非零底层错误计数及实际 trace 见[设备证据](README.md)。

### 连续请求窗口

[outage.json](outage.json) 单独使用 A。两个线程分别创建 TCP 和 UDP 请求，单次超时 300 ms，每次完成后等 100 ms。时间从对应 UTC 试验开始计，注入偏移 1～8 ms。计数为应用成功/尝试，包含无路由、超时和拒绝。无独立 Operator 退出检测时间，记录的是重建观察值。

|UTC|故障|重建动作返回 s|dump / Ready s|TCP|UDP|首次恢复 TCP / UDP s|
|---|---|---:|---:|---:|---:|---|
|00:19:24.802|rollout|4.176|4.202 / 4.412|45/45|46/46|未见中断|
|00:19:29.717|SIGKILL|3.097|3.121 / 3.305|35/35|36/36|未见中断|
|00:19:33.523|VPP 停止|22.794|22.845 / 35.690|125/323|124/323|20.884 / 20.935|

未检出重复回显。VPP 窗口首个失败为 0.301/0.303 s，控制面 18.841 s 发现后才开始重建，失败分别 198/199 次。启动函数还在做邻居和放置检查时已可转发。重启需外部恢复进程和网络，Operator 只重建规则。

## H 复核与回收

- 检查竞争、取消、死锁及退出路径。Manager 按设备串行，等待可取消，Sync 返回释放，关闭连接后释放目录锁。race、取消等待、锁外复核和容器重建通过。短测未发现持续 goroutine 增长，没有做长时间泄漏证明。
- 审核实际写前复核、UID、RV、Finalizer、旧新 Slice 映射、epoch 与 ACK/Verified 分离。权限或设备持续故障会导致退避重试和删除等待，需要修复前提。保留该保护。无跨系统事务或强 fencing。
- 复核工作队列并发边界、全量 dump 成本、指标基数、SA 权限和镜像参数。单设备初始化可能呈平方增长。未测试生产规模、IPv6、双物理机、长期并发或 Lease 接管。
- 最终全局 VPPService 为空、实验接口和 API socket 消失，目录中仅余锁。运行期间改动 sandbox 脚本导致旧 Shell 在退出时报 extraMounts 命令错误，退出 trap 仍删除两个节点，日志确认 Daemon shutdown complete。包装脚本改为通过标准输入执行。核查实验 PID、进程和挂载消失，宿主无 g9 容器，删除 3.3 GiB 临时目录及标记。未改动在线 VPP、系统插件、已有集群、管理网络或归档。
- 限定实验路径内未发现未解决 P0、P1 或阻塞正确性的 P2。技术自验满足本地条件，最终结论须同时核实文档 HEAD 的 CI。附加研究单列，正式发布不在范围内。
