# Goal007 Round 2 全量独立验收

**结论：PASS（仅限 Goal007 planning-only 控制面）。** 候选 `04f5bf40aa163900bc123901ecd862e1c2ac284b` 关闭 Round 1 的 G007-01、G007-02、G007-03；未发现 P0/P1 或阻塞核心功能的 P2。满足提交给 ChatGPT 作最终验收、讨论 Goal008 授权的技术前置条件；本报告不授权或实施 Goal008。没有真实 VPP、在线集群或数据面成功结论。

## 1. 基线、CI 与环境

- 执行前 `git status --short` 为空，`main` 上 `git fetch origin`、`git pull --ff-only origin main` 成功，本机 HEAD 为上述候选。主要复核 `4abd75b..04f5bf4` 的差异；只新增独立验收测试和本报告。
- [GitHub Actions run 46380284839](https://github.com/oublie6/vpp-cloud-native-service-gateway/actions/runs/46380284839) 的 job `141717473989` 为 `completed/success`；读取 job 日志，checkout 的确切 SHA 为 `04f5bf40aa163900bc123901ecd862e1c2ac284b`。模块锁、格式、`go test ./...`、`go vet ./...`、envtest 1.36.2、race、生成物一致性、默认与 Leader overlay Kustomize 渲染、Shell/Python 语法均为 success。复用这些同 SHA 结果，没有重复运行生成器和完整 race 套件。
- 本机 Linux `5.15.0-139-generic`、Go `1.26.9`、`kubectl` `v1.36.4` / Kustomize `v5.8.1`，独立 envtest 使用 Kubernetes API Server `1.36.2`。模块基线为 controller-runtime `v0.24.1`、Kubernetes SDK `v0.36.4`、GoVPP `v0.13.0`；VPP 项目基线 `24.10`，本轮未连接 VPP。
- `origin/release/v0.1.0` 的远端引用观测为 `53387d068eae2addfdfb9cdb87bbb3cc68df4ccc`；未 checkout、提交或推送该归档分支。`4abd75b..HEAD` 未改旧 Agent、`internal/service`、`internal/vppcnat`、历史脚本；共享 `BuildDesired` 的过滤变化另行核对。

## 2. Round 1 缺陷复验

| 编号 | 结论 | 证据与边界 |
| --- | --- | --- |
| G007-01 P1 | **关闭** | `internal/kube/desired.go` 的 `hasMismatchedServiceOwner` 对显式 Service owner 校验 `APIVersion=v1`、Name、UID；删除中的 Slice 被跳过。独立 `TestRound2DesiredOwnerMatrix` 验证正常、旧 UID、异名、错版本、多个冲突 owner、无 owner、非 Service owner、标签不符和删除中共九种组合。真实 API+Manager 探针 `TestAcceptanceForeignEndpointOwner` 在同 SHA CI 中通过：异主 Slice 不增加 `BackendCount`，合法 Slice 正常加入并移除。`BuildDesired` 是 Planner 输入与 hash 的来源，异主后端不进入二者。旧 Agent 共享该函数；本机全包回归通过，新增过滤仅影响错误 owner 或删除中的 Slice。Ownerless/非 Service owner 的同标签 Slice 仍按手动 Slice 信任；这不是多租户安全隔离，写 EndpointSlice 的 RBAC 是信任边界。 |
| G007-02 P2 | **关闭** | CRD `selectableFields` 声明两个不可变 `spec.serviceRef` 字段；`listSourceResources` 向 API Server 用这两个字段查询、处理 Continue Token。Native 不再以 informer 漏项认定旧 VIP 已释放，删除前重读对象与 Service，并用 UID/RV precondition。独立真实 API 测试查询 201 条同来源、排除另一来源，证实跨页和字段过滤；过期 RV 删除返回 Conflict。独立 envtest 用无普通 CR watch 的 Manager、100ms 审计周期证明第二页孤儿经 channel、WorkQueue、Native 协调被回收，显式 CR 保留。首个 List 故障注入返回 error 且不入队；后续页失败时已入队对象仍由 Native 逐项重读，不能仅凭审计页直接删除。候选原有 envtest 另覆盖 annotation 去除、Service 删除/重建、手动删除生成 CR 后恢复、VIP 竞争与切换、未授权 namespace 回收。普通无 annotation Service 的 Create/Delete 被过滤，生成资源才参加周期审计。 |
| G007-03 P2 | **关闭** | Operator 显式设置 `LeaderElectionNamespace=vpp-system`；可选 `config/leader-election` 提供匹配的 Namespace、ServiceAccount、ClusterRoleBinding、namespace Role/RoleBinding。Role 的 Lease create 与指定 Lease 的 get/update 分开授权，events 权限位于 election namespace；默认 `config/default` 不声称启用选举。候选 envtest 的受限身份真实执行 Lease create/get/update，跨 namespace create 和无关 Lease get 被拒绝。独立双 Manager envtest 验证仅持 Lease 的 Manager 扫描，取消后备用 Manager 接管。controller-runtime `v0.24.1` 的 `pkg/manager/runnable_group.go` 按 `NeedLeaderElection()` 分组，`orphanAudit` 返回 true；其 `manager_test.go` 验证默认 lock 为 Lease。没有部署到真实集群。 |

## 3. Stage A～D 与系统性审查

| Stage | 结果 | 验收依据 |
| --- | --- | --- |
| A 框架 | PASS | Operator Manager/Scheme、双 Controller、索引、CRD/DeepCopy、RBAC、Leader overlay、生成物一致性与 Kustomize 渲染经源码和 CI 核对。Kubebuilder CLI 未实际执行，开发记录对此如实说明；本阶段的实际产物可编译和再生成。 |
| B API/归属 | PASS | cluster-scoped CRD、status subresource、immutable spec、规范 VIP 名称、同名 Create 原子冲突、显式 ServiceUID 持久绑定、生成 SourceUID 与允许 namespace 校验，均有原 envtest 和本轮 owner/字段选择器证据。自动与显式资源不互相接管或误删。 |
| C 协调 | PASS | Service/EndpointSlice 两索引、旧新映射、单 Key 规划、默认 4 Worker、冲突重试及孤儿审计均核对。原真实 Manager 用例覆盖双 VIP 隔离、后端增删/零、标签迁移、同名 UID 重建、竞争释放后的接管、注解变更与生成 CR 恢复。新增审计真实恢复与 Leader 接管探针覆盖 Round 1 关键缺口。没有在热路径全量扫描；审计每 2 分钟全量分页，受 API Server 查询成本与对象规模约束。 |
| D 状态与回归 | PASS | Planner 为 Log/recording，无设备写入；`Ready=False`、`AppliedHash=""`，Planned 仅表示计算完成。Planner 持续失败及恢复由候选 envtest 覆盖；独立 fake client 注入一次 Status Conflict，下一次协调成功且只产生一次成功规划。无变化事件不重复规划由候选 envtest 检查。本机 `go test ./...`、`go vet ./...`、新探针 race 和 `git diff --check` 均通过。 |

## 4. 本轮新增独立运行证据

| 命令 | 结果 |
| --- | --- |
| `KUBEBUILDER_ASSETS=/root/.local/share/kubebuilder-envtest/k8s/1.36.2-linux-amd64 go test -count=1 -run 'TestRound2' -v ./internal/controller` | PASS；真实 API 分页/孤儿 WorkQueue 回收、查询失败注入、双 Manager Leader-only 与接管，以及 fake Status Conflict。 |
| 同上加 `-race` | PASS；真实 envtest 三项及 fake Conflict 无 race 报告。 |
| `go test -count=1 -run TestRound2DesiredOwnerMatrix -v ./results/goal007/acceptance` | PASS，九种 owner/标签/删除组合。 |
| `go test ./...`；`go vet ./...`；`git diff --check` | 均 PASS；无 envtest assets 的全包测试会按设计跳过真实 API 测试，故以独立 assets 命令和同 SHA CI 补足。 |

独立探针位于 `internal/controller/acceptance_round2_test.go` 和 `results/goal007/acceptance/round2_owner_test.go`。分页/审计/Leader 测试使用真实 envtest API Server；Status Conflict 是受控 fake client 注入；Owner 矩阵是纯函数测试。审计探针故意省略普通 CR watch，使回收只能由审计 channel 入队；生产 Controller 的 watch 连接与基础行为由候选原 envtest 覆盖。没有将模拟测试表述为真实集群或 VPP 证据。

## 5. 缺陷、风险与未覆盖范围

- **新增已确认缺陷：0（P0/P1/P2/P3/P4 均 0）。** 本轮没有可复现的新增阻塞问题。
- **非阻塞风险：** Manager 重启后持久化 `Planned=True` 与相同 DesiredHash 会跳过新进程的 `Planner.Plan`；当前 Planner 无设备副作用，状态语义仍是“该 desired 已计算过”。Goal008 若改为有状态或设备写入 Planner，必须在重启时重建/核对实际状态，不得把 Goal007 的 Planned 当作设备已应用。此项是源码推断，未作为当前功能缺陷。
- **覆盖限制：** 未对十万对象、长时间并发、后续页 API 故障、快速多次 annotation 更新、Manager 重启后的缓存重新建立逐项独立压测；没有量化 API Server 字段选择器成本，不能视为 O(1)。2 分钟审计周期代表遗漏事件的正常恢复延迟上界还受分页、API 错误、WorkQueue 重试影响。原 envtest 与源码提供部分间接覆盖，不将这些未测场景声称为全面通过。
- 本轮禁止触及在线 VPP、真实 Kubernetes、宿主网络和封版代码，因此 Goal001～006 只以未改旧路径、全包回归和既有真实证据确认边界，未重跑 packet E2E。Goal008 增量设备写入、Actual State cache、正式 Finalizer，以及 Goal009 部署/HA 均未实施。

**交付判断：** G007-01～03 关闭，Stage A～D 的 Goal007 强制范围达标；可交由 ChatGPT 做最终验收。进入 Goal008 仍须新的执行授权，且应先处理本报告所述重启/设备状态语义。
