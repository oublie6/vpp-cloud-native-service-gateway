# 排障索引

1. **API 连接或 schema 失败**：检查 `/run/vpp-goal001/api.sock`、VPP pid 和 `show version`；Goal 005 的 GoVPP CLI 先做 `CheckCompatiblity`，失败时核对仓库 `.api`、构建生成的 JSON 与实际插件版本。不要盲目升级 VPP/GoVPP。
2. **feature 已启用但无 node 计数**：`show interface features tap101` 应在 `ip4-unicast` 下列出 `goal005-observe`。检查 input node 与 `show trace`；当前 TAP 实测 input 为 `virtio-input`。feature 只观察进入指定 RX interface 的 IPv4 packet。
3. **首个 ping 丢失**：查看 `show ip neighbors`、`show adj`、`show trace` 的 `ip4-glean` 与 ARP；本机实验首包因邻居未解析而丢失，后续完成 adjacency 后成功。不要将该现象直接解释为插件 drop。
4. **remote backend 超时**：按 Goal 004 证据检查 `/32` VPP API route、next-hop adjacency、namespace 路由和 EndpointSlice readiness。远端 veth down/up 后 Linux 曾删除 namespace 默认路由。
5. **VPP/controller 重启后缺 CNAT**：检查 `cmd/vpp-service-agent` 的 reconcile 指标、API socket 和 `cnat_translation_dump`；controller 会在 API 恢复后重新收敛。不能仅凭进程活着认定 actual state 正确。

插件复验：`scripts/goal005/test-plugin.sh`。它会临时重启独立 VPP、建立/清理 Goal 001 拓扑，并复查默认 route、管理 IPv4、namespace 和插件文件；请在无其他 Goal 001 拓扑实验时运行。

Goal006：发行版 CNAT 在双 worker、TAP 分离 RX、后端零人为延迟时若首个 UDP 应答源为 backend 而非 VIP，检查 `tap101/tap102` RX placement、`show trace` 的逆向路径是否经过 `ip4-cnat-tx`、`show cnat session` 与客户端 /32 FIB。候选 patch 的构建/3×100 复验和常驻候选加载见 `results/goal006/README.md`；不能用后端 sleep 或单 worker 当修复。检查独立 VPP `/proc/<PID>/maps` 是否加载 `/var/lib/vpp-goal006/plugins/cnat_plugin.so`，后端报文入口是否启用 `cnat-input-ip4`。受控回退命令是 `scripts/goal006/deploy-cnat.sh rollback`；系统发行版插件文件未改。Goal005 插件异常回滚可显式运行 `scripts/goal006/test-plugin-rollback.sh`。

VPP 24.10 的 `show interface rx-placement` 输出在本机含 `\r`；解析线程名时必须去掉它。本次脚本曾因此误判自动分离 RX 为未设置，重复执行 `set interface rx-placement` 后隔离 VPP 在 worker barrier 处 abort。Goal006 回归可设置 `GOAL006_REQUIRE_AUTO_RX=true`，仅核对两个 TAP 自动落在不同 worker，不触发动态迁移。

## Goal009 隔离演示

- 先查独立 kubeconfig、kind-g9、私有 DockerRootDir、两个 Node Ready 和本地镜像。默认 Never 拉取策略，镜像缺失检查 prepare.sh。只在 enter.sh 指定的实验环境查看 Pod 日志、describe 和 CR conditions。8081 的 /healthz、/readyz 是进程探针，设备成功以 Verified、实际 dump 和新流为准。
- Planned 后没有规则时确认部署 overlay。若锁冲突先核对旧 Pod 退出和共享目录 inode。不可删除锁抢占、挂单个 socket 或改变 device ID 沿用账本。确认目录 1770、锁和 socket 0660、属组 65532。设备断开后恢复原独立实例、权限、接口、返回路由和 input feature，等待下一次观察。
- 只有回包异常时同时比对后端日志、tap102 回程 trace、cnat-input-ip4、session 和源 VIP。看不到首包时先核对邻居与 FIB。发行版 worker 路径有已知反例。不要用 sleep 或跳首包掩盖。
- CleanupFailed 时先恢复原设备及账本。未知 key 先做只读核对，禁止强删 Finalizer 或批量清空 CNAT。指标可通过实验 Pod 的 8080 /metrics 查看，--metrics-bind-address=0 可关闭，勿对外暴露。
- 演示异常时先等退出处理。若包装进程被强制终止，核对本轮 /tmp/g9.* 目录中 pid、独立 net/mnt namespace、DockerRootDir 和 kubeconfig 后，仅向该目录写 stop 文件。核查 cluster.log 的 Deleted nodes、daemon.log 的 Daemon shutdown complete、实验 PID、挂载和 socket 消失后才清理该目录。不要对当前默认 context 执行删除或在宿主批量清路由。若只有历史日志，见 [本轮证据](../results/goal009/README.md)。

### Round 2

- 空闲设备排查先看 vpp_session_connected、vpp_session_epoch、vpp_rpc_seconds_count 的 ping 和 dump。区分 socket 路径变化、连接异常、规则回读和 Ready 更新时间。等待 gate 的健康任务会延后，限速事件也不会让所有 VIP 同时转为 False。
- outage.json 以 inject 为相对时间起点。先看两协议各自 last_failure、since 和 stable，再看最终 actual、ready。首次成功后再失败会重置窗口。控制面轮询有采样误差，未捕获的变化不能填零。错误源、内容或重复回显会直接终止。
- 实验只接受新建的输出目录。失败的中间数据不得与下一轮拼接。先核对本轮 VPP 退出日志、独立 socket、候选校验和和短 trace，再从新 sandbox 重跑。保留脚本失败退出码。
- 出现 UDP peer 错误时，同时记录客户端源端口、请求目标、实际后端和回包源。先查 [同端口反例](../results/goal009/round2/collision.jsonl)。同源先访问 VIP 再访问该 PodIP 可能命中 VIP 的回程 session。C、D 分离源地址只能隔离测量。双 worker 少收时核对后端 Received、两个 TAP 的 RX/TX 和 UDP socket 超时，不能只看 show errors 或根据缺失总数断定某个流失败。
