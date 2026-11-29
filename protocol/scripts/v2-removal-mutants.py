#!/usr/bin/env python3
"""Require semantic failures when retired relay/carrier surfaces are reopened."""

import json
import os
from pathlib import Path
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
RELAY = "./protocol/pkg/agentpacketrelay"
DAEMON = "./messenger/pkg/daemon"
CONTROLS = [
    (
        "retired-route-alias",
        "protocol/pkg/agentpacketrelay/v2_http.go",
        "func (s *V2Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {",
        'func (s *V2Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {\n r.URL.Path = strings.Replace(r.URL.Path, "/v1/", "/v2/", 1)',
        RELAY,
        "TestA13EveryRetiredRelayEndpointIsNotFound",
    ),
    (
        "implicit-carrier",
        "messenger/pkg/daemon/config.go",
        "r.Carrier != CarrierBuiltin || r.Builtin == nil",
        "r.Builtin == nil",
        DAEMON,
        "TestExternalCarrierConfigurationIsRefused",
    ),
    (
        "retired-socket-fields",
        "messenger/pkg/daemon/config.go",
        "decoder.DisallowUnknownFields()",
        "// decoder.DisallowUnknownFields()",
        DAEMON,
        "TestExternalCarrierConfigurationIsRefused",
    ),
    (
        "pre-journal-refusal-frame",
        "messenger/pkg/daemon/relay.go",
        "if sent == nil {",
        "if false && sent == nil {",
        DAEMON,
        "TestBuiltinPreJournalRefusalRetainsItsTypedOutcome",
    ),
    (
        "source-inventory-bypass",
        "protocol/pkg/agentpacketrelay/v2_source_guard_test.go",
        "func v2OnlySource(path string, raw []byte) bool {",
        "func v2OnlySource(path string, raw []byte) bool {\n return true\n}\nfunc ignoredV2OnlySource(path string, raw []byte) bool {",
        RELAY,
        "TestV2OnlyGuardRejectsRetiredDeclarationsAndAliases",
    ),
]


def run(args):
    result = subprocess.run(
        ["go", "test", "-count=1", *args],
        cwd=ROOT,
        env={**os.environ, "GOWORK": "off"},
        capture_output=True,
        text=True,
        timeout=180,
    )
    return result.returncode, result.stdout + result.stderr


def main():
    for name, filename, old, new, package, test in CONTROLS:
        code, output = run(["-run", "^" + test + "$", package])
        if code:
            raise RuntimeError("baseline failed: " + name + "\n" + output)
        source = ROOT / filename
        raw = source.read_text()
        if raw.count(old) != 1:
            raise RuntimeError("nonunique anchor: " + name)
        with tempfile.TemporaryDirectory(prefix="v2-removal-") as tmp:
            replacement = Path(tmp) / source.name
            replacement.write_text(raw.replace(old, new))
            overlay = Path(tmp) / "overlay.json"
            overlay.write_text(json.dumps({"Replace": {str(source): str(replacement)}}))
            code, output = run([
                "-vet=off", "-overlay", str(overlay), "-run", "^" + test + "$", package
            ])
        if not code or "--- FAIL: " + test not in output or "[build failed]" in output:
            raise RuntimeError("mutant was not caught: " + name + "\n" + output)
        print("RED " + name + ": " + test, flush=True)
    print(f"V2_REMOVAL_MUTANTS_OK: {len(CONTROLS)} controls")


if __name__ == "__main__":
    main()
