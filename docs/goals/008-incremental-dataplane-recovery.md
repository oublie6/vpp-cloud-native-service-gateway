# Goal008 — 增量数据面协调与故障恢复

状态：已授权开发，未验收。基线 cc10992a / Goal007 PASS。ChatGPT 开发，Codex 仅独立验收。

## Stage A — 设备会话与实际状态
复用 GoVPP v0.13.0 CNAT binding / VPP24.10。独立 adapter 返回 translation ID 与后端，更新返回 ID，删除按当前连接 ID；单串行 manager，长连接、epoch、缓存失效及重连。初始及低频全量 dump、按 VIP 索引，正常增量不每 key dump。失败/超时/不确定结果断开并重新查询，不盲重试。ACK 不等于回读验证。

## Stage B — 所有权与协调
独占设备、明确隔离 VIP、禁止旧 Agent 双写。CR 持久化账本（设备 ID、CR UID、translation keys）及 finalizer；首次写前 CAS 保存，设备写前直接重读身份、RV、来源。未知 key 不接管或删除；按 VIP 和已登记 key diff。零 backend、端口变更、引用失效、删除清理；删除强制回读再释放 finalizer，设备不可达保留。重启不能依赖 persisted Planned/Hash 跳过 actual 查询。显式设备模式，默认 planning-only，独立 socket 与本地 writer lock。限制：CNAT 无 owner tag，独占 writer 与稳定设备 ID 为前置条件，不提供生产 fencing；禁止自动迁移历史规则。

## Stage C — 状态和恢复
Applied/Verified/Ready 分离；未验证不 Ready；异常标记失败，保留重试。周期检查发现漂移，连接 epoch 变化重新同步，部分写入与响应丢失幂等收敛，其他 VIP 保持不变。记录真实测试范围，设备状态变化后 status 有有限观察延迟。

## Stage D — 测试与证据
fake session 注入失败、重连 ID 变化、漂移、部分提交/响应丢失、未知归属、两 VIP 隔离、删除、重启；envtest 验证 finalizer/账本持久化、冲突与状态。真实独立 VPP 24.10 实验需要隔离实例及明确设备所有权，禁止使用现有在线 socket 或变更宿主网络；若环境不可用标记 BLOCKED。CI go test/vet/race、生成物、Kustomize 回归；记录 results/goal008/README.md。Goal009 部署、十万规模、双节点和生产 HA 不在本轮。

## 验收
当前未完成，不能视为通过。Codex 独立验收需真实证据和安全边界。
