# v0.2.0 实验/学习版封版说明

2026-12-23。相对 v0.1 独立 Agent 与数据面实验，本版增加了 Kubebuilder CRD、双 Controller、命名空间准入、每个 VIP 的增量规则账本、独占设备连接及失效恢复、可部署镜像、指标与分层验证。旧 Agent 保留，禁止与新 Operator 同写。v0.1 归档维持原位。

从[架构](architecture-v0.2.md)了解控制面与数据面分工，按[隔离演示](../results/goal009/README.md)运行，再检查[故障与 CI 证据](../results/goal009/acceptance.md)、[性能](benchmark.md)和[排障](troubleshooting.md)。封版条件是开发自验核心矩阵通过、无已知阻塞缺陷、实验资源回收，且最终 main 的 [verify](https://github.com/oublie6/vpp-cloud-native-service-gateway/actions/workflows/verify.yml?query=branch%3Amain) 对相同 SHA 成功。仅提供评审材料，未发布镜像、tag 或 release。

## 适用范围

- 可信实验管理员，单逻辑网关，独立 IPv4 VIP，静态返回路由和两节点 kind。默认 planning-only。集群级 CR 权限和目录访问限可信主体。Lease 无法禁止另一个外部 writer。
- VPP 24.10 TAP worker 回程限定 Goal006 候选及显式 cnat-input-ip4。发行版有首包反例。未保证 IPv6、任意入口、长期 aging、多机 HA、会话连续或零中断。
- 常规 Kubernetes Service 推荐原生路径。需要区分集群内外 VIP、研究显式网关、可追踪翻译和恢复时可采用实验路径。承担额外 TAP、软件转发、连接和规则管理成本。十万规模仅用于分组模拟。
- 退出设备模式前先撤销生成来源和显式 CR，保持原设备及 Operator 可达，等待 Finalizer、账本和受管规则清理，再退出实验环境。禁止直接删 CRD、强制剥离 Finalizer 或将旧设备账本复用于新设备。
