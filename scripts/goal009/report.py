"""离线汇总本轮单次干净运行。CPU 分母为整个观察窗口内的有效报文。"""
from collections import defaultdict
import csv
import json
from pathlib import Path
from statistics import median
import sys


def aggregate(source):
    groups = defaultdict(list)
    for line in source:
        row = json.loads(line)
        key = tuple(row[k] for k in ("config", "path", "mode", "size", "flows",
                                     "window", "pps", "seconds"))
        cli = row["client"]
        cpu = row["cpu"]
        core = sum(v for k, v in cpu.items() if k.endswith("_cpu") and k.startswith("vpp"))
        wait = sum(v for k, v in cpu.items() if k.endswith("_wait"))
        switches = sum(v for k, v in cpu.items() if k.endswith("_switch"))
        if (cli["Lost"] != cli["Sent"]-cli["Received"] or cli["Invalid"] or
                row["server"]["Received"] > cli["Sent"]):
            raise ValueError(key)
        groups[key].append(dict(tx=cli["TxPPS"], rx=cli["RxPPS"],
                                loss_pct=100*cli["Lost"]/cli["Sent"], mbps=cli["Mbps"],
                                p50=cli["P50us"], p95=cli["P95us"], p99=cli["P99us"],
                                vpp_s_M=core*1e6/cli["Received"],
                                busy_s_M=cpu["busy"]*1e6/cli["Received"],
                                wait=wait, switches=switches, steal=cpu["steal"],
                                send_errors=cli["SendErrors"], duplicate=cli["Duplicate"],
                                reordered=cli["Reordered"]))
    for key, rows in groups.items():
        out = dict(zip("config path mode size flows window pps seconds".split(), key))
        out["n"] = len(rows)
        for name in rows[0]:
            values = [r[name] for r in rows]
            for op in (median, min, max):
                out[name+"_"+op.__name__] = round(op(values), 5)
        yield out


if __name__ == "__main__":
    records = list(aggregate(Path(sys.argv[1]).read_text().splitlines()))
    writer = csv.DictWriter(sys.stdout, fieldnames=list(records[0]), lineterminator="\n")
    writer.writeheader()
    writer.writerows(records)
