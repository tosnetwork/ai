#!/usr/bin/env python3
"""Red controls for the admission checks of execution/internal/resourceguard.

Each mutant weakens one check: a sampler error no longer counts as a failed
sample, or a threshold admits one sample late. A mutant is applied through
`go test -overlay`, so the working tree is never modified and runs cannot
leave a mutated file behind.

A mutant is caught only when its named test reports `--- FAIL: <test>`.
A mutant whose text does not occur exactly once, or that does not build, is
a script error, not a catch. The unmutated package must pass first.

Usage (from the repository root):

    python3 -I execution/scripts/resourceguard-mutants.py [--only NAME]
"""

import argparse
import json
import os
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
PACKAGE = "./execution/internal/resourceguard"
SOURCE = ROOT / "execution/internal/resourceguard"

# (name, file in the package, original text, mutated text, test that must fail).
MUTANTS = [
    # A sampler that times out returns a report that passes evaluation with
    # ctx.Err(), so only the sampler error makes the sample a failure.
    ("sampler-error-ignored", "guard.go",
     "good := sampleErr == nil && evaluationErr == nil",
     "good := evaluationErr == nil",
     "TestGuardSamplerTimeoutCountsAsFailure"),
    ("failure-threshold-late", "guard.go",
     "if g.failures >= g.config.FailureThreshold {",
     "if g.failures > g.config.FailureThreshold {",
     "TestGuardFailureAndRecoveryThresholds"),
    ("recovery-threshold-late", "guard.go",
     "if g.recoveries >= g.config.RecoveryThreshold {",
     "if g.recoveries > g.config.RecoveryThreshold {",
     "TestGuardFailureAndRecoveryThresholds"),
]


def go_env():
    env = dict(os.environ)
    env.setdefault("GOWORK", "off")
    return env


def run(arguments, env):
    return subprocess.run(arguments, cwd=ROOT, env=env, capture_output=True, text=True, check=False)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--only", action="append", default=[], help="run only the named mutants")
    options = parser.parse_args()
    env = go_env()
    names = [mutant[0] for mutant in MUTANTS]
    if len(names) != len(set(names)):
        print("script error: duplicate mutant names", file=sys.stderr)
        return 2
    unknown = set(options.only) - set(names)
    if unknown:
        print(f"script error: unknown mutants {sorted(unknown)}", file=sys.stderr)
        return 2
    selected = [m for m in MUTANTS if not options.only or m[0] in options.only]

    baseline = run(["go", "test", "-count=1", PACKAGE], env)
    if baseline.returncode != 0:
        print("script error: the unmutated package does not pass\n" + baseline.stdout + baseline.stderr,
              file=sys.stderr)
        return 2
    tests = set(run(["go", "test", "-list", ".", PACKAGE], env).stdout.split())
    survivors, errors = [], []
    with tempfile.TemporaryDirectory(prefix="resourceguard-mutants-") as scratch:
        for name, file_name, original, mutated, test in selected:
            if test not in tests:
                errors.append(f"{name}: no test named {test} in {PACKAGE}")
                continue
            source = SOURCE / file_name
            text = source.read_text()
            if text.count(original) != 1:
                errors.append(f"{name}: the original text occurs {text.count(original)} times in {file_name}")
                continue
            target = Path(scratch) / f"{name}-{file_name}"
            target.write_text(text.replace(original, mutated))
            overlay = Path(scratch) / f"{name}.json"
            overlay.write_text(json.dumps({"Replace": {str(source): str(target)}}))
            build = run(["go", "test", "-c", "-o", os.devnull, f"-overlay={overlay}", PACKAGE], env)
            if build.returncode != 0:
                errors.append(f"{name}: the mutant does not build:\n{build.stdout}{build.stderr}")
                continue
            result = run(["go", "test", "-count=1", f"-overlay={overlay}", "-run", f"^{test}$", PACKAGE], env)
            caught = result.returncode != 0 and f"--- FAIL: {test} " in result.stdout
            print(f"{'caught' if caught else 'SURVIVED'}  {name}  ({test})", flush=True)
            if not caught:
                survivors.append(name)
    for error in errors:
        print(f"script error: {error}", file=sys.stderr)
    if errors:
        return 2
    if survivors:
        print(f"{len(survivors)} of {len(selected)} mutants survived: {', '.join(survivors)}", file=sys.stderr)
        return 1
    print(f"resourceguard mutants: all {len(selected)} caught")
    return 0


if __name__ == "__main__":
    sys.exit(main())
