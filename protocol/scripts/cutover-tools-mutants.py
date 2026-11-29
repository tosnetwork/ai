#!/usr/bin/env python3
"""Overlay-only cut-over controls. Build failures never count as catches."""

import argparse
import json
import os
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
MUTANTS = [
    (
        "seed-ancestor-owner",
        "protocol/cmd/tos-service-wallet/transport_material.go",
        "osguard.TrustedExecutableOwner(info) &&",
        "true &&",
        "TestTransportMaterialRefusesForeignOwnedAncestors",
    ),
    (
        "seed-pinned-create",
        "protocol/cmd/tos-service-wallet/transport_material.go",
        "return parent.root.OpenFile(name, flags, mode)",
        "return os.OpenFile(filepath.Join(parent.root.Name(), name), flags, mode)",
        "TestTransportMaterialPinsCreationAndSyncToTheSameDirectory",
    ),
    (
        "seed-pinned-sync",
        "protocol/cmd/tos-service-wallet/transport_material.go",
        "return parent.directory.Sync()",
        "f, err := os.Open(parent.root.Name()); if err != nil { return err }; defer f.Close(); return f.Sync()",
        "TestTransportMaterialPinsCreationAndSyncToTheSameDirectory",
    ),
    (
        "provider-probe-expiry",
        "provider/pkg/servicebridge/preflight_relay.go",
        "if !certificateNotAfter.IsZero() && !p.env.Now().Before(certificateNotAfter) {",
        "if !certificateNotAfter.IsZero() && !p.env.Now().Before(certificateNotAfter) && false {",
        "TestPreflightRechecksTheFirstRelaysCertificateAfterTheSecondProbe",
    ),
    (
        "keygen-help",
        "protocol/cmd/tos-service-wallet/transport_material.go",
        "set.SetOutput(usage)",
        "set.SetOutput(io.Discard)",
        "TestTransportKeygenHelpListsSeedOutputOnlyOnStderr",
    ),
    (
        "action-hash",
        "protocol/cmd/tos-service-wallet/transport.go",
        "if *actionHash != review.ActionHash {",
        "if *actionHash != review.ActionHash && false {",
        "TestTransportPublicActionHashConfirmationDoesNotReadStdin",
    ),
    (
        "provider-token",
        "provider/pkg/servicebridge/setup_init.go",
        "config.Token = existing.Token",
        "// token not retained",
        "TestReinitPreservesEveryConfigurationSection",
    ),
    (
        "provider-sections",
        "provider/pkg/servicebridge/setup_init.go",
        "config.Provider, config.MaxAssemblies = existing.Provider, existing.MaxAssemblies",
        "// sections not retained",
        "TestReinitPreservesEveryConfigurationSection",
    ),
    (
        "buyer-preserve",
        "protocol/pkg/buyerinit/adopt.go",
        "if !reflect.DeepEqual(expected, original) {",
        "if !reflect.DeepEqual(expected, original) && false {",
        "TestExistingBuyerAdoptionRefusesMissingOrChangedAuthority",
    ),
    (
        "buyer-finalized",
        "protocol/cmd/tos-service-buyer/preflight.go",
        "verified, until, err := env.verify(ctx, raw, purpose)",
        "verified, until, err := delegation, env.now().Add(time.Hour), error(nil); _ = purpose",
        "TestBuyerPreflightRefusesEachInvalidTransport",
    ),
    (
        "buyer-seed",
        "protocol/cmd/tos-service-buyer/preflight.go",
        "if !bytes.Equal(key.Public().(ed25519.PublicKey), delegation.TransportKey[:]) {",
        "if !bytes.Equal(key.Public().(ed25519.PublicKey), delegation.TransportKey[:]) && false {",
        "TestBuyerPreflightRefusesEachInvalidTransport",
    ),
    (
        "buyer-two-relays",
        "protocol/cmd/tos-service-buyer/preflight.go",
        "if len(values) < 2 || len(values) > agentpacketseal.MaxRelays {",
        "if len(values) < 1 || len(values) > agentpacketseal.MaxRelays {",
        "TestBuyerPreflightRefusesEachInvalidTransport",
    ),
    (
        "buyer-directory",
        "protocol/cmd/tos-service-buyer/preflight.go",
        "if err != nil || description.URL != url || union[url] && !description.Directory {",
        "if err != nil || description.URL != url || union[url] && !description.Directory && false {",
        "TestBuyerPreflightRefusesEachInvalidTransport",
    ),
    (
        "buyer-freshness",
        "protocol/cmd/tos-service-buyer/preflight.go",
        "!now.Before(freshUntil)",
        "(!now.Before(freshUntil) && false)",
        "TestBuyerPreflightRefusesEachInvalidTransport",
    ),
    (
        "buyer-expiry",
        "protocol/cmd/tos-service-buyer/preflight.go",
        "uint64(now.Unix()) >= delegation.NotAfter",
        "(uint64(now.Unix()) >= delegation.NotAfter && false)",
        "TestBuyerPreflightRefusesEachInvalidTransport",
    ),
    (
        "buyer-ca-expiry",
        "protocol/cmd/tos-service-buyer/preflight.go",
        "if now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) {",
        "if (now.Before(cert.NotBefore) || !now.Before(cert.NotAfter)) && false {",
        "TestBuyerPreflightRefusesExpiredCAAndExpiryDuringReads",
    ),
    (
        "buyer-not-before",
        "protocol/cmd/tos-service-buyer/preflight.go",
        "uint64(now.Unix()) < delegation.NotBefore",
        "(uint64(now.Unix()) < delegation.NotBefore && false)",
        "TestBuyerPreflightRefusesANotYetValidDelegationWithinTheVerifierTolerance",
    ),
    (
        "buyer-description-url",
        "protocol/cmd/tos-service-buyer/preflight.go",
        "description.URL != url",
        "(description.URL != url && false)",
        "TestBuyerPreflightRefusesAMisroutedDescription",
    ),
    (
        "provider-description-url",
        "provider/pkg/servicebridge/preflight_relay.go",
        "case description.URL != relay:",
        "case description.URL != relay && false:",
        "TestPreflightRefusesAMisroutedRelayDescription",
    ),
    (
        "provider-not-before",
        "provider/pkg/servicebridge/preflight_relay.go",
        "if now < delegation.NotBefore {",
        "if now < delegation.NotBefore && false {",
        "TestPreflightRefusesANotYetValidTransport",
    ),
    (
        "seed-exclusive-create",
        "protocol/cmd/tos-service-wallet/transport_material.go",
        "os.O_WRONLY|os.O_CREATE|os.O_EXCL",
        "os.O_WRONLY|os.O_CREATE",
        "TestTransportMaterialExclusiveCreateClosesTheRace",
    ),
    (
        "seed-file-sync",
        "protocol/cmd/tos-service-wallet/transport_material.go",
        "if err = f.Sync(); err != nil {",
        "if err = error(nil); err != nil {",
        "TestTransportMaterialSyncsBeforePrintingAndRefusesSyncFailures",
    ),
    (
        "seed-directory-sync",
        "protocol/cmd/tos-service-wallet/transport_material.go",
        "return ops.syncDirectory(parent)",
        "return nil",
        "TestTransportMaterialSyncsBeforePrintingAndRefusesSyncFailures",
    ),
    (
        "seed-owner-mode",
        "protocol/cmd/tos-service-wallet/transport_material.go",
        "if err = f.Chmod(0o600); err != nil {",
        "if err = error(nil); err != nil {",
        "TestTransportMaterialKeepsExactModeWithRestrictiveCreation",
    ),
    (
        "seed-entropy",
        "protocol/cmd/tos-service-wallet/transport_material.go",
        "rand.Reader, materialIO()",
        "io.MultiReader(bytes.NewReader(make([]byte,ed25519.SeedSize)),rand.Reader), materialIO()",
        "TestTransportKeygenWritesOnlyPrivateSeedAndPublicOutput",
    ),
    (
        "seed-short-entropy",
        "protocol/cmd/tos-service-wallet/transport_material.go",
        "if _, err := io.ReadFull(random, seed); err != nil {",
        "if _, err := io.ReadFull(random, seed); err != nil && false {",
        "TestTransportKeygenRefusesEntropyFailure",
    ),
    (
        "delegate-cli-key-mode",
        "protocol/cmd/tos-service-wallet/transport.go",
        'if specified["key-name"] == specified["transport-public-key"] || specified["key-name"] && *key == "" || specified["transport-public-key"] && *public == "" {',
        'if (specified["key-name"] == specified["transport-public-key"] || specified["key-name"] && *key == "" || specified["transport-public-key"] && *public == "" ) && false {',
        "TestTransportPublicModeAndRawDelegationOutput",
    ),
    (
        "delegate-cli-vault-separation",
        "protocol/cmd/tos-service-wallet/transport.go",
        'if specified["vault-helper"] || specified["vault-helper-sha256"] {',
        'if (specified["vault-helper"] || specified["vault-helper-sha256"]) && false {',
        "TestTransportPublicModeAndRawDelegationOutput",
    ),
    (
        "delegate-export-finalization",
        "protocol/cmd/tos-service-wallet/transport.go",
        'if err != nil {\n\t\treturn err\n\t}\n\tif *delegationOut != "" {',
        'if err != nil && false {\n\t\treturn err\n\t}\n\tif *delegationOut != "" {',
        "TestTransportPublicModeAndRawDelegationOutput",
    ),
    (
        "delegate-core-key-mode",
        "protocol/pkg/nativewallet/transport.go",
        '!(request.TransportPublicKey != "" && request.KeyName == "" || request.TransportPublicKey == "" && validTransportLabel(request.KeyName))',
        "false",
        "TestTransportSuppliedPublicKeyModesRefuseBeforeSigning",
    ),
    (
        "delegate-public-journal",
        "protocol/pkg/nativewallet/transport.go",
        "raw, err := json.Marshal(r)",
        'r.Request.TransportPublicKey = ""; raw, err := json.Marshal(r)',
        "TestTransportSuppliedPublicKeyIsJournalledAndNeverTouchesVault",
    ),
    (
        "delegate-no-vault-read",
        "protocol/pkg/nativewallet/transport.go",
        "if !external {\n\t\tkey, err = w.Keys.EnsureKey",
        "if true {\n\t\tkey, err = w.Keys.EnsureKey",
        "TestTransportSuppliedPublicKeyIgnoresConfiguredVault",
    ),
    (
        "buyer-certificate-age",
        "protocol/cmd/tos-service-buyer/preflight.go",
        "if !now.Before(certificateNotAfter) {",
        "if !now.Before(certificateNotAfter) && false {",
        "TestBuyerPreflightReportsRemainingDaysAndRefusesAgedCertificates",
    ),
    (
        "provider-certificate-age",
        "provider/pkg/servicebridge/preflight_relay.go",
        "case !description.CertificateNotAfter.IsZero() && !p.env.Now().Before(description.CertificateNotAfter):",
        "case !description.CertificateNotAfter.IsZero() && !p.env.Now().Before(description.CertificateNotAfter) && false:",
        "TestPreflightReportsTransportAndCertificateRemainingDays",
    ),
    (
        "certificate-metadata",
        "protocol/pkg/agentpacketrelay/v2_directory_client.go",
        "out.CertificateNotAfter = certificateNotAfter",
        "out.CertificateNotAfter = time.Time{}",
        "TestV2DescriptionTLSExpiryIsLocalMetadata",
    ),
]


def package_of(file_name):
    """Every mutant names its source relative to the repository root."""
    return "./" + str(Path(file_name).parent)


def source_of(file_name):
    return ROOT / file_name


def go_env():
    env = dict(os.environ)
    env.setdefault("GOWORK", "off")
    env.setdefault("GOFLAGS", "-p=8")
    return env


def run(arguments, env):
    return subprocess.run(
        arguments,
        cwd=ROOT,
        env=env,
        capture_output=True,
        text=True,
        check=False,
        timeout=900,
    )


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument(
        "--only", action="append", default=[], help="run only the named mutants"
    )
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

    packages = sorted({package_of(file_name) for _, file_name, _, _, _ in selected})
    tests = {}
    for package in packages:
        baseline = run(["go", "test", "-count=1", package], env)
        if baseline.returncode != 0:
            print(
                f"script error: the unmutated package {package} does not pass\n"
                + baseline.stdout
                + baseline.stderr,
                file=sys.stderr,
            )
            return 2
        tests[package] = set(
            run(["go", "test", "-list", ".", package], env).stdout.split()
        )
    survivors, errors = [], []
    with tempfile.TemporaryDirectory(prefix="cutover-tools-mutants-") as scratch:
        for name, file_name, original, mutated, test in selected:
            package = package_of(file_name)
            if test not in tests[package]:
                errors.append(f"{name}: no test named {test} in {package}")
                continue
            source = source_of(file_name)
            text = source.read_text()
            if text.count(original) != 1:
                errors.append(
                    f"{name}: the original text occurs {text.count(original)} times in {file_name}"
                )
                continue
            target = Path(scratch) / f"{name}-{Path(file_name).name}"
            target.write_text(text.replace(original, mutated))
            overlay = Path(scratch) / f"{name}.json"
            overlay.write_text(json.dumps({"Replace": {str(source): str(target)}}))
            build = run(
                ["go", "test", "-c", "-o", os.devnull, f"-overlay={overlay}", package],
                env,
            )
            if build.returncode != 0:
                errors.append(
                    f"{name}: the mutant does not build:\n{build.stdout}{build.stderr}"
                )
                continue
            result = run(
                [
                    "go",
                    "test",
                    "-count=1",
                    f"-overlay={overlay}",
                    "-run",
                    f"^{test}$",
                    package,
                ],
                env,
            )
            caught = result.returncode != 0 and f"--- FAIL: {test} " in result.stdout
            print(f"{'caught' if caught else 'SURVIVED'}  {name}  ({test})", flush=True)
            if not caught:
                survivors.append(name)
    for error in errors:
        print(f"script error: {error}", file=sys.stderr)
    if errors:
        return 2
    if survivors:
        print(
            f"{len(survivors)} of {len(selected)} mutants survived: {', '.join(survivors)}",
            file=sys.stderr,
        )
        return 1
    print(f"cutover tools mutants: all {len(selected)} caught")
    return 0


if __name__ == "__main__":
    sys.exit(main())
