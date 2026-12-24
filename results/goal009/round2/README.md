# Goal009 Round 2 实验索引

起点 main 18b40a39effb6766e54d067c81188221af2ccfe9，工作区干净，fetch 与 ff-only pull 后相同。[验收](acceptance.md) · [性能](performance.md) · [原轮记录](../README.md)。

2026-12-24 复核时 main 已含专项代码 18fb212，未发现新的上游差异。完整运行来自同一次 PERF=1 COMPARE=1，导出文件包括 flows、outage、idle、comparison、calibration、perf、collision 和三个队列配置。另从该次运行提取 demo-trace 和 links。before、after、grouped 为独立控制面实验，带 before 的故障和空闲数据来自旧 Operator。screen、pin-screen 仅为开发期独立筛选。没有把失败轮次拼入正式结果。脚本退出成功仍需查看 collision.jsonl 的 correct、perf.jsonl 的 Lost 和两端计数。

## 对照方法

1. 单设备在 e76a67f 添加相同量具，以 18b40a3 的 Manager 运行 `bash scripts/goal009/single.sh` 输出 before.jsonl，再用新实现输出 after.jsonl。GOMAXPROCS=4，每组独立进程，1 或 4 个 workqueue worker。198.19.0.1 起连续 /16 内地址，每个一个独立 TCP key，同一 fake device、同一 Manager。每阶段直接验证设备、后端和账本。总秒数含入队，P50/95/99 为自入队到返回微秒；wait_s、hold_s 为阶段内所有请求累计秒。scans 统计成功 dump 返回行数。GC、分配、堆和累计峰值 RSS 随行保存。共享虚拟机单轮，优先比较确定性扫描量。
2. init、steady、one、ten、burst、repeat、slices、delete、recreate、restart、drift、epoch 依次为初始化、无变化、约 1%（至少一个）与 10% 后端端口变化、全量更新、同键去重、增加后端、删一半、集中补回、重建 Manager、每百项移除一条后等待审计、注入一次 dump 断开并重新编号。verified 是逐键检查数。fake 无网络往返与真实 Kubernetes CAS。原分组模型沿用 `bash scripts/goal009/scale.sh | python3 scripts/goal009/check_scale.py`。
3. 先在临时集群装入 git archive 18b40a3 编译的 Operator，运行新版采样框架和新 echo，采样起点差异见验收说明。旧版与新环境使用相同核数、scratch 基底和 TAP 拓扑，旧版用本机静态编译装入临时镜像。outage-before.json、idle-before.json 为旧实现。时间是各轮从注入前起算的 monotonic 秒，stopped 为 kill 后 wait 结束，restart 为外部发起，api 是首次成功 GoVPP dump，routes 为接口、路由和回程 feature 完成。cnat、detected、unready、ready_transition 均为轮询观察上界，未观察到的字段缺省。ready 是主线程确认最终 Verified、Ready 的时刻。TCP/UDP 的失败含拒绝、无路由、超时等请求错误。
4. 按[隔离要求](../README.md)准备本地镜像、Go 模块、候选插件和权限。仅在可销毁环境使用下列入口。RESULT_DIR 必须尚不存在。输出为本次完整运行独立目录，perf.py 依赖同一次 lab 的 Pod 和命名空间。不要直接运行独立子脚本对已有集群发包。

```bash
export PATH="$HOME/go/bin:$PATH"
export KUBEBUILDER_ASSETS="$(setup-envtest use -p path 1.36.2)"
bash scripts/goal008/lab.sh
RESULT_DIR="$PWD/run-round2" PERF=1 COMPARE=1 bash scripts/goal009/lab.sh
python3 scripts/goal009/report.py run-round2/perf.jsonl > run-round2/summary.csv
```
