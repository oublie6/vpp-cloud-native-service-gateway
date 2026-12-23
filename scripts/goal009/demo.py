"""在专用 kind 集群中执行规划、故障注入和双节点报文回归。"""
import collections
import datetime
import json
import os
import select
import socket
import subprocess
import time
from gateway import Gateway, check, ctl, dump, kub, root, run, wait

vip = "198.19.0.20"
other = "198.19.0.21"
key = "vip-198-19-0-20"
ns = "vpp-system"
target = ("-n", ns, "deployment/vpp-operator")
addr = (vip, 18080)
nodes = {"A": "g9-control-plane", "B": "g9-worker"}
ips = {}
rows = []


def stamp():
    return datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="milliseconds")


def obj(*args):
    return json.loads(kub("get", *args, "-o", "json"))


def apply(value):
    kub("apply", "-f", "-", data=json.dumps(value))


def pod(name):
    return obj("pod", name)


def backend(label):
    name = "echo-"+label.lower()
    apply(dict(apiVersion="v1", kind="Pod", metadata=dict(name=name, labels={"app": "echo"}),
               spec=dict(nodeName=nodes[label], automountServiceAccountToken=False,
                         containers=[dict(name="echo", image="goal009/echo:dev", imagePullPolicy="Never",
                                          env=[dict(name="NODE", value=label)],
                                          readinessProbe=dict(tcpSocket=dict(port=8080), periodSeconds=1))])))
    kub("wait", "pod/"+name, "--for=condition=Ready", "--timeout=90s", timeout=100)
    ips[label] = pod(name)["status"]["podIP"]
    print(label, nodes[label], ips[label], flush=True)


def update(labels):
    eps = [{"addresses": [ips[x]]} for x in labels]
    kub("patch", "endpointslice", "echo", "--type=merge", "-p", json.dumps({"endpoints": eps}))


def condition(name, value, resource=key):
    status = obj("vppservice", resource).get("status", {})
    return any(c["type"] == name and c["status"] == value for c in status.get("conditions", []))


def matches(labels, target_vip=vip):
    entries = [e for e in dump() if e["Key"]["VIP"] == target_vip]
    if not labels:
        return not entries
    want = sorted((ips[x], 8080) for x in labels)
    return (len(entries) == 2 and {e["Key"]["Protocol"] for e in entries} == {"TCP", "UDP"} and
            all(e["Key"]["Port"] == 18080 and not e["Unsupported"] and not e["Recreate"] and
                sorted((b["Address"], b["Port"]) for b in e["Backends"]) == want for e in entries))


def tcp_echo(sock):
    b = os.urandom(64)
    sock.sendall(b)
    out = sock.recv(65, socket.MSG_WAITALL)
    if out[1:] != b:
        raise ValueError("TCP payload")
    return out[:1].decode()


def observe_existing(phase, sock):
    # 记录旧连接的实际行为，独立于强制校验的新流。
    try:
        outcome = tcp_echo(sock)
    except OSError as exc:
        outcome = type(exc).__name__
    rows[-1]["existing_tcp"] = outcome
    print(phase, outcome, flush=True)


def flow(proto, dst=addr, timeout=1):
    if proto == "TCP":
        with socket.create_connection(dst, timeout) as s:
            if s.getpeername() != dst:
                raise ValueError("TCP peer")
            return tcp_echo(s), 0
    with socket.socket(type=socket.SOCK_DGRAM) as s:
        s.settimeout(timeout)
        b = os.urandom(64)
        s.sendto(b, dst)
        out, peer = s.recvfrom(2048)
        if peer != dst or out[1:] != b:
            raise ValueError(("UDP peer/payload", peer))
        return out[:1].decode(), int(bool(select.select([s], [], [], .001)[0]))


def measure(phase, labels, action, count=4, protocols=("UDP", "TCP")):
    start = time.monotonic()
    row = {"phase": phase, "utc": stamp(), "expected": labels}
    def ms():
        return round((time.monotonic()-start)*1000, 2)
    action()
    row["action_ms"] = ms()
    wait(lambda: matches(labels))
    row["dump_ms"] = ms()
    for proto in protocols:
        hits = collections.Counter()
        dup = 0
        for _ in range(count):
            try:
                who, extra = flow(proto)
                row.setdefault("first_"+proto+"_ms", ms())
                hits[who] += 1
                dup += extra
            except OSError:
                hits["loss"] += 1
        row[proto] = dict(sent=count, duplicates=dup, **hits)
        if (set(hits) != (set(labels) if labels else {"loss"})) or dup:
            raise AssertionError(row)
    wait(lambda: condition("Ready", "True" if labels else "False"))
    row["ready_ms"] = ms()
    rows.append(row)
    print(json.dumps(row), flush=True)


def rollout():
    kub("rollout", "status", *target, "--timeout=120s", timeout=130)


def planning():
    sa = "--as=system:serviceaccount:vpp-system:vpp-operator"
    for verb, resource, expected in (("get", "services", True), ("list", "endpointslices.discovery.k8s.io", True),
                                     ("update", "vppservices.networking.vpp.example.io", True),
                                     ("get", "secrets", False), ("delete", "services", False)):
        ret = subprocess.run(["kubectl", "auth", "can-i", verb, resource, sa], capture_output=True, text=True, timeout=20)
        if ret.stdout.strip() != ("yes" if expected else "no"):
            raise AssertionError((resource, ret))
    kub("apply", "-f", "config/samples")
    wait(lambda: condition("Planned", "True"))
    if condition("Ready", "True"):
        raise AssertionError("planning ready")
    apply(dict(apiVersion="v1", kind="Namespace", metadata=dict(name="gateway-demo")))
    for namespace, last in (("gateway-demo", 31), ("default", 32)):
        apply(dict(apiVersion="v1", kind="Service",
                   metadata=dict(namespace=namespace, name="native", annotations={"vpp-gateway.example/test-vip": f"198.19.0.{last}"}),
                   spec=dict(ports=[dict(port=80)])))
    wait(lambda: "vip-198-19-0-31" in kub("get", "vppservice", "-o", "name"))
    kub("delete", "svc", "native", "-n", "gateway-demo")
    wait(lambda: "vip-198-19-0-31" not in kub("get", "vppservice", "-o", "name"))
    if "vip-198-19-0-32" in kub("get", "vppservice", "-o", "name"):
        raise AssertionError("namespace bypass")
    kub("delete", "svc", "native")
    print("planning RBAC namespace PASS", flush=True)


def operator():
    pods = obj("pods", "-n", ns, "-l", "app=vpp-operator")["items"]
    return next(p for p in pods if not p["metadata"].get("deletionTimestamp"))


def lock_test():
    spec = obj(*target)["spec"]["template"]["spec"]
    spec["restartPolicy"] = "Never"
    apply(dict(apiVersion="v1",kind="Pod",metadata=dict(name="contender",namespace=ns),spec=spec))
    wait(lambda: obj("pod","-n",ns,"contender")["status"]["phase"]=="Failed",30)
    if "device writer lock" not in kub("logs","-n",ns,"contender"):
        raise AssertionError("lock not enforced")
    kub("delete","pod","contender","-n",ns)
    print("second writer denied",flush=True)


def restart():
    uid=operator()["metadata"]["uid"]
    kub("rollout","restart",*target)
    rollout()
    if operator()["metadata"]["uid"]==uid:
        raise AssertionError("Pod UID did not change")


def crash():
    old=operator()["status"]["containerStatuses"][0]
    cid=old["containerID"].split("//")[1]
    pid=json.loads(run("docker","exec","g9-control-plane","crictl","inspect",cid))["info"]["pid"]
    if int(pid)<=1 or run("docker","exec","g9-control-plane","cat",f"/proc/{pid}/comm")!="operator":
        raise RuntimeError("unexpected process")
    run("docker","exec","g9-control-plane","kill","-KILL",str(pid))
    def back():
        now=operator()["status"]["containerStatuses"][0]
        return now["ready"] and now["containerID"]!=old["containerID"]
    wait(back)


def interrupt_api():
    # 仅由隔离节点内的 CRI 停止本轮 kubeadm 静态 Pod，kubelet 自动恢复。
    node=["docker","exec","g9-control-plane","crictl"]
    cid=run(*node,"ps","--name","^kube-apiserver$","-q")
    if not cid or len(cid.splitlines())!=1:
        raise RuntimeError("not a unique sandbox API")
    start=time.monotonic()
    run(*node,"stop","--timeout","1",cid)
    def available():
        try:
            return kub("get","--raw=/readyz","--request-timeout=2s")=="ok"
        except subprocess.CalledProcessError:
            return False
    if available():
        raise AssertionError("API failure not observed")
    print("api down",stamp(),flow("UDP"),flow("TCP"),flush=True)
    wait(available)
    print("api recovered",stamp(),time.monotonic()-start,flush=True)
    update("A")


def evidence():
    for command in ("show cnat translation","show cnat session","show ip fib 10.244.0.0/16","show interface","show errors","show trace"):
        out=ctl(command)
        if command == "show trace" and ("ip4-cnat-tx" not in out or "cnat-input-ip4" not in out):
            raise AssertionError(out[:300])
        (root/(command.replace(" ","-").replace("/","-")+".txt")).write_text(out)
        print(command,len(out),out[:130],flush=True)
    print("dump",dump(),flush=True)
    for label in nodes:
        print(kub("logs","echo-"+label.lower())[:250],flush=True)


def second():
    svc = obj("service","echo")
    apply(dict(apiVersion="v1",kind="Service",metadata=dict(name="second"),
               spec=dict(ports=svc["spec"]["ports"])))
    apply(dict(apiVersion="discovery.k8s.io/v1",kind="EndpointSlice",
               metadata=dict(name="second",labels={"kubernetes.io/service-name":"second"}),
               addressType="IPv4",ports=obj("endpointslice","echo")["ports"],
               endpoints=[{"addresses":[ips["B"]]}]))
    apply(dict(apiVersion="networking.vpp.example.io/v1alpha1",kind="VPPService",
               metadata=dict(name="vip-198-19-0-21"),
               spec=dict(vip=other,serviceRef=dict(namespace="default",name="second"),loadBalancer=dict(algorithm="Maglev"))))
    wait(lambda: matches("B",other))


def verify_other():
    if not matches("B",other) or flow("UDP",(other,18080))[0]!="B":
        raise AssertionError("unrelated VIP changed")


def activate():
    kub("apply","-k","config/device")
    rollout()
    if operator()["spec"]["nodeName"]!="g9-control-plane":
        raise AssertionError("wrong node")


def remove_gateway(gw):
    gw.stop()
    start=time.monotonic()
    kub("delete","vppservice",key,"--wait=false")
    def held():
        cr=obj("vppservice",key)
        return ("networking.vpp.example.io/dataplane-cleanup" in cr["metadata"].get("finalizers",[]) and
                any(c["reason"]=="CleanupFailed" for c in cr["status"]["conditions"]))
    wait(held)
    print("finalizer retained",stamp(),time.monotonic()-start,flush=True)
    gw.start()
    wait(lambda: not kub("get","vppservice",key,"--ignore-not-found","-o","name"))
    wait(lambda:matches("B",other))
    verify_other()
    kub("delete","vppservice","vip-198-19-0-21",timeout=100)
    if dump():
        raise AssertionError("residual rules")
    print("empty dump",stamp(),time.monotonic()-start,flush=True)


def main():
    check()
    if kub("get","vppservice",key,"--ignore-not-found","-o","name"):
        # 上次中断后的清理仍走原设备和 finalizer。
        previous=Gateway()
        try:
            previous.start()
            activate()
            kub("delete","vppservice",key,"vip-198-19-0-21","--ignore-not-found",timeout=120)
        finally:
            previous.close()
    kub("apply","-k","config/default")
    rollout()
    planning()
    for label in nodes:
        backend(label)
    update("A")
    gw=Gateway()
    try:
        gw.start()
        measure("local","A",activate)
        lock_test()
        second()

        with socket.create_connection(addr,2) as old:
            if tcp_echo(old)!="A":
                raise AssertionError("old session")
            measure("remote","B",lambda:update("B"))
            observe_existing("existing TCP after replacement", old)
        verify_other()
        measure("scale-out","AB",lambda:update("AB"),32)
        # 在同一配置下立即读取短 trace，避免跨后端切换引用历史对象。
        ctl("clear trace")
        ctl("trace add virtio-input 4")
        if flow("UDP")[0] not in "AB":
            raise AssertionError("trace backend")
        evidence()
        ctl("clear trace")
        measure("scale-in","A",lambda:update("A"))
        kub("delete","pod","echo-b")
        backend("B")
        second()
        measure("recreated","B",lambda:update("B"))
        verify_other()
        measure("zero","",lambda:update(""),2)
        measure("restored","B",lambda:update("B"))
        with socket.create_connection(addr,2) as old:
            print("existing before rollout",tcp_echo(old),flush=True)
            measure("rollout","B",restart)
            observe_existing("existing after rollout", old)
        measure("crash","B",crash)
        measure("api-watch","A",interrupt_api)
        def churn():
            for i in range(20):
                update("AB" if i%2==0 else "B")
        measure("churn","B",churn)
        with socket.create_connection(addr,2) as old:
            print("pre-VPP restart",tcp_echo(old),flush=True)
            def reboot():
                gw.stop()
                wait(lambda:condition("Ready","False"))
                print("device outage detected",stamp(),flush=True)
                gw.start()
            measure("restart-vpp","B",reboot)
            observe_existing("old session after VPP restart", old)
        verify_other()
        gw.stop()
        gw.start(dual=True)
        measure("dual","B",lambda:None,100,("UDP",))
        verify_other()
        remove_gateway(gw)
    finally:
        (root/"flows.json").write_text(json.dumps(rows,indent=2))
        gw.close()


if __name__=="__main__":
    main()
