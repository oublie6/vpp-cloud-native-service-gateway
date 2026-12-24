# Round 2 开发自验

**2026-12-24 结论为 FAIL，建议暂缓封版。** 独立实验流程完整结束，但同一 UDP socket 混用 VIP 和 PodIP 会得到错误的响应源，且双 worker 的某轮出现 3.125% 应用缺失。源地址分开只保证对照独立。实验没有修复混用时的反向映射。

|遗留项|判定|依据|
|---|---|---|
|单设备 dump|PARTIAL|四 workers 下冷启动扫描下降，固定并发最坏仍为平方级|
|设备发现与恢复|FIXED|持续离线三次均在 1 秒内观察到断连，固定重启三次恢复。限定单 CR 与本次设备|
|持续恢复断言|FIXED|分别重置，最终双协议同时满足，错误内容直接失败|
|完整干净复跑|FIXED|同一次运行完成 demo、outage、compare、perf 与回收，单列异常样本|
|Actions 兼容性|FIXED|checkout v6，核对实际代码 SHA、日志、单设备和新增测试|

## 代码与环境

开发从 18b40a39effb6766e54d067c81188221af2ccfe9 开始。测量工具 e76a67f，恢复与 checkout e895bf4，设备优化 f9a4012，负载工具 33cc74c，竞态与超时 c113e65，脚本校验 d67661e，四路径实验 f6c3afba87dd1da6337709f95452abc6b2fd57f6。独立软件设备，Linux 5.15.0-139-generic，Go 1.26.9，GoVPP v0.13.0，VPP 24.10-release，Kubernetes 库 v0.36.4、controller-runtime v0.24.1，envtest 1.36.2，kind 节点 v1.33.1。不得据此承诺任意混合版本兼容。

- gofmt 无差异，go mod tidy 后 go.mod/go.sum 无变化，go vet ./...、带 KUBEBUILDER_ASSETS 的 go test -count=1 ./... 成功。Controller 84.054 s、Goal007 acceptance 8.950 s。race 覆盖 internal/controller、internal/dataplane、results/goal007/acceptance、cmd/operator、scripts/goal009/...，Controller 85.582 s，Goal007 12.412 s。make generate manifests 后 api、config/crd 无变化，default、device、leader-election 均能渲染，默认无设备 socket，设备 overlay 需显式独占。全脚本 bash -n 和 py_compile 成功。
- 独立 Goal008 真实 VPP 实验 TestGoal008VPP PASS，47.58 s，包括 TCP/UDP、未知规则、漂移、重建及离线删除，最终 17 写、19 dump，空表。使用 Goal008 包装会话，不以此证明生产 Ping。健康机制以 Goal009 Operator 另验。
- Python unittest 三个方法覆盖单次成功、再次中断、单协议未恢复、空输入、时长不足、错误源/内容/后端和重复回显。错误内容及重复直接使实验失败。UDP 重复检测只覆盖 1 ms 的额外读取窗口。Go TestAccounting/TestSummary 覆盖消息损坏、去重、重排、超时、PPS 和分位；TestHealthFence、TestNewClaimMustObserveLateForeignKey、TestConcurrentHealthShutdown 覆盖断开、授权期间 epoch 变化、后到未知 key 和并发关闭。普通 CI 不运行特权 VPP。
- [首轮代码 CI](https://github.com/oublie6/vpp-cloud-native-service-gateway/actions/runs/51419441123) checkout 实际为 33cc74c82309f5c70d897cce476139b3d4dbc912，成功。[checkout v6 action.yml](https://github.com/actions/checkout/blob/v6/action.yml) 使用 node24。最终文档 HEAD 的运行结果单列在交付报告，避免提交后回写改变被验 SHA。

## 单设备与分组

[原始 before](before.jsonl) · [after](after.jsonl) · [分组 132 行](grouped.csv)。下表时间为秒，箭头左侧为旧版。

|VIP|workers|初始化|dump|扫描|删除一半|
|---:|---:|---:|---:|---:|---:|
|64|1|0.020→0.003|64→64|2016→2016|0.018→0.003|
|64|4|0.012→0.001|64→18|2016→500|0.010→0.003|
|256|1|0.099→0.028|256→256|32640→32640|0.140→0.041|
|256|4|0.112→0.012|256→67|32640→8135|0.152→0.037|
|1024|1|1.394→0.446|1024→1024|523776→523776|1.930→0.571|
|1024|4|1.428→0.126|1024→262|523776→131419|2.108→0.558|
|4096|1|20.261→6.900|4096→4096|8386560→8386560|34.090→11.838|
|4096|4|22.494→2.468|4096→1071|8386560→2140467|34.991→19.137|

前后各 96 行。复用单端口桶降低分配和构建成本；4 workers 合并已经排队的新增观察，4096 冷启动累计持锁 22.302→2.411 s。单 worker 和删除扫描数量保持不变。删除 2048 个键仍需 4096 次 dump、12582912 行。没有使用老快照换取更好的复杂度。分组 fake 4 workers 的 1k/10k/100k 初始化分别为 0.050/0.435/3.858 s，100k 稳态 0 写、1563 次审计。共享虚拟机存在构建和集群后台负载，分组用 nice 12 执行。不能将单次时差解释成稳定的加速倍数。

## 调试记录

开发环境首次长 trace 横跨 EndpointSlice 切换，show trace 空，随后探针连接重置。该环境已销毁，无法确认进程退出原因。改为配置稳定后只追踪一个新 UDP 往返，检查正反向节点后关闭 trace。未把失败运行的样本拼入验收。另建环境单独测旧版 outage 和性能筛选。[短筛选](screen.jsonl) 及 [亲和性预试](pin-screen.jsonl) 仅用于选择变量。

第一次完整包装运行在双队列双 worker 的 trace 判定失败，虽然功能回归完成，也不使用该轮性能数字。原脚本把整段 trace 内任意 ip4-cnat-tx 都判为 C 走了 VIP 转换。返回客户端的节点不能证明正向发生 VIP 改写。按 [VPP v24.10 trace.c](https://github.com/FDio/vpp/blob/v24.10/src/vlib/trace.c) 的 Packet 分隔符拆分并按 tap102-tx、tap101-tx 分辨方向，对 C 正向仍要求无 ip4-cnat-tx，对 D 正向明确要求有该节点，均验证回程 feature 和实际 peer。未保留失败轮对应的完整 trace，具体触发分支无法追溯。增加 FAILED 标记与失败时的独立证据导出。复跑从新私有 dockerd、镜像构建和新集群开始，双队列双 worker 提前执行。

第二次从头复跑在双队列双 worker 300 次 UDP 通过后，topology 的 UDP 校验收到来源 VIP 的异常回包。该轮已经完成的故障与串行数据也未用于最终矩阵。此前校验未打印目的地址，不能仅凭该错误断定同一原因。进一步把可能冲突的场景拆成两个测试。

- 路径性能测量保持同一客户端 namespace、同一 TAP 与 Pod，但 C 经独立源 192.0.3.3，D 经 192.0.3.2，防止随机端口复用产生相同的后端回包。
- collision 在每个拓扑完成后独立执行。用 192.0.3.2:27001 同一 UDP socket 先访问 VIP，再访问 PodIP，检查实际 peer 和随机 payload。保留错误 peer 的观测，不能把负例的运行成功解释成两种业务可以透明混用。

## 干净环境的功能链

[最终代码 18fb21273859416c956bf00a1609c7b5088668a7 的 verify](https://github.com/oublie6/vpp-cloud-native-service-gateway/actions/runs/51428404868) 成功。已核对 job 158914610336 的实际 checkout、恢复负例、单设备校验、TestSummary、TestAccounting 和 TestHealthFence。后续文档和归档数据以最后一次 verify 为准。

2026-12-23 UTC 运行 [完整入口](README.md)，使用全新目录、独立 net/mnt namespace、私有 dockerd、专用 kind-g9 两节点、静态 scratch 镜像及目录挂载。最终脚本运行时工作树已经包含 18fb212 的改动，启动后提交，未在执行中改脚本。保留 [flows](flows.json) 与[短 trace](demo-trace.txt)。通过 planning-only、RBAC 与 namespace、重复 writer 拒绝、同节点及跨节点、第二 VIP 隔离、替换/缩放/重建、清空和恢复、Operator rollout 与进程强制退出、API Server 中断后恢复、20 次 Slice 抖动。双后端 TCP 命中 A/B 各 16 次，UDP 分别 15/17。API 中断至恢复约 7.031 秒。替换后端前的旧 TCP 超时，VPP 重启前旧 TCP 在该轮可用，不保证连接连续。设备重建使用原目录中新 socket，双 worker 分方向 100/100 首包成功，双队列双 worker 另做 300 次立即回显并通过。删除时设备离线，0.253 秒观察到 Finalizer 保留，恢复后关联 VIP 清理、其他 VIP 正常，再删除其余规则，4.754 秒观察空表。

16 组串行和 75 组并发测量、12 组 loopback 校准与 3 组同端口验证见[性能](performance.md)。同一运行结束时 CR 列表和设备 API socket 检查通过，private kind 删除后 dockerd 正常退出，日志末行 sandbox removed。次日接续查验时没有 FAILED 标记、残留 g9 目录、挂载、宿主 g9cl/g9be、实验 VPP 或宿主 Docker 中 g9 集群容器。未动在线 VPP、既有集群、管理网络、系统插件和归档分支。

## 独立故障窗口

[旧实现](outage-before.json) · [最终实现](outage.json)。所有时间为从故障注入起算的秒数，含 kill 到退出的时间。offline 停止后必须同时观察到 disconnected 和 Ready=False 才外部重建。fixed 以进程退出为基准等待 2 秒。两组除了控制面观察外各自持续采样 TCP 和 UDP，每协议至少 20 次、至少 3 秒，失败重置。旧版探针在进程退出后才开始采样，最终版移到 kill 发出后，所以不直接比较首个失败或窗口内请求失败率。监控在进程退出后开始，周期包含 docker exec、curl、kubectl 延迟。部分指标早于其他轮询结果，有时首个正确回包早于探针读到规则。Ready 取监控首次捕获的 True，主线程最终校验时间另存 ready。

|新实现|退出|断连|False|外部启动|API|路由|CNAT|TCP 首成|UDP 首成|两者稳定|True|
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
|offline 1|0.216|0.586|0.423|0.620|1.151|1.595|1.564|1.933|1.624|4.997|2.753|
|fixed 1|0.266|0.873|0.983|2.268|2.807|3.253|3.053|3.260|3.629|6.631|4.141|
|offline 2|0.266|0.634|0.460|0.670|1.206|1.612|1.678|1.618|1.618|4.696|2.818|
|fixed 2|0.267|0.332|0.466|2.269|2.805|3.193|2.961|3.530|3.531|6.619|3.501|
|offline 3|0.317|0.960|1.077|1.122|1.658|2.047|2.158|2.417|2.418|5.479|3.267|
|fixed 3|0.266|1.171|1.008|2.268|2.805|3.204|3.232|3.225|3.539|6.607|4.109|

持续停机时旧 Manager 断连 14.612～17.623 s，中位 15.342，新 0.586～0.960 s，中位 0.634。旧 Ready=False 14.425～17.431 s，新 0.423～1.077 s。固定重启时旧版三轮断连 gauge 的短暂变化均未捕获，仍观察到 Ready=False 与新 epoch。两协议都已首次恢复的时间旧 15.468/18.451/15.641 s，新 3.629/3.531/3.540 s。新 UDP 首次失败到首次恢复约 3.23～3.33 s，首个超时本身约 0.30 s。业务恢复须由外部重建进程、路由、接口和 feature。旧 Round 1 的约 20.9 秒含人工等待，不直接作为分母。

[旧空闲](idle-before.json) 与 [新空闲](idle.json) 各约 10 秒，进程 CPU 增量分别为 0.04 和 0.03 核秒，RSS 结束值约 32.7/35.6 MiB。新增 10 次轻量 RPC，连接 epoch 和成功 dump 次数各自未变化，ping 失败增量为 0。该窗口之前有 3 次 ping 错误、1 次 dump 错误，包含 demo 主动停机。样本短且两个进程存活时间不同，无法把 RSS 差值归因于心跳或估计长期误报率。单资源实测不保证繁忙设备、数千 CR、长阻塞或 API Server 不可用时的感知上界。
