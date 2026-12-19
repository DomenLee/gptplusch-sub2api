#!/usr/bin/env bash
# Install release infrastructure only; never deploy an application.
set -Eeuo pipefail
[[ "${EUID}" == 0 ]]
source_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
deploy_dir=/opt/sub2api
backup_dir="${deploy_dir}/guard-backups/$(date -u +%Y%m%dT%H%M%SZ)"
for tool in python3 iptables-restore nsenter ss modprobe sysctl; do command -v "$tool" >/dev/null; done
test -f "${deploy_dir}/compose.production.json"
bash -n "${source_dir}/vultr-ssh-deploy.sh"
python3 -c 'import ast,sys; ast.parse(open(sys.argv[1]).read())' "${source_dir}/vultr_rollout.py"
umask 077
exec 9>/run/lock/sub2api-vultr-deploy.lock
flock -n 9
if [[ -f "${deploy_dir}/zero-downtime.json" ]]; then
  python3 - "${deploy_dir}/zero-downtime.json" <<'PY'
import json, sys
s = json.load(open(sys.argv[1]))
if s["phase"] != "stable" or s["active"] != s["anchor"] or s["retired"]:
    raise SystemExit("Active rollout exists; keep its installed controller and finish rollback/drain before guard maintenance")
PY
fi
mkdir -p "${backup_dir}" /usr/local/lib/sub2api
cp /usr/local/sbin/sub2api-vultr-deploy "${backup_dir}/deploy.sh"
for file in /usr/local/lib/sub2api/vultr_rollout.py /etc/systemd/system/sub2api-rollout.service /etc/systemd/system/sub2api-rollout.timer; do
  if [[ -f "${file}" ]]; then cp "${file}" "${backup_dir}/$(basename "${file}")"; fi
done
if [[ -f "${deploy_dir}/zero-downtime.json" ]]; then cp "${deploy_dir}/zero-downtime.json" "${backup_dir}/zero-downtime.json"; fi
iptables-save -t nat > "${backup_dir}/nat.before"
python3 - "${backup_dir}/network.before.json" <<'PY'
import json, pathlib, subprocess, sys
network = json.loads(subprocess.check_output(["docker", "network", "inspect", "sub2api-trial_production-egress"]))[0]
bridge = network.get("Options", {}).get("com.docker.network.bridge.name", "br-" + network["Id"][:12])
paths = ["/proc/sys/net/bridge/bridge-nf-call-iptables", "/proc/sys/net/ipv4/conf/" + bridge + "/route_localnet"]
json.dump({p: pathlib.Path(p).read_text().strip() if pathlib.Path(p).exists() else None for p in paths}, open(sys.argv[1], "w"))
PY
cat > "${backup_dir}/ROLLBACK_INFRA.sh" <<'ROLLBACK'
#!/usr/bin/env bash
set -Eeuo pipefail
[[ "${EUID}" == 0 ]]
backup_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
exec 8>/run/lock/sub2api-vultr-deploy.lock
flock -n 8
python3 - "${backup_dir}" <<'PY'
import json, pathlib, subprocess, sys
backup = pathlib.Path(sys.argv[1])
state = pathlib.Path('/opt/sub2api/zero-downtime.json')
if state.exists():
    s = json.loads(state.read_text())
    if s['active'] != s['anchor'] or s['retired'] or s['phase'] != 'stable':
        raise SystemExit('Application cutover exists; roll back and drain it before infrastructure rollback')
subprocess.run(['systemctl', 'disable', '--now', 'sub2api-rollout.timer'], check=False, capture_output=True)
module = pathlib.Path('/usr/local/lib/sub2api/vultr_rollout.py')
if module.exists():
    sys.path.insert(0, str(module.parent))
    from vultr_rollout import hooks, CHAINS
    for chain, args in hooks():
        while subprocess.run(['iptables', '-w', '5', '-t', 'nat', '-C', chain, *args], capture_output=True).returncode == 0:
            subprocess.run(['iptables', '-w', '5', '-t', 'nat', '-D', chain, *args], check=True)
    for chain in CHAINS:
        subprocess.run(['iptables', '-w', '5', '-t', 'nat', '-F', chain], capture_output=True)
        subprocess.run(['iptables', '-w', '5', '-t', 'nat', '-X', chain], capture_output=True)
for path, value in json.loads((backup/'network.before.json').read_text()).items():
    p = pathlib.Path(path)
    if p.exists():
        p.write_text((value if value is not None else '0') + '\n')
for target, name in [('/usr/local/lib/sub2api/vultr_rollout.py','vultr_rollout.py'),
                     ('/etc/systemd/system/sub2api-rollout.service','sub2api-rollout.service'),
                     ('/etc/systemd/system/sub2api-rollout.timer','sub2api-rollout.timer'),
                     ('/opt/sub2api/zero-downtime.json','zero-downtime.json')]:
    p = pathlib.Path(target)
    if (backup/name).exists():
        p.write_bytes((backup/name).read_bytes())
    elif p.exists():
        p.unlink()
PY
install -m 0755 "${backup_dir}/deploy.sh" /usr/local/sbin/.sub2api-vultr-deploy.restore
mv /usr/local/sbin/.sub2api-vultr-deploy.restore /usr/local/sbin/sub2api-vultr-deploy
systemctl daemon-reload
sha256sum /usr/local/sbin/sub2api-vultr-deploy
echo 'ROLLBACK PASS: original entry restored; owned NAT hooks removed; application untouched'
ROLLBACK
chmod 700 "${backup_dir}/ROLLBACK_INFRA.sh"
rollback_install() {
  local status="$?"
  trap - ERR
  flock -u 9
  "${backup_dir}/ROLLBACK_INFRA.sh" || true
  echo "Guard installation failed; restored deployment entry. Backup: ${backup_dir}" >&2
  exit "${status}"
}
trap rollback_install ERR
install -m 0755 "${source_dir}/vultr_rollout.py" /usr/local/lib/sub2api/.vultr_rollout.py.new
mv /usr/local/lib/sub2api/.vultr_rollout.py.new /usr/local/lib/sub2api/vultr_rollout.py
cat > /etc/systemd/system/sub2api-rollout.service <<'UNIT'
[Unit]
Description=Reconcile Sub2API ingress and drain retired candidate connections
After=docker.service network-online.target
Requires=docker.service

[Service]
Type=oneshot
ExecStart=/usr/bin/python3 /usr/local/lib/sub2api/vultr_rollout.py reconcile
TimeoutStartSec=180
UNIT
cat > /etc/systemd/system/sub2api-rollout.timer <<'UNIT'
[Unit]
Description=Restore Sub2API ingress after Docker restart and finish draining

[Timer]
OnBootSec=20s
OnUnitInactiveSec=30s
Unit=sub2api-rollout.service

[Install]
WantedBy=timers.target
UNIT
systemctl daemon-reload
systemd-analyze verify /etc/systemd/system/sub2api-rollout.service /etc/systemd/system/sub2api-rollout.timer
python3 - <<'PY'
import sys
sys.path.insert(0, "/usr/local/lib/sub2api")
from vultr_rollout import Controller
ctl = Controller()
ctl.init()
print("initialized active=" + ctl.state["active"]["name"])
PY
install -m 0755 "${source_dir}/vultr-ssh-deploy.sh" /usr/local/sbin/.sub2api-vultr-deploy.new
mv /usr/local/sbin/.sub2api-vultr-deploy.new /usr/local/sbin/sub2api-vultr-deploy
systemctl enable --now sub2api-rollout.timer
flock -u 9
systemctl start sub2api-rollout.service
systemctl is-enabled sub2api-rollout.timer
systemctl is-active sub2api-rollout.timer
python3 /usr/local/lib/sub2api/vultr_rollout.py status
sha256sum /usr/local/sbin/sub2api-vultr-deploy /usr/local/lib/sub2api/vultr_rollout.py
echo "guard_installed backup=${backup_dir}"
trap - ERR
