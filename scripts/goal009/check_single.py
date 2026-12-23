"""CI 最小单设备样本，校验规模、逐键检查、写入和恢复路径。"""
import json
import sys

expected = dict(init=64, steady=0, one=1, ten=6, burst=64, repeat=1, slices=64,
                delete=32, recreate=32, restart=0, drift=1, epoch=0)
for line in sys.stdin:
    row = json.loads(line)
    phase = row["phase"]
    if (row["model"] or row["n"] != 64 or row["workers"] != 4 or row["verified"] != 64
            or row["writes"] != expected.pop(phase)):
        raise ValueError(row)
    if phase == "epoch" and (row["dumps"] != 2 or row["scans"] != 64):
        raise ValueError(row)
    print(phase, row["dumps"], row["scans"], row["writes"])
if expected:
    raise ValueError(expected)
