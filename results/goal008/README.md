# Goal008 实验与证据

[自验记录和验收门槛](acceptance.md) · [需求](../../docs/goals/008-incremental-dataplane-recovery.md)

## 复现

普通 CI 运行 fake 和真实 envtest，仅编译带 `goal008` 标签的 VPP 用例。真实实验须使用可独占的 Linux 实验环境，具备 root、unshare、iproute2、ping、Python 3、TAP/vhost-net、VPP 24.10 及其 cnat、ping、acl 插件。使用项目规定的 Go 工具链和 envtest 资产。

```bash
export GOTOOLCHAIN=go1.26.9
export KUBEBUILDER_ASSETS="$(setup-envtest use -p path 1.36.2)"
"$KUBEBUILDER_ASSETS/kube-apiserver" --version
go test -count=2 -shuffle=on -v ./internal/controller ./results/goal007/acceptance
go test -count=1 -race ./internal/controller ./results/goal007/acceptance ./internal/dataplane
bash scripts/goal008/lab.sh
```

仅通过 lab.sh 运行实验。脚本创建私有 network、mount、PID namespace，临时挂载 /dev/shm。测试在临时目录启动专用 VPP 和 envtest，不读取 kubeconfig，不接受现成 socket。稳定设备标识为 `goal008-lab`。独立 GoVPP 探针核对实际 ID、协议、端口和后端，并定向注入一次漂移和一条未知规则。计数器只统计 Controller 发起的操作。CLI 用于 TAP 拓扑、版本与 CNAT 交叉检查。

客户端 192.0.3.2 经 tap81 到 198.19.0.81:18080，后端 192.0.2.2:8080 位于 tap82 对端的另一临时 netns。先解析两侧邻居，再验证 UDP recvfrom 的源地址和 TCP 连接对端及回显。后续变更和重启检查控制状态，未在每轮重做流量测试。

## 安全与恢复

默认 planning-only。独占实验设备模式要求 `--device-socket`、稳定的 `--device-id` 和 `--confirm-exclusive-experiment`，关闭 leader election，停止旧 Agent 与所有其他 writer。文件锁只覆盖遵守同一锁协议的本机进程。不得把同一设备 ID 指向不同设备，或将历史 CIDR 当作账本。

删除卡住时先检查 Ready 原因、CR UID、device-claims、socket 和对应实例实际 dump。恢复原设备及独占 writer，让协调器重新回读。遇到账本损坏或未知规则时暂停其他变更，由管理员核对可信备份与来源，保留 Finalizer，禁止自动接管、全局 purge 或直接移除保护。实验终止后确认临时进程、TAP 和目录已随命名空间及测试清理退出。
