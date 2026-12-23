"""所有相对时间为 monotonic 秒。失败率只描述应用请求。"""
import argparse
import json
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from demo import (activate, condition, crash, flow, ips, key, matches, operator,
                  pod, restart, stamp, update)
from gateway import Gateway, check, dump, kub, node, root, wait
from recovery import Window, recovered, validate


def metrics(ip):
    raw = node("control-plane", "curl", "-fsS", "--max-time", "2",
               f"http://{ip}:8080/metrics")
    return {k: float(v) for line in raw.splitlines()
            if line.startswith(("vpp_session_", "vpp_rpc_seconds_count",
                                "process_cpu_seconds_total ", "process_resident_memory_bytes "))
            for k, v in [line.split()[:2]]}


def trial(name, gw, args):
    protocols = ("TCP", "UDP")
    row = dict(event=name, utc=stamp(), preflight={})
    for proto in protocols:
        validate(*flow(proto))
        row["preflight"][proto] = True
    device = name in ("offline", "fixed")
    if device:
        ip = operator()["status"]["podIP"]
        row["before"] = metrics(ip)
        if not row["before"]["vpp_session_connected"]:
            raise AssertionError(row)
    windows = {p: Window() for p in protocols}
    done = threading.Event()
    lock = threading.Lock()
    start = time.monotonic()

    def now():
        return round(time.monotonic()-start, 4)

    def mark(field):
        row[field] = now()

    def sampler(proto):
        while not done.is_set():
            try:
                validate(*flow(proto, timeout=.3))
                ok = True
            except OSError:
                ok = False
            with lock:
                windows[proto].sample(now(), ok, args.count, args.duration)
            done.wait(.1)

    def monitor():
        while not done.is_set():
            sample = metrics(ip)
            if "api" in row and "cnat" not in row and matches("A"):
                mark("cnat")
            if not sample["vpp_session_connected"]:
                row.setdefault("detected", now())
            if condition("Ready", "False"):
                row.setdefault("unready", now())
            elif "unready" in row and condition("Ready", "True"):
                row.setdefault("ready_transition", now())
            done.wait(.1)

    def until(predicate):
        while now() < args.timeout:
            for f in jobs:
                if f.done():
                    f.result()
            if predicate():
                return
            time.sleep(.05)
        raise TimeoutError(row, {p: w.data for p, w in windows.items()})

    with ThreadPoolExecutor(max_workers=3) as pool:
        jobs = []
        try:
            def begin():
                mark("inject")
                jobs.extend(pool.submit(sampler, p) for p in protocols)
            if device:
                gw.stop(injected=begin)
                mark("stopped")
                jobs.append(pool.submit(monitor))
                if name == "offline":
                    until(lambda: "unready" in row and "detected" in row)
                else:
                    time.sleep(max(0, row["stopped"] + 2 - now()))
                mark("restart")
                gw.start(mark=mark)
            else:
                begin()
                (restart if name == "rollout" else crash)()
            mark("returned")
            until(lambda: matches("A"))
            mark("actual")
            if device:
                row.setdefault("cnat", row["actual"])
            until(lambda: condition("Ready", "True") and condition("Verified", "True"))
            mark("ready")
            def stable():
                with lock:
                    return recovered(windows)
            until(stable)
            if not matches("A") or len(dump()) != 2 or not condition("Ready", "True"):
                raise AssertionError(row)
            if device:
                row["after"] = metrics(ip)
                if row["after"]["vpp_session_epoch"] <= row["before"]["vpp_session_epoch"]:
                    raise AssertionError("no new epoch")
        finally:
            done.set()
        for f in jobs:
            f.result()
    for p, w in windows.items():
        row[p] = w.data
        w.data["request_failure_ratio"] = 1 - w.data["ok"]/w.data["sent"]
        if device and "first_recovery" not in w.data:
            raise AssertionError(row)
    if not recovered(windows) or now() > args.timeout:
        raise AssertionError(row)
    print(json.dumps(row), flush=True)
    return row


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--count", type=int, default=20)
    parser.add_argument("--duration", type=float, default=3)
    parser.add_argument("--timeout", type=float, default=150)
    args = parser.parse_args()
    if not (args.count > 0 and 0 < args.duration < args.timeout <= 300):
        parser.error("invalid window")
    check()
    ips["A"] = pod("echo-a")["status"]["podIP"]
    gw = Gateway()
    try:
        gw.start()
        activate()
        update("A")
        kub("apply", "-f", "config/samples/networking_v1alpha1_vppservice.yaml")
        wait(lambda: matches("A") and condition("Ready", "True"))
        ip = operator()["status"]["podIP"]
        idle = {"before": metrics(ip)}
        start = time.monotonic()
        time.sleep(10)
        idle["after"] = metrics(ip)
        idle["duration"] = time.monotonic()-start
        (root/"idle.json").write_text(json.dumps(idle, indent=2))
        rows = []
        for name in ["rollout", "kill"] + ["offline", "fixed"] * 3:
            rows.append(trial(name, gw, args))
            (root/"outage.json").write_text(json.dumps(rows, indent=2))
    finally:
        try:
            kub("delete", "vppservice", key, "--ignore-not-found", timeout=120)
            if dump():
                raise AssertionError("unexpected translations")
        finally:
            gw.close()


if __name__ == "__main__":
    main()
