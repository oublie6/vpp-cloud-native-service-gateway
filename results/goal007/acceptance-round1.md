# Goal007 Round 1 独立验收

**结论：FAIL。** 候选 `49c1f585cf9dbe76a8aa8210580be061c375eed5` 的 CI 通过，但独立 envtest 复现了跨 Service EndpointSlice OwnerReference 被纳入目标 VIP 的核心所有权缺陷（G007-01，P1）。另有缓存遗漏后的资源回收路径（G007-02，P2）和 Leader Election RBAC（G007-03，P2）未满足 Goal007 要求。**不满足进入 Goal008 的前置条件。** 本轮仅验收，不修改业务代码。

## 1. 候选、CI 和环境

- 仓库/分支：`oublie6/vpp-cloud-native-service-gateway` / `main`。执行前 `git status --short` 为空，`git fetch origin` 和 `git pull --ff-only origin main` 成功；本机 `HEAD` 与候选 SHA 一致。历史基线 `d158473d` 到候选的变更没有修改 `internal/kube`、`internal/service`、`internal/vppcnat`、旧 Agent 或历史脚本；`release/v0.1.0` 未操作。
- [GitHub Actions run 46365310956](https://github.com/oublie6/vpp-cloud-native-service-gateway/actions/runs/46365310956)：通过 GitHub 工具读取 job `141669537666`，`static-and-unit` 为 `completed/success`；job 日志的 checkout SHA 为上述候选。模块图、格式、`go test ./...`、`go vet ./...`、固定 envtest 1.36.2、race、生成物一致性、Kustomize、Shell/Python 语法步骤均为 success。CI 只证明该工作流中实际执行的覆盖范围。
- 本机：Linux `5.15.0-139-generic`，Go `1.26.9`，`kubectl` `v1.36.4`，Kustomize `v5.8.1`；独立 envtest 使用 `setup-envtest@v0.24.1` 下载的 Kubernetes API Server `v1.36.2`。项目模块：GoVPP `v0.13.0`、Kubernetes SDK `v0.36.4`、controller-runtime `v0.24.1`；VPP 项目基线 `24.10`，本轮未连接 VPP。controller-runtime `v0.24.1` 官方模块声明 Go `1.26.0`、Kubernetes `v0.36.0`，与当前同 minor SDK 基线相容。

## 2. Stage A～D 结果

| Stage | 结果 | 独立判断 |
| --- | --- | --- |
| A 框架 | **FAIL** | Manager/Scheme/Cache/APIReader、双 Controller 注册、索引、ClusterRole、CRD/DeepCopy、Kustomize 均已检查；编译、CI 生成物和渲染通过。`--leader-elect` 已暴露，但随附 ClusterRole 没有 Lease 权限，见 G007-03。`PROJECT` 是手工适配的 v4 布局；开发记录明确未运行 Kubebuilder CLI，未发现由此直接造成的其他故障。Goal009 的 Deployment/绑定尚未实施，本轮不把它当作已部署证明。 |
| B CRD/所有权 | **FAIL** | Cluster scope、status subresource、spec 不可变 CEL、canonical 名称运行时校验、API 同名 Create 原子冲突已核对；已有真实 API 测试覆盖显式资源不接管、Service 同名重建与 UID 绑定。独立真实 API 测试确认异主 EndpointSlice 被规划，见 G007-01。Schema 的 VIP pattern 不能单独证明合法 IP；运行时 `canonicalName` 补充了隔离范围和规范形式校验。 |
| C 增量协调 | **FAIL** | controller-runtime `v0.24.1` 官方 `pkg/handler/enqueue_mapped.go:98-109` 对 Update 分别映射旧、新对象；因此 EndpointSlice 标签迁移的旧/新 Key 映射成立，不能把它列为缺陷。ServiceRef/EndpointSlice 索引及局部查询已检查；没有把单一 Service desired 传给旧版全量删除 Reconciler。Native Controller 在缓存漏项且注解已移除时不重试，见 G007-02。 |
| D desired/status | **FAIL** | 旧 `BuildDesired` 的端口匹配、Ready/Serving/Terminating、排序去重与 UID 检查沿用；Goal007 入口使用 `Store.Replace` 归一化和确定性 hash；Planner 失败返回 error 并将 Planned 设 False，CI envtest 覆盖恢复。`Ready` 始终 False、`AppliedHash` 清空，本阶段没有 VPP 写入或 Goal008 Finalizer。异主 backend 仍被纳入 `BackendCount`、DesiredHash 和 Planner 输入，见 G007-01。 |

## 3. 独立测试与故障注入

可复现探针位于 [acceptance/acceptance_probe_test.go](acceptance/acceptance_probe_test.go)，仅使用 envtest/fake API 与 recording/log planner，不访问真实集群或 VPP。探针**断言候选当前的错误行为**，用于复现；修复后应将其改为正确性回归断言。

| 命令/检查 | 实际结果 |
| --- | --- |
| `go test ./...` | PASS；候选全包编译/单测通过。独立 envtest 探针在未指定 assets 时明确 Skip。 |
| `go vet ./...` | PASS。 |
| `kubectl kustomize config/default` | PASS，渲染出 cluster-scoped CRD 与 ClusterRole。 |
| `KUBEBUILDER_ASSETS=/root/.local/share/kubebuilder-envtest/k8s/1.36.2-linux-amd64 go test -count=1 -v ./results/goal007/acceptance` | PASS（复现确认）：真实 API Server + Manager + Cache + WorkQueue 将 `foreign` Service 所有的 Slice 计入 `target` 的 VPPService，`BackendCount=1`，两 Service UID 不同；另一个受控 stale-list 注入留下生成 CR 且 `RequeueAfter=0`。 |
| `git diff --name-only d158473d..HEAD -- internal/kube internal/service internal/vppcnat cmd/vpp-service-agent scripts` | 空；Goal001～006 既有实现没有被本候选直接改动。原有全包测试由本机和同 SHA CI 通过；未重跑需宿主网络变更的历史 E2E。 |
| `make generate manifests`、`git diff --exit-code -- api config/crd`、`go test -race ./internal/controller/...`、`go mod tidy`/模块锁、Shell/Python 语法 | 复用同 SHA CI success；未在本机重复昂贵且已有可信结果的步骤。 |

现有 `TestManagerIntegration` 的真实 API 用例覆盖两个不同 VIP 的局部规划、EndpointSlice 标签迁移、删除、显式资源 UID 重建、CRD 不可变、同名 CR Create 冲突、Planner 失败重试和无变化事件；这些结果不能外推到两个 Native Service 竞争同一 VIP、长时间事件遗漏、Manager 重启或所有 OwnerReference 形态。`go test ./...` 在未设置 `KUBEBUILDER_ASSETS` 时会跳过该 envtest，需结合 CI 固定 assets 步骤看待。

## 4. 缺陷清单

### G007-01 — P1：异主 EndpointSlice 进入目标 VIP 计划

- **位置**：[internal/kube/desired.go](../../internal/kube/desired.go) `BuildDesired` 第 73–95 行、`hasMismatchedServiceOwner` 第 134–141 行；[internal/controller/vppservice.go](../../internal/controller/vppservice.go) 第 151–192 行。
- **触发**：EndpointSlice 的 `kubernetes.io/service-name` 标签指向 `target`，但其 OwnerReference 是同 namespace 的另一个 Service `foreign`，UID 与 `target` 不同；端口和地址有效。
- **实际/预期**：真实 API Server 接受该对象；Controller 将其 `192.0.2.50:8080` 纳入 `target` 的 desired，`BackendCount=1` 并标记 Planned=True。预期有明确的 Service OwnerReference 时必须与引用 Service 的 Name 和 UID 一致，否则不纳入计划。
- **根因/影响**：helper 只在 `owner.Kind == Service && owner.Name == svc.Name && owner.UID != svc.UID` 时拒绝；不同 Name 的 Service owner 直接绕过。Goal007 尚无设备写入，但资源所有权与后端期望状态已被污染；Goal008 若消费该计划，将有跨 Service 后端流量风险。
- **复现证据**：独立 envtest 探针输出 `target UID=c96f...`、`foreign UID=adede...`、`count=1`，见上表；源码逻辑与结果一致。建议：对存在的 Service OwnerReference 严格校验 Name+UID（并明确其他/多个 OwnerReference 的策略），加入真实 API 反例回归。

### G007-02 — P2：缓存漏项时 Native 回收无重试或审计

- **位置**：[internal/controller/native.go](../../internal/controller/native.go) 第 56–59、95–96 行；相关 Watch 第 28–38 行。
- **触发**：Service 的 VIP 注解已移除，但本次缓存索引 `List` 暂时漏掉仍存在的生成 VPPService；之后没有新的相关事件。探针通过包装 Client 让索引查询返回空，APIReader/存储仍含该 CR。
- **实际/预期**：`Reconcile` 返回零值 Result、无错误，生成 CR 留存，且不安排下一次检查。设计要求事件遗漏、缓存滞后后能有界最终收敛；不能依赖一次缓存结果决定回收完成。
- **根因/影响**：当 `target == ""` 时直接返回，低频 orphan scan 未实现。此为受控故障注入，不证明正常 watch 一定丢事件；但证明目标文档明确要求的故障路径缺少恢复机制。建议：对移除注解/删除 Service 的回收使用直接 API 核对或安排有界重试，并加入低频 orphan audit；测试注入缓存漏项后验证最终删除。

### G007-03 — P2：Leader Election 缺少 Lease RBAC

- **位置**：[cmd/operator/main.go](../../cmd/operator/main.go) 第 23、47 行；[config/rbac/role.yaml](../../config/rbac/role.yaml) 第 5–17 行。
- **触发**：按随附 ClusterRole 给 Operator 授权并启用 `--leader-elect`。controller-runtime `v0.24.1` 官方 `pkg/manager/manager.go` 的 `LeaderElectionResourceLock` 默认 `leases`。
- **实际/预期**：ClusterRole 仅有 Service、EndpointSlice、VPPService 权限，没有 `coordination.k8s.io/leases` 的 get/create/update 等权限；按该角色运行时无法获得 Lease。预期启用该开关所需权限和 namespace 运行条件应具备。此为配置与上游实现的确定性静态核对，未向真实集群部署做 RBAC 运行实验。
- **影响/建议**：Leader Election 选项不能按随附权限实际使用；补齐最小 Lease 权限与明确的 election namespace/RoleBinding，并在隔离 API 环境通过授权测试。Goal009 部署清单仍属后续阶段，不要求本轮部署。

## 5. 未覆盖场景与限制

- 本轮未对两个 **Native** Service 的同 VIP 并发竞争、冲突解除自动恢复、annotation 快速连改、生成 CR 手删恢复、删除 UID/RV 竞态、Manager 重启、Status Conflict 注入、长时间大量重复事件及多 Worker 压力逐项独立运行；现有 CI 仅覆盖其中一部分，不能把未测项记作通过。当前 FAIL 已有实证，无需操作线上系统来扩大负面结论。
- 缓存漏项探针是故障注入，非真实 watch 断链实验；G007-02 的运行发生概率未量化。Leader Election 是 RBAC 静态核对，未部署实测。
- `v0.1.0` 真实 VPP/双节点历史证据只做边界与改动检查；Goal007 明确禁止在线 VPP、真实集群及宿主网络操作，故本报告不主张重新验证数据面。
- P0：0；P1：1；P2：2；P3/P4：0 个已确认缺陷。没有把源码推测或未测场景计为确定性缺陷。

## 6. 修复后复验建议

先修 G007-01 并将探针改为拒绝异主 backend 的断言；再补齐缓存遗漏恢复与 Lease 权限。下一轮以新的候选 SHA 重新运行真实 envtest 的所有权竞态、事件遗漏、Manager 重启和状态冲突场景，并核对新 CI。**本轮结论仅适用于 `49c1f585…`，不能与后续修复 SHA 混用。**
