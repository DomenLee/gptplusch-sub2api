#!/usr/bin/env python3
"""Vultr TCP cutover controller. Only stdlib; no application credentials in output."""
import argparse
import copy
import datetime
import fcntl
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import re
import signal
import subprocess
import sys
import time
import urllib.request

ROOT = Path("/opt/sub2api")
REPO = "DomenLee/gptplusch-sub2api"
IMAGE = "ghcr.io/domenlee/sub2api:"
NETS = ("sub2api-trial_sub2api-network", "sub2api-trial_production-egress")
STABLE = ("172.30.88.10", "172.30.90.10")
GATEWAYS = ("172.30.88.1", "172.30.90.1")
SUBNETS = ("172.30.88.0/24", "172.30.90.0/24")
CHAINS = ("S2API_ZD_IN", "S2API_ZD_SNAT")


class RolloutError(RuntimeError):
    pass


def run(args, *, data=None, timeout=120, check=True):
    p = subprocess.run(args, input=data, text=True, stdout=subprocess.PIPE,
                       stderr=subprocess.PIPE, timeout=timeout)
    if check and p.returncode:
        # docker compose may print expanded environment on errors; never echo it.
        raise RolloutError(f"{args[0]} {args[1] if len(args) > 1 else ''} failed (exit {p.returncode})")
    return p


def json_command(*args):
    return json.loads(run(list(args)).stdout)


def atomic(path, data):
    path = Path(path)
    tmp = path.with_name(path.name + ".tmp")
    with open(tmp, "w", encoding="utf-8") as f:
        os.chmod(tmp, 0o600)
        f.write(data)
        f.flush()
        os.fsync(f.fileno())
    os.replace(tmp, path)
    fd = os.open(path.parent, os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def github(path):
    req = urllib.request.Request("https://api.github.com/repos/" + REPO + "/" + path,
                                 headers={"Accept": "application/vnd.github+json"})
    with urllib.request.urlopen(req, timeout=30) as response:
        return json.load(response)


def migration_tree(sha):
    tree = sha
    for name in ("backend", "migrations"):
        entries = github("git/trees/" + tree)["tree"]
        tree = next(e["sha"] for e in entries if e["path"] == name and e["type"] == "tree")
    return tree


def validate_target(sha, image):
    if not re.fullmatch("[0-9a-f]{40}", sha) or image != IMAGE + sha:
        raise RolloutError("Expected this repository's immutable full-SHA image")


def inspect(name):
    return json_command("docker", "inspect", name)[0]


def node(info):
    return {"name": info["Name"].lstrip("/"), "id": info["Id"],
            "image": info["Config"]["Image"],
            "ips": [info["NetworkSettings"]["Networks"][n]["IPAddress"] for n in NETS]}


def validate_node(value):
    if not re.fullmatch(r"sub2api(?:-zd-[0-9a-f]{12}-[0-9]+)?", value["name"]):
        raise RolloutError("Unexpected rollout container name")
    if not re.fullmatch("[0-9a-f]{64}", value["id"]):
        raise RolloutError("Invalid rollout container ID")
    for ip, subnet in zip(value["ips"], SUBNETS):
        if ipaddress.ip_address(ip) not in ipaddress.ip_network(subnet):
            raise RolloutError("Rollout address is outside the production network")


def render_candidate(base, image, name, ips):
    config = copy.deepcopy(base)
    app = copy.deepcopy(config["services"]["sub2api"])
    for field in ("ports", "depends_on", "build", "hostname", "network_mode", "links"):
        app.pop(field, None)
    app["image"], app["container_name"] = image, name
    app["restart"] = "unless-stopped"
    labels = app.setdefault("labels", {})
    if not isinstance(labels, dict):
        raise RolloutError("Production labels must be a Compose mapping")
    labels["org.sub2api.rollout"] = "candidate"
    # Only this opt-in candidate preserves live peer slots and skips scheduled tests.
    if not isinstance(app.get("environment"), dict):
        raise RolloutError("Production environment must be a Compose mapping")
    app["environment"]["DEPLOYMENT_CANDIDATE"] = "true"
    app["networks"] = {
        "sub2api-network": {"ipv4_address": ips[0]},
        "production-egress": {"ipv4_address": ips[1], "gw_priority": 1},
    }
    config["services"] = {"app": app}
    config["networks"] = {
        "sub2api-network": {"name": NETS[0], "external": True},
        "production-egress": {"name": NETS[1], "external": True},
    }
    config.pop("name", None)
    return config


def nat_rules(ips):
    for ip, subnet in zip(ips, SUBNETS):
        if ipaddress.ip_address(ip) not in ipaddress.ip_network(subnet):
            raise RolloutError("Invalid route address")
    lines = ["*nat", *(":" + c + " - [0:0]" for c in CHAINS),
             *("-F " + c for c in CHAINS)]
    if list(ips) != list(STABLE):
        for target, destination in zip((*STABLE, "127.0.0.1"), (*ips, ips[1])):
            lines.append(f"-A {CHAINS[0]} -d {target}/32 -p tcp --dport 8080 "
                         f"-j DNAT --to-destination {destination}:8080")
        for original, destination, subnet, gateway in zip(STABLE, ips, SUBNETS, GATEWAYS):
            lines.append(f"-A {CHAINS[1]} -s {subnet} -d {destination}/32 -p tcp --dport 8080 "
                         f"-m conntrack --ctstate DNAT --ctorigdst {original} --ctorigdstport 8080 "
                         f"-j SNAT --to-source {gateway}")
        lines.append(f"-A {CHAINS[1]} -s 127.0.0.0/8 -d {ips[1]}/32 -p tcp --dport 8080 "
                     f"-m conntrack --ctstate DNAT --ctorigdst 127.0.0.1 --ctorigdstport 8080 "
                     f"-j SNAT --to-source {GATEWAYS[1]}")
    return "\n".join([*lines, "COMMIT", ""])


def hooks():
    result = []
    for target in (*STABLE, "127.0.0.1"):
        result.append(("OUTPUT", ["-d", target + "/32", "-p", "tcp", "--dport", "8080", "-j", CHAINS[0]]))
    for target, subnet in zip(STABLE, SUBNETS):
        result.append(("PREROUTING", ["-s", subnet, "-d", target + "/32", "-p", "tcp",
                                     "--dport", "8080", "-j", CHAINS[0]]))
    result.append(("POSTROUTING", ["-p", "tcp", "--dport", "8080", "-j", CHAINS[1]]))
    return result


def apply_route(ips):
    # A single NAT-table transaction changes all paths. No conntrack flush, filter edit,
    # Caddy reload, container restart, or transient empty routing table.
    rules = nat_rules(ips)
    run(["iptables-restore", "--wait", "5", "--noflush", "--test"], data=rules)
    run(["iptables-restore", "--wait", "5", "--noflush"], data=rules)
    for chain, args in hooks():
        if run(["iptables", "-w", "5", "-t", "nat", "-C", chain, *args], check=False).returncode:
            run(["iptables", "-w", "5", "-t", "nat", "-I", chain, "1", *args])


def prepare_network():
    # Docker's userland loopback proxy hides these prerequisites in the old path.
    # Bridge packets must traverse NAT; only the egress bridge accepts loopback
    # routing and the paired SNAT removes 127/8 before packets reach a container.
    run(["modprobe", "br_netfilter"])
    run(["sysctl", "-w", "net.bridge.bridge-nf-call-iptables=1"])
    network = json_command("docker", "network", "inspect", NETS[1])[0]
    bridge = network.get("Options", {}).get("com.docker.network.bridge.name", "br-" + network["Id"][:12])
    if not re.fullmatch(r"[a-zA-Z0-9_-]{1,15}", bridge):
        raise RolloutError("Invalid Docker bridge name")
    run(["sysctl", "-w", "net.ipv4.conf." + bridge + ".route_localnet=1"])


class Controller:
    def __init__(self, root=ROOT):
        self.root = Path(root)
        self.path = self.root / "zero-downtime.json"
        self.state = json.loads(self.path.read_text()) if self.path.exists() else None

    def save(self):
        atomic(self.path, json.dumps(self.state, ensure_ascii=False, indent=2) + "\n")

    def check_node(self, n, healthy=True):
        validate_node(n)
        info = inspect(n["name"])
        if node(info) != n or not info["State"]["Running"]:
            raise RolloutError("Container identity/image/network changed: " + n["name"])
        if healthy and info["State"].get("Health", {}).get("Status") != "healthy":
            raise RolloutError("Container is unhealthy: " + n["name"])
        return info

    def init(self):
        if self.state:
            if self.state.get("schema") != 1:
                raise RolloutError("Unsupported rollout state schema")
            self.check_node(self.state["anchor"])
            return
        n = node(inspect("sub2api"))
        if n["ips"] != list(STABLE):
            raise RolloutError("Unexpected legacy ingress addresses")
        self.check_node(n)
        self.state = {"schema": 1, "phase": "stable", "anchor": n, "active": n,
                      "previous": None, "candidate": None, "retired": [], "backup": None}
        self.save()

    def route(self, n):
        self.check_node(n)
        apply_route(n["ips"])

    def count(self, n):
        info = self.check_node(n, healthy=False)
        # Failed ss/nsenter is an error, never interpreted as zero connections.
        p = run(["nsenter", "-t", str(info["State"]["Pid"]), "-n", "ss",
                 "-Htan", "(", "sport", "=", ":8080", ")"])
        # Include SYN-RECV, CLOSE-WAIT etc. A draining connection is not only ESTAB.
        return sum(1 for line in p.stdout.splitlines()
                   if line.split()[0] not in ("LISTEN", "TIME-WAIT", "CLOSED"))

    def reap(self):
        remaining = []
        for n in self.state["retired"]:
            if n == self.state["anchor"] or n == self.state["active"]:
                continue
            current = inspect(n["name"])
            if current["Id"] != n["id"]:
                raise RolloutError("Retired container was replaced: " + n["name"])
            if not current["State"]["Running"]:
                continue
            if self.count(n):
                remaining.append(n)
                print("drain=pending container=" + n["name"], flush=True)
                continue
            # Unique candidate has no stable DNS alias or public port. No new client
            # connections arrive once the immutable ingress DNAT changes.
            time.sleep(1)
            if self.count(n):
                remaining.append(n)
                continue
            run(["docker", "update", "--restart=no", n["name"]])
            run(["docker", "stop", "--time", "60", n["name"]], timeout=90)
            print("drain=complete container=" + n["name"], flush=True)
        self.state["retired"] = remaining
        self.save()

    def recover(self):
        self.init()
        prepare_network()
        # Before the commit point, the journal continues to name the previous active.
        if self.state["phase"] in ("starting", "switching", "rolling_back"):
            candidate = self.state.get("candidate")
            if candidate is None and self.state.get("pending_name"):
                found = run(["docker", "inspect", self.state["pending_name"]], check=False)
                if not found.returncode:
                    info = json.loads(found.stdout)[0]
                    if info["Config"].get("Labels", {}).get("org.sub2api.rollout") != "candidate":
                        raise RolloutError("Pending container identity is not a rollout candidate")
                    candidate = node(info)
            if candidate and candidate != self.state["active"]:
                if candidate not in self.state["retired"]:
                    self.state["retired"].append(candidate)
            self.state["phase"] = "stable"
            self.state["candidate"] = None
            self.state.pop("pending_name", None)
            self.save()
        try:
            self.route(self.state["active"])
        except RolloutError:
            if self.state["active"] == self.state["anchor"]:
                raise
            # A candidate may become unhealthy after CI's observation window.
            # Keep serving on the retained healthy instance, without killing streams.
            if not self.state.get("previous"):
                self.state["previous"] = self.state["anchor"]
            self.rollback()
        # Keep the preceding app during a rollback window; never retire the anchor.
        if time.time() >= self.state.get("retain_until", 0):
            self.reap()

    def rollback(self):
        previous = self.state.get("previous")
        if not previous:
            raise RolloutError("No preceding deployment is recorded")
        try:
            self.check_node(previous)
        except RolloutError:
            previous = self.state["anchor"]
            self.check_node(previous)
        old = self.state["active"]
        self.state.update(phase="rolling_back", active=previous, candidate=old)
        self.save()  # A crash after this point restores the previous route.
        self.route(previous)
        if old != previous and old not in self.state["retired"]:
            self.state["retired"].append(old)
        self.state.update(phase="stable", candidate=None, previous=None,
                          retain_until=time.time() + 300)
        self.save()
        atomic(self.root / "deployed-commit.txt", previous["image"].removeprefix(IMAGE) + "\n")
        print("rollback=complete active=" + previous["name"], flush=True)

    def ips(self):
        result = []
        for network, subnet in zip(NETS, SUBNETS):
            data = json_command("docker", "network", "inspect", network)[0]
            if (data["Driver"] != "bridge" or
                    data["IPAM"]["Config"][0]["Subnet"] != subnet):
                raise RolloutError("Production network topology changed")
            used = {v["IPv4Address"].split("/")[0] for v in data["Containers"].values()}
            available = [str(ipaddress.ip_network(subnet).network_address + i)
                         for i in range(11, 30)]
            result.append(next(ip for ip in available if ip not in used))
        return result

    def backup(self, base, current, sha):
        stamp = datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%dT%H%M%S")
        folder = self.root / "release-backups" / (stamp + "-" + sha[:12])
        folder.mkdir(parents=True, exist_ok=False, mode=0o700)
        env = dict(v.split("=", 1) for v in current["Config"]["Env"])
        user, database = env["DATABASE_USER"], env["DATABASE_DBNAME"]
        if env["DATABASE_HOST"] != "postgres" or not all(
                re.fullmatch("[a-zA-Z0-9_]+", v) for v in (user, database)):
            raise RolloutError("Unexpected production database configuration")
        atomic(folder / "compose.production.json", json.dumps(base))
        atomic(folder / "app-inspect.json", json.dumps(current))
        atomic(folder / "route-state.json", json.dumps(self.state))
        atomic(folder / "old-image.txt", current["Config"]["Image"] + "\n")
        atomic(folder / "iptables-nat.txt", run(["iptables-save", "-t", "nat"]).stdout)
        with open(folder / "database.dump.partial", "wb") as output:
            p = subprocess.run(["docker", "exec", "sub2api-postgres", "pg_dump",
                                "-U", user, "-d", database, "-Fc", "-Z1"],
                               stdout=output, stderr=subprocess.PIPE, timeout=300)
        partial = folder / "database.dump.partial"
        if p.returncode or not partial.stat().st_size:
            raise RolloutError("Production database backup failed")
        partial.rename(folder / "database.dump")
        atomic(folder / "SHA256SUMS", "".join(
            hashlib.sha256(p.read_bytes()).hexdigest() + "  " + p.name + "\n"
            for p in sorted(folder.iterdir()) if p.is_file()))
        return folder

    def wait_ready(self, name, image, sha, version, folder):
        for _ in range(60):
            info = inspect(name)
            if info["State"]["Status"] in ("exited", "dead"):
                break
            if info["State"].get("Health", {}).get("Status") == "healthy":
                if info["Config"]["Image"] != image:
                    raise RolloutError("Candidate image changed")
                version_result = run(["docker", "exec", name, "/app/sub2api", "-version"])
                version_output = version_result.stdout + version_result.stderr
                if f"Sub2API {version} (commit: {sha}," not in version_output:
                    raise RolloutError("Candidate binary version/commit mismatch")
                run(["docker", "exec", name, "wget", "-q", "-T", "10", "-O",
                     "/dev/null", "http://127.0.0.1:8080/health"])
                logs = run(["docker", "logs", name])
                atomic(folder / "startup.log", logs.stdout + logs.stderr)
                if re.search(r'"level":"fatal"|panic:|migration.*(fail|error)|failed.*migration',
                             logs.stdout + logs.stderr, re.I):
                    raise RolloutError("Candidate startup log contains a failure")
                return node(info)
            time.sleep(3)
        raise RolloutError("Candidate failed its readiness deadline")

    def deploy(self, sha, image):
        validate_target(sha, image)
        if github("git/ref/heads/main")["object"]["sha"] != sha:
            raise RolloutError("Only the latest main commit can be deployed")
        self.recover()
        if self.state["retired"]:
            raise RolloutError("Previous streams still active; retry after drain completes")
        if self.state["active"]["image"] == image:
            print("deployment=already-active image=" + image)
            return
        # The retained ingress anchor also runs the previous schema. Refuse all
        # migration-tree changes; a schema upgrade requires a separate reviewed plan.
        anchor_sha = self.state["anchor"]["image"].removeprefix(IMAGE)
        validate_target(anchor_sha, self.state["anchor"]["image"])
        if migration_tree(anchor_sha) != migration_tree(sha):
            raise RolloutError("Database migrations changed; rolling cutover is not eligible")
        run(["docker", "pull", image], timeout=300)
        meta = json_command("docker", "image", "inspect", image)[0]
        labels = meta["Config"].get("Labels", {})
        version = labels.get("org.opencontainers.image.version", "")
        if (labels.get("org.opencontainers.image.revision") != sha or
                labels.get("org.sub2api.rollout.candidate") != "1" or
                not re.fullmatch(r"(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)", version)):
            raise RolloutError("Candidate image lacks verified version/revision/rollout support")
        base = json.loads((self.root / "compose.production.json").read_text())
        base_hash = hashlib.sha256((self.root / "compose.production.json").read_bytes()).hexdigest()
        old = self.state["active"]
        current = self.check_node(old)
        folder = self.backup(base, current, sha)
        name = f"sub2api-zd-{sha[:12]}-{int(time.time())}"
        project = name
        config = render_candidate(base, image, name, self.ips())
        candidate_file = folder / "candidate.json"
        atomic(candidate_file, json.dumps(config, indent=2))
        compose = ["docker", "compose", "--project-name", project, "--project-directory",
                   str(self.root), "-f", str(candidate_file)]
        run([*compose, "config", "--quiet"])
        self.state.update(phase="starting", previous=old, backup=str(folder),
                          pending_name=name, candidate=None)
        self.save()
        try:
            run([*compose, "up", "-d", "--no-deps", "app"], timeout=180)
            self.state["candidate"] = node(inspect(name))
            self.save()
            candidate = self.wait_ready(name, image, sha, version, folder)
            # main may have advanced while building, pulling or backing up.
            if github("git/ref/heads/main")["object"]["sha"] != sha:
                raise RolloutError("main advanced before cutover")
            if hashlib.sha256((self.root / "compose.production.json").read_bytes()).hexdigest() != base_hash:
                raise RolloutError("Production configuration changed before cutover")
            self.state.update(phase="switching", candidate=candidate)
            self.save()
            self.route(candidate)
            # This durable state is the cutover commit point. Recovery thereafter
            # preserves active streams to both instances.
            self.state.update(phase="stable", active=candidate, candidate=None,
                              previous=old, retain_until=time.time() + 300)
            if old != self.state["anchor"]:
                self.state["retired"].append(old)
            self.save()
            # Verify the fresh-connection path independently of the Docker healthcheck.
            for _ in range(5):
                run(["curl", "--fail", "--silent", "--show-error", "--max-time", "10",
                     "--noproxy", "*", "http://127.0.0.1:8080/health"])
                self.check_node(candidate)
                time.sleep(2)
            atomic(self.root / "deployed-commit.txt", sha + "\n")
            print("deployment=complete active=" + name + " image=" + image, flush=True)
            print("anchor=retained existing_streams=preserved backup=" + str(folder), flush=True)
        except BaseException:
            logs = run(["docker", "logs", name], check=False)
            atomic(folder / "failed-startup.log", logs.stdout + logs.stderr)
            # If compose was interrupted before inspect, still find and retain its app.
            if self.state.get("candidate") is None and self.state["active"] == old:
                found = run(["docker", "inspect", name], check=False)
                if not found.returncode:
                    self.state["candidate"] = node(json.loads(found.stdout)[0])
            candidate = self.state.get("candidate")
            if self.state["active"] != old:
                self.rollback()
            else:
                self.state["phase"] = "rolling_back"
                self.save()
                self.route(old)
                if candidate and candidate not in self.state["retired"]:
                    self.state["retired"].append(candidate)
                self.state.update(phase="stable", candidate=None)
                self.save()
            raise


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("action", choices=("deploy", "init", "status", "reconcile", "rollback"))
    parser.add_argument("sha", nargs="?")
    parser.add_argument("image", nargs="?")
    args = parser.parse_args()
    if os.geteuid() != 0:
        raise RolloutError("Root is required")
    os.umask(0o077)
    with open("/run/lock/sub2api-vultr-deploy.lock", "w") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            if args.action == "reconcile":
                return
            raise RolloutError("Another deployment is running")
        def interrupted(signum, frame):
            raise RolloutError("Deployment interrupted by signal " + str(signum))
        for signum in (signal.SIGTERM, signal.SIGINT, signal.SIGHUP):
            signal.signal(signum, interrupted)
        ctl = Controller()
        if args.action == "deploy":
            ctl.deploy(args.sha or "", args.image or "")
        elif args.action == "init":
            ctl.init()
            print("initialized active=" + ctl.state["active"]["name"])
        elif args.action == "reconcile":
            if ctl.state:
                ctl.recover()
        elif args.action == "rollback":
            ctl.rollback()
        else:
            print(json.dumps(ctl.state, indent=2))


if __name__ == "__main__":
    try:
        main()
    except (RolloutError, OSError, ValueError, KeyError, StopIteration,
            subprocess.TimeoutExpired) as error:
        print("rollout failed: " + str(error), file=sys.stderr)
        sys.exit(1)
