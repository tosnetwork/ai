#!/usr/bin/env python3
"""Assertion-only red controls for preparation safeguards; never run concurrently.

Only this preparation's source is temporarily changed. Files are restored in a
finally block. Live commands, services and the existing network are untouched.
"""

import argparse
import json
import os
import re
import subprocess
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
PYTHON = ["python3", "-m", "unittest", "discover", "-s", str(HERE), "-p", "test_*.py"]
GO = ["go", "test", "-json", "-count=1", "./messenger/e2e/v2probe"]
DRIVE = ["go", "test", "-json", "-count=1", "./protocol/e2e/messenger-v2/v2drive"]
CONTROLS = [
    (
        "loopback",
        "prepare.py",
        "if not good or not p.port:",
        "if not p.port:",
        1,
        PYTHON,
    ),
    (
        "missing-drill",
        "prepare.py",
        'if "skip" in found or "fail" in found or found.count("pass") != 1:',
        'if "skip" in found or "fail" in found:',
        1,
        PYTHON,
    ),
    (
        "dirty-source",
        "prepare.py",
        'if git("status", "--porcelain"):',
        'if False and git("status", "--porcelain"):',
        1,
        PYTHON,
    ),
    (
        "false-live-claim",
        "prepare.py",
        '"live_status": "not_run"',
        '"live_status": "passed"',
        2,
        PYTHON,
    ),
    (
        "owner-authority",
        "main.go",
        "if !localapi.Permits(localapi.PrincipalRuntime, r.Op) || localapi.Deciding(r.Op) {",
        "if false {",
        1,
        GO,
    ),
    (
        "registry-pin",
        "main.go",
        "nativecore.RegistryV2CodeHash,",
        'nativecore.RegistryV2CodeHash + "bad",',
        1,
        GO,
    ),
    (
        "relay-validation",
        "prepare.py",
        '"url": local_url(f"https://127.0.0.1:{18840 + i}"),',
        '"url": f"https://127.0.0.1:{18840 + i}",',
        1,
        PYTHON,
    ),
    (
        "a10-stays-out-of-scope",
        "scenarios.py",
        '"first-contact": ["A9", "A15"],',
        '"first-contact": ["A9", "A10", "A15"],',
        1,
        PYTHON,
    ),
    (
        "retired-acceptance",
        "scenarios.py",
        "CHECKS = {",
        'CHECKS = {"A10": [],',
        1,
        PYTHON,
    ),
    (
        "relay-forwarder-isolation",
        "prepare.py",
        '"endpoints": [f["listen"] for f in forwarders if f["relay"] == i],',
        '"endpoints": [f["listen"] for f in forwarders],',
        1,
        PYTHON,
    ),
    (
        "keygen-probe-side-effect",
        "prepare.py",
        "and not any(probe.iterdir())",
        "and True",
        1,
        PYTHON,
    ),
    (
        "custody-supplied-public-key",
        "prepare.py",
        '"--transport-public-key",',
        '"--key-name",',
        1,
        PYTHON,
    ),
    (
        "substitute-never-accepted",
        "matrix.py",
        '"substitute_meets_criterion": False,',
        '"substitute_meets_criterion": True,',
        1,
        PYTHON,
    ),
    (
        "flood-distinct-sources",
        "v2drive/main.go",
        "return netip.AddrFrom4([4]byte{127, 0, 1, byte(1 + i)})",
        "return netip.AddrFrom4([4]byte{127, 0, 1, 1})",
        1,
        DRIVE,
    ),
    (
        "publish-chosen-issued-at",
        "v2drive/publish.go",
        "return uint64(now.Unix() + offset), nil",
        "return uint64(now.Unix()), nil",
        1,
        DRIVE,
    ),
    (
        "floor-already-passed",
        "v2drive/probe.go",
        "if uint64(now.Unix()) > cfg.floor {",
        "if false {",
        1,
        DRIVE,
    ),
    (
        "probe-private-files",
        "v2drive/probe.go",
        "info.Mode().Perm()&0o077 != 0",
        "false",
        1,
        DRIVE,
    ),
    (
        "partial-proxies",
        "scenarios.py",
        '"classification": "partial_proxy"',
        '"classification": "offline_drill"',
        2,
        PYTHON,
    ),
    (
        "live-step-assertions",
        "scenarios.py",
        '"assertion":',
        '"missing_assertion":',
        18,
        PYTHON,
    ),
]


def command(argv, out):
    r = subprocess.run(
        argv,
        cwd=ROOT,
        env={**os.environ, "GOWORK": "off"},
        capture_output=True,
        text=True,
        check=False,
        timeout=180,
    )
    out.write_text(r.stdout + r.stderr)
    return r


def assertion_failure(r, go):
    if r.returncode != 1:
        return False
    if go:
        rows = [json.loads(s) for s in r.stdout.splitlines() if s.startswith("{")]
        return any(x.get("Action") == "fail" and x.get("Test") for x in rows)
    match = re.search(r"FAILED \(failures=([1-9][0-9]*)\)", r.stderr)
    return match is not None and "ERROR:" not in r.stderr


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--output", type=Path, required=True)
    args = p.parse_args()
    output = args.output.resolve()
    if output.is_relative_to(ROOT):
        raise ValueError("control logs must stay outside the repository")
    output.mkdir(mode=0o700, parents=True, exist_ok=False)
    for i, argv in enumerate([PYTHON, GO, DRIVE]):
        if command(argv, output / f"baseline-{i}.log").returncode:
            raise ValueError("unmutated baseline is not green")
    for label, name, old, new, count, argv in CONTROLS:
        path = (
            HERE / name
            if name.endswith(".py") or name.startswith("v2drive/")
            else ROOT / "messenger/e2e/v2probe" / name
        )
        original = path.read_bytes()
        text = original.decode()
        if text.count(old) != count:
            raise ValueError(f"control pattern changed: {label}")
        try:
            path.write_text(text.replace(old, new))
            if name.endswith(".py"):
                compile(path.read_text(), str(path), "exec")
            r = command(argv, output / f"{label}.log")
            if not assertion_failure(r, argv in (GO, DRIVE)):
                raise ValueError(f"invalid or surviving control: {label}")
            print(f"{label}: assertion red", flush=True)
        finally:
            path.write_bytes(original)
    for i, argv in enumerate([PYTHON, GO, DRIVE]):
        if command(argv, output / f"restored-{i}.log").returncode:
            raise ValueError("restored baseline is not green")
    print(f"{len(CONTROLS)}/{len(CONTROLS)} assertion red; restored baselines green")


if __name__ == "__main__":
    main()
