"""仅由独立 netns 中的 Goal008 实验调用。"""
import os
import socket
import subprocess
import sys

if os.getpid() == 1:
    raise RuntimeError("expected lab parent")

vip = ("198.19.0.81", 18080)
backend = ("192.0.2.2", 8080)


def run(*args):
    subprocess.run(args, check=True, timeout=5)


if len(sys.argv) > 1:
    # 子进程在新的后端 netns 中等候 TAP 移入。
    print("started", flush=True)
    input()
    run("ip", "addr", "add", "192.0.2.2/24", "dev", "g8be")
    run("ip", "link", "set", "g8be", "up")
    run("ip", "route", "add", "192.0.3.0/24", "via", "192.0.2.1")
    with socket.socket() as tcp, socket.socket(type=socket.SOCK_DGRAM) as udp:
        for sock in (udp, tcp):
            sock.bind(backend)
        tcp.listen()
        print("ready", flush=True)
        payload, addr = udp.recvfrom(128)
        udp.sendto(payload, addr)
        conn, addr = tcp.accept()
        with conn:
            conn.sendall(conn.recv(128))
    sys.exit(0)

server = subprocess.Popen(["unshare", "-n", "python3", __file__, "server"],
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
try:
    if server.stdout.readline().strip() != "started":
        raise RuntimeError("backend failed to start")
    run("ip", "link", "set", "g8be", "netns", str(server.pid))
    run("ip", "addr", "add", "192.0.3.2/24", "dev", "g8cl")
    run("ip", "link", "set", "g8cl", "up")
    run("ip", "route", "add", "198.19.0.81/32", "via", "192.0.3.1")
    server.stdin.write("\n")
    server.stdin.flush()
    if server.stdout.readline().strip() != "ready":
        raise RuntimeError("backend setup failed")
    # 先解析两侧邻居，避免将 ARP 丢包与翻译行为混为一谈。
    run("ping", "-c", "2", "-W", "1", "192.0.3.1")
    run("nsenter", "-t", str(server.pid), "-n", "ping", "-c", "2", "-W", "1", "192.0.2.1")
    with socket.socket(type=socket.SOCK_DGRAM) as udp:
        udp.settimeout(4)
        udp.sendto(b"goal008", vip)
        if udp.recvfrom(128) != (b"goal008", vip):
            raise RuntimeError("UDP reply mismatch")
        print("UDP echo", vip)
    with socket.create_connection(vip, timeout=4) as tcp:
        tcp.sendall(b"goal008")
        if tcp.recv(7, socket.MSG_WAITALL) != b"goal008" or tcp.getpeername() != vip:
            raise RuntimeError("TCP reply mismatch")
        print("TCP echo", tcp.getpeername())
    if server.wait(timeout=3):
        raise RuntimeError("backend failed")
finally:
    server.kill()
    server.wait()
