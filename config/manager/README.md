# Goal007 manager

本阶段仅提供 cmd/operator 本地 envtest/规划入口，不提供实际集群 Deployment 或 socket mount；Goal009 单独设计部署。config/default 仅渲染 CRD 与 ClusterRole，不自动绑定权限或启动 Operator。禁止将样例安装到现有集群。
