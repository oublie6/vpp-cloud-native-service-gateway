# Goal008 开发证据

已授权，初始设计已记录。尚无本 Goal 真实设备测试证据。

Stage A/B/C 初始实现：dataplane.Manager 独占串行 session/epoch、VIP scoped diff、持久化 key 预留回调、ACK/回读区分、失败重连、未知 key 拒绝；GoVPP adapter ID 方法；Operator 默认规划模式，显式独立 socket / ID / exclusive flag 启用设备模式，Linux 本地 lock，暂不允许设备模式 leader election；CR 账本 + Finalizer、来源直接读与 RV CAS、失败状态、定期回读和清理。CI 待验证；实际 VPP E2E 和真实 API 生命周期测试待补齐。

Added development regressions: fake device lost ACK and scoped ownership, restart/current ID and drift repair, reservation failure; envtest lifecycle with actual Kubernetes API and fake device verifying claim persistence before write, unavailable-device deletion retention and cleanup retry. These are not real VPP tests. Latest CI pending.