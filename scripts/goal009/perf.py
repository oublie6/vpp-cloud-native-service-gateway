"""同一个 sandbox、同一 Pod，逐组切换客户端 /32 路由。"""
import json
import os
from pathlib import Path
import re
import socket
import subprocess
import time

from demo import activate, addr, flow, ips, key, matches, obj, pod, update
from gateway import Gateway, check, ctl, dump, kub, node, root, run, wait

proc = Path("/proc")
nodes = ("virtio-input", "ethernet-input", "ip4-input", "ip4-input-no-checksum",
         "ip4-lookup", "ip4-cnat-tx", "cnat-input-ip4", "ip4-rewrite",
         "tap101-output", "tap102-output", "tap101-tx", "tap102-tx", "error-drop")


def snapshot(tasks):
    ticks = list(map(int, (proc/"stat").read_text().splitlines()[0].split()[1:9]))
    hz = os.sysconf("SC_CLK_TCK")
    out = dict(steal=ticks[7]/hz, softirq=ticks[6]/hz,
               busy=(sum(ticks[:3])+sum(ticks[5:7]))/hz)
    for tid, name in tasks.items():
        path = proc/str(tid)
        runtime, delay, slices = map(int, (path/"schedstat").read_text().split()[:3])
        out[name+"_cpu"] = runtime/1e9
        out[name+"_wait"] = delay/1e9
        out[name+"_slices"] = slices
        out[name+"_switch"] = sum(int(line.split()[1]) for line in
                                  (path/"status").read_text().splitlines()
                                  if "ctxt_switches:" in line)
    return out


def threads(gw):
    pid = gw.process.pid
    tasks = {int(p.name): (p/"comm").read_text().strip() for p in (proc/str(pid)/"task").iterdir()}
    for i, tid in enumerate(run("pgrep", "-x", f"vhost-{pid}").split()):
        if (proc/tid/"comm").read_text().strip() != f"vhost-{pid}":
            raise RuntimeError("vhost identity")
        tasks[int(tid)] = f"host{i}"
    return tasks


def queues():
    out = {}
    for part in re.split(r"(?m)^tap10", ctl("show hardware-interfaces"))[1:]:
        rx = part.split("RX QUEUE : Total Packets")[1].split("TX QUEUE")[0]
        for q, count in re.findall(r"(\d+)\s*:\s*(\d+)", rx):
            out["tap10"+part[0]+"/"+q] = int(count)
    if not out:
        raise AssertionError("missing hardware RX counters")
    return out


def backend():
    container = pod("echo-a")["status"]["containerStatuses"][0]["containerID"].split("//")[1]
    info = json.loads(run("docker", "exec", "g9-control-plane", "crictl", "inspect", container))
    return str(info["info"]["pid"])


def backend_stat(pid):
    fields = run("docker", "exec", "g9-control-plane", "cat", "/proc/"+pid+"/stat").split()
    if fields[1] != "(server)":
        raise RuntimeError("backend changed")
    return (int(fields[13])+int(fields[14]))/os.sysconf("SC_CLK_TCK"), int(fields[38])


def runtime():
    data = {}
    for line in ctl("show runtime").splitlines():
        fields = line.split()
        if not fields:
            continue
        if fields[0] == "Thread":
            name = fields[2]
        if fields[0] in nodes:
            data[name+"/"+fields[0]] = list(map(float, fields[-5:]))
    return data


def stats(run_id, reset=False):
    return json.loads(node("control-plane", "curl", "-fsS", "--max-time", "3",
                           "-X", "POST" if reset else "GET",
                           f"http://{ips['A']}:8081/?id={run_id}"))


def select_path(gw, path):
    if path == "C":
        run("ip", "route", "replace", ips["A"]+"/32", "via", "192.0.3.1", "src", "192.0.3.3")
    if path == "A":
        run("ip", "route", "replace", ips["A"]+"/32", "via", gw.gw)


def sample(gw, tasks, path, dst, config, seconds, rate, size, flows, window, mode):
    select_path(gw, path)
    if flow("TCP" if mode in ("new", "long") else "UDP", dst)[0] != "A":
        raise AssertionError("warmup")
    run_id = time.monotonic_ns()
    stats(run_id, True)
    ctl("clear runtime")
    ctl("clear interfaces")
    ctl("clear errors")
    rx = queues()
    pod_cpu, pod_core = backend_stat(gw.backend)
    before = snapshot(tasks)
    start = time.monotonic()
    result = json.loads(run("taskset", "-c", "2,3", root/"load", "-id", str(run_id),
                            "-dst", "%s:%d" % dst, "-duration", f"{seconds}s",
                            "-pps", str(rate), "-size", str(size), "-flows", str(flows),
                            "-window", str(window), "-mode", mode, timeout=seconds+30))
    wall = time.monotonic()-start
    cpu = {k: round(v-before[k], 6) for k, v in snapshot(tasks).items()}
    server = stats(run_id)
    pod_end, pod_last = backend_stat(gw.backend)
    cpu["backend"] = round(pod_end-pod_cpu, 3)
    delta = {k: v-rx[k] for k, v in queues().items()}
    if mode == "sink":
        result.update(Received=server["Received"], Lost=result["Sent"]-server["Received"],
                      RxPPS=server["Received"]/seconds, Mbps=server["Received"]*size*8/seconds/1e6)
    if (not result["Sent"] or not result["Received"] or result["Invalid"] or
            result["Lost"] < 0 or server["Received"] > result["Sent"]):
        raise AssertionError((result, server))
    row = dict(config=config, path=path, mode=mode, seconds=seconds, wall=wall,
               pps=rate, size=size, flows=flows, window=window, client=result,
               server=server, cpu=cpu, backend_cpus=[pod_core, pod_last], rx=delta, graph=runtime(), errors=ctl("show errors"),
               interfaces=ctl("show interface"))
    print(config, path, mode, rate, size, flows, result["RxPPS"], result["Lost"],
          result["P99us"], flush=True)
    with (root/"perf.jsonl").open("a") as f:
        print(json.dumps(row), file=f)


def topology(gw, config, destinations, tasks):
    info = {cmd: ctl("show "+cmd) for cmd in ("threads", "interface rx-placement",
            "hardware-interfaces", "interface", "cnat translation", "interface features tap102")}
    info["affinity"] = {name: sorted(os.sched_getaffinity(t)) for t, name in tasks.items()}
    info["offload"] = run("ethtool", "-k", "g9cl")
    info["backend"] = node("control-plane", "ethtool", "-k", "g9be")
    info["return"] = node("control-plane", "ip", "route", "get", "192.0.3.2")
    info["service"] = run("docker", "exec", "g9-control-plane", "iptables-save", "-t", "nat")
    info["service"] = [x for x in info["service"].splitlines() if "default/echo" in x][:10]
    for path, dst in destinations.items():
        select_path(gw, path)
        ctl("clear trace")
        ctl("trace add virtio-input 12")
        try:
            if flow("UDP", dst) != ("A", 0):
                raise AssertionError(path)
        except Exception as exc:
            raise AssertionError((config, path, dst)) from exc
        trace = ctl("show trace")
        # 双 worker 输出按线程分组，先按报文分隔，再按实际出口判断方向。
        packets = []
        for packet in re.split(r"(?m)^Packet [0-9]+", trace):
            names = re.findall(r"(?m)^\s*\d+:\d+:\d+[:.]\d+: ([\w-]+)\s*$", packet)
            if names:
                packets.append(names)
        info[path] = dict(route=run("ip", "route", "get", dst[0]), packets=packets)
        ctl("clear trace")
        if path in "CD":
            forward = [p for p in packets if "tap102-tx" in p and "ip4-lookup" in p]
            reverse = [p for p in packets if "tap101-tx" in p and "ip4-lookup" in p]
            if not forward or not reverse or not any("cnat-input-ip4" in p for p in reverse):
                raise AssertionError((path, packets))
            if path == "D" and not any("ip4-cnat-tx" in p for p in forward):
                raise AssertionError((path, packets))
            if path == "C" and not any("ip4-cnat-tx" not in p for p in forward):
                raise AssertionError((path, packets))
    info["pod_fib"] = ctl("show ip fib "+ips["A"]+"/32")
    info["client_fib"] = ctl("show ip fib 192.0.3.2/32")
    info["links"] = [run("ip", "-o", "link", "show", "g9cl").split("link/")[0].strip(),
                     node("control-plane", "ip", "-o", "link", "show", "g9be").split("link/")[0].strip()]
    info["session"] = ctl("show cnat session")[:600]
    (root/(config+".json")).write_text(json.dumps(info, indent=2))


def collision(config):
    # 单独的负例，不计入性能矩阵。保持同一个 UDP socket，先经过 VIP，再用 PodIP。
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as client:
        client.bind(("192.0.3.2", 27001))
        client.settimeout(2)
        outcomes = []
        for dst in (addr, (ips["A"], 8080)):
            payload = os.urandom(64)
            client.sendto(payload, dst)
            data, peer = client.recvfrom(2048)
            if data != b"A"+payload or (dst == addr and peer != addr):
                raise AssertionError((dst, peer, "collision probe"))
            outcomes.append(dict(dst=dst, peer=peer, correct=dst == peer))
        with (root/"collision.jsonl").open("a") as out:
            print(json.dumps(dict(config=config, src=client.getsockname(), results=outcomes)), file=out)
        print("same UDP socket", config, outcomes, flush=True)


def calibration():
    # 同一私有 namespace 的 loopback，无 TAP 或 Pod 转发。独立收发端、相同消息格式。
    with subprocess.Popen(["taskset", "-c", "0,1", root/"echo/server"],
                          env=dict(os.environ, NODE="A"), stderr=subprocess.DEVNULL) as server:
        try:
            def ready():
                try:
                    return flow("UDP", ("127.0.0.1", 8080)) == ("A", 0)
                except OSError:
                    return False
            wait(ready, 5)
            rows = []
            for size in (64, 1200):
                for mode in ("udp", "sink"):
                    for rate in (10000, 50000, 100000):
                        run_id = str(time.monotonic_ns())
                        url = "http://127.0.0.1:8081/?id="+run_id
                        run("curl", "-fsS", "-X", "POST", url)
                        result = json.loads(run("taskset", "-c", "2,3", root/"load",
                                                "-id", run_id, "-dst", "127.0.0.1:8080",
                                                "-duration", "3s", "-size", str(size),
                                                "-mode", mode, "-window", "1024", "-pps", str(rate)))
                        actual = json.loads(run("curl", "-fsS", url))
                        if not actual["Received"] or result["Invalid"]:
                            raise AssertionError(result)
                        rows.append(dict(size=size, mode=mode, pps=rate, seconds=3,
                                         client=result, server=actual))
            (root/"calibration.json").write_text(json.dumps(rows, indent=2))
        finally:
            server.kill()
            server.wait(timeout=5)


def affinity(gw, tasks, pinned):
    for tid, name in tasks.items():
        if name.startswith("host"):
            if gw.process.poll() is not None or (proc/str(tid)/"comm").read_text().strip() != f"vhost-{gw.process.pid}":
                raise RuntimeError("private vhost thread lost")
            cores = {1, 7} if pinned else gw.original[tid]
            os.sched_setaffinity(tid, cores)
            if os.sched_getaffinity(tid) != cores:
                raise AssertionError("affinity")


def main():
    check()
    calibration()
    ips["A"] = pod("echo-a")["status"]["podIP"]
    direct = (ips["A"], 8080)
    dest = dict(A=direct, B=(obj("svc", "echo")["spec"]["clusterIP"], 18080),
                C=direct, D=addr)
    if (root/"perf.jsonl").exists():
        raise RuntimeError("fresh performance output required")
    gw = Gateway()
    try:
        gw.backend = backend()
        activate()
        update("A")
        for queues, workers in [(2, 2), (2, 1), (1, 1)]:
            config = f"q{queues}w{workers}"
            gw.start(dual=workers == 2, queues=queues)
            kub("apply", "-f", "config/samples/networking_v1alpha1_vppservice.yaml")
            wait(lambda: matches("A"))
            if workers == 2:
                for _ in range(300):
                    if flow("UDP") != ("A", 0):
                        raise AssertionError("dual first packet")
            # 同一客户端为纯路由流量保留独立源地址，避免与 VIP 流量产生相同回程元组。
            run("ip", "addr", "add", "192.0.3.3/32", "dev", "g9cl")
            run("ping", "-I", "192.0.3.3", "-c", "2", "-W", "1", "192.0.3.1")
            tasks = threads(gw)
            gw.original = {t: os.sched_getaffinity(t) for t in tasks}
            topology(gw, config, dest, tasks)
            for test in matrix(config):
                path, *args = test
                if path == "P":
                    affinity(gw, tasks, True)
                    sample(gw, tasks, "D", dest["D"], config+"pin", *args)
                    affinity(gw, tasks, False)
                else:
                    sample(gw, tasks, path, dest[path], config, *args)
            for proto in ("TCP", "UDP"):
                if flow(proto) != ("A", 0):
                    raise AssertionError("post-load echo")
            select_path(gw, "C")
            collision(config)
            kub("delete", "vppservice", key, timeout=120)
            if dump():
                raise AssertionError("residual translations")
            gw.stop()
    finally:
        gw.close()


def matrix(config):
    base = config == "q1w1"
    for order in ("ABCDP", "PDCBA", "CDPAB"):
        for path in (order if base else "D"):
            yield path, 30, 10000, 64, 32, 256, "udp"
    # 单变量短筛选，单独报告，不能作为稳定上限。
    for flows, window in ((1, 64), (1024, 1024)):
        yield "D", 4, 10000, 64, flows, window, "udp"
    for rate in (1000, 10000, 25000, 30000, 50000, 100000):
        for path in ("BD" if base else "D"):
            yield path, 4, rate, 1200, 32, 1024, "udp"
    if base:
        for size in (600, 1024, 1250):
            for path in "ABCD":
                yield path, 4, 10000, size, 32, 256, "udp"
        for mode in ("sink", "long", "new"):
            for path in "ABCD":
                yield path, 4, 25000 if mode != "new" else 1000, 64, 32, 256, mode


if __name__ == "__main__":
    main()
