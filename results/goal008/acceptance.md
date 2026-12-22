# Goal008 开发自验 · 2026-12-22

代码候选 `0e042db3593055a3ac8bfc47d86344727f74671a`，起点 `b10528146f3323d468614c99042a1ee1d5cd901a`。本轮专项授权 Codex 开发、修复和自验，未安排第三方验收。

**代码候选自验 PASS。** [verify 51116918419](https://github.com/oublie6/vpp-cloud-native-service-gateway/actions/runs/51116918419) SUCCESS。[Job 157851957593](https://github.com/oublie6/vpp-cloud-native-service-gateway/actions/runs/51116918419/job/157851957593) checkout 与上述 SHA 一致，日志确认 Kubernetes 1.36.2、两个原始用例及新增陈旧快照测试通过。真实 VPP 结果来自本机隔离实验。文档提交的独立检查以 [main 的 verify](https://github.com/oublie6/vpp-cloud-native-service-gateway/actions/workflows/verify.yml?query=branch%3Amain) 对应 SHA 为准。

## 失败复现与修复

[原 CI 46566124386](https://github.com/oublie6/vpp-cloud-native-service-gateway/actions/runs/46566124386) FAILURE。本地设置真实 KUBEBUILDER_ASSETS 后，运行 `go test -v -count=1 -run 'Test(DeviceFinalizerLifecycle|ManagerIntegration)$' ./internal/controller`，前者通过，后者在注册 vpp-service 时失败。

controller-runtime v0.24.1 的 [checkName](https://github.com/kubernetes-sigs/controller-runtime/blob/v0.24.1/pkg/controller/name.go) 把名称记入进程级 usedNames，Manager 停止后仍保留。测试为每次注册分配独立名称，包括 Native、Round2 审计与外部验收探针。生产保留 vpp-service、native-service 和唯一性校验。CI 对 envtest 资产和版本做硬检查，逐文件检查脚本。

## 需求覆盖

| 阶段 | 结果与实现 | 验证 |
| --- | --- | --- |
| A | 单连接串行执行，支持取消排队、幂等关闭。首次及重连 dump 建立 epoch 和 VIP 索引，低频共享全量观察。RPC 异常使 ID 和缓存失效。撤销普通端口也强制回读，防止旧 ID 指向另一 VIP。 | TestScopedRecoveryAndUnknownOwnership、TestRestartAndDriftUseCurrentIDs、TestPartialCommitDeleteTimeoutAndIDReuse、TestCanceledWaiter、真实 VPP 重启 |
| B | UID、设备 ID、key 与 Finalizer 在首次写入前 CAS 保存。修复缺字段时反序列化继承默认身份，核查保存结果。操作前直接重读 CR、Service 和同标签 Slice 集合，拒绝滞后快照。删除后 dump 再释放旧 key。未知或无法解释的规则阻止该 VIP 写入。 | TestMissingLedgerIdentity、TestDeviceStaleEndpointsAndRecreatedService、TestReservationFailurePreventsWrite、TestDeviceFinalizerLifecycle、两 VIP 及未知规则实验 |
| C | ResolvedRefs/Planned 表示引用和计划，AppliedHash 只随成功应用记录，ACK 后等待回读才 Verified。零后端或清理失败撤销 Ready。重启从 actual 重建，部分提交、更新和删除丢回复后通过错误退避及新连接回读恢复。 | fake 注入第二条写入丢 ACK、删除超时、dump 失败、ID 复用和非 Maglev 漂移，真实 Manager 重建与设备离线恢复 |
| D | 单测、真实 API、故障注入、真实 VPP 及回归分层执行。 | 下列命令、[复现入口](README.md)及 CI |

## 环境与回归

Ubuntu 20.04.4 amd64，内核 5.15.0-139-generic，Go 1.26.9，GoVPP v0.13.0，VPP 24.10-release，controller-runtime v0.24.1，Kubernetes SDK v0.36.4，envtest kube-apiserver 1.36.2，kubectl v1.36.4 / Kustomize v5.8.1，controller-gen v0.21.0。使用现成 binding，连接时核对六个 CNAT 消息 CRC。未升级依赖。

- PASS，gofmt 检查、`go mod tidy` 后 go.mod/go.sum 无差异、`go test ./...`、`go vet ./...`、`go vet -tags goal008 ./internal/controller`。
- PASS，`setup-envtest use -i -p path 1.36.2` 返回本地资产，实际执行 kube-apiserver --version。两个原始用例各自单跑通过。设置资产后 `go test -count=2 -shuffle=on -v ./internal/controller ./results/goal007/acceptance` 无 Skip，Controller seed 1797958542668654668。Goal007 双 Controller、索引与标签迁移、显式和自动归属、分页回收、Lease 权限和切换均通过。
- PASS，`go test -count=1 -race ./internal/controller ./results/goal007/acceptance ./internal/dataplane`。新增 stale cache 和算法漂移用例另做 race 复测。envtest 使用真实 API 和 fake 设备，首次预留时并发更新元数据引发真实 Conflict，写入后另注入一次 Status Conflict。零后端释放、端口切换、离线保留和恢复清理通过。
- PASS，生成器首次自动选用 Go 1.26.12，随后固定 `GOTOOLCHAIN=go1.26.9 make generate manifests`，api 和 config/crd 均无差异。分别对 config/default 和 config/leader-election 运行 kubectl kustomize，得到 2 和 7 个对象。scripts 全部 Shell 逐文件 bash -n、Python py_compile 和 git diff --check 通过。

## 真实设备

`bash scripts/goal008/lab.sh` PASS。TestGoal008VPP 最终运行 69.99 秒。真实 envtest Manager 通过独立 socket 驱动发行版 VPP，另一 GoVPP 连接检查 dump。CLI 交叉确认 v24.10-release、Maglev 和 TAP 路径。

| 场景 | 观测 |
| --- | --- |
| 创建 | 198.19.0.81 和 .82 各 TCP/UDP 18080 到 192.0.2.2:8080，共 4 次写入。UDP 源地址、TCP 对端均为 198.19.0.81:18080，回显一致。 |
| 变更 | .81 后端依次为 .2+.3、.3、.4，累计写入 6、8、10。每轮 .82 两条规则仍指向 .2。 |
| 重启与漂移 | 重建 Manager 和连接，等待两次新 dump 后累计写入仍为 10。将 .81 TCP 目的改成 .5，周期核对恢复 .4，累计 11。 |
| 未知归属 | 预置 .83 TCP 再创建同 VIP 的 CR，Applied=False 且无账本。删除 CR 后原 ID、key 和后端仍在，探针仅清理自己预置的规则。 |
| 断开、重启、删除 | 停止专用 VPP 后 Ready=False。重启后两 VIP 共四条重建，累计 15。删除 .81 后仅 .82 两条，累计 17。再次停机删除 .82，观察 CleanupFailed 与 Finalizer。恢复空设备后 CR 消失，最终 dump 空，共 21 次成功回读。非空设备恢复清理另由 envtest fake 覆盖。 |

实验调试中为隔离 API Server 指定 advertise-address，为 ICMP 邻居预热启用专用实例 ping 插件。首次严格解码曾误拒绝 Flags=1。核对 v24.10 [cnat_api.c](https://github.com/FDio/vpp/blob/v24.10/src/plugins/cnat/cnat_api.c) 的 cnat_translation_send_details 和 [cnat_types.h](https://github.com/FDio/vpp/blob/v24.10/src/plugins/cnat/cnat_types.h)，dump 直接输出 ct_flags，bit 0 是 ACTIVE。按该版本校验静态路径，限制无法识别的规则影响范围。[cnat_translation.c](https://github.com/FDio/vpp/blob/v24.10/src/plugins/cnat/cnat_translation.c) 仅新建时设置 lb_type，已登记规则的算法漂移须删除重建。

实验进程已退出，临时目录和 g8cl/g8be 未残留。未连接在线 VPP 或真实集群，未改变宿主路由、防火墙、系统 VPP 或归档分支。

## 最终审查与限制

复核取消、锁、连接关闭、UID/RV、重建、丢回复、隔离和回读顺序。未发现未关闭的 P0/P1 或阻塞核心正确性的 P2。设备与 Kubernetes 间没有原子事务，最后一次检查后仍可竞争。周期核对存在观察延迟。无 owner tag，依赖可信账本、稳定设备和独占 writer。损坏或未知归属需人工核实，见复现入口。v24.10 dump 未完整编码 is_real_ip、顶层 flags 和 flow hash，Verified 限可观察字段。未覆盖长期并发、真实集群、跨节点、Leader 设备接管、IPv6、硬件性能、重启后存量 session 及双 worker 首包。Goal009 未执行，v0.2 尚不具备整体封版评审条件。
