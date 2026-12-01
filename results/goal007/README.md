# Goal007 开发记录

本轮 ChatGPT 已读取最新 main 与官方 controller-runtime v0.24.1/controller-tools v0.21.0 go.mod，选择 Kubernetes 1.36 对应版本。Kubebuilder v4.15.0 为 scaffold 参考，未实际执行 CLI（本地 Go 1.23.2，无法下载 Go1.26/依赖）；当前为手工适配 scaffold，不宣称已经运行生成器。

- 实现：CRD 类型、初始 schema、双 Controller、两个索引、planning-only 入口。
- 本地构建/测试：BLOCKED（工具链不足、网络不可达）。
- GitHub CI：待执行，不代表 PASS。
- 依赖 tidy、生成物复核、envtest 及完整故障场景测试仍待开发补齐。
- 无真实 VPP/socket/集群操作，无生产级能力声明。

第二批新增真实 Manager+Cache+WorkQueue envtest、VIP 冲突/immutable/后端关联变化和删除用例，以及 CI 固定 setup-envtest v0.24.1 / Kubernetes 1.36.2 测试入口。结果尚未取得；不能视为通过。仍需完整场景覆盖与生成物/模块锁核验。

第三批：根据 GitHub Actions 46343486734 的真实 go mod tidy/gofmt diff 修复依赖锁和格式；49a4234d 的 CI 已观察到 Verify module graph 和 Go format 成功，Go tests 正在执行（2026-11-30 本轮观察）。其余步骤不能宣称通过。工作流已调整为 ChatGPT 开发、Codex 只验收。

## 生成物修复与异常场景补强

5242fe54 / [CI 46343732706](https://github.com/oublie6/vpp-cloud-native-service-gateway/actions/runs/46343732706)：模块图、Go format、go test、go vet、envtest 1.36.2、race 均 PASS；TestManagerIntegration 7.25s，A/B 各3次 plan。controller-gen v0.21.0 成功运行，但生成物 diff 导致 FAIL，shell/python 被跳过。83eb9882 精确应用该 CI 的 DeepCopy 与 CRD 生成 diff（生成 blob 前缀 9931937 / 8a74184）。进一步修复 planner 失败时的 Planned 状态、CR status-only 触发及重复 Create RPC；增加真实 API 并发申请、显式资源 UID 重建、非法资源、失败重试、无变化事件测试与 Kustomize render CI。新增用例待 CI 实际执行，尚无最终 PASS。Goal007 无设备写入，未实施 Goal008/009。

## Round 1 FAIL 后修复

基线 4abd75b3；保留原独立报告。G007-01 严格 Service owner API/name/UID 和删除状态过滤；G007-02 CRD 服务端字段选择器、Native 热路径直接归属查询、leader-only 分页 orphan audit；G007-03 明确 election namespace、独立命名空间 RBAC overlay。复现探针转换为正确性回归并加入固定 envtest/race CI。生成物 marker 与 YAML 同步，实际生成器一致性及测试尚待本轮 CI。无真实 VPP 操作。

补充真实 API 生命周期用例：两个 Native Service 竞争及释放后接管、生成 CR 手动删除后恢复、VIP 切换、未授权 namespace 孤儿回收；使用 envtest 受限身份读取实际 Role/RoleBinding 清单验证 Lease create/get/update 及跨 namespace 拒绝。待 CI 运行，不是已通过证据。实际 Manager leader failover 仍属于后续专项。

## 最终验收

2026-12-01 ChatGPT 同意 Round2 PASS，核对 cc10992a 与 CI 46388683833 SUCCESS；仅规划控制面。已授权 Goal008，保留全部历史证据。
