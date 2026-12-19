"""Real Linux namespace test for the production NAT renderer, inside Docker only."""
import importlib.util
import json
import os
from pathlib import Path
import socket
import subprocess
import sys
import time
import urllib.request

BASE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("rollout", BASE.parent / "vultr_rollout.py")
rollout = importlib.util.module_from_spec(spec)
spec.loader.exec_module(rollout)


def cmd(*args):
    return subprocess.check_output(args, text=True).strip()


def client(path, target):
    # Reuse actual WebSocket framing from the previous isolated experiment.
    sys.path.insert(0, str(BASE))
    from rollout_client import connect, echo
    ready = Path("/tmp/" + path)
    ws = connect(target, 8080)
    assert echo(ws) == "blue:probe"
    with urllib.request.urlopen("http://" + target + ":8080/sse", timeout=20) as sse:
        first = sse.readline()
        assert first == b"data: blue-0\n"
        ready.with_suffix(".ready").touch()
        while not Path("/tmp/switch").exists():
            time.sleep(.05)
        assert echo(ws) == "blue:probe"
        green = connect(target, 8080)
        assert echo(green) == "green:probe", "cutover failed on " + path
        body = first + sse.read()
        assert body.count(b"data:") == 20, body
        ready.with_suffix(".switched").touch()
        while not Path("/tmp/rollback").exists():
            time.sleep(.05)
        assert echo(ws) == "blue:probe"
        assert echo(green) == "green:probe"
        restored = connect(target, 8080)
        assert echo(restored) == "blue:probe"
        for pair in (ws, green, restored):
            pair[1].close()
            pair[0].close()
    print(path + ": SSE=20/20 oldWS=blue newWS=green rollback=blue retainedWS=both", flush=True)


def setup():
    cmd("ip", "link", "set", "lo", "up")
    cmd("sysctl", "-w", "net.ipv4.ip_forward=1")
    cmd("sysctl", "-w", "net.bridge.bridge-nf-call-iptables=1")
    for label, subnet in (("a", "172.30.88"), ("b", "172.30.90")):
        bridge = "bridge" + label
        cmd("ip", "link", "add", bridge, "type", "bridge")
        cmd("ip", "addr", "add", subnet + ".1/24", "dev", bridge)
        cmd("ip", "link", "set", bridge, "up")
        cmd("sysctl", "-w", "net.ipv4.conf." + bridge + ".route_localnet=1")
    for ns, suffix in (("blue", 10), ("green", 11), ("internal", 20), ("external", 21)):
        cmd("ip", "netns", "add", ns)
        cmd("ip", "-n", ns, "link", "set", "lo", "up")
        networks = ("a", "b") if ns in ("blue", "green") else (("a",) if ns == "internal" else ("b",))
        for label in networks:
            subnet = "172.30.88" if label == "a" else "172.30.90"
            outer, inner = ns + label, "eth" + label
            cmd("ip", "link", "add", outer, "type", "veth", "peer", "name", outer + "p")
            cmd("ip", "link", "set", outer + "p", "netns", ns)
            cmd("ip", "-n", ns, "link", "set", outer + "p", "name", inner)
            cmd("ip", "link", "set", outer, "master", "bridge" + label)
            cmd("ip", "link", "set", outer, "up")
            cmd("ip", "-n", ns, "addr", "add", subnet + "." + str(suffix) + "/24", "dev", inner)
            cmd("ip", "-n", ns, "link", "set", inner, "up")
    # Emulate Docker's localhost port forward before the first rollout.
    cmd("iptables", "-t", "nat", "-A", "OUTPUT", "-d", "127.0.0.1", "-p", "tcp",
        "--dport", "8080", "-j", "DNAT", "--to-destination", "172.30.90.10:8080")
    cmd("iptables", "-t", "nat", "-A", "POSTROUTING", "-s", "127.0.0.0/8",
        "-d", "172.30.90.10", "-p", "tcp", "--dport", "8080", "-j", "SNAT",
        "--to-source", "172.30.90.1")


def main():
    setup()
    processes = []
    for ns in ("blue", "green"):
        processes.append(subprocess.Popen(["ip", "netns", "exec", ns, "python3",
                                           str(BASE / "rollout_backend.py"), ns]))
    time.sleep(.5)
    probes = []
    routes = [("caddy", [], "172.30.88.10"), ("loopback", [], "127.0.0.1"),
              ("host-egress", [], "172.30.90.10"),
              ("internal", ["ip", "netns", "exec", "internal"], "172.30.88.10"),
              ("tosub", ["ip", "netns", "exec", "external"], "172.30.90.10")]
    for name, prefix, target in routes:
        probes.append(subprocess.Popen([*prefix, "python3", __file__, name, target],
                                       stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True))
    for _ in range(100):
        if all(Path("/tmp/" + n + ".ready").exists() for n, _, _ in routes):
            break
        if any(p.poll() is not None for p in probes):
            raise AssertionError([p.communicate() for p in probes if p.poll() is not None])
        time.sleep(.1)
    else:
        raise AssertionError("baseline readiness timeout")
    # Exercise the real renderer and real iptables-restore, not mocked strings.
    rollout.apply_route(["172.30.88.11", "172.30.90.11"])
    # Reconciliation after process restart must be idempotent for live conntrack.
    rollout.apply_route(["172.30.88.11", "172.30.90.11"])
    Path("/tmp/switch").touch()
    for _ in range(150):
        if all(Path("/tmp/" + n + ".switched").exists() for n, _, _ in routes):
            break
        if any(p.poll() is not None for p in probes):
            raise AssertionError([p.communicate() for p in probes if p.poll() is not None])
        time.sleep(.1)
    else:
        raise AssertionError("cutover timeout")
    rollout.apply_route(list(rollout.STABLE))
    Path("/tmp/rollback").touch()
    for p in probes:
        stdout, stderr = p.communicate(timeout=20)
        print(stdout, end="")
        assert p.returncode == 0, stderr
    for p in processes:
        p.terminate()
        p.wait()
    print("PASS: 5 production ingress paths, SSE/WebSocket cutover and rollback")


if __name__ == "__main__":
    if len(sys.argv) == 3:
        client(*sys.argv[1:])
    else:
        main()
