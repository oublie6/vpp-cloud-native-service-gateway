"""同一 sandbox 客户端、单后端、串行 request/echo。仅测应用可见成本。"""
import contextlib
import json
import os
import socket
import time
from demo import addr, activate, flow, ips, matches, obj, pod, tcp_echo, update, key
from gateway import Gateway, check, kub, root, wait


def busy():
    with open("/proc/stat") as f:
        ticks=list(map(int, f.readline().split()[1:9]))
    return (sum(ticks)-ticks[3]-ticks[4])/os.sysconf("SC_CLK_TCK")


def vpptime(pid):
    with open(f"/proc/{pid}/stat") as f:
        fields=f.read().split()
    return (int(fields[13])+int(fields[14]))/os.sysconf("SC_CLK_TCK")


def bench(path,dst,mode,size,flows,pid):
    with contextlib.ExitStack() as stack:
        clients=[]
        if mode=="long":
            conn=stack.enter_context(socket.create_connection(dst,1))
        if mode=="udp":
            for _ in range(flows):
                sock=stack.enter_context(socket.socket(type=socket.SOCK_DGRAM))
                sock.settimeout(.2)
                clients.append(sock)
        lat=[]
        count=0
        cpu=busy()
        server=vpptime(pid)
        client=time.process_time()
        start=time.monotonic()
        while time.monotonic()-start<3:
            now=time.monotonic()
            count+=1
            try:
                if mode=="long":
                    who=tcp_echo(conn)
                elif mode=="new":
                    who=flow("TCP",dst)[0]
                else:
                    b=count.to_bytes(8,"big")+bytes(size-8)
                    sock=clients[count%flows]
                    sock.sendto(b,dst)
                    data,peer=sock.recvfrom(2048)
                    if peer!=dst or data[1:]!=b:
                        raise ValueError("reply mismatch")
                    who=data[:1].decode()
                if who!="A":
                    raise ValueError(who)
                lat.append((time.monotonic()-now)*1e6)
            except OSError:
                if mode=="long":
                    raise
        duration=time.monotonic()-start
        client=time.process_time()-client
        server=vpptime(pid)-server
        cpu=busy()-cpu
        lat.sort()
        n=len(lat)
        if not n:
            raise ValueError("no replies")
        row=dict(path=path,mode=mode,payload=size,flows=flows,seconds=duration,sent=count,
                 received=n,loss=1-n/count,echo_rate=n/duration,request_mbps=n*size*8/duration/1e6,
                 cpu_cores=cpu/duration,vpp_cores=server/duration,client_cores=client/duration,
                 p50_us=lat[n//2],p95_us=lat[n*95//100],p99_us=lat[n*99//100])
        print(json.dumps(row),flush=True)
        return row


def main():
    check()
    for x in "AB":
        ips[x]=pod("echo-"+x.lower())["status"]["podIP"]
    gw=Gateway()
    rows=[]
    try:
        gw.start()
        activate()
        update("A")
        kub("apply","-f","config/samples/networking_v1alpha1_vppservice.yaml")
        wait(lambda:matches("A"))
        destinations={"iptables":(obj("svc","echo")["spec"]["clusterIP"],18080),"cnat":addr}
        os.sched_setaffinity(0,{3})
        for dst in destinations.values():
            for proto in ("TCP","UDP"):
                if flow(proto,dst)[0]!="A":
                    raise ValueError("warmup")
        tests=[("long",64,1),("new",64,0)]+[("udp",size,n) for size in (64,512,1200) for n in (1,32)]
        for i,(mode,size,n) in enumerate(tests):
            order=list(destinations.items())
            if i%2:
                order.reverse()
            for path,dst in order:
                rows.append(bench(path,dst,mode,size,n,gw.process.pid))
        start=time.monotonic()
        update("B")
        convergence={}
        while len(convergence)<2 and time.monotonic()-start<60:
            for path,dst in destinations.items():
                if path not in convergence and flow("UDP",dst)[0]=="B":
                    convergence[path]=time.monotonic()-start
        if len(convergence)!=2:
            raise RuntimeError(convergence)
        print("switch",convergence,flush=True)
        (root/"comparison.json").write_text(json.dumps(dict(rows=rows,change_seconds=convergence),indent=2))
    finally:
        try:
            kub("delete","vppservice",key,"--ignore-not-found",timeout=120)
        finally:
            gw.close()


if __name__=="__main__":
    main()
