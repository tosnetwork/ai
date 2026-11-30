#!/usr/bin/env python3
"""Prepare V2 local evidence without provisioning or submitting anything.

This command deliberately exposes no live-execution option. Dry-run invokes
bounded production-interface drills and emits the attended live checklist; it
cannot reset a chain, mutate a service, issue a delegation or start a relay.
"""

import argparse
import base64
import hashlib
import ipaddress
import json
import os
import subprocess
import tempfile
from pathlib import Path
from urllib.parse import urlsplit

from scenarios import (
    CHECKS,
    LIVE,
    MR1,
    MR2,
    OFFLINE_SCOPE,
    RECORDS,
    REGRESSIONS,
    SCENARIO_REGRESSIONS,
    SCENARIOS,
)

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[2]
DEPENDENCIES = json.loads((HERE / "dependencies.json").read_text())

BINARIES = {
    "relay": "./protocol/cmd/tos-service-packet-relay-v2",
    "daemon": "./messenger/cmd/tos-messengerd",
    "owner": "./messenger/cmd/tos-messenger-owner",
    "mcp": "./messenger/cmd/tos-messenger-mcp",
    "probe": "./messenger/e2e/v2probe",
    "wallet": "./protocol/cmd/tos-service-wallet",
    "driver": "./protocol/e2e/messenger-v2/v2drive",
}
# Delegation lifetime for local test networks (30 days, owner decision 44).
TRANSPORT_LIFETIME_SECONDS = 2592000


def run(argv, timeout=600, stdin=None, cwd=REPO):
    return subprocess.run(
        argv,
        cwd=cwd,
        env={**os.environ, "GOWORK": "off"},
        input=stdin,
        capture_output=True,
        text=True,
        timeout=timeout,
        check=False,
    )


def git(*args):
    r = run(["git", *args], 30)
    if r.returncode:
        raise ValueError("Git source prerequisite failed")
    return r.stdout.strip()


def local_url(value):
    p = urlsplit(value)
    if (
        p.scheme not in {"http", "https"}
        or p.username
        or p.password
        or p.query
        or p.fragment
    ):
        raise ValueError("local endpoint without URL credentials required")
    try:
        good = ipaddress.ip_address(p.hostname).is_loopback
    except ValueError:
        good = False
    if not good or not p.port:
        raise ValueError("numeric loopback endpoint required")
    return value


def local_topology():
    return {
        "hosts": {
            "a": {"state": "${private_run}/host-a", "port": 18851},
            "b": {"state": "${private_run}/host-b", "port": 18852},
        },
        "relays": [
            {
                "url": local_url(f"https://127.0.0.1:{18840 + i}"),
                "state": f"${{private_run}}/relay-{i}",
            }
            for i in range(1, 3)
        ],
        "rpc": [local_url(f"http://127.0.0.1:{8010 + i}") for i in range(1, 7)],
        # Each test relay reads through its own three cuttable forwarders
        # (rpccut.py), so A3/A4 cut chain access without touching a validator.
        "rpc_forwarders": [
            {
                "relay": i,
                "listen": local_url(f"http://127.0.0.1:{18860 + 3 * (i - 1) + j}"),
                "upstream": local_url(f"http://127.0.0.1:{8010 + 3 * (i - 1) + j}"),
            }
            for i in range(1, 3)
            for j in range(1, 4)
        ],
        # The fresh V2 stack's two systemd relays (3 h production D10 profile).
        # The test relays above take every cut, restart, flood or tamper step.
        "stack_relays": [
            {
                "url": local_url(f"https://127.0.0.1:{port}"),
                "account": account,
                "ttl_seconds": 10800,
            }
            for port, account in ((8098, "ai-relay-8098"), (8099, "ai-relay-8097"))
        ],
        "same_physical_host": True,
        "remote_vps": False,
        "fresh_network": False,
    }


def target(tos_root, net_root, network_file, global_config):
    if not tos_root.is_dir() or not net_root.is_dir():
        raise ValueError("existing local roots required; no bootstrap is available")
    net = json.loads(network_file.read_text())
    if net.get("global_id") != 3:
        raise ValueError("local global id 3 required")
    validators = net.get("validators")
    if not (
        (type(validators) is int and validators == 4)
        or (isinstance(validators, list) and len(validators) == 4)
    ):
        raise ValueError("existing four-validator network required")
    z = json.loads(global_config.read_text())["validator"]["zero_state"]
    if z.get("seqno") != 0 or z.get("workchain") != -1:
        raise ValueError("invalid zero-state locator")
    pins = {}
    for field in ["root_hash", "file_hash"]:
        b = base64.b64decode(z[field], validate=True)
        if len(b) != 32:
            raise ValueError("invalid zero-state hash")
        pins[field] = b.hex()
    # Source metadata is not a chain assertion. Live preflight must independently
    # obtain CP19 and this zero state through a strict-majority finalized reader.
    commit = subprocess.run(
        ["git", "-C", str(tos_root), "rev-parse", "HEAD"],
        capture_output=True,
        text=True,
        check=True,
    ).stdout.strip()
    return {
        "network_id": "tos:global-id:3",
        "global_id": 3,
        "zero_state": pins,
        "tos_commit": commit,
        "metadata_only": True,
        "chain_identity_verified": False,
    }


def checked_events(text, names):
    events = [json.loads(x) for x in text.splitlines() if x.strip()]
    for name in names:
        found = [x["Action"] for x in events if x.get("Test") == name]
        if "skip" in found or "fail" in found or found.count("pass") != 1:
            raise ValueError(f"missing, skipped or failed drill: {name}")
    if any(x.get("Action") in {"fail", "skip"} for x in events):
        raise ValueError("drill package failed")
    return len(names)


def drills(items, directory):
    grouped = {}
    tests = {**CHECKS, **REGRESSIONS}
    for item in items:
        for package, test, tag in tests[item]:
            grouped.setdefault((package, tag), set()).add(test)
    total = 0
    for index, ((package, tag), names) in enumerate(sorted(grouped.items())):
        argv = ["go", "test", "-json", "-count=1", "-timeout=10m"]
        if tag:
            argv += ["-tags", tag]
        argv += [package, "-run", "^(" + "|".join(sorted(names)) + ")$"]
        r = run(argv, 660)
        (directory / f"drill-{index}.log").write_text(r.stdout + r.stderr)
        if r.returncode:
            raise ValueError(f"offline drill failed; inspect drill-{index}.log")
        total += checked_events(r.stdout, names)
    return total


def private_directory(path):
    path = path.resolve()
    if path == REPO or path.is_relative_to(REPO):
        raise ValueError("generated output must stay outside the repository")
    path.mkdir(mode=0o700, parents=True, exist_ok=False)
    os.chmod(path, 0o700)
    return path


def durable_json(path, value):
    raw = (json.dumps(value, indent=2, sort_keys=True) + "\n").encode()
    # Publication is create-only; failed or interrupted runs retain their output.
    with tempfile.NamedTemporaryFile(
        dir=path.parent, prefix=".publish-", delete=False
    ) as f:
        os.chmod(f.name, 0o600)
        f.write(raw)
        f.flush()
        os.fsync(f.fileno())
        temp = Path(f.name)
    os.link(temp, path)
    temp.unlink()
    fd = os.open(path.parent, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def programs(catalog):
    schema = catalog["request_schema"]
    return {
        "first_contact": [
            {
                "host": "a",
                "channel": "mcp",
                "tool": catalog["mcp_tools"][0],
                "arguments": {"recipient": "${agent_b}"},
            },
            {
                "host": "a",
                "channel": "mcp",
                "tool": catalog["mcp_tools"][1],
                "note": "recipient Agent ID only, no contact file; record exact MCP schema from tools/list",
            },
            {
                "host": "b",
                "channel": "owner",
                "argv": [
                    "tos-messenger-owner",
                    "-socket",
                    "${owner_socket_b}",
                    "pending",
                ],
            },
            {
                "host": "b",
                "channel": "owner",
                "sequence": [
                    "prepare-grant ACTION_ID",
                    "sign -key PRIVATE_FILE -decision PREPARED_FILE",
                    "submit -decision SIGNED_FILE",
                ],
                "note": "new owner challenge; sign offline, no transport credential in argv",
            },
            {
                "host": "b",
                "channel": "runtime",
                "request": {
                    "schema": schema,
                    "op": "messages.send-direct",
                    "recipient": "${agent_a}",
                    "media_type": "text/plain; charset=utf-8",
                    "body": "${fresh_plaintext_canary}",
                    "idempotency_key": "${idem_id}",
                    "expires_at_unix": "${expiry}",
                },
            },
        ],
        "rooms": [
            {
                "host": "a",
                "channel": "owner",
                "request": {"schema": schema, "op": op, "room_id": "${room_id}"},
                "note": "member/authority and challenge/signature fields must be bound by owner tooling",
            }
            for op in catalog["owner_operations"]
            if op.startswith("rooms.")
        ],
        "runtime_call": ["v2probe", "-call", "-socket", "${runtime_socket}"],
        "owner_note": "v2probe refuses deciding operations; owner actions use the owner tool separately",
    }


def provisioning_interface(wallet, directory):
    """Probe the wallet's custody-keygen and supplied-key delegation interface.

    The probes are side-effect free: keygen is given a relative path, which it
    refuses before generating or writing anything, from an empty private
    directory that must stay empty; delegate is only asked for its help text.
    """
    probe = directory / "keygen-probe"
    probe.mkdir(mode=0o700)
    keygen = run(
        [str(wallet), "transport-keygen", "-seed-out", "relative-probe"],
        30,
        cwd=probe,
    )
    keygen_ok = (
        keygen.returncode == 1
        and "absolute clean path" in keygen.stderr
        and not any(probe.iterdir())
    )
    delegate = run([str(wallet), "transport-delegate", "-help"], 30)
    help_text = delegate.stdout + delegate.stderr
    flags = {
        flag: f"-{flag}" in help_text
        for flag in [
            "transport-public-key",
            "delegation-out",
            "authorization-epoch",
            "purposes",
            "lifetime-seconds",
            "journal",
        ]
    }
    ready = keygen_ok and all(flags.values())
    return {
        "transport_keygen": keygen_ok,
        "transport_delegate_flags": flags,
        "status": "present in the evidence checkout"
        if ready
        else "pending: transport-keygen and supplied-key delegation (ai #186) are not in the evidence checkout",
    }


def provisioning_plan():
    """Attended per-Agent provisioning steps (owner decision 44); never executed.

    The seed is generated by the custody account that runs the installation;
    only its public key reaches the controller operator, whose vault signs the
    delegation. No seed, vault location or relay token appears in any argv.
    """

    def operation(role, label):
        stamp = "${utc_stamp}"
        seed = f"${{{role}_state}}/transport-v2/seed-{label}-{stamp}.bin"
        delegation = f"${{{role}_state}}/transport-v2/delegation-{label}-{stamp}.bin"
        journal = f"${{operator_root}}/{role}-{label}-{stamp}.issue"
        return [
            {
                "as": f"custody account of {role}",
                "argv": ["${wallet}", "transport-keygen", "--seed-out", seed],
                "stdout": f"${{operator_root}}/{role}-{label}-{stamp}.public.hex",
                "note": "prints only the 64-hex public key; refuses an existing path",
            },
            {
                "as": "controller operator (vault environment stays with the operator)",
                "argv": [
                    "${wallet}",
                    "transport-delegate",
                    "--transport-config",
                    "${operator_transport_config}",
                    "--journal",
                    journal,
                    "--agent",
                    f"${{{role}_agent}}",
                    "--transport-public-key",
                    "${public_hex_from_receipt}",
                    "--purposes",
                    "relay,hints",
                    "--authorization-epoch",
                    "${current_finalized_epoch}",
                    "--lifetime-seconds",
                    str(TRANSPORT_LIFETIME_SECONDS),
                    "--tosctl",
                    "${operator_tosctl}",
                    "--tosctl-sha256",
                    "${operator_tosctl_sha256}",
                    "--tosctl-config",
                    "${operator_tosctl_config}",
                    "--authority-controller",
                    "${controller_name}",
                    "--delegation-out",
                    f"${{operator_root}}/{role}-{label}-{stamp}.delegation",
                ],
                "note": "type the reviewed action hash at the prompt; a rerun reuses the same journal and only reconciles",
            },
            {
                "as": f"custody account of {role}",
                "install": delegation,
                "note": "exclusive create, 0600, fsync; exactly 167 bytes",
            },
        ]

    return {
        "decision": "custody keygen, supplied-public-key delegation (owner decision 44)",
        "lifetime_seconds": TRANSPORT_LIFETIME_SECONDS,
        "purposes": "relay,hints",
        "agents": {
            "host_a": {
                "use": "MCP sender installation without a contact file (A9, M-R1)",
                "registration": "new Registry v2 Agent; read its positive epoch before issuing",
                "operations": operation("host_a", "messenger"),
            },
            "host_b": {
                "use": "ai provider Agent that is first-contacted by Agent ID (A9) and owns five directory delegations (A18)",
                "registration": "new Registry v2 Agent through tos-service-provider init",
                "operations": operation("host_b", "messenger")
                + [
                    step
                    for n in range(1, 5)
                    for step in operation("host_b", f"slot-{n}")
                ],
            },
            "registry": {
                "use": "dedicated Registry v2 Agent for policy cycles and withdrawals (A17, A19)",
                "registration": "new Registry v2 Agent; its policy is changed by the tests, so no service runs on it",
                "operations": operation("registry", "epoch"),
            },
        },
        "refusals": [
            "never issue at epoch zero or at an assumed epoch",
            "never pass a seed, vault URL or relay token on a command line",
            "never use vault-held transport keys for a service installation",
            "never reuse a seed across Agents",
        ],
    }


def clean_source():
    if git("status", "--porcelain"):
        raise ValueError("committed clean evidence source required")
    return git("rev-parse", "HEAD")


def preparation(args):
    head = clean_source()
    directory = private_directory(args.output)
    source = {k: v["commit"] for k, v in DEPENDENCIES.items()}
    for ref in source.values():
        if run(["git", "merge-base", "--is-ancestor", ref, "HEAD"], 30).returncode:
            raise ValueError(
                "required branch head is not merged in the evidence checkout"
            )
    net = target(args.tos_root, args.net_root, args.network_file, args.global_config)
    topology = local_topology()
    forwarders = topology["rpc_forwarders"]
    bin_dir = directory / "bin"
    bin_dir.mkdir(mode=0o700)
    binary_hashes = {}
    for name, package in BINARIES.items():
        r = run(["go", "build", "-o", str(bin_dir / name), package])
        (directory / f"build-{name}.log").write_text(r.stdout + r.stderr)
        if r.returncode:
            raise ValueError(f"cannot build {name}")
        binary_hashes[name] = hashlib.sha256((bin_dir / name).read_bytes()).hexdigest()
    r = run([str(bin_dir / "probe")])
    if r.returncode:
        raise ValueError("production interface catalog failed")
    catalog = json.loads(r.stdout)
    for name, flag in [
        ("relay", "-config"),
        ("daemon", "-config"),
        ("owner", "-socket"),
        ("mcp", "-runtime-socket"),
    ]:
        # The owner command deliberately suppresses flag help; its no-argument
        # usage includes -socket and returns before creating any client.
        argv = [str(bin_dir / name)] + ([] if name == "owner" else ["-help"])
        result = run(argv, 30)
        if flag not in result.stdout + result.stderr:
            raise ValueError(f"{name} command interface changed")
    provisioning = provisioning_interface(bin_dir / "wallet", directory)
    r = run(["go", "test", "./provider/...", "./protocol/pkg/buyeragent", "-run", "^$"])
    (directory / "dependency-compile.log").write_text(r.stdout + r.stderr)
    if r.returncode:
        raise ValueError("provider/buyer dependency compile failed")
    checks = SCENARIOS[args.scenario]
    regressions = SCENARIO_REGRESSIONS.get(args.scenario, [])
    helpers = {}
    if "room_mr2" in regressions:
        driver = Path(os.environ.get("TOS_OPENMLS_DRIVER", ""))
        if not driver.is_file() or not os.access(driver, os.X_OK):
            raise ValueError("room preparation requires an existing TOS_OPENMLS_DRIVER")
        helpers["openmls_sha256"] = hashlib.sha256(driver.read_bytes()).hexdigest()
    passed = drills(checks + regressions, directory)
    record_hashes = {
        name: hashlib.sha256(
            (REPO / "spec/deployments" / name).read_bytes()
        ).hexdigest()
        for name in RECORDS
    }
    gates = {
        "v1_removal_14d": "pending"
        if (REPO / "messenger/pkg/carrierapi").exists()
        or (REPO / "protocol/pkg/agentpacketrelay/server.go").exists()
        else "source_absent_not_live_verified",
        "provider_14b": "compile checked; application-level live receipt not verified",
        "carry_journal_budget": "dependency pinned"
        if "carry_journal_budget" in DEPENDENCIES
        else "pending: final carry-journal byte-budget head must be merged and pinned before live evidence",
        "provisioning_tooling": provisioning["status"],
        "provisioning": "not performed: Registry v2 test Agents with a positive epoch, custody-generated seeds and finalized delegations are attended steps (provisioning_plan)",
        "registry_v2_on_chain": "not checked here: chain.py --read-only-check --account reads each Agent account and its code hash",
        "go": "not given: preparation does not start a relay, node or chain action",
    }
    result = {
        "schema": "tos.messenger.v2.preparation.v1",
        "scenario": args.scenario,
        "ai_commit": head,
        "dependencies": source,
        "target": net,
        "qualifies_as_public_acceptance": False,
        "live_status": "not_run",
        "mode": "offline drills on real V2 packages; not a test-chain evidence run",
        "dry_run_tests_passed": passed,
        "gates": gates,
        "historical_records_sha256": record_hashes,
        "topology": topology,
        "relay_config_templates": [
            {
                "directory": True,
                "listen": f"127.0.0.1:{urlsplit(relay['url']).port}",
                "url": relay["url"],
                "tls_cert": "${run_tls_certificate}",
                "tls_key": "${run_tls_private_key}",
                "state_dir": relay["state"],
                "checkpoint": f"${{private_run}}/relay-{i}-checkpoint",
                "network": {
                    "network_id": net["network_id"],
                    "genesis_root_hash": net["zero_state"]["root_hash"],
                    "genesis_file_hash": net["zero_state"]["file_hash"],
                },
                "endpoints": [f["listen"] for f in forwarders if f["relay"] == i],
                "code_hash": catalog["registry_code_hash"],
                "code_base64": "${verified_registry_v2_code_boc}",
                "global_entries": 10000,
                "global_bytes": 268435456,
                "ttl_seconds": 3600,
            }
            for i, relay in enumerate(topology["relays"], 1)
        ],
        "daemon_requirements": {
            "carrier": "builtin",
            "public_contact": True,
            "independent_lane_state": True,
            "transport_delegation_path": "${private_positive_epoch_delegation}",
            "transport_key_path": "${private_transport_seed}",
            "no_contact_file_for_first_contact": True,
            "no_external_carrier_sockets": True,
        },
        "program_templates": programs(catalog),
        "provisioning_interface": provisioning,
        "provisioning_plan": provisioning_plan(),
        "interface_catalog": catalog,
        "binaries_sha256": binary_hashes,
        "helpers": helpers,
        "acceptance": {
            k: {
                "live_status": "not_run",
                "required_live_assertion": LIVE[k],
                "offline_tests": [x[1] for x in CHECKS[k]],
                "offline_scope": OFFLINE_SCOPE.get(
                    k, {"classification": "offline_drill"}
                ),
            }
            for k in checks
        },
        "regressions": {
            k: {
                "scope": "room/M-R2 regression, not live builtin V2 evidence",
                "offline_tests": [x[1] for x in REGRESSIONS[k]],
            }
            for k in regressions
        },
        "milestone_steps": MR2
        if args.scenario == "mr2"
        else MR1
        if args.scenario == "mr1"
        else [],
        "not_verified": [
            "all live acceptance assertions",
            "two-host application interoperability",
            "production timing, process restart and clock faults",
            "on-chain identity or revocation",
            "OS security separation (two directories are not isolated machines)",
        ],
    }
    if clean_source() != head:
        raise ValueError("source changed during preparation")
    durable_json(directory / "preparation.json", result)
    return result


def parser():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--dry-run", action="store_true", required=True)
    p.add_argument("--scenario", choices=sorted(SCENARIOS), required=True)
    p.add_argument(
        "--tos-root",
        type=Path,
        default=Path(os.environ["TOS_ROOT"]) if "TOS_ROOT" in os.environ else None,
        required="TOS_ROOT" not in os.environ,
    )
    p.add_argument("--net-root", type=Path, default=Path("/data/testnet"))
    p.add_argument("--network-file", type=Path, default=Path("/data/network.json"))
    p.add_argument(
        "--global-config", type=Path, default=Path("/data/configs/global.json")
    )
    p.add_argument("--output", type=Path, required=True)
    return p


def main():
    args = parser().parse_args()
    try:
        result = preparation(args)
    except (
        ValueError,
        OSError,
        KeyError,
        subprocess.SubprocessError,
        json.JSONDecodeError,
    ) as e:
        raise SystemExit(f"preparation refused: {e}") from e
    print(
        json.dumps(
            {
                "scenario": args.scenario,
                "live_status": result["live_status"],
                "dry_run_tests_passed": result["dry_run_tests_passed"],
            }
        )
    )


if __name__ == "__main__":
    main()
