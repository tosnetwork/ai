import base64
import contextlib
import io
import json
import os
import subprocess
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import prepare as p
from scenarios import (
    CHECKS,
    LIVE,
    MR1,
    MR2,
    OFFLINE_SCOPE,
    OUT_OF_SCOPE,
    REGRESSIONS,
    SCENARIO_REGRESSIONS,
    SCENARIOS,
)


class PreparationTests(unittest.TestCase):
    def test_acceptance_inventory_complete_without_claiming_live(self):
        wanted = {f"A{i}" for i in [3, 4, 5, 6, 7, 8, 9, 13, 14, 15, 16, 17, 18, 19]}
        self.assertEqual(set(CHECKS), wanted)
        self.assertEqual(set(LIVE), wanted)
        self.assertEqual(set().union(*(set(x) for x in SCENARIOS.values())), wanted)
        self.assertGreater(
            len({t for tests in CHECKS.values() for _, t, _ in tests}), 20
        )
        self.assertEqual(set(OUT_OF_SCOPE), {"A10", "A11", "A12"})
        self.assertFalse(set(OUT_OF_SCOPE) & wanted)
        for item in ["A17", "A19"]:
            self.assertTrue(CHECKS[item])
            self.assertTrue(OFFLINE_SCOPE[item]["missing"])

    def test_only_numeric_loopback_endpoints(self):
        for url in ["http://127.0.0.1:8011", "https://[::1]:18841"]:
            self.assertEqual(p.local_url(url), url)
        for url in [
            "https://example.invalid:443",
            "http://0.0.0.0:80",
            "http://127.0.0.1",
            "http://user:secret@127.0.0.1:80",
            "http://127.0.0.1:80/?credential=x",
            "file:///tmp/x",
        ]:
            with self.subTest(url=url), self.assertRaises(ValueError):
                p.local_url(url)

    def test_all_topology_urls_are_validated_including_relays(self):
        with patch.object(p, "local_url", wraps=p.local_url) as checked:
            topology = p.local_topology()
        urls = (
            set(topology["rpc"])
            | {r["url"] for r in topology["relays"]}
            | {r["url"] for r in topology["profile_relays"]}
            | {f[k] for f in topology["rpc_forwarders"] for k in ["listen", "upstream"]}
        )
        self.assertEqual(urls, {c.args[0] for c in checked.call_args_list})
        self.assertEqual(len(urls), 16)

    def test_each_test_relay_reads_only_through_its_own_forwarders(self):
        forwarders = p.local_topology()["rpc_forwarders"]
        by_relay = {}
        for f in forwarders:
            by_relay.setdefault(f["relay"], set()).add(f["listen"])
        self.assertEqual(sorted(by_relay), [1, 2])
        self.assertTrue(all(len(v) == 3 for v in by_relay.values()))
        self.assertFalse(by_relay[1] & by_relay[2])
        upstreams = [f["upstream"] for f in forwarders]
        self.assertEqual(len(upstreams), len(set(upstreams)))

    def test_partial_proxies_are_not_room_regressions(self):
        self.assertNotIn("A10", CHECKS)
        self.assertNotIn("A10", OFFLINE_SCOPE)
        self.assertEqual(SCENARIO_REGRESSIONS, {"mr2": ["room_mr2"]})
        self.assertEqual(
            REGRESSIONS["room_mr2"][0][1], "TestRoomTestFourDaemonsWalkTheGate"
        )
        for item in ["A13", "A15"]:
            with self.subTest(item=item):
                self.assertEqual(OFFLINE_SCOPE[item]["classification"], "partial_proxy")
                self.assertTrue(OFFLINE_SCOPE[item]["missing"])

    def test_each_live_milestone_has_an_assertion_and_named_evidence(self):
        ids = []
        for prefix, steps in [("mr1", MR1), ("mr2", MR2)]:
            for index, step in enumerate(steps, 1):
                with self.subTest(step=step.get("id")):
                    self.assertEqual(
                        set(step), {"id", "action", "assertion", "evidence"}
                    )
                    self.assertEqual(step["id"], f"{prefix}-{index:02}")
                    self.assertGreater(len(step["assertion"]), 30)
                    self.assertTrue(step["action"])
                    self.assertTrue(step["evidence"])
                    self.assertTrue(
                        all(
                            Path(name).name == name and name.endswith(".json")
                            for name in step["evidence"]
                        )
                    )
                    ids.append(step["id"])
        self.assertEqual(len(ids), len(set(ids)))

    def test_missing_skipped_failed_and_duplicate_drills_refused(self):
        rows = [
            {"Action": "run", "Test": "TestExample"},
            {"Action": "pass", "Test": "TestExample"},
        ]
        self.assertEqual(
            p.checked_events("\n".join(map(json.dumps, rows)), {"TestExample"}), 1
        )
        for bad in [
            [],
            [{"Action": "skip", "Test": "TestExample"}],
            rows + [{"Action": "skip", "Test": "TestExample/child"}],
            rows + [{"Action": "fail"}],
            rows + [rows[-1]],
        ]:
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                p.checked_events("\n".join(map(json.dumps, bad)), {"TestExample"})

    def test_no_live_option_is_exposed(self):
        base = [
            "--dry-run",
            "--scenario",
            "mr1",
            "--tos-root",
            "/unused",
            "--output",
            "/unused",
        ]
        with contextlib.redirect_stderr(io.StringIO()):
            for option in ["--execute", "--live", "--reset", "--ssh"]:
                with self.subTest(option=option), self.assertRaises(SystemExit):
                    p.parser().parse_args(base + [option])
            with self.assertRaises(SystemExit):
                p.parser().parse_args(base[1:])

    def test_generated_state_is_private_create_only_and_outside_repo(self):
        with tempfile.TemporaryDirectory() as tmp:
            out = p.private_directory(Path(tmp) / "run")
            self.assertEqual(out.stat().st_mode & 0o777, 0o700)
            p.durable_json(out / "result.json", {"live_status": "not_run"})
            before = (out / "result.json").read_bytes()
            self.assertEqual((out / "result.json").stat().st_mode & 0o777, 0o600)
            with self.assertRaises(FileExistsError):
                p.durable_json(out / "result.json", {"live_status": "passed"})
            self.assertEqual((out / "result.json").read_bytes(), before)
            with self.assertRaises(FileExistsError):
                p.private_directory(out)
        with self.assertRaises(ValueError):
            p.private_directory(p.REPO / "generated-evidence")

    def test_existing_local_network_only_and_metadata_is_not_chain_evidence(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            net = root / "network.json"
            global_file = root / "global.json"
            net.write_text(json.dumps({"global_id": 3, "validators": 4}))
            zero = {
                "seqno": 0,
                "workchain": -1,
                "root_hash": base64.b64encode(bytes(32)).decode(),
                "file_hash": base64.b64encode(bytes([1]) * 32).decode(),
            }
            global_file.write_text(json.dumps({"validator": {"zero_state": zero}}))
            with patch.object(
                subprocess,
                "run",
                return_value=subprocess.CompletedProcess([], 0, "a" * 40, ""),
            ):
                got = p.target(root, root, net, global_file)
                self.assertFalse(got["chain_identity_verified"])
                self.assertTrue(got["metadata_only"])
                for data in [
                    {"global_id": 2, "validators": 4},
                    {"global_id": 3, "validators": 3},
                ]:
                    net.write_text(json.dumps(data))
                    with self.assertRaises(ValueError):
                        p.target(root, root, net, global_file)
                net.write_text(json.dumps({"global_id": 3, "validators": 4}))
                zero["seqno"] = 1
                global_file.write_text(json.dumps({"validator": {"zero_state": zero}}))
                with self.assertRaises(ValueError):
                    p.target(root, root, net, global_file)

    def test_commands_force_module_mode_and_never_use_a_shell(self):
        with (
            patch.dict(os.environ, {"GOWORK": "/unrelated/workspace"}),
            patch.object(subprocess, "run") as r,
        ):
            p.run(["go", "test", "./messenger/e2e/v2probe"])
            self.assertEqual(r.call_args.kwargs["env"]["GOWORK"], "off")
            self.assertNotIn("shell", r.call_args.kwargs)

    def test_clean_source_is_required(self):
        with (
            patch.object(p, "git", return_value="dirty"),
            self.assertRaises(ValueError),
        ):
            p.clean_source()
        with patch.object(p, "git", side_effect=["", "committed-head"]):
            self.assertEqual(p.clean_source(), "committed-head")

    def test_preparation_never_claims_live_acceptance(self):
        catalog = {
            "request_schema": "test-schema",
            "registry_code_hash": "sdk-pin",
            "mcp_tools": ["resolve", "send"],
            "owner_operations": ["rooms.create"],
        }
        network = {
            "network_id": "tos:global-id:3",
            "zero_state": {"root_hash": "0" * 64, "file_hash": "1" * 64},
            "chain_identity_verified": False,
        }

        def fake_run(argv, *_, **__):
            if argv[:2] == ["go", "build"]:
                Path(argv[3]).write_bytes(b"test binary")
            output = (
                json.dumps(catalog)
                if len(argv) == 1 and Path(argv[0]).name == "probe"
                else "-config -socket -runtime-socket"
            )
            if argv[1:2] == ["transport-keygen"]:
                return subprocess.CompletedProcess(argv, 1, "", "no keygen here")
            return subprocess.CompletedProcess(argv, 0, output, "")

        with (
            tempfile.TemporaryDirectory() as tmp,
            patch.object(p, "clean_source", return_value="test-commit"),
            patch.object(p, "run", side_effect=fake_run),
            patch.object(p, "target", return_value=network),
            patch.object(p, "drills", return_value=1),
            patch.object(p, "RECORDS", []),
            patch.object(p, "local_url", wraps=p.local_url) as checked_urls,
            patch.dict(os.environ, {"TOS_OPENMLS_DRIVER": str(Path(tmp) / "driver")}),
        ):
            driver = Path(tmp) / "driver"
            driver.write_bytes(b"offline test driver")
            driver.chmod(0o700)
            args = SimpleNamespace(
                output=Path(tmp) / "run",
                tos_root=Path(tmp),
                net_root=Path(tmp),
                network_file=Path(tmp),
                global_config=Path(tmp),
                scenario="mr2",
            )
            result = p.preparation(args)
            self.assertEqual(result["live_status"], "not_run")
            self.assertFalse(result["qualifies_as_public_acceptance"])
            self.assertFalse(result["target"]["chain_identity_verified"])
            self.assertTrue(
                all(
                    v["live_status"] == "not_run" for v in result["acceptance"].values()
                )
            )
            self.assertEqual(
                json.loads((args.output / "preparation.json").read_text()), result
            )
            self.assertNotIn("A10", result["acceptance"])
            self.assertIn("room_mr2", result["regressions"])
            self.assertTrue(
                result["gates"]["provisioning_tooling"].startswith("pending")
            )
            self.assertFalse(result["provisioning_interface"]["transport_keygen"])
            for item in ["A13", "A15"]:
                self.assertEqual(
                    result["acceptance"][item]["offline_scope"]["classification"],
                    "partial_proxy",
                )
            validated = {c.args[0] for c in checked_urls.call_args_list}
            self.assertEqual(len(result["relay_config_templates"]), 2)
            for config in result["relay_config_templates"]:
                self.assertIn(config["url"], validated)
                self.assertTrue(set(config["endpoints"]) <= validated)
                self.assertNotIn("${port}", config["url"])
            self.assertNotEqual(
                set(result["relay_config_templates"][0]["endpoints"]),
                set(result["relay_config_templates"][1]["endpoints"]),
            )

    def test_templates_do_not_smuggle_owner_authority_into_mcp(self):
        c = {
            "request_schema": "actual-schema",
            "mcp_tools": ["resolve", "send"],
            "owner_operations": ["rooms.create", "rooms.add"],
        }
        programs = p.programs(c)
        self.assertEqual(
            programs["first_contact"][0]["arguments"], {"recipient": "${agent_b}"}
        )
        self.assertEqual(
            programs["first_contact"][-1]["request"]["schema"], "actual-schema"
        )
        self.assertEqual({x["channel"] for x in programs["rooms"]}, {"owner"})
        self.assertIn("sign offline", programs["first_contact"][3]["note"])


class ProvisioningTests(unittest.TestCase):
    def fake(self, keygen_rc, keygen_err, help_text, touch=False):
        def run(argv, *_, cwd=None, **__):
            if argv[1] == "transport-keygen":
                if touch:
                    (Path(cwd) / "relative-probe").write_bytes(b"x")
                return subprocess.CompletedProcess(argv, keygen_rc, "", keygen_err)
            return subprocess.CompletedProcess(argv, 0, "", help_text)

        return run

    HELP = " ".join(
        f"-{f}"
        for f in [
            "transport-public-key",
            "delegation-out",
            "authorization-epoch",
            "purposes",
            "lifetime-seconds",
            "journal",
        ]
    )
    REFUSAL = (
        "transport output requires an absolute clean path on a private-storage host"
    )

    def probe(self, run):
        with tempfile.TemporaryDirectory() as tmp, patch.object(p, "run", run):
            return p.provisioning_interface(Path("/unused"), Path(tmp))

    def test_interface_present_only_with_keygen_refusal_and_all_flags(self):
        got = self.probe(self.fake(1, self.REFUSAL, self.HELP))
        self.assertTrue(got["transport_keygen"])
        self.assertEqual(got["status"], "present in the evidence checkout")
        for run in [
            self.fake(1, "unknown", self.HELP),
            self.fake(0, self.REFUSAL, self.HELP),
            self.fake(1, self.REFUSAL, self.HELP.replace("-delegation-out", "")),
            self.fake(1, self.REFUSAL, self.HELP, touch=True),
        ]:
            with self.subTest():
                self.assertTrue(self.probe(run)["status"].startswith("pending"))

    def test_plan_follows_custody_keygen_and_never_carries_secrets(self):
        plan = p.provisioning_plan()
        self.assertEqual(plan["lifetime_seconds"], 2592000)
        text = json.dumps(plan)
        for forbidden in [
            "--key-name",
            "--vault-helper",
            "VAULT_URL",
            "RELAY_TOKEN",
            "sudo -E",
        ]:
            self.assertNotIn(forbidden, text)
        slots = 0
        for agent in plan["agents"].values():
            ops = agent["operations"]
            self.assertEqual(len(ops) % 3, 0)
            for keygen, delegate, install in zip(ops[0::3], ops[1::3], ops[2::3]):
                self.assertEqual(keygen["argv"][1], "transport-keygen")
                self.assertTrue(keygen["as"].startswith("custody account"))
                self.assertIn("--transport-public-key", delegate["argv"])
                self.assertIn("--delegation-out", delegate["argv"])
                i = delegate["argv"].index("--purposes")
                self.assertEqual(delegate["argv"][i + 1], "relay,hints")
                self.assertTrue(delegate["as"].startswith("controller operator"))
                self.assertTrue(install["as"].startswith("custody account"))
                seed = keygen["argv"][-1]
                self.assertNotIn(seed, delegate["argv"])
            slots += len(ops) // 3
        self.assertEqual(len(plan["agents"]["host_b"]["operations"]) // 3, 5)
        self.assertEqual(slots, 7)


if __name__ == "__main__":
    unittest.main()
