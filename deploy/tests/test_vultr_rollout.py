import importlib.util
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("rollout", Path(__file__).parents[1] / "vultr_rollout.py")
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)

SHA = "a" * 40
BASE = {"services": {"sub2api": {
    "image": m.IMAGE + "b" * 40, "container_name": "sub2api",
    "ports": ["127.0.0.1:8080:8080"], "depends_on": ["postgres", "redis"],
    "environment": {"DATABASE_HOST": "postgres", "JWT_SECRET": "fixture-secret"},
    "volumes": ["/data:/app/data"], "networks": {"old": {"aliases": ["sub2api"]}}}},
    "networks": {"old": {"name": "old-network"}}}


def node(name="sub2api", ips=m.STABLE, suffix="b"):
    return {"name": name, "id": suffix * 64, "image": m.IMAGE + suffix * 40,
            "ips": list(ips)}


ANCHOR = node()
GREEN = node("sub2api-zd-aaaaaaaaaaaa-123", ("172.30.88.11", "172.30.90.11"), "a")


class RolloutTests(unittest.TestCase):
    def setUp(self):
        network = patch.object(m, "prepare_network")
        network.start()
        self.addCleanup(network.stop)
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.ctl = m.Controller(self.temp.name)
        self.ctl.state = {"schema": 1, "phase": "stable", "anchor": ANCHOR,
                          "active": ANCHOR, "previous": None, "candidate": None,
                          "retired": [], "backup": None}

    def test_immutable_target(self):
        m.validate_target(SHA, m.IMAGE + SHA)
        for sha, image in [(SHA, m.IMAGE + "latest"), ("main", m.IMAGE + "main"),
                           (SHA, "ghcr.io/other/app:" + SHA)]:
            with self.assertRaises(m.RolloutError):
                m.validate_target(sha, image)

    def test_candidate_preserves_config_without_alias_or_port_collision(self):
        c = m.render_candidate(BASE, m.IMAGE + SHA, GREEN["name"], GREEN["ips"])
        app = c["services"]["app"]
        self.assertEqual(app["environment"]["JWT_SECRET"], "fixture-secret")
        self.assertEqual(app["environment"]["DEPLOYMENT_CANDIDATE"], "true")
        self.assertEqual(app["volumes"], BASE["services"]["sub2api"]["volumes"])
        self.assertNotIn("ports", app)
        self.assertNotIn("depends_on", app)
        self.assertTrue(all("aliases" not in n for n in app["networks"].values()))
        self.assertNotIn("DEPLOYMENT_CANDIDATE", BASE["services"]["sub2api"]["environment"])
        self.assertTrue(all(n["external"] for n in c["networks"].values()))

    def test_route_is_atomic_and_has_hairpin_and_loopback_snat(self):
        rules = m.nat_rules(GREEN["ips"])
        self.assertEqual(rules.count("COMMIT"), 1)
        self.assertIn("--to-destination 172.30.88.11:8080", rules)
        self.assertIn("--to-destination 172.30.90.11:8080", rules)
        for original in (*m.STABLE, "127.0.0.1"):
            self.assertIn("--ctorigdst " + original, rules)
        self.assertNotIn("DNAT", m.nat_rules(m.STABLE))
        self.assertNotIn("*filter", rules)

    def test_recovery_before_commit_returns_to_old_and_keeps_candidate(self):
        self.ctl.state.update(phase="switching", candidate=GREEN)
        with patch.object(self.ctl, "init"), patch.object(self.ctl, "route") as route, \
                patch.object(self.ctl, "reap"):
            self.ctl.recover()
        route.assert_called_once_with(ANCHOR)
        self.assertEqual(self.ctl.state["retired"], [GREEN])
        persisted = json.loads(self.ctl.path.read_text())
        self.assertEqual(persisted["active"], ANCHOR)

    def test_unhealthy_active_falls_back_without_stopping_streams(self):
        self.ctl.state.update(active=GREEN, previous=ANCHOR, retain_until=10**12)
        def route(n):
            if n == GREEN:
                raise m.RolloutError("candidate unhealthy")
        with patch.object(self.ctl, "init"), patch.object(self.ctl, "check_node"), \
                patch.object(self.ctl, "route", side_effect=route), patch.object(m, "run") as run:
            self.ctl.recover()
        run.assert_not_called()
        self.assertEqual(self.ctl.state["active"], ANCHOR)
        self.assertIn(GREEN, self.ctl.state["retired"])

    def test_recovery_after_commit_keeps_new(self):
        self.ctl.state.update(active=GREEN, previous=ANCHOR, retain_until=10**12)
        with patch.object(self.ctl, "init"), patch.object(self.ctl, "route") as route, \
                patch.object(self.ctl, "reap") as reap:
            self.ctl.recover()
        route.assert_called_once_with(GREEN)
        reap.assert_not_called()

    def test_rollback_journals_old_route_before_switch_and_retains_live_green(self):
        self.ctl.state.update(active=GREEN, previous=ANCHOR)
        def route(n):
            persisted = json.loads(self.ctl.path.read_text())
            self.assertEqual(persisted["phase"], "rolling_back")
            self.assertEqual(persisted["active"], ANCHOR)
        with patch.object(self.ctl, "check_node"), patch.object(self.ctl, "route", side_effect=route), \
                patch.object(m, "run") as run:
            self.ctl.rollback()
        run.assert_not_called()
        self.assertIn(GREEN, self.ctl.state["retired"])
        self.assertEqual(self.ctl.state["active"], ANCHOR)

    def test_failed_rollback_retains_recoverable_intent(self):
        self.ctl.state.update(active=GREEN, previous=ANCHOR)
        with patch.object(self.ctl, "check_node"), \
                patch.object(self.ctl, "route", side_effect=m.RolloutError("fixture")):
            with self.assertRaises(m.RolloutError):
                self.ctl.rollback()
        self.assertEqual(json.loads(self.ctl.path.read_text())["active"], ANCHOR)
        self.assertEqual(self.ctl.state["phase"], "rolling_back")

    def test_reap_never_stops_anchor_or_live_streams(self):
        self.ctl.state["retired"] = [ANCHOR, GREEN]
        with patch.object(m, "inspect", return_value={"Id": GREEN["id"], "State": {"Running": True}}), \
                patch.object(self.ctl, "count", return_value=1), patch.object(m, "run") as run:
            self.ctl.reap()
        run.assert_not_called()
        self.assertEqual(self.ctl.state["retired"], [GREEN])

    def test_reap_preserves_container_if_observation_fails(self):
        self.ctl.state["retired"] = [GREEN]
        with patch.object(m, "inspect", return_value={"Id": GREEN["id"], "State": {"Running": True}}), \
                patch.object(self.ctl, "count", side_effect=m.RolloutError("ss failed")), patch.object(m, "run") as run:
            with self.assertRaises(m.RolloutError):
                self.ctl.reap()
        run.assert_not_called()

    def test_reap_stops_only_drained_unique_candidate(self):
        self.ctl.state["retired"] = [GREEN]
        with patch.object(m, "inspect", return_value={"Id": GREEN["id"], "State": {"Running": True}}), \
                patch.object(self.ctl, "count", return_value=0), patch.object(m.time, "sleep"), \
                patch.object(m, "run") as run:
            self.ctl.reap()
        self.assertEqual(run.call_args_list[1].args[0], ["docker", "stop", "--time", "60", GREEN["name"]])
        self.assertEqual(self.ctl.state["retired"], [])

    def test_migration_changes_rejected_before_start(self):
        with patch.object(m, "github", return_value={"object": {"sha": SHA}}), \
                patch.object(self.ctl, "recover"), patch.object(m, "migration_tree", side_effect=["old", "new"]), \
                patch.object(m, "run") as run:
            with self.assertRaisesRegex(m.RolloutError, "migrations changed"):
                self.ctl.deploy(SHA, m.IMAGE + SHA)
        run.assert_not_called()

    def test_live_previous_release_blocks_more_candidates(self):
        self.ctl.state["retired"] = [GREEN]
        with patch.object(m, "github", return_value={"object": {"sha": SHA}}), \
                patch.object(self.ctl, "recover"), patch.object(m, "run") as run:
            with self.assertRaisesRegex(m.RolloutError, "streams still active"):
                self.ctl.deploy(SHA, m.IMAGE + SHA)
        run.assert_not_called()


    def simulate_deploy(self, failure=None):
        folder = Path(self.temp.name) / "backup"
        folder.mkdir()
        (Path(self.temp.name) / "compose.production.json").write_text(json.dumps(BASE))
        self.ctl.check_node = lambda n, healthy=True: {"Config": {"Image": n["image"]}}
        self.ctl.backup = lambda *args: folder
        self.ctl.ips = lambda: GREEN["ips"]
        self.ctl.recover = lambda: None
        self.ctl.wait_ready = lambda *args: GREEN
        routes = []
        def route(n):
            routes.append(n)
            if n == GREEN and failure == "cutover":
                raise m.RolloutError("injected cutover failure")
        self.ctl.route = route
        if failure == "readiness":
            def unready(*args):
                raise m.RolloutError("injected readiness failure")
            self.ctl.wait_ready = unready
        commands = []
        def command(args, **kwargs):
            commands.append(args)
            if args[0] == "curl" and failure == "verification":
                raise m.RolloutError("injected verification failure")
            return subprocess.CompletedProcess(args, 0, "", "")
        meta = [{"Config": {"Labels": {
            "org.opencontainers.image.revision": SHA,
            "org.opencontainers.image.version": "0.2.30",
            "org.sub2api.rollout.candidate": "1"}}}]
        with patch.object(m, "github", return_value={"object": {"sha": SHA}}), \
                patch.object(m, "migration_tree", return_value="same-schema"), \
                patch.object(m, "json_command", return_value=meta), \
                patch.object(m, "inspect", return_value={}), patch.object(m, "node", return_value=GREEN), \
                patch.object(m, "run", side_effect=command), patch.object(m.time, "sleep"):
            if failure:
                with self.assertRaisesRegex(m.RolloutError, "injected"):
                    self.ctl.deploy(SHA, m.IMAGE + SHA)
            else:
                self.ctl.deploy(SHA, m.IMAGE + SHA)
        self.assertFalse(any(a[:2] in (["docker", "stop"], ["docker", "rm"]) for a in commands))
        return routes

    def test_full_deploy_commits_healthy_candidate(self):
        self.assertEqual(self.simulate_deploy(), [GREEN])
        self.assertEqual(self.ctl.state["active"], GREEN)
        self.assertEqual(self.ctl.state["phase"], "stable")
        self.assertEqual((Path(self.temp.name) / "deployed-commit.txt").read_text(), SHA + "\n")

    def test_readiness_failure_never_switches_traffic(self):
        self.assertEqual(self.simulate_deploy("readiness"), [ANCHOR])
        self.assertEqual(self.ctl.state["active"], ANCHOR)
        self.assertIn(GREEN, self.ctl.state["retired"])
        self.assertTrue((Path(self.temp.name) / "backup/failed-startup.log").exists())

    def test_cutover_failure_restores_previous_path(self):
        self.assertEqual(self.simulate_deploy("cutover"), [GREEN, ANCHOR])
        self.assertEqual(self.ctl.state["active"], ANCHOR)

    def test_post_cutover_failure_keeps_streams_and_rolls_back(self):
        self.assertEqual(self.simulate_deploy("verification"), [GREEN, ANCHOR])
        self.assertEqual(self.ctl.state["active"], ANCHOR)
        self.assertIn(GREEN, self.ctl.state["retired"])


if __name__ == "__main__":
    unittest.main()
