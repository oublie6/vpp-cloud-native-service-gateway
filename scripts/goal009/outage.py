"""跨故障窗口采样新流。应用超时、无路由和拒绝均计失败，不推算线速丢包。"""
import json
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from demo import activate, condition, crash, flow, ips, key, matches, pod, restart, stamp, update
from gateway import Gateway, check, dump, kub, root, wait


def trial(name, action):
    start=time.monotonic()
    def elapsed():
        return round(time.monotonic()-start,3)
    row={"event":name,"utc":stamp()}
    done=threading.Event()
    def sampler(proto):
        res=dict(sent=0,ok=0,duplicates=0)
        while not done.is_set():
            res["sent"]+=1
            try:
                label,dup=flow(proto,timeout=.3)
                if label!="A":
                    raise AssertionError(label)
                res["ok"]+=1
                res["duplicates"]+=dup
                res.setdefault("first_ok",elapsed())
                if "first_loss" in res:
                    res.setdefault("first_recovered",elapsed())
            except OSError:
                res.setdefault("first_loss",elapsed())
            done.wait(.1)
        return res
    with ThreadPoolExecutor(max_workers=2) as pool:
        results={p:pool.submit(sampler,p) for p in ("TCP","UDP")}
        try:
            row["inject"]=elapsed()
            action(row,elapsed)
            row["returned"]=elapsed()
            wait(lambda:matches("A"))
            row["actual"]=elapsed()
            wait(lambda:condition("Ready","True"))
            row["ready"]=elapsed()
            time.sleep(.5)
        finally:
            done.set()
        for proto,f in results.items():
            row[proto]=f.result()
            if not row[proto]["ok"] or ("first_loss" in row[proto] and "first_recovered" not in row[proto]):
                raise AssertionError(row)
    print(json.dumps(row),flush=True)
    return row


def main():
    check()
    ips["A"]=pod("echo-a")["status"]["podIP"]
    gw=Gateway()
    def device(row,elapsed):
        gw.stop()
        wait(lambda:condition("Ready","False"))
        row["detected"]=elapsed()
        gw.start()
    try:
        gw.start()
        activate()
        update("A")
        kub("apply","-f","config/samples/networking_v1alpha1_vppservice.yaml")
        wait(lambda:matches("A") and condition("Ready","True"))
        rows=[trial("rollout",lambda *_:restart()),trial("kill",lambda *_:crash()),trial("vpp",device)]
        (root/"outage.json").write_text(json.dumps(rows,indent=2))
    finally:
        try:
            kub("delete","vppservice",key,"--ignore-not-found",timeout=120)
            if dump():
                raise AssertionError("unexpected translations")
        finally:
            gw.close()


if __name__=="__main__":
    main()
