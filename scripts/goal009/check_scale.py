"""校验完整矩阵，输出适合归档的小型 CSV。"""
import csv
import itertools
import json
import sys

rows = [json.loads(line) for line in sys.stdin]
phases = "init steady one ten burst repeat slices delete recreate restart drift".split()
expected = set(itertools.product([1000,10000,100000], [1,4], [True,False], phases))
if len(sys.argv)>1 and sys.argv[1]=="smoke":
    expected = {(1000,4,False,p) for p in phases}
for row in rows:
    n, w, model, phase = (row[k] for k in ("n","workers","model","phase"))
    expected.remove((n,w,model,phase))
    writes = dict(init=n,steady=0,one=n//100,ten=n//10,burst=n,repeat=1,slices=n,
                  delete=n//2,recreate=n//2,restart=0,drift=n//100)
    paths = n*2 if phase in ("slices","recreate","restart","drift") else n
    if (row["writes"] != (0 if model else writes[phase]) or row["paths"]!=paths or
            row["verified"]!=n or row["depth"]!=(1 if phase=="repeat" else row["events"])):
        raise ValueError(row)
if expected:
    raise ValueError(expected)
writer=csv.DictWriter(sys.stdout,fieldnames=list(rows[0]),lineterminator="\n")
writer.writeheader()
for r in rows:
    writer.writerow({k:round(v,6) if isinstance(v,float) else v for k,v in r.items()})
