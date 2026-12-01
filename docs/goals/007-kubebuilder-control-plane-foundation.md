# Goal007 — Kubebuilder 控制面基础与 VPPService 资源模型

> 状态：开发中，已有实现和测试候选，尚未通过完整 CI 或独立验收。2026-11-30。前置：v0.1.0 封版；总体设计见 [v0.2 架构](../architecture-v0.2.md)。仅执行本 Goal，不创建或实现 Goal008/009。

## 1. 背景和学习目标
现有 client-go Controller 用 cap=1 signal + 全量协调。引入标准 Kubebuilder/controller-runtime，理解 Manager/Cache/Indexer/WorkQueue、事件映射、CRD/schema/status、资源所有权和冲突恢复。保留原有 VPP 业务与证据；本阶段不执行实际 GoVPP 写入。

## 2. 实施范围与 Stage
### A — 框架及版本
同步最新 main（遵循 AGENTS.md，工作区不干净或 fast-forward 失败即停止）。阅读 v0.1 封版、Goal006、总体设计、现有 Go 文件与 CI。核对官方兼容矩阵与实际 go.mod，固定 Kubebuilder CLI、controller-runtime v0.24.x 兼容补丁版本、controller-gen、envtest/K8s 版本；保留 Go1.26/SDK v0.36.4/VPP24.10/GoVPP0.13 基线，任何必要变化说明原因。采用标准 scaffold（可在临时目录生成后合并），不得覆盖已有 Makefile、cmd、CI 或历史脚本；新增 Operator 入口、PROJECT、Make targets、config 和最小 RBAC。保留旧 Agent，默认不启用新 Operator 实际部署。记录生成命令与版本。
验收：gofmt、go test ./...、go vet ./...；make generate/manifests 可重复，生成物无意外 diff；Kustomize 渲染/CRD schema 检查。不得将部署样例实际安装到现有集群。

### B — API 和 ownership
新增 cluster-scoped VPPService v1alpha1、DeepCopy、status subresource、schema/default/immutable 约束、samples。canonical name + IPv4 隔离范围 + single VIP ownership；同名 Create 原子占用，AlreadyExists 仅确认同一来源后幂等处理；生成来源 UID 不可被其他资源接管，禁止非法跨 scope OwnerReference。显式绑定先持久化 UID，不能因同名重建换绑；受信 admin-only CRD 写权限、annotation 允许 namespace 配置默认安全拒绝。严格区分自动/显式资源。引用删除、annotation 改动、生成资源被删、冲突解除均有确定性收敛；旧资源删除/新资源创建采用 UID preconditions 和直接读，不能依赖 stale cache 判定删除。无实际设备副作用，不安装虚假设备清理 finalizer；若本阶段演示 finalizer，限 fake 对象和测试，不能阻塞真实删除。
验收：真实 envtest API 测试 CRD 安装/校验、不可变 spec、并发 Create 同 VIP 一胜一冲突、UID 不匹配、非法对象不进入 planner、无越权接管/删除。

### C — 双 Controller、Indexer、计划协调
NativeServiceReconciler: 原生 Service annotation -> VPPService，仅做资源管理。VPPServiceReconciler: For VPPService, Watches Service/EndpointSlice（非 Owns），注册两个 field index，旧/新关联对象映射、delete、zero endpoints、同名重建和重试。复用 existing BuildDesired/normalize 语义或提取纯函数，按 Key 处理，禁止对单对象调用旧全量 Reconcile。使用 fake/recording planner 验证只处理目标资源，不连接 VPP、不调用真实 Upsert/Delete；status 仅 ResolvedRefs/Planned 等，Ready=False 或 Unknown，禁止 Applied/Verified 成功。状态相同不重复 patch，过滤纯 status 更新但保留有效触发；低频有界孤儿/重试机制。并发 Worker 可配置，默认4；无全局扫描热路径。错误须可恢复，非法对象不阻塞无关资源。
验收：envtest 启动真实 Manager+Cache+WorkQueue；创建 Service/EndpointSlice/CRD 后观察映射；Backend 增删/零、旧新 label、annotation 变化、删除/重建、冲突、重复事件、状态更新冲突与失败退避，记录目标 Key 和 planner 调用；两个 VIP 证明 A 变化不触及 B。测试真实 API 与 fake client 区分，禁止用手工调用 Reconcile 替代全部集成测试。

### D — 回归与证据
运行 go test ./...、go vet ./...、go test -race ./internal/controller/...（及新增共享状态相关包，按实际目录调整）、gofmt 检查、生成物一致性、envtest、Kustomize render、现有 CI/脚本语法检查、git diff --check。记录 envtest 版本、命令、PASS/FAIL/BLOCKED、日志摘要和触发/处理 Key 证据，写入 results/goal007/README.md，更新本 Goal 实施记录及 README 状态为待 ChatGPT 验收。失败或环境缺失如实标注，不跳过后宣称完成。不要重跑需要宿主网络改动的历史 E2E；Goal008/009 再在授权的隔离环境回归。

## 3. Non-goals / 安全边界
不改 VPP/CNAT plugin、真实数据面、live VPP socket、系统网络、kube-proxy、集群安装、归档分支；不实现 Goal008 的增量设备写入、Actual State cache 和正式 Finalizer；不实现 Goal009 的部署/HA/十万规模测试。不得引入额外数据库/消息队列。旧 Agent 和新 Operator 不得同时实际写设备。不得提交 token/kubeconfig/证书/大日志。遵循 AGENTS.md 和历史封版约束。

## 4. 实施记录
ChatGPT 开发、Codex 仅独立验收。当前已提交首批 scaffold、API/CRD、Native/VPPService Controller、索引及 planning-only 入口。由于本地工具链不足，使用 CI 实际验证。5242fe54 已通过模块锁、格式、Go tests/vet、envtest 与 race；生成物一致性检查失败，随后按实际生成器 diff 同步（83eb9882）。本轮补齐显式资源身份、竞争申请、planner 失败恢复及重复事件等场景，最终候选仍需完整 CI 和 Codex 独立验收。不得自主创建下一 Goal。

## 5. ChatGPT 验收
待开发完成与 Codex 独立验收；当前无通过结论。

## 6. Round 1 修复

独立报告 [acceptance-round1](../../results/goal007/acceptance-round1.md) 保留 FAIL。已编写 G007-01～03 修复及回归，须新候选 CI 与 Round 2 独立验收，不能用旧 CI 证明新代码。

## 7. 最终验收（2026-12-01）

PASS，仅限 planning-only。候选 04f5bf40，独立验收提交 cc10992a，CI 46388683833 SUCCESS；G007-01～03 关闭，Stage A～D 通过。参见 [Round2](../../results/goal007/acceptance-round2.md)。Manager 完整重启、长期并发、规模和真实 VPP 未在本 Goal 证明。Goal008 已单独授权。
