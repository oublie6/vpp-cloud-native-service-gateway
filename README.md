# VPP Cloud-Native Service Gateway

**项目状态：v0.1.0 实验/学习版已封版（2026-10-16）。** Goal001～006 的主要功能与证据已完成审查，Goal006 为限定 IPv4 TAP 场景的附条件验收，**不是生产级网关或已全面验证的 CNAT 修复**。详见 [封版记录](docs/RELEASE-v0.1.0.md)；固定快照见 [release/v0.1.0](https://github.com/oublie6/vpp-cloud-native-service-gateway/tree/release/v0.1.0)（归档分支，非 Git tag）。

**当前主线（2026-12-24）**　v0.2.0 实验/学习版候选暂缓封版。[Goal009 Round 2 自验](results/goal009/round2/acceptance.md) 为 FAIL。同一 UDP socket 混用 VIP 与直连 PodIP 的回包源异常可重复，双队列双 worker 另有一轮应用缺失 3.125%。默认只规划，设备路径限定为独占的实验 VPP。v0.1 归档不变。

[复现和证据](results/goal009/round2/README.md) · [四路径性能与候选取舍](results/goal009/round2/performance.md) · [同端口反例](results/goal009/round2/collision.jsonl)

[架构和报文路径](docs/architecture-v0.2.md) · [封版条件](docs/RELEASE-v0.2.0.md) · [演示](results/goal009/README.md) · [故障矩阵](results/goal009/acceptance.md) · [基准](docs/benchmark.md)

从 default/echo 的 Service 和 EndpointSlice 生成期望后端，VPPService 声明独立 VIP，GoVPP 将增量变化写入 VPP。默认清单可用 `kubectl kustomize config/default` 离线检查。满足演示的隔离前提后，`bash scripts/goal009/lab.sh` 创建临时集群并验证访问、替换后端、重启和回收。单 worker 和双 worker 的报文结果依赖指定 CNAT 候选及回程 feature。10 万逻辑服务仅在模拟环境测量。

一个面向 **云原生容器网络 / 云网络数据面研发** 的 VPP / GoVPP 学习与工程项目。

本仓库承接前序 `dpdk-high-speed-flow-router` 项目：前序项目负责从零理解和实现 RXQ/TXQ、mbuf、RTC、hash/LPM、multi-lcore、RCU/QSBR 等高性能数据面基础；本项目不再重复实现 packet loop，而是转向学习 **成熟工业级 dataplane 如何组织 graph、worker、FIB、adjacency、feature、service/NAT，以及 Go 控制面如何通过 Binary API 驱动 VPP**。

最终目标不是做一个 VPP CLI demo，而是完成一个可以用于求职展示的：

> **Kubernetes VPP Service Dataplane / Cloud-Native L4 Service Gateway**

---

## 1. 最终目标架构

~~~text
Kubernetes API
  ├─ Service
  └─ EndpointSlice
        |
        v
+------------------------------+
| Go Controller                |
|                              |
| informer / watcher           |
| desired-state store          |
| reconciler                   |
| idempotent update            |
+---------------+--------------+
                |
              GoVPP
                |
          VPP Binary API
                |
                v
+-----------------------------------------------+
| VPP Dataplane                                 |
|                                               |
| interface input                               |
|      |                                        |
|      v                                        |
| service / CNAT lookup                         |
|      |                                        |
| backend selection                             |
|      |                                        |
| rewrite / translation                         |
|      |                                        |
| FIB / adjacency                               |
|      |                                        |
| interface output                              |
+----------------------+------------------------+
                       |
                  TAP / AF_PACKET / memif
                       |
                Linux / Kubernetes

后续具备真实 NIC 条件后，可再评估 DPDK device backend：

NIC -> DPDK PMD -> VPP graph -> Service/FIB -> output
~~~

核心原则：

~~~text
Go 负责控制面
VPP 负责 packet dataplane
GoVPP 负责 Binary API 边界
Kubernetes 负责 desired state 来源
~~~

Go 不逐包处理，也不通过 cgo 自己再写一套 DPDK RX/TX loop。

---

## 2. 为什么做这个项目

前序 DPDK 项目已经解决了“底层为什么这么做”的问题：

- RX/TX queue ownership；
- mbuf / mempool ownership；
- Run-To-Completion；
- RSS / flow affinity；
- NUMA / cache locality；
- exact-flow hash / IPv4 LPM；
- DROP / FORWARD / REWRITE；
- multi-lcore；
- immutable snapshot；
- RCU / QSBR；
- benchmark 与 failure cleanup。

本项目要解决下一层问题：

1. VPP 的 **vector / frame / graph / node** 与 DPDK burst/RTC 有什么关系；
2. VPP worker 如何组织 packet processing；
3. FIB、adjacency、DPO 等成熟转发抽象如何工作；
4. feature arc 如何把功能插入已有 graph，而不是自己写完整 packet loop；
5. VPP Binary API 如何把控制面和数据面解耦；
6. GoVPP 如何生成/使用 API bindings、调用 RPC、读取 stats；
7. VPP 现有 CNAT / Service 能力如何实现 VIP -> backend；
8. Kubernetes Service / EndpointSlice 如何转换成 VPP runtime state；
9. backend add/delete、scale in/out、失败恢复如何做到幂等 reconcile；
10. 双节点条件下 local/remote backend 的数据路径如何验证。

---

## 3. 项目最终功能

最终版本至少实现以下能力。

### 3.1 Go 控制面

Go controller 负责：

~~~text
Kubernetes Service / EndpointSlice
        |
        v
normalize desired state
        |
        v
ServiceStore / BackendStore
        |
        v
reconciler
        |
        v
GoVPP
        |
        v
VPP
~~~

至少支持：

- watch Service；
- watch EndpointSlice；
- Service add/update/delete；
- Backend add/update/delete；
- desired state 与 actual VPP state 的幂等 reconcile；
- VPP/GoVPP reconnect 后重新收敛；
- 日志、基础 metrics 与可诊断状态。

### 3.2 VPP Service Dataplane

第一版优先复用 VPP 已有能力，而不是重新实现成熟组件。

目标包括：

- IPv4 TCP/UDP VIP；
- 多 backend；
- Service -> backend selection；
- L3/L4 rewrite / translation；
- VPP FIB forwarding；
- local backend；
- cross-node backend；
- backend 动态增删；
- 多 worker 条件下功能验证；
- packet trace / node counter / interface counter 诊断。

负载分配优先研究 VPP 现有 CNAT / load-balancing 能力；如果当前 VPP 版本的 CNAT/API 与目标不完全匹配，再基于真实能力调整设计，禁止在不了解现有机制的情况下先重造一套 LB/NAT。

### 3.3 Kubernetes 双节点实验

至少使用两个节点验证：

~~~text
Client / test namespace
        |
      VIP
        |
      VPP
     /   \
local   remote
backend backend
~~~

至少覆盖：

- 同节点 backend；
- 跨节点 backend；
- EndpointSlice 增加 backend；
- EndpointSlice 删除 backend；
- Service 删除；
- controller/VPP 重启后的状态恢复；
- 同一个 flow 的 backend affinity（具体语义依据最终 LB 实现）；
- 多 flow distribution；
- packet trace 与状态验证。

---

## 4. kube-proxy 共存策略

项目早期 **不直接全局替换 kube-proxy**。

先采用隔离测试 VIP 范围，例如：

~~~text
普通 Kubernetes Service CIDR
    -> 现有 kube-proxy / CNI 继续负责

VPP test VIP CIDR
    -> 只由 VPP Service Dataplane 负责
~~~

原则：

> 同一个节点上的同一个 VIP，不允许 kube-proxy 和 VPP 同时宣称 ownership。

推荐逐步推进：

~~~text
Phase 1
kube-proxy 保持不动
+ 独立 VPP test VIP

Phase 2
Service / EndpointSlice 驱动 VPP test VIP

Phase 3
受控测试真实 ClusterIP Service

Phase 4
再评估局部或完整 kube-proxy replacement
~~~

不在第一阶段为了“看起来更完整”而破坏 CoreDNS、`kubernetes.default.svc` 等现有 Service。

---

## 5. 学习路线

本项目采用 **5 个较大的 Goal**，减少频繁切换任务，让每个阶段包含更多机制学习、源码理解、实验验证和工程实现。

~~~text
Goal 001
VPP Runtime / GoVPP / Graph / L3 Forwarding
+ 固定版本与环境
+ VPP 启动 / CLI / Binary API socket
+ GoVPP ShowVersion
+ interface / graph / node / frame / worker
+ TAP / network namespace
+ two-interface L3 forwarding
+ FIB / DPO / adjacency
+ packet trace / counters

        ↓

Goal 002
GoVPP Control Plane / FIB / Stats / CNAT Service
+ interface / route programming
+ FIB add/delete
+ Stats API
+ CNAT Translation / Backend / Session
+ VIP -> multiple backends
+ TCP / UDP
+ Maglev / session stickiness
+ reverse path / session lifecycle
+ dynamic backend add/delete

        ↓

Goal 003
Go Service Model / Reconciler / Kubernetes Integration
+ desired state / actual state
+ idempotent reconcile
+ reconnect / recovery
+ Service informer
+ EndpointSlice informer
+ Kubernetes -> Go -> GoVPP -> VPP

        ↓

Goal 004
Two-Node Service Dataplane / Recovery / Observability
+ local / remote backend
+ scale in / scale out
+ Service / Backend delete
+ VPP restart
+ GoVPP reconnect
+ controller restart
+ trace / counters / stats
+ troubleshooting
+ software benchmark

        ↓

Goal 005
Small Custom VPP Plugin / Finalization
+ node registration
+ frame / buffer traversal
+ next-node
+ feature arc
+ trace / counters
+ custom Binary API
+ GoVPP custom API
+ architecture / troubleshooting / benchmark docs
+ final project summary
~~~

所有 5 个 Goal 都计划完成，Goal 005 不再作为可选项。

Goal 可以根据实际版本和实验结果调整内部 stage，但不得跳过机制学习直接堆最终功能。

---

## 6. 与前序 DPDK 项目的关系

~~~text
P4 / P4Runtime
        ↓
DPDK High-Speed Flow Router
        ↓
VPP / GoVPP
        ↓
Kubernetes Service Dataplane
        ↓
Cloud Native / Cloud Network Dataplane
~~~

前序项目回答：

> 一个高性能用户态 dataplane 从 queue、mbuf、lookup、ownership 到 RCU/QSBR 应该怎么自己实现？

本项目回答：

> 一个成熟工业 dataplane 如何用 graph、worker、FIB、feature、Binary API 和控制面协同，把这些机制组织成可扩展网络系统？

因此本项目不会为了“代码更多”而重复实现已经封板的 DPDK Flow Router。

---

## 7. Non-goals

本仓库现阶段明确不做：

- 从零重写 DPDK RX/TX loop；
- 自己实现完整 FIB；
- 自己实现 ARP/neighbor stack；
- 自己实现完整 NAT/CNAT；
- 自己实现完整 Maglev/LB framework，除非后续 Goal 明确需要并有充分理由；
- 完整 CNI replacement；
- 完整 Calico/Cilium replacement；
- L7 proxy；
- TCP termination；
- service mesh；
- Envoy 替代品；
- Web frontend；
- 大规模 CRD framework；
- 生产级 HA control plane。

优先保证主线：

> **Kubernetes desired state -> GoVPP -> VPP Service Dataplane**

---

## 8. 与 Calico-VPP 的关系

Calico-VPP 可以作为参考实现和源码教材，但本项目不直接以“fork Calico-VPP 改几行”为主要交付方式。

重点参考：

~~~text
Kubernetes Service state
        |
        v
service handler / reconciler
        |
        v
VPP link / API
        |
        v
CNAT / forwarding
~~~

本仓库保持实现范围小、路径清晰，使每一层都能解释、测试和独立验收。

---

## 9. 预期仓库结构

~~~text
.
├── AGENTS.md
├── README.md
├── cmd/
│   └── vpp-service-agent/
├── internal/
│   ├── controller/
│   ├── model/
│   ├── reconcile/
│   └── vpp/
├── pkg/
├── deploy/
│   ├── vpp/
│   └── kubernetes/
├── scripts/
├── docs/
│   ├── goals/
│   ├── architecture.md
│   ├── learning-notes.md
│   └── troubleshooting.md
├── tests/
└── results/
~~~

不要求第一天就创建所有目录；目录随 Goal 推进逐步落地。

---

## 10. 工程与学习原则

1. **机制优先**：每个 Goal 不只是“跑通”，还要能解释 packet/control path。
2. **复用成熟能力**：优先理解和调用 VPP 已有 FIB/CNAT/feature，再决定是否扩展。
3. **版本可追溯**：VPP、GoVPP、Go、Kubernetes 版本必须记录。
4. **software evidence != hardware evidence**：软件 TAP/AF_PACKET benchmark 不宣称真实 NIC 性能。
5. **控制面幂等**：Kubernetes controller 必须围绕 desired state/reconcile 设计，而不是堆命令式 API 调用。
6. **故障路径必须验证**：VPP 重启、GoVPP disconnect、backend 删除等不能只测 happy path。
7. **小步 Goal**：一个 Goal 解决一组紧密相关的问题，完成后由 ChatGPT 验收再继续。

---

## 11. 历史状态（2026-10-16 v0.1 封版）

~~~text
DPDK High-Speed Flow Router v0.1     ✅ 已封板（独立项目）
VPP Cloud-Native Service Gateway   ✅ v0.1.0 实验/学习版封版
  Goal001  ✅ 正式功能验收通过
  Goal002  ✅ 代码与真实运行证据审查通过
  Goal003  ✅ 代码与真实运行证据审查通过
  Goal004  🟡 跨节点功能验证通过；原双 worker UDP 问题由 Goal006 定向修复，保留适用限制
  Goal005  ✅ 观测插件功能审查通过；异常回滚在 Goal006 加固
  Goal006  ✅ 附条件验收（独立 VPP IPv4 TAP、显式 input feature）
~~~

**v0.1 工程主线封版，历史 Goal 不再执行。** v0.2 当前进度见文首。 以上不代表 ChatGPT 直接连接测试机独立复跑，不代表生产可用。详细交付、版本、剩余限制及维护规则见 [v0.1.0 封版记录](docs/RELEASE-v0.1.0.md)、[Goal006 最终验收](docs/goals/006-cnat-multiworker-hardening-and-release.md)、[运行证据](results/goal006/README.md)。


## Goal006：遗留稳定性问题收尾（2026-10-15）

[正式 Goal006](docs/goals/006-cnat-multiworker-hardening-and-release.md)：发行版 CNAT 的双 worker 零延迟 UDP 首包错误已复现；固定 VPP v24.10 的候选补丁在分离 RX 下通过每轮 100 flow、三轮首回包验证和重启复验。用户授权后，Goal001 独立常驻 VPP 已从专用目录加载候选插件并再次通过零延迟、rollback/reinstall 和默认 Service E2E；系统发行版插件文件未改。接收 backend 回包的接口仍需启用 `cnat-input-ip4`。Goal005 插件失败回滚、Kubernetes v1.36.4 SDK/真实 API、watch 断连恢复与跨节点 Pod TCP、最小 CI 和受影响回归也已实现。ChatGPT 于 2026-10-16 完成代码/证据验收，**附条件通过**：仅确认 IPv4 TAP 的定向输入 feature 回归，不代表 IPv6/任意 backend ingress 自动生效或生产级并发正确性。完整证据与正式验收：[Goal006](docs/goals/006-cnat-multiworker-hardening-and-release.md)、[results/goal006](results/goal006/README.md)。

---

## 12. 2026-10-09 对话知识归档 / 新对话接续

- **以下为 2026-10-09 的历史接续快照**：当时 Goal001 ✅ 已验收通过、Goal002 ⬜ 尚未启动。当前工程状态以文首 v0.2 状态为准。
- [Goal001 VPP runtime、adaptive vector activity、DPO 并发/adjacency lifetime 及完整接续笔记](docs/2026-10-09-goal001-vpp-runtime-dpo-concurrency-handoff.md)。
- [高性能学习仓库本轮知识点与掌握程度](https://github.com/oublie6/high-performance-network-learning/blob/main/notes/2026/2026-10-09-vpp-runtime-dpo-concurrency-learning-handoff.md)。
- 已掌握（源码对照）：VLIB graph/RTC 与 worker main-loop boundary；128-loop 双桶 vector activity；DPO slot 64-bit 原子更新；refcount、barrier 和 adjacency 的生命周期；rewrite / incomplete→complete 的同步。注意 DPO stacking 是 **LB child → adjacency parent**，并非旧对话里偶尔反用的术语。
- 接下来先补 Goal001 理论复盘的约 20%～25%：glean/ARP 首包状态、/32 complete adjacency、正反向 UDP/trace/counter，以及 cleanup 异常路径；之后再进入 Goal002 的 GoVPP/CNAT 设计（先查 24.10 API/schema）。不重做已通过的 Stage1～4。

### 当前 Goal（2026-12-22）

Goal007 PASS（[Round2](results/goal007/acceptance-round2.md)，仅规划控制面）；[Goal008](docs/goals/008-incremental-dataplane-recovery.md) 完成增量协调和故障恢复自验，详见[报告](results/goal008/acceptance.md)及[隔离实验](results/goal008/README.md)。[Goal009](docs/goals/009-deployment-reliability-benchmark-and-release.md) 已完成开发自验工作。
