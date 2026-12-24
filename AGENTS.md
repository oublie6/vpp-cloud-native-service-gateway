# AGENTS.md

本文件定义 `vpp-cloud-native-service-gateway` 仓库中 Codex / Agent 的长期工作规则。

项目目标不是快速堆功能，而是以可解释、可测试、可追溯的方式完成：

> **Kubernetes Service / EndpointSlice -> Go Controller -> GoVPP -> VPP Service Dataplane**

后续 Agent 必须优先遵守本文，而不是根据单次提示词自行扩大范围。

---

## 1. 协作模式

本项目默认工作流：

~~~text
ChatGPT
-> 设计 Goal / 开发 / 测试 / 文档 / focused commit

Codex
-> 同步最新 main
-> 独立验收（仅审查、运行测试、记录证据，不修改业务实现）

ChatGPT
-> 阅读验收证据
-> 修复 / 解释机制
-> 决定下一 Goal
~~~

Codex 不得自行创建下一 Goal，不得在完成当前 Goal 后继续“顺手扩展”。

---

## 2. 每次执行前必须同步 Git

每次任务开始前必须执行：

~~~bash
git status --short
git branch --show-current
git fetch origin
git pull --ff-only origin main
~~~

规则：

- 必须基于远端最新 `main`；
- 工作区存在未提交修改时，不允许覆盖、丢弃、自动 stash；
- `git pull --ff-only` 失败、分叉或冲突时立即停止并报告；
- 禁止 `git reset --hard`；
- 禁止 force push；
- 禁止未经确认的 rebase；
- 禁止覆盖用户本地未提交内容。

同步后重新阅读：

~~~text
AGENTS.md
README.md
当前 Goal
docs/architecture.md（存在时）
相关上一 Goal 验收记录
~~~

不能依赖旧 clone、旧聊天上下文或旧 Goal 继续开发。

---

## 3. 当前项目边界

### 3.1 Go 是控制面，不是 packet hot path

目标：

~~~text
Go controller
-> GoVPP
-> VPP Binary API
-> VPP dataplane
~~~

禁止重新实现：

~~~text
Go
-> cgo
-> 自己写 rte_eth_rx_burst/rte_eth_tx_burst
~~~

前序 DPDK 项目已经完成这部分学习，本项目必须转向 VPP 架构。

### 3.2 VPP owns dataplane

packet parse、FIB、adjacency、feature、CNAT/service、worker graph 等优先使用 VPP 现有框架。

只有当前 Goal 明确要求时才新增自定义 VPP plugin。

禁止为了“证明会写 C”而重写：

- FIB；
- ARP / neighbor；
- CNAT/NAT；
- 完整 Service LB；
- 通用 graph engine。

### 3.3 GoVPP 是正式控制边界

Go 与 VPP 主要通过：

- Binary API；
- generated binapi / RPC；
- Stats API；
- 必要时 event/notification。

禁止大量依赖 `vppctl` shell command 作为正式控制面实现。

CLI 可用于学习、debug、trace、验收交叉检查；项目控制面最终必须通过 GoVPP/Binary API。

---

## 4. 版本与 API 兼容性

VPP / GoVPP API 会变化。

每个涉及 GoVPP bindings 的 Goal 必须明确记录：

~~~text
VPP version
GoVPP version / module version
Go version
OS / kernel
Kubernetes version（进入 K8s 阶段后）
~~~

原则：

- 优先使用稳定 release，不默认追 `master`；
- GoVPP bindings 必须与实际 VPP API schema 匹配；
- 如需自行生成 binapi，必须记录 API JSON 来源和生成命令；
- 不允许为了编译通过随机升级/降级依赖；
- 版本调整必须写入 Goal 实现记录；
- 涉及当前版本、安装命令、CNAT API 等内容时，先查官方文档或实际安装环境，不凭旧博客猜测。

---

## 5. 第一阶段 I/O 边界

当前主要运行环境是普通云服务器 / 虚拟机。

第一阶段允许：

- TAP；
- AF_PACKET；
- memif；
- Linux network namespace；
- software VPP dataplane。

第一阶段禁止为了性能展示主动引入：

- VFIO；
- 管理网卡 bind/unbind；
- hardware RSS/RETA；
- SmartNIC；
- RDMA；
- cross-NUMA tuning。

以后如果有真实 NIC，必须单独设计硬件 Goal。

software benchmark 只能表述为 software evidence，禁止写成 line-rate 或真实 NIC 性能。

---

## 6. Kubernetes 集成原则

进入 Kubernetes 阶段后，必须采用 desired-state / reconcile 模型：

~~~text
Service informer
EndpointSlice informer
        |
        v
internal desired state
        |
        v
reconciler
        |
        v
GoVPP operations
        |
        v
VPP actual state
~~~

要求：

- add/update/delete 幂等；
- duplicate event 不应破坏状态；
- event 顺序变化不能让状态永久错误；
- VPP 重启/GoVPP reconnect 后可以重新 reconcile；
- 不把 Kubernetes informer callback 直接写成一长串不可恢复的命令式 VPP 操作。

### kube-proxy coexistence

项目早期必须使用隔离 VPP test VIP 或其他明确流量引导方式。

禁止在同一个节点上让 kube-proxy 和 VPP 同时拥有同一个 VIP，而不说明冲突处理。

不允许第一阶段全局关闭 kube-proxy，除非当前 Goal 已经证明 CoreDNS、API Service 等关键依赖不会被破坏。

---

## 7. VPP 学习重点

Agent 在实现功能时，需要保留足够证据支持学习：

~~~text
vlib / vnet
vector / frame / buffer
graph / node / next node
worker
feature arc
FIB
adjacency
DPO
CNAT / Service
Binary API
Stats API
packet trace
~~~

如果一个 Goal 只是“CLI 能 ping 通”，但无法解释 packet 经过哪些 graph/node 或 control state 如何写入 VPP，则不算完整学习成果。

---

## 8. 自定义 VPP plugin 规则

自定义 plugin 是后置学习内容，不是项目起点。

只有在：

1. 已理解现有 VPP graph/feature；
2. 主 Service dataplane 已经跑通；
3. 当前能力确实无法通过现有 VPP feature/plugin 完成；

或者当前 Goal 明确用于学习 plugin 开发时，才写 plugin。

首个 plugin 应保持很小，例如：

- service stats；
- classify / mark；
- observability feature node。

plugin 必须至少包含：

- node registration；
- frame/buffer traversal；
- next-node 逻辑；
- trace 或 counter；
- Binary API（如果有控制参数）；
- GoVPP 调用测试。

---

## 9. 代码风格

优先级：

~~~text
清晰
> 可解释
> 可测试
> 再考虑微优化
~~~

### Go

- 避免过度抽象；
- 不为未来可能需求提前设计复杂 interface hierarchy；
- 小型命名 helper 优于深层匿名函数；
- error 必须带上下文；
- context lifecycle 明确；
- informer / reconciler 状态转换要可测试；
- 避免 reflection / metaprogramming；
- 不为“高级感”引入没必要的 generic abstraction。

### C / VPP plugin

- 仅在 plugin Goal 中出现；
- packet hot path 代码要直接、顺序清晰；
- pointer arithmetic、buffer access、next-node 选择必须有解释性 helper 或注释；
- 不做未经 benchmark 支持的微优化；
- ownership / buffer lifetime 必须明确。

---

## 10. 文档与注释语言

说明性内容默认中文：

- README；
- AGENTS；
- Goal；
- architecture；
- troubleshooting；
- Go/C/Shell 解释性注释。

identifier、API/type/function name、VPP/GoVPP 固有术语、command、log field、protocol name 保持英文。

例如 frame / vector / node / FIB / adjacency / DPO / CNAT / feature arc 无需强行翻译。

---

## 11. 测试原则

每个 Goal 至少要有与范围匹配的验证层级。

基础：

~~~text
gofmt
go test ./...
go vet ./...
~~~

如有 shell/python：

~~~text
bash -n
python3 -m py_compile
~~~

VPP/GoVPP Goal 不能只验证程序 exit code，至少检查：

- VPP process / API socket；
- GoVPP connection；
- API reply；
- VPP actual state；
- 必要的 packet E2E；
- cleanup。

Kubernetes Goal 至少检查：

- informer event；
- desired state；
- reconcile；
- VPP actual state；
- packet behavior；
- delete / restart / reconnect。

---

## 12. 失败路径

不要只写 happy path。随着项目推进，逐步覆盖：

- VPP 未启动；
- API socket 不存在；
- GoVPP disconnect；
- VPP restart；
- incompatible API；
- invalid desired state；
- Service 删除；
- Backend 删除；
- duplicate event；
- partial reconcile failure；
- Kubernetes watch reconnect。

失败时不允许悄悄产生“Go 认为成功但 VPP 实际失败”的永久分歧。

---

## 13. 性能与 benchmark

本项目重点先是 architecture correctness。

做 benchmark 时必须记录：

- VPP version；
- I/O backend；
- worker count；
- CPU / NUMA；
- packet size；
- flow count；
- offered load；
- RX/TX/drop；
- vector rate / node counters（可行时）；
- generator 类型；
- 是否经过 Linux kernel/TAP。

禁止把 TAP / AF_PACKET / Python generator 结果解释成 VPP line-rate 或 DPDK hardware performance。

---

## 14. Git 与提交

每个 Goal 应形成 focused commit。

建议格式：

~~~text
vpp: ...
govpp: ...
controller: ...
test: ...
docs: ...
~~~

禁止一次提交混入无关重构、格式化全仓库、依赖大升级、多个未验收 Goal、大日志 / pcap / binary / build output。

提交前：

~~~bash
git diff --check
git status --short
~~~

并检查 secrets、token、kubeconfig、证书和 host-specific 敏感数据。

---

## 15. Goal 文档要求

Goal 放在 `docs/goals/`。

每个 Goal 至少写清楚：

1. 背景；
2. 要学习的机制；
3. 要实现的功能；
4. 明确 non-goals；
5. 环境/版本；
6. 实现边界；
7. 验收命令；
8. 必须证明的运行证据；
9. Codex 实现记录；
10. ChatGPT 验收结论。

没有真实运行证据时，不允许把 Goal 标为完成。

---

## 16. 当前 5-Goal 演进路线（2026-10-09 生效）

> 早期九 Goal 计划已合并为五个较大 Goal。以本节和 README 为准；不允许根据历史 Goal 编号误判进度。

~~~text
Goal 001 ✅ 已完成并通过真实 VPP24.10 工程验收
  Runtime / GoVPP / TAP graph / L3 forwarding / trace
  （理论回讲约 75%～80%，还有少量首包/trace/cleanup 复盘）

Goal 002 ⬜ 未启动
  GoVPP Control Plane / FIB / Stats / CNAT Service
  VIP/backend/session/TCP/UDP/动态增删

Goal 003 ⬜ 未启动
  Go Service Model / Reconciler / Kubernetes Integration

Goal 004 ⬜ 未启动
  Two-Node Service Dataplane / Recovery / Observability

Goal 005 ⬜ 未启动
  Small Custom VPP Plugin / Finalization（计划完成，并非可选）
~~~

Goal001 现成的证据、代码与验收以 `docs/goals/001-vpp-govpp-environment-baseline.md` 和 `results/goal001/README.md` 为准。Goal002 不得在 Goal001 理论回讲收尾前被自动执行，且启动前必须匹配 VPP24.10 核对 GoVPP/CNAT API/schema。

---

## 17. 新对话权威接续状态（2026-10-09）

新对话请先按顺序阅读：

1. `docs/2026-10-09-goal001-vpp-runtime-dpo-concurrency-handoff.md`；
2. `README.md` 的当前 Goal 与五阶段路线；
3. `docs/goals/001-vpp-govpp-environment-baseline.md` 的最终验收段落；
4. `results/goal001/README.md`（真实 packet trace / counters / ARP / cleanup）；
5. 高性能学习仓库 `notes/2026/2026-10-09-vpp-runtime-dpo-concurrency-learning-handoff.md`。

本轮已理解：worker main-loop boundary、128-loop adaptive activity 双桶、RTC、DPO child/parent（LB child stack onto adjacency parent）、64-bit dpo_copy atomic、adjacency 对象 refcount=0 后 barrier 回收、adj rewrite 内容更新的 barrier 与 back-walk。此前部分笔记曾反转 DPO parent/child 或把 ip4-load-balance 当普通 trace 必经 node；以 matching-tag 源码和实际 Goal001 trace 为准。

继续顺序：**glean/ARP→resolved /32 adjacency（首包丢失）→正反向 UDP/trace/counters→cleanup 边界→Goal001 知识小结→设计 Goal002**。不要重讲已掌握的 DPO/barrier，也不要把尚未实施的 Goal002 写成已完成。

### 源码 / 证据边界

任何新的 VPP 机制结论仍需先读取 FD.io VPP 24.10 官方源码/文档；本次只是记录已核对的材料与学习位置，不替代重新核对。单 `vpp_main` 的 TAP software 实验不等于 multi-worker / hardware NIC 的性能或功能验证。

---

## 18. 正式资料优先与回答依据

本项目后续所有涉及 VPP / GoVPP / dataplane 机制、API 语义、版本行为、实现设计与验收结论的回答和代码决策，必须先核对正式资料，不允许仅凭聊天记忆、经验印象或二手博客下结论。

资料优先级：

1. 与当前项目版本匹配的 FD.io VPP 官方文档；
2. 与当前 VPP release/tag 匹配的 VPP 官方源码、源码注释、API JSON 与 CLI help/runtime 输出；
3. GoVPP 官方仓库、版本对应的 generated binapi、官方示例与文档；
4. 相关正式标准/RFC、Linux kernel 官方文档或上游源码；
5. 本项目在真实环境中采集并可复现的运行证据；
6. 社区文章、博客、问答只能作为补充线索，不能作为关键机制结论的唯一依据。

执行规则：

- ChatGPT / Codex / Agent 在解释 VPP 机制前，先查与当前版本相符的官方文档或官方源码；
- 涉及 parent/child、DPO、FIB、adjacency、feature arc、graph/node/frame、worker、CNAT、Binary API 等容易产生术语歧义的内容，必须以官方定义为准；
- 官方文档与源码存在版本差异时，以项目实际 VPP 版本对应源码和实际运行行为为最终依据，并明确说明版本；
- 官方资料与此前聊天中的 mental model 冲突时，必须直接指出并修正，不得为了维持前文一致而继续错误解释；
- 如果正式资料没有明确说明，必须标注为“推断 / 当前理解 / 待实验证实”，不能包装成官方结论；
- 回答中应尽量指出所依据的官方文档、源码文件/函数、API schema 或真实运行证据，保证结论可追溯；
- 不允许把未核对的博客、搜索摘要或模型记忆写成项目长期知识；
- 学习笔记中的关键结论同样需要记录其依据，尤其是纠正既有认知时。

当前 VPP 基线为 24.10 release 时，源码级机制解释默认优先核对对应的 VPP 24.10 tag/release，而不是直接引用 master 的实现行为。

---

## 19. 2026-10-15 当前执行授权：Goal006（覆盖上述历史进度快照）

用户已授权由 ChatGPT 设立 **Goal006**。当前 Goal：[docs/goals/006-cnat-multiworker-hardening-and-release.md](docs/goals/006-cnat-multiworker-hardening-and-release.md)。以上 2026-10-09 的 Goal002 未启动、Goal001 理论学完前不得开始等文字为历史快照，**不再是当前进度和执行阻塞**；其安全、版本、源码依据与 Git 工作流规则仍然有效。

原 Goal002～005 的实现和真实证据已审查：Goal002/003/005 主要功能达标，Goal004 因双 worker 首次快速 UDP 应答偶发未经 VIP 逆向改写而附条件通过。不能声称零延迟双 worker 行为已修复。

Codex **仅被授权**围绕 Goal006 Stage A→D 完成遗留收尾，并可连续推进。Stage A 为最高优先级；200ms sleep、跳过首包或退回单 worker 不是修复。破坏性网络/系统变更必须服从 Goal006 的边界，保留 SSH/TCP Node 连接及 Kubernetes 现有状态，不私自升级 VPP/kubelet 或修改宿主管理网络。若需修改现有系统安装的 VPP 二进制/插件、真实集群控制平面或 live 连接，停止并取得单独授权。

运行证据放到 results/goal006/README.md；所有 Stage 按真实结果记录 DONE/BLOCKED，未修复不得宣称全部完成。代码完成后由 ChatGPT 再次审查并给出最终验收。不得由 Codex 擅自创建 Goal007。

2026-10-15 执行进度：Goal006 Stage A～D 已由 Codex 实现并本机复验。用户已单独授权 Stage A 的常驻切换：Goal001 独立 VPP 从专用目录加载固定 VPP 24.10 CNAT 候选补丁，系统发行版文件未改；双 worker 零延迟首包、rollback/reinstall 与默认 Service E2E 通过。接收 backend 回包的接口仍须启用 `cnat-input-ip4`。ChatGPT 已于 2026-10-16 对 Goal006 完成**附条件验收**：Stage B/C/D 通过、Stage A 仅限独立 VPP IPv4 TAP + 显式启用 `cnat-input-ip4` 的候选路径。源码共享 IPv4/IPv6、其他 ingress 和 session aging/长期并发仍未普适验证；不得声称生产级或全部场景修复。具体以 `docs/goals/006-cnat-multiworker-hardening-and-release.md` 的正式验收与 `results/goal006/README.md` 为准。

---

## 20. 2026-10-16 正式封版规则（最高优先级的当前状态）

用户明确要求将本项目**封版**，版本标识 **v0.1.0 实验/学习版**。本节取代上方 2026-10-09/10-15 关于“当前 Goal”、“自动连续开发”以及“待 ChatGPT 验收”的过期执行状态；上方项目架构、安全、版本、学习和 Git 要求继续有效。

- **当前无待开发 Goal。** Goal001～006 均完成主要功能；Goal006 已于 2026-10-16 获 ChatGPT **附条件验收**，范围与限制见 `docs/goals/006-cnat-multiworker-hardening-and-release.md`、`docs/RELEASE-v0.1.0.md`。
- 固定归档分支 `release/v0.1.0` **不得修改或强制移动**（这是协作约定，不是 GitHub 权限保护或 Git tag）。不得主动新建 Goal007、开发新功能、改动封版代码、升级 VPP/GoVPP/Kubernetes、重启 live VPP 或改变宿主网络/真实集群。
- Codex 在未来学习/讲解任务中只能执行只读源码查阅、文档整理和无需网络变更的分析；修改代码、运行破坏性集成测试或维护补丁均需用户新的明确授权，且必须先阅读封版限制与本节。
- Goal006 一行 CNAT 补丁依赖显式 `cnat-input-ip4`；未覆盖 IPv6、任意 ingress、长期 Session aging/scanner 或生产级并发。不得夸大实验范围或性能结论。
- 归档快照、证据、CI、实验安全与后续学习路线，详见 `docs/RELEASE-v0.1.0.md`。

---

## 21. 2026-11-30 当前执行授权：v0.2 / Goal007（覆盖旧执行状态）

用户已批准 [v0.2 总体设计](docs/architecture-v0.2.md) 和启动 [Goal007](docs/goals/007-kubebuilder-control-plane-foundation.md)。本节仅覆盖第20节“无待开发 Goal”和禁止新建 Goal007 的历史执行限制；v0.1 归档、所有既有证据、正式资料优先、Git 与宿主网络安全要求继续有效。release/v0.1.0 不得移动或修改。

ChatGPT 按 Goal007 Stage A→D 连续实施框架/CRD/双 Controller/索引/资源归属/测试及文档；Codex 仅独立验收；必须使用 fake/recording planner，不接入真实 VPP，不部署到真实集群，不修改 VPP plugin、网络或 live 实例。保留旧 Agent；不得双写。Goal008/009 仅为规划，必须在 ChatGPT 验收和新的执行授权后开始。记录真实证据，不得将设计、模拟测试或 RPC 未执行标为真实数据面成功。当前状态：Goal007 已授权、开发中、待独立验收。

## 22. 2026-11-30 工作流修正（用户明确要求）

ChatGPT 负责开发与修复，Codex 仅独立验收，不负责业务实现。覆盖此前关于 Codex 实施 Goal007 的职责表述，保留当前 Goal 范围和全部安全约束。未通过 CI 的候选不得直接视为验收通过；Codex 不修改业务代码或依赖，不自行开启下一 Goal，发现缺陷报告给 ChatGPT。

## 23. 2026-12-01 Goal007 最终验收及 Goal008 执行授权

Goal007 由 ChatGPT 最终技术验收 PASS（planning-only）：候选 04f5bf40，Round2 报告提交 cc10992a，CI 46388683833 SUCCESS。G007-01～03 关闭，保留未测边界。用户授权 ChatGPT 开发 [Goal008](docs/goals/008-incremental-dataplane-recovery.md)，Codex 仅独立验收。Goal009 未授权。允许实现 GoVPP adapter 和独立软件 VPP 实验用例；禁止连接在线 VPP、真实集群或修改宿主网络/系统 VPP/归档分支。默认规划模式；真实写入必须显式独立 socket、稳定设备 ID 和独占 writer 前提，不能以 CIDR 作为所有权。未通过 CI 或真实隔离测试不得声称设备成功。

## 24. 2026-12-22 Goal009 专项授权

Goal008 已通过开发自验。用户授权 Codex 在 [Goal009](docs/goals/009-deployment-reliability-benchmark-and-release.md) 范围内连续设计、开发、优化、隔离实验、自验、提交及推送 main。本节覆盖第 22、23 节旧分工与未授权状态。仅使用本轮独立设备和临时集群，保留宿主网络、在线 VPP、真实集群及 v0.1 归档。不发布镜像、tag 或 release，不创建 Goal010。

2026-12-23 Goal009 已完成开发、隔离实验与证据整理，详见 [自验](results/goal009/acceptance.md) 及 [v0.2.0 边界](docs/RELEASE-v0.2.0.md)。以最终 main 对应 verify 成功为封版条件。保留默认 planning-only、候选插件及显式回程 feature 限制。专项授权在本轮收尾后结束。

## 25. 2026-12-24 Goal009 Round 2 封版评审

用户专项授权 Codex 在 Goal009 内开发、优化、隔离验证及推送 main，覆盖上一轮结束状态。现已停在封版评审。[自验](results/goal009/round2/acceptance.md) 为 FAIL。完整复跑通过流程检查，但同一 UDP socket 先后访问 VIP 和同一 PodIP 的返回源错误可复现，双队列双 worker 的长测也有异常。不得将 CI 成功、分离客户端源地址或首包测试通过写成这些问题已解决。保留 planning-only、独占 writer、Goal006 候选与显式回程 feature。该专项授权于评审交付后结束，不新建 Goal010，不发布镜像、分支、tag 或 Release，保护 v0.1 归档。
