# v0.2.0 Kubebuilder 云原生控制面设计

> 2026-11-30 用户批准 v0.2 设计及 Goal007 启动。当前进度见 [Goal009 自验](../results/goal009/acceptance.md)。v0.1.0 归档分支和 Goal001～006 证据保持不变。

## 1. 目标与边界

复用成熟 Kubernetes controller-runtime 管理 Manager、Cache、Indexer、WorkQueue、retry、metrics、RBAC、生命周期；GoVPP 仍是控制边界，VPP 仍拥有数据面。原生 Service annotation 和显式 VPPService 共用唯一数据面协调器。第一版单逻辑网关、IPv4 TCP/UDP、Maglev、隔离 VIP 198.19.0.0/16；不替换 kube-proxy，不新增 VPP plugin、CNI、VPPRoute/VPPInterface/VPPPolicy，不引入外部 DB/MQ，不承诺生产 HA 或硬件性能。

版本基线：Go 1.26.0/toolchain go1.26.9、Kubernetes SDK v0.36.4、VPP 24.10、GoVPP v0.13.0；controller-runtime v0.24.x 为候选匹配线，Goal007 核对官方兼容矩阵、Kubebuilder CLI/scaffold、controller-gen/envtest 版本并固定可复现版本，禁止隐式降级或无关升级。
参考：[controller-runtime](https://github.com/kubernetes-sigs/controller-runtime)、[Kubebuilder](https://book.kubebuilder.io/)、[CNAT v24.10 API](https://github.com/FDio/vpp/blob/v24.10/src/plugins/cnat/cnat.api)、[GoVPP v0.13.0 binding](https://github.com/FDio/govpp/blob/v0.13.0/binapi/cnat/cnat.ba.go)。

## 2. 体系结构

~~~text
Service (opt-in annotation) --> NativeServiceReconciler --> VPPService
                                                        ↑ explicit YAML
Service + EndpointSlice --> cache/index --> VPPServiceReconciler
                                          --> Dataplane Manager --> GoVPP --> VPP
                                          --> status / conditions
~~~

两个 Controller 共享 Manager，不双写数据面。Native Controller 只生成/维护资源；VPPService Controller 唯一业务写入口。现有 cmd/vpp-service-agent、internal/kube、internal/service、internal/vppcnat 及历史脚本保留；新增 api/v1alpha1、internal/controller、internal/dataplane、cmd/operator、config/{crd,rbac,manager,samples,default}。旧 Agent 与新 Operator 禁止同时控制同一 VPP 实例；Goal007 不接入真实 socket。

## 3. 资源模型与所有权

Cluster-scoped networking.vpp.example.io/v1alpha1 VPPService，canonical name vip-198-19-0-20，一 VIP 独占全部 TCP/UDP 端口。单网关下以 API Server 同名 Create 原子竞争；AlreadyExists 必须确认身份，不覆盖其他声明。禁止单靠 cache 判重。所有写入前必须验证 canonical IPv4、隔离范围、名称和 VIP 一致、不可变 spec.vip/serviceRef、来源 UID、引用 Service 类型/地址冲突。必须拒绝无效对象，即使 admission 被绕过。通过 schema/CEL 实现可表达的限制，其余在协调入口严格校验并测试；不能声称跨对象约束均由 CRD schema 实现。

~~~yaml
apiVersion: networking.vpp.example.io/v1alpha1
kind: VPPService
metadata:
  name: vip-198-19-0-20
spec:
  vip: "198.19.0.20"
  serviceRef:
    namespace: default
    name: echo
  loadBalancer:
    algorithm: Maglev
~~~

不复制 Service ports/EndpointSlice；沿用原有 ready/serving/terminating、端口匹配、Service UID owner 检查、排序去重和隔离 VIP 校验。显式资源第一次绑定 Service 时先持久化 status.serviceUID，绑定后不自动换绑同名新 UID；需删除重建。生成资源额外记录不可变的来源类型和 Service UID（字段名实施时确定）。只有受信 Native Controller 可生成该来源；首版写权限限可信集群管理员/Operator，普通租户不能直接创建或修改 cluster-scoped VPPService 或授权他人 Service；原生 annotation 仅在明确允许的实验 namespace 中接入。跨 namespace 引用不是租户授权模型。集群资源不得 OwnerReference namespaced Service；显式维护生命周期。生成资源仅按来源 UID 删除/更新；显式资源不被接管。VIP 或引用变更通过删除重建；annotation 变化先清理旧归属，再创建新资源，不复用 deleting 对象。删除/转移前使用直接 API 读取和 UID/resourceVersion precondition；cache NotFound 不能单独授权破坏性操作。

Status: observedGeneration, serviceUID, desiredHash, appliedHash, backendCount, conditions (Ready/ResolvedRefs/Applied/Verified 等按阶段实现)。Hash 使用确定性归一化内容，不使用 RV 当全局版本；EndpointSlice 更新不必改变 CR generation。Goal007 只记录已解析/计划状态，不能宣称 Applied/Verified/Ready 已收敛。Goal008 区分 RPC 成功与回读验证，并在失败/断连/变化时取消过期 Ready。

## 4. 事件与协调

注册 ServiceRef namespace/name -> VPPService，EndpointSlice namespace/service-name -> EndpointSlice 两个 field index；Service/EndpointSlice Watches 映射到关联的 VPPService Key。处理 add/update/delete、旧新关联键、annotation 去除、同名 UID 重建；禁止 predicate 漏掉删除或后端变化。Native Controller 也 watch 生成资源生命周期，低频 orphan scan 补偿漏事件。只对关联 Key 构建 desired，WorkQueue 同 Key 串行，默认少量并发 Worker（4 可配置）；失败退避、抖动周期核对，避免 status-only 更新自激。索引错误必须可重试或通过有界审计恢复。Cache 初始同步完成前不执行破坏性操作。

## 5. Goal008 数据面协调

现有 Reconciler.Reconcile 全量删除语义不能接收单一 Service 的 desired。新增 scoped reconcile/delete，只触碰经验证归属的 VIP 下规则；端口/协议变更及零 backend 清理本 VIP 对应 translation；保留独立低频全量审计。非受管规则永不修改；未知/历史孤儿不能仅靠 CIDR 或空缓存删除，必须显式迁移/确认归属。旧 Agent 停止及独立实验实例/空白受管地址段是接入前提。Finalizer 必须在第一次设备副作用之前持久化并确认当前 UID；删除清理后回读才移除。设备不可达时保留 Finalizer，明确人工应急流程，不自动强制清除。进程崩溃、部分写入、回复丢失均通过读 actual 再协调收敛。

CNAT dump 无 key 过滤参数，Update reply 返回 translation ID，Delete 使用 ID。Dataplane Manager 持有长连接、connection epoch、actual index (key -> ID/backends)，初始化/重连全量 dump，正常增量使用当前连接 ID，写入、dump、epoch 切换在同一串行执行域；异常或不确定结果立即失效，重新 dump，禁止跨 epoch 复用 ID。根据官方 API 和真实结果验证语义；不能将本地 cache 当真实读回。周期 audit 批量核对和修复，错误时不盲删。目标是避免每 key 全量 dump，不承诺数据面本身支持十万 VIP。

## 6. 部署与并发

Goal009 单逻辑网关 Deployment，单活 replica、Recreate、固定节点、最小权限 RBAC、受限 Unix socket hostPath、进程级共享文件锁。旧 agent 必须先停止，不能仅依靠锁隔离不遵循该协议的外部 writer。可配置 Lease leader election 并验证接管，但不能宣称外部 VPP fencing/分布式事务或跨节点生产 HA。多 Worker 只并行查询/计算，单 manager 串行执行 VPP 写和状态切换；防止 stale desired 及 UID 变化后写入，设备侧强 fencing 留待未来独立授权。保持现有 SSH、路由、防火墙、集群及系统 VPP 文件不变。

## 7. Goal 路线与验收

- Goal007：Kubebuilder 基础、CRD、双 Controller、索引、所有权和 fake/recording planner，真实 API envtest 证据；不访问在线 VPP。
- Goal008（2026-12-01 已授权开发）：scoped diff、持久连接、cache epoch、Finalizer、恢复和独立 software VPP E2E。
- Goal009（2026-12-23 实验完成）：容器化、RBAC、单活部署/重启/故障注入、双节点回归、规模基准、v0.2 封版评审。

每 Goal 由 ChatGPT 开发、修复并记录开发验证证据；Codex 独立验收且不修改业务实现，ChatGPT 根据验收结论决定下一 Goal。控制面 1k/10k/100k 基准使用独立模拟地址模型（当前 /16 不足十万独占 VIP），报告对象数、事件率、去重、收敛 P50/P95/P99、内存、队列及写调用；区分 fake 与真实 API 测试。真实 VPP TAP 只报告实测规模，保留 Goal006 的限定 IPv4 ingress feature 与 CNAT 候选补丁局限，禁止称硬件线速、十万真实 VIP 或普适修复。

## 8. Round 1 缺陷修复设计（2026-11-30）

G007-01：任何明确 Service owner 必须 v1/Name/UID 与目标一致；多 owner 有任一冲突即排除，保留无 Service owner 的手动/自定义 EndpointSlice，跳过正在删除的 slice。手动 EndpointSlice 的信任依赖 namespace RBAC，不是租户隔离保证。共享 BuildDesired 修复同时覆盖旧 Agent（v0.1 归档不变）。

G007-02：Native 回收及切换改用 API Server 对不可变 spec.serviceRef.namespace/name 的 CRD selectableFields 查询（Kubernetes 1.36），分页、有界每页；不是将 informer 自定义 index 发给 API Server。仅 opt-in Service 的 add/delete/update（包含移除 annotation 的 old/new）及生成 CR 事件进入 Native queue，普通 Service 不永久 requeue。Leader-only 低频直接 API 分页审计（2分钟）把生成 CR 的来源 Service key 发入同一 WorkQueue，使用既有直接读及 UID/RV precondition 回收。没有跨对象事务，短暂竞争依赖后续协调；不宣称服务端字段查询 O(1)。

G007-03：可选 config/leader-election overlay 提供 vpp-system SA/RoleBinding、最小 namespaced Lease 权限及既有 ClusterRole 绑定；明确 election namespace。Goal007 当时未执行真实部署。Goal009 验证单活恢复，未验证生产 HA。

## 9. Goal008 实施细化

设备模式显式启用（默认 planning-only），持久化 CR metadata 上的设备 ID/CR UID/translation key 归属账本与 cleanup finalizer；在首次设备副作用前用 API resourceVersion CAS 保存。未知实际 key 不自动接管，即使在隔离网段；同 VIP 未登记规则拒绝协调，其他 VIP 永不改动。仅持有独立设备的独占 writer 假设下，账本证明已预留 key；不声称 CNAT 提供 owner tag 或外部 fencing。设备 ID 与 socket 绑定由操作者保证；更换设备必须走显式迁移，不可直接复用账本。连接恢复后重新 dump 建立 ID 索引，RPC 失败或不确定结果使连接/cache 整体失效。增量写入 ACK 与下一批全量回读验证分离；删除须强制回读确认后才移除 finalizer。每次设备协调均校验 actual，不因持久化 Planned/Hash 跳过。没有跨 Kubernetes/VPP 原子事务，依赖单 writer、持久化账本和幂等恢复。

## 10. Goal008 恢复与观测边界

本轮用户专项授权 Codex 开发和自验。单设备 manager 串行化连接、dump 和写操作，排队期间可取消。Goal009 默认每个设备 CR 约 4.5～5.5 秒复核，按需共享最近 15 秒内的全量观察。首次连接、重连、预留新 key、撤销端口及最终清理须重新 dump。清理在当前连接按 ID 删除，再回读确认，最后用 CR resourceVersion 释放旧 key。设备异常使整个连接索引失效。其他 CR 的状态可能要等下一次协调才反映故障。

设备操作前直接读取 CR 和 Service 的 UID/RV，同时按 namespace 和 Service 标签复核 EndpointSlice 集合的 UID/RV。冲突或索引滞后会触发重试。这会增加 API 读取量，仍存在最后一次读取到 RPC 之间的竞争窗口。独占 writer、可信 CR 写权限、稳定设备身份是必要条件。

Applied 表示已完成本轮写入或观察到一致状态，AppliedHash 此时才记录本轮 DesiredHash。写入 ACK 会把该 VIP 标记为待回读。Verified 只覆盖当前连接 dump 可观察到的配置，Ready 还要求引用有效且至少一个后端。它不保证后端健康、存量 session 或实际连通性。v24.10 的 translation details 未完整编码所有顶层 flags，限制见自验记录。

## 11. Goal009 部署与数据流

```text
Kubernetes API Server                                 独占实验设备
Service annotation → NativeService Controller ──┐
管理员显式创建 ─────────────────────────────────┴→ VPPService
Service + EndpointSlice → cache/index → queue → VPPService Controller
      ↑                                ↓ BuildDesired / Store
      └── APIReader 复核、CAS 账本、Status ←┬─ 默认 LogPlanner
                                            └─ Manager → GoVPP socket
                                               ↑ dump       ↓ diff
-----------------------------------------------┼------------┼--------
client → TAP101 → IPv4 FIB → CNAT VIP / Maglev / session → TAP102
   ↑                                                         ↓
   └── VIP 源地址 ← cnat-input-ip4 ← 返回路由 ← Linux → A 或跨节点 B
```

Controller 按 Service 引用索引找到 CR，Slice 标签变化需处理旧、新映射。一个 VIP 的每组协议和服务端口映射一条 translation。后端地址和端口来自匹配的就绪 Slice，零后端撤销规则。默认工作队列按 key 合并事件，每个 Controller 默认 4 个并发协调，设备侧只有一个串行入口。事件立即入队，设备审计带抖动，多个 VIP 按需共享一次 15 秒观察。单次设备同步设 30 秒 context，阻塞中的底层连接建立仍受适配器自身超时约束。

只读规划在设备锁外；需要改变设备时仍在串行区内直接复核身份及来源。最终 API 复核移到锁外，依赖同 key 串行以及 resourceVersion 条件更新。冲突交给队列重试。API 与设备之间仍有时间窗口。回读验证反映某次观察，不能排除随后的漂移。指标对修复和正常变更合并计数。

[hostPath](https://kubernetes.io/docs/concepts/storage/volumes/#hostpath) 只在 device overlay 挂载 g9-control-plane 的 /var/local/goal009 到 /device。设备 ID goal009-kind，显式 --confirm-exclusive-experiment。目录 root:65532 模式 1770，api.sock 和 api.sock.operator.lock 为 root:65532 模式 0660。进程 UID/GID 65532 持有文件锁直到 Manager 关闭。目录稳定、socket 可替换，设备离线时也可先加锁。若更换目录、绕过协议、复用其他设备或引入不可信 writer，锁不再保证安全。默认部署不挂载设备。Lease 仅适用于规划模式。

## 12. Goal009 Round 2 设备观察

设备模式使用 [GoVPP v0.13.0 同步连接](https://github.com/FDio/govpp/blob/v0.13.0/core/connection.go)，避免 AsyncConnect 在 Manager 外自行恢复。每台设备一个受 controller-runtime 生命周期管理的 Runnable。已有连接每秒在设备串行域内检查 socket inode，用 [ControlPing](https://github.com/FDio/govpp/blob/v0.13.0/binapi/memclnt/memclnt_rpc.ba.go) 检查请求与回复，RPC context 750 ms。健康任务的回读 context 5 秒，底层连接另受 socketclient 超时约束。队列等待、进程调度和关闭连接耗时不在 750 ms 内。首次连接由 Sync 建立。失联先清除有效 epoch，丢弃整份设备索引。连接失败共享 250 ms 至 2 s 退避，重新建立会话必须成功 dump 才公布新 epoch。重连后首次有未确认写入时补一次共享回读。常规 15 秒按需审计和约 5 秒 CR 复核保留。

单槽通知合并设备变化。通过 [controller-runtime v0.24.1 source.Channel](https://github.com/kubernetes-sigs/controller-runtime/blob/v0.24.1/pkg/source/source.go) 发送带账本或 Finalizer 的资源事件，每个间隔 10 ms，事件只提示重读。大规模状态传播仍受缓存遍历和队列限制。Sync 在锁外完成来源复核后复查 epoch，Controller 写状态前再次检查。WorkQueue 同键串行与 Kubernetes resourceVersion CAS 保护较新状态。设备变化与 API 写入之间仍可能短暂陈旧，无跨系统事务。

[VPP v24.10 cnat_api.c](https://github.com/FDio/vpp/blob/v24.10/src/plugins/cnat/cnat_api.c) 的 dump handler 遍历全部 translation。新预留只共享排队后才启动、同 VIP 无未验证写入的观察。更晚请求仍需新 dump。每次重新检查键、ID、阻塞项和缺失项；只有单规则桶的键、ID、重建标志、后端逐项一致才复用。删除和非 Maglev 重建仍强制新读，删除后再读。保持独占 writer、UID/RV、来源检查、首次副作用前持久化、ACK 与 Verified 分离。固定并发度下批量新增和删除的扫描量最坏仍为平方级。

### 返回键冲突

[限定拓扑的实测](../results/goal009/round2/collision.jsonl) 显示，保留客户端源的 VIP 转发与直连 PodIP 可能在回程形成相同的 UDP 地址端口组合。VPP 24.10 [cnat_rsession_create](https://github.com/FDio/vpp/blob/v24.10/src/plugins/cnat/cnat_node.h) 使用转发后的端点构造返回键。控制面账本、epoch 和多 VIP 键隔离无法使两个相同返回键携带不同来源信息。对照实验的 C/D 使用同一 namespace 内不同客户端地址，仍保留同源负例。没有引入新的源 NAT 或设备插件。
