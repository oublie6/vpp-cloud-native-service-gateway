"""仅供新建的 g9 kind sandbox，所有网络操作位于 sandbox 或其节点内。"""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import time

root = Path(os.environ["LAB"])
socket = root / "device/api.sock"
cli = root / "cli.sock"


def run(*args, data=None, timeout=40):
    return subprocess.run(args, input=data, check=True, stdout=subprocess.PIPE,
                          text=True, timeout=timeout).stdout.strip()


def kub(*args, **kwargs):
    return run("kubectl", "--context=kind-g9", *args, **kwargs)


def check():
    if (root.parent != Path("/tmp") or not root.name.startswith("g9.") or
            os.readlink("/proc/self/ns/net") == os.readlink("/proc/1/ns/net") or
            run("docker", "info", "--format", "{{.DockerRootDir}}") != str(root/"docker") or
            Path(os.environ["KUBECONFIG"]) != root/"kube" or
            run("kubectl", "config", "current-context") != "kind-g9"):
        raise RuntimeError("isolated g9 required")


def wait(fn, seconds=90):
    end = time.monotonic()+seconds
    while time.monotonic() < end:
        value = fn()
        if value:
            return value
        time.sleep(.25)
    raise TimeoutError(fn)


def node(name, *args):
    pid = run("docker", "inspect", "-f", "{{.State.Pid}}", "g9-"+name)
    return run("nsenter", "-t", pid, "-n", "--", *args)


def ctl(command):
    out = run("vppctl", "-s", cli, command)
    if any(s in out.lower() for s in ("unknown input", "failed", "unknown interface")):
        raise RuntimeError(command, out)
    return out


def dump():
    return json.loads(run(root/"probe")) or []


class Gateway:
    process = None

    def __init__(self):
        check()
        self.node_pid = run("docker", "inspect", "-f", "{{.State.Pid}}", "g9-control-plane")
        self.gw = run("docker", "inspect", "-f", "{{.NetworkSettings.Networks.kind.IPAddress}}", "g9-control-plane")
        os.chown(socket.parent, 0, 65532)
        socket.parent.chmod(0o1770)
        lock = socket.with_suffix(".sock.operator.lock")
        lock.touch(exist_ok=True)
        os.chown(lock, 0, 65532)
        lock.chmod(0o660)
        node("worker", "ip", "route", "replace", "192.0.3.0/24", "via", self.gw)
        run("ip", "route", "replace", "10.96.0.0/12", "via", self.gw)

    def stop(self, injected=lambda: None):
        if self.process:
            self.process.kill()
            injected()
            self.process.wait(timeout=10)
            self.process = None
            for f in (socket, cli):
                f.unlink(missing_ok=True)

    def start(self, dual=False, queues=1, mark=lambda _: None):
        if self.process or socket.exists():
            raise RuntimeError("device still exists")
        plugins = root/"plugins"
        plugins.mkdir(exist_ok=True)
        distro = Path("/usr/lib/x86_64-linux-gnu/vpp_plugins")
        for name in ("cnat", "ping", "acl"):
            lib = name+"_plugin.so"
            source = distro/lib
            if name == "cnat":
                source = Path("/var/lib/vpp-goal006/plugins")/lib
                if hashlib.sha256(source.read_bytes()).hexdigest() != (source.parent.parent/"active.sha256").read_text().strip():
                    raise RuntimeError("candidate checksum mismatch")
            target = plugins/lib
            target.unlink(missing_ok=True)
            target.symlink_to(source)
        cpu = "main-core 4 corelist-workers 5,6" if dual else "main-core 4 corelist-workers 5"
        conf = root/"startup.conf"
        conf.write_text(f"""unix {{ nodaemon runtime-dir {root} cli-listen {cli} pidfile {root}/vpp.pid }}
cpu {{ {cpu} }}
api-segment {{ prefix goal009 }}
socksvr {{ socket-name {socket} }}
buffers {{ page-size default }}
plugins {{ path {plugins} }}
""")
        with (root/"vpp.log").open("a") as log:
            self.process = subprocess.Popen(["nsenter", "-t", self.node_pid, "-n", "--", "vpp", "-c", conf],
                                            cwd=root, stdout=log, stderr=log)
        wait(lambda: socket.exists() and cli.exists(), 15)
        os.chown(socket, 0, 65532)
        socket.chmod(0o660)
        dump()
        mark("api")
        for number, dev, subnet in ((101, "g9cl", 3), (102, "g9be", 2)):
            ctl(f"create tap id {number} host-if-name {dev} num-rx-queues {queues}")
            ctl(f"set interface state tap{number} up")
            ctl(f"set interface ip address tap{number} 192.0.{subnet}.1/24")
        node("control-plane", "ip", "link", "set", "g9cl", "netns", str(os.getpid()))
        for dev, subnet in (("g9cl", 3), ("g9be", 2)):
            ip = ["ip"] if dev == "g9cl" else ["docker", "exec", "g9-control-plane", "ip"]
            run(*ip, "addr", "add", f"192.0.{subnet}.2/24", "dev", dev)
            run(*ip, "link", "set", dev, "up")
        run("ip", "route", "add", "198.19.0.0/16", "via", "192.0.3.1")
        node("control-plane", "ip", "route", "add", "192.0.3.0/24", "via", "192.0.2.1")
        ctl("ip route add 10.244.0.0/16 via 192.0.2.2 tap102")
        print(run(root/"probe", "feature"))
        mark("routes")
        run("ping", "-c", "2", "-W", "1", "192.0.3.1")
        node("control-plane", "ping", "-c", "2", "-W", "1", "192.0.2.1")
        placement=ctl("show interface rx-placement")
        print(ctl("show version"), placement, flush=True)
        if dual and queues == 1:
            first,sep,second=placement.partition("Thread 2 (vpp_wk_1)")
            if not sep or "tap101 queue 0" not in first or "tap102 queue 0" not in second:
                raise RuntimeError("unexpected dual worker placement")

    def close(self):
        self.stop()
        node("worker", "ip", "route", "del", "192.0.3.0/24", "via", self.gw)
        run("ip", "route", "del", "10.96.0.0/12", "via", self.gw)


if __name__ == "__main__":
    gateway = Gateway()
    try:
        gateway.start()
        print(dump())
    finally:
        gateway.close()
