#!/usr/bin/env python3
"""Require named semantic failures when transport-wallet guards are removed."""

import json
import os
from pathlib import Path
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
WALLET = "./protocol/pkg/nativewallet"
CUSTODY = "./protocol/pkg/mldsa44"
COMMAND = "./protocol/cmd/tos-service-wallet"
MUTANTS = [
    (
        "network",
        "agenttransport/networks.go",
        "if !approvedLocal && !approvedPublic {",
        "if false && !approvedLocal && !approvedPublic {",
        WALLET,
        "TestTransportEpochAndNetworkRefusals",
    ),
    (
        "epoch",
        "agenttransport/verify.go",
        "if d.AuthorizationEpoch != *s.CurrentEpoch {",
        "if false {",
        WALLET,
        "TestTransportEpochAndNetworkRefusals/future-epoch",
    ),
    (
        "journal-epoch",
        "nativewallet/transport.go",
        " || s.Action.GetDelegateAgent().AuthorizationEpoch != d.AuthorizationEpoch",
        "",
        WALLET,
        "TestTransportJournalActionMustBindDocumentEpoch",
    ),
    (
        "signing-epoch",
        "nativewallet/transport.go",
        "if err = w.checkTransportAction(ctx, signed.Action, d); err != nil {\n\t\t\treturn TransportResult{}, err\n\t\t}\n\t\tsignatures",
        "if err = error(nil); err != nil {\n\t\t\treturn TransportResult{}, err\n\t\t}\n\t\tsignatures",
        WALLET,
        "TestTransportEpochChangesBeforeSigning",
    ),
    (
        "finalized-membership",
        "nativewallet/transport.go",
        "err == nil {\n\t\t\treturn TransportResult{Delegation: bytes.Clone(r.Delegation), VaultKeyName: r.VaultKeyName}, nil",
        "err == nil || len(r.Delegation)>0 {\n\t\t\treturn TransportResult{Delegation: bytes.Clone(r.Delegation), VaultKeyName: r.VaultKeyName}, nil",
        WALLET,
        "TestTransportAcknowledgementIsNotFinalization",
    ),
    (
        "second-send",
        "nativewallet/transport.go",
        'if r.Phase == "prepared" {',
        'if r.Phase == "prepared" || r.Phase == "dispatching" {',
        WALLET,
        "TestTransportLostAcknowledgementReconcilesWithoutResubmit",
    ),
    (
        "draft-before-sign",
        "nativewallet/transport.go",
        'r.Delegation, r.Submission, r.Phase = wire, submission, "drafted"\n\t\tif err = saveTransport(path, r); err != nil {',
        'r.Delegation, r.Submission, r.Phase = wire, submission, "drafted"\n\t\tif err = error(nil); err != nil {',
        WALLET,
        "TestTransportDraftIsDurableBeforeSigning",
    ),
    (
        "dispatch-before-send",
        "nativewallet/transport.go",
        'r.Phase = "dispatching"\n\t\tif err = saveTransport(path, r); err != nil {',
        'r.Phase = "dispatching"\n\t\tif err = error(nil); err != nil {',
        WALLET,
        "TestTransportRoundTripAndRerun",
    ),
    (
        "submit-budget",
        "nativewallet/transport.go",
        "if err = transportSubmitReady(ctx, submitBudget); err != nil {",
        "if err = transportSubmitReady(ctx, submitBudget); false && err != nil {",
        WALLET,
        "TestTransportDeadlineBeforeDispatchLeavesPrepared",
    ),
    (
        "submit-budget-ok-only",
        "nativewallet/transport.go",
        "if time.Until(deadline) < budget {",
        "if false && time.Until(deadline) < budget {",
        WALLET,
        "TestTransportShortDeadlineLeavesPrepared",
    ),
    (
        "submit-budget-no-deadline",
        "nativewallet/transport.go",
        "if !ok {\n\t\treturn errTransportDeadlineRequired",
        "if false && !ok {\n\t\treturn errTransportDeadlineRequired",
        WALLET,
        "TestTransportSubmitReadiness",
    ),
    (
        "request-deadline-now",
        "nativewallet/transport.go",
        "DeadlineUnixMillis: deadline.UnixMilli()",
        "DeadlineUnixMillis: deadline.Add(-time.Until(deadline)).UnixMilli()",
        WALLET,
        "TestTransportRoundTripAndRerun",
    ),
    (
        "request-deadline-early",
        "nativewallet/transport.go",
        "DeadlineUnixMillis: deadline.UnixMilli()",
        "DeadlineUnixMillis: deadline.Add(-30 * time.Second).UnixMilli()",
        WALLET,
        "TestTransportRoundTripAndRerun",
    ),
    (
        "expiry",
        "nativewallet/transport.go",
        "if transportExpiredAt(w.Config.Clock, d.NotAfter) {\n\t\t\treturn TransportResult{}, refuseExpiredTransport(path, r)\n\t\t}\n\t\tif err = w.checkTransportAction",
        "if false && transportExpiredAt(w.Config.Clock, d.NotAfter) {\n\t\t\treturn TransportResult{}, refuseExpiredTransport(path, r)\n\t\t}\n\t\tif err = w.checkTransportAction",
        WALLET,
        "TestTransportExpiryBeforeDispatchRefuses",
    ),
    (
        "expiry-after-final-read",
        "nativewallet/transport.go",
        "// a delegation that can no longer be used.\n\t\tif transportExpiredAt(w.Config.Clock, d.NotAfter) {",
        "// a delegation that can no longer be used.\n\t\tif false && transportExpiredAt(w.Config.Clock, d.NotAfter) {",
        WALLET,
        "TestTransportExpiryDuringFinalReadRefuses",
    ),
    (
        "expired-terminal",
        "nativewallet/transport.go",
        'if r.Phase == "expired" {',
        'if false && r.Phase == "expired" {',
        WALLET,
        "TestTransportExpiryDuringFinalReadRefuses",
    ),
    (
        "request-binding",
        "nativewallet/transport.go",
        "!bytes.Equal(expected, actual)",
        "(!bytes.Equal(expected, actual) && false)",
        WALLET,
        "TestTransportPrivateJournalAndBinding/request",
    ),
    (
        "missing-version-default",
        "nativewallet/transport.go",
        "r = transportRecord{}",
        "// leave defaults in the decoder",
        WALLET,
        "TestTransportPrivateJournalAndBinding/corrupt",
    ),
    (
        "key-binding",
        "nativewallet/transport.go",
        "d.TransportKey != key",
        "(d.TransportKey != key && false)",
        WALLET,
        "TestTransportPrivateJournalAndBinding/key",
    ),
    (
        "private-directory",
        "nativewallet/transport.go",
        "info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o077 != 0 || !osguard.CurrentUserOwns(info)",
        "info.Mode()&os.ModeSymlink != 0 || (info.Mode().Perm()&0o077 != 0 && false) || !osguard.CurrentUserOwns(info)",
        WALLET,
        "TestTransportPrivateJournalAndBinding/directory",
    ),
    (
        "hardlink",
        "nativewallet/transport.go",
        "!singleTransportLink(info)",
        "(!singleTransportLink(info) && false)",
        WALLET,
        "TestTransportPrivateJournalAndBinding/lock-link",
    ),
    (
        "ancestor",
        "nativewallet/transport.go",
        "info.Mode().Perm()&0o022 != 0 && info.Mode()&os.ModeSticky == 0",
        "false && info.Mode().Perm()&0o022 != 0 && info.Mode()&os.ModeSticky == 0",
        WALLET,
        "TestTransportUntrustedAncestorRefuses",
    ),
    (
        "read-bound",
        "nativewallet/transport.go",
        "if len(raw) > 1<<20 {\n\t\treturn nil,",
        "if false && len(raw) > 1<<20 {\n\t\treturn nil,",
        WALLET,
        "TestTransportReadAndWriteBounds",
    ),
    (
        "write-bound",
        "nativewallet/transport.go",
        "if len(raw) > 1<<20 {\n\t\treturn errors.New",
        "if false && len(raw) > 1<<20 {\n\t\treturn errors.New",
        WALLET,
        "TestTransportReadAndWriteBounds",
    ),
    (
        "nonextractable",
        "mldsa44/transport_vault.go",
        'fields[3] != "No"',
        '(fields[3] != "No" && false)',
        CUSTODY,
        "TestTransportVaultTableRefusals/extractable",
    ),
    (
        "key-algorithm",
        "mldsa44/transport_vault.go",
        'fields[1] != "Ed25519"',
        '(fields[1] != "Ed25519" && false)',
        CUSTODY,
        "TestTransportVaultTableRefusals/algorithm",
    ),
    (
        "key-name",
        "mldsa44/transport_vault.go",
        "fields[0] != name",
        "(fields[0] != name && false)",
        CUSTODY,
        "TestTransportVaultTableRefusals/name",
    ),
    (
        "epoch-command",
        "../cmd/tos-service-wallet/transport.go",
        "if *epoch == 0 {",
        "if false && *epoch == 0 {",
        COMMAND,
        "TestTransportCommandNetworkGatePrecedesSideEffects/epoch",
    ),
    (
        "reflected-error",
        "nativewallet/transport.go",
        'errors.New("delegation outcome unknown; keep this journal and rerun to reconcile")',
        'fmt.Errorf("delegation outcome unknown: %w", err)',
        WALLET,
        "TestTransportSubmissionErrorDoesNotReflectCredentials",
    ),
    (
        "prompt-cancellation",
        "../cmd/tos-service-wallet/transport.go",
        "case <-ctx.Done():",
        "case <-context.Background().Done():",
        COMMAND,
        "TestTransportPromptHonorsCancellation",
    ),
    (
        "prompt-bound",
        "../cmd/tos-service-wallet/transport.go",
        "if len(line) > 256 {",
        "if false && len(line) > 256 {",
        COMMAND,
        "TestTransportPromptBound",
    ),
    (
        "private-journal",
        "nativewallet/transport.go",
        "!info.Mode().IsRegular() || !singleTransportLink(info) || info.Mode().Perm()&0o077 != 0",
        "!info.Mode().IsRegular() || !singleTransportLink(info) || (info.Mode().Perm()&0o077 != 0 && false)",
        WALLET,
        "TestTransportPrivateJournalAndBinding/journal",
    ),
    (
        "operation-lock",
        "nativewallet/transport.go",
        "if !acquired {",
        "if false && !acquired {",
        WALLET,
        "TestTransportPrivateJournalAndBinding/busy",
    ),
    (
        "native-request-context",
        "nativewallet/transport.go",
        "RequestId: requestID,",
        'RequestId: "",',
        WALLET,
        "TestTransportRoundTripAndRerun",
    ),
    (
        "key-purpose-separation",
        "nativewallet/transport.go",
        "w.Keys.EnsureKey(ctx, r.VaultKeyName)",
        "w.Keys.EnsureKey(ctx, request.KeyName)",
        WALLET,
        "TestTransportRoundTripWithRealControllerCustody",
    ),
    (
        "vault-id-before-create",
        "nativewallet/transport.go",
        'r.VaultKeyName = "mtv2-" + base64.RawURLEncoding.EncodeToString(keyID)\n\t\tif err = saveTransport(path, r); err != nil {',
        'r.VaultKeyName = "mtv2-" + base64.RawURLEncoding.EncodeToString(keyID)\n\t\tif err = error(nil); err != nil {',
        WALLET,
        "TestTransportVaultIDSurvivesAStopAfterKeyCreation",
    ),
]


def run(args):
    result = subprocess.run(
        args,
        cwd=ROOT,
        env={**os.environ, "GOWORK": "off"},
        capture_output=True,
        text=True,
        timeout=120,
    )
    return result.returncode, result.stdout + result.stderr


def main():
    code, output = run(
        ["go", "test", "-count=1", "-run", "Transport", WALLET, CUSTODY, COMMAND]
    )
    if code:
        raise RuntimeError("baseline failed\n" + output)
    for name, filename, old, new, package, test in MUTANTS:
        source = (ROOT / "protocol/pkg" / filename).resolve()
        text = source.read_text()
        if text.count(old) != 1:
            raise RuntimeError("nonunique anchor: " + name)
        replacement = text.replace(old, new)
        with tempfile.TemporaryDirectory(prefix="transport-wallet-mutant-") as tmp:
            modified = Path(tmp) / source.name
            modified.write_text(replacement)
            overlay = Path(tmp) / "overlay.json"
            overlay.write_text(json.dumps({"Replace": {str(source): str(modified)}}))
            code, output = run(
                [
                    "go",
                    "test",
                    "-vet=off",
                    "-count=1",
                    "-overlay",
                    str(overlay),
                    "-run",
                    "^" + test + "$",
                    package,
                ]
            )
        if code == 0 or "--- FAIL: " + test not in output or "[build failed]" in output:
            raise RuntimeError(
                "control did not fail its named test: " + name + "\n" + output
            )
        print("RED " + name + ": " + test, flush=True)
    print(f"TRANSPORT_WALLET_MUTANTS_OK: {len(MUTANTS)} controls")


if __name__ == "__main__":
    main()
