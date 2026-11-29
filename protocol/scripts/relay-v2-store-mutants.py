#!/usr/bin/env python3
"""Semantic red controls for the durable V2 relay foundation; no source edits."""

import json
import os
from pathlib import Path
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
PACKAGE = "./protocol/pkg/agentpacketrelay"
MUTANTS = [
    (
        "v1-download-during-ack",
        "store.go",
        "\tif _, busy := s.busy[key]; busy {\n\t\treturn nil, errEnvelopeAbsent\n\t}\n\tif stone, ok := s.tombstones[key]; ok && stone.expires > now {\n\t\treturn nil, errEnvelopeAbsent\n\t}\n",
        "",
        "TestDownloadDuringAckIsNotFound",
    ),
    (
        "v1-download-during-ack-busy",
        "store.go",
        "if _, busy := s.busy[key]; busy {",
        "if _, busy := s.busy[key]; false && busy {",
        "TestDownloadDuringAckIsNotFound",
    ),
    (
        "ancestor-owner",
        "v2_disk.go",
        "osguard.TrustedExecutableOwner(info)",
        "(osguard.TrustedExecutableOwner(info) || true)",
        "TestV2AncestorOwnerCannotReplaceStore",
    ),
    (
        "recovery-audit-failure",
        "v2_replay.go",
        "if err = audit(*recoverFloor); err != nil {",
        "if err = audit(*recoverFloor); false && err != nil {",
        "TestV2RecoveryAuditMustSucceedBeforeOpen",
    ),
    (
        "missing-mark-rebaseline",
        "v2_replay.go",
        'return nil, errors.New("used V2 store has a missing or corrupt replay record")',
        'mark = v2Mark{"tos.service.relay-replay.v2", now + agenttransport.MarkLeadSeconds}',
        "TestV2MissingAndCorruptReplayRefuseUsedStore",
    ),
    (
        "missing-data-directory",
        "v2_disk.go",
        "path := filepath.Join(d.root, name)\n\t\tif fresh {",
        "path := filepath.Join(d.root, name)\n\t\tif true {",
        "TestV2UsedStoreNeverRecreatesMissingDataDirectory",
    ),
    (
        "failed-write-cleanup",
        "v2_disk.go",
        "if err := os.Remove(f.Name()); err != nil && !errors.Is(err, os.ErrNotExist) {",
        "if err := error(nil); err != nil && !errors.Is(err, os.ErrNotExist) {",
        "TestV2FailedWritesDoNotAccumulateTemporaryFiles",
    ),
    (
        "tagged-lane",
        "v2_store.go",
        "v2DefaultLane  = 2",
        "v2DefaultLane  = 1",
        "TestV2TaggedLaneAndVerifiedIdentity",
    ),
    (
        "verified-chain",
        "v2_replay.go",
        "if err := checked.Credential.VerifyChain(); err != nil {",
        "if err := error(nil); err != nil {",
        "TestV2TaggedLaneAndVerifiedIdentity",
    ),
    (
        "default-lane-binding",
        "v2_store.go",
        "if !firstExplicit {",
        "if false && !firstExplicit {",
        "TestV2HolderCannotReplaceDefaultLane",
    ),
    (
        "issuer-key",
        "v2_store.go",
        "identity.IssuerChain}, nil",
        "identity.CredentialID}, nil",
        "TestV2AppendedCredentialsShareDefaultLane",
    ),
    (
        "mailbox-stranger-count",
        "v2_store.go",
        "usedStranger.Count < stranger.Count",
        "(usedStranger.Count < stranger.Count || true)",
        "TestV2StrangerMailboxAndRelayReservation",
    ),
    (
        "mailbox-stranger-address",
        "v2_store.go",
        "fromStranger < 8",
        "(fromStranger < 8 || true)",
        "TestV2AddressAndByteShares/per-mailbox-address",
    ),
    (
        "relay-stranger-address",
        "v2_store.go",
        "if s.strangers[rec.Client] >= 64 {",
        "if false && s.strangers[rec.Client] >= 64 {",
        "TestV2AddressAndByteShares/relay-address",
    ),
    (
        "site-48",
        "v2_store.go",
        "ok && s.sites[site] >= 256",
        "ok && false && s.sites[site] >= 256",
        "TestV2AddressAndByteShares/ipv6-sites",
    ),
    (
        "address-64",
        "v2_store.go",
        "addr = netip.PrefixFrom(addr, 64).Masked().Addr()",
        "// retain host bits",
        "TestV2IPv6AddressesShareTheir64",
    ),
    (
        "share-count",
        "v2_store.go",
        "usage.Count >= countLimit",
        "(usage.Count >= countLimit && false)",
        "TestV2StrangerMailboxAndRelayReservation",
    ),
    (
        "share-bytes",
        "v2_store.go",
        "usage.Bytes > byteLimit-rec.Size",
        "(usage.Bytes > byteLimit-rec.Size && false)",
        "TestV2AddressAndByteShares/byte-reservation",
    ),
    (
        "mailbox-count",
        "v2_store.go",
        "count >= s.limits.Base.PerRecipientMaxEnvelopes",
        "(count >= s.limits.Base.PerRecipientMaxEnvelopes && false)",
        "TestV2ContactMailboxCountAndBytes/count",
    ),
    (
        "mailbox-bytes",
        "v2_store.go",
        "used > s.limits.Base.PerRecipientMaxBytes-rec.Size",
        "(used > s.limits.Base.PerRecipientMaxBytes-rec.Size && false)",
        "TestV2ContactMailboxCountAndBytes/bytes",
    ),
    (
        "tombstone-charge",
        "v2_store.go",
        "s.add(key, stone)",
        "// do not retain tombstone charge",
        "TestV2TombstoneChargesSurviveRestart",
    ),
    (
        "tombstone-address",
        "v2_store.go",
        "if !rec.Contact {\n\t\ts.strangers[rec.Client]++",
        "if !rec.Contact && !rec.Tombstone {\n\t\ts.strangers[rec.Client]++",
        "TestV2TombstoneChargesSurviveRestart",
    ),
    (
        "candidate-monotonic",
        "v2_replay.go",
        "max(r.candidate, r.table.NextMark(now))",
        "r.table.NextMark(now)",
        "TestV2UncertainMarkNeverDecreasesAndStoreWritesFailClosed",
    ),
    (
        "publish-after-sync",
        "v2_replay.go",
        'if err = r.disk.write("REPLAY", raw); err != nil {',
        "if err = error(nil); err != nil {\n        _ = raw",
        "TestV2UncertainMarkNeverDecreasesAndStoreWritesFailClosed",
    ),
    (
        "checksum",
        "v2_disk.go",
        "if wrapper.SHA256 != hex.EncodeToString(sum[:]) {",
        "if false && wrapper.SHA256 != hex.EncodeToString(sum[:]) {",
        "TestV2RecordChecksumsAndNames",
    ),
    (
        "format",
        "v2_disk.go",
        "err != nil || string(format) != v2Format",
        "err != nil || (string(format) != v2Format && false)",
        "TestV2CheckedRecordShapeAndStorePermissions/format",
    ),
    (
        "recovery-audit",
        "v2_replay.go",
        "audit == nil || now >",
        "false || now >",
        "TestV2ExplicitReplayRecovery/no-audit",
    ),
    (
        "recovery-bound",
        "v2_replay.go",
        "*recoverFloor < now+agenttransport.MarkLeadSeconds",
        "(*recoverFloor < now+agenttransport.MarkLeadSeconds && false)",
        "TestV2ExplicitReplayRecovery/too-low",
    ),
    (
        "recovery-monotonic",
        "v2_replay.go",
        "readErr == nil && *recoverFloor < mark.Mark",
        "readErr == nil && false && *recoverFloor < mark.Mark",
        "TestV2ExplicitReplayRecovery/valid-old-mark",
    ),
    (
        "issuer-replay-counter",
        "../agenttransport/replay.go",
        "group := k.IssuerChain",
        "group := k.CredentialID",
        "TestV2ReplayIssuerBoundAndNoLiveEviction",
    ),
    (
        "floor-on-restore",
        "../agenttransport/replay.go",
        "t.floor, t.mark = recordedMark, recordedMark",
        "t.floor, t.mark = 0, recordedMark",
        "TestV2ReplayRestartFloorRollbackAndBounds",
    ),
    (
        "f-plus-one",
        "../agenttransport/replay.go",
        "return wait + 1",
        "return wait",
        "TestV2ReplayRestartFloorRollbackAndBounds",
    ),
    (
        "high-water-gate",
        "../agenttransport/replay.go",
        "if p.IssuedAt >= t.mark {",
        "if false && p.IssuedAt >= t.mark {",
        "TestV2ReplayRestartFloorRollbackAndBounds",
    ),
    # Read and write I/O failures: corruption poisons, a transient failure
    # refuses one request, and persistent failures escalate.
    (
        "read-no-reverify",
        "v2_faults.go",
        "if v2TransientIO(err) {\n\t\terr = read()\n\t}",
        "",
        "TestV2SingleReadErrorIsReverified",
    ),
    (
        "transient-read-poisons",
        "v2_faults.go",
        "case v2TransientIO(err):\n\t\treturn s.ioFailedLocked(name, false)",
        "case v2TransientIO(err):\n\t\treturn s.poisonLocked()",
        "TestV2TransientReadRefusesOnlyThatRequest",
    ),
    (
        "transient-read-uncounted",
        "v2_faults.go",
        "\t\tif s.readFailures < math.MaxUint64 {\n\t\t\ts.readFailures++\n\t\t}\n",
        "",
        "TestV2TransientReadRefusesOnlyThatRequest",
    ),
    (
        "retry-after-missing",
        "v2_faults.go",
        'w.Header().Set("Retry-After", v2RetryAfterSeconds)',
        "",
        "TestV2TransientReadRefusesOnlyThatRequest",
    ),
    (
        "corruption-retryable",
        "v2_faults.go",
        "\tdefault:\n\t\treturn s.poisonLocked()\n\t}\n}\n\n// writeLocked",
        "\tdefault:\n\t\treturn errV2StoreRetry\n\t}\n}\n\n// writeLocked",
        "TestV2CorruptRecordPoisonsStore",
    ),
    (
        "missing-file-transient",
        "v2_faults.go",
        "[]error{fs.ErrNotExist, fs.ErrPermission,",
        "[]error{fs.ErrPermission,",
        "TestV2CorruptRecordPoisonsStore/missing",
    ),
    (
        "index-mismatch-served",
        "v2_store.go",
        "\t\t\treturn errV2Mismatch\n",
        "\t\t\treturn nil\n",
        "TestV2CorruptRecordPoisonsStore/index-mismatch",
    ),
    (
        "index-received-unchecked",
        "v2_store.go",
        "r.Received == index.Received && ",
        "",
        "TestV2CorruptRecordPoisonsStore/received-mismatch-after-eio",
    ),
    (
        "index-client-unchecked",
        "v2_store.go",
        "r.Client == index.Client && ",
        "",
        "TestV2CorruptRecordPoisonsStore/client-mismatch-after-eio",
    ),
    (
        "remove-missing-record-idempotent",
        "v2_disk.go",
        "if err := os.Remove(filepath.Join(d.root, name)); err != nil {",
        "if err := os.Remove(filepath.Join(d.root, name)); err != nil && !errors.Is(err, os.ErrNotExist) {",
        "TestV2RemovingAMissingIndexedFilePoisons/record",
    ),
    (
        "remove-missing-hint-idempotent",
        "v2_disk.go",
        "if err := os.Remove(filepath.Join(d.root, name)); err != nil {",
        "if err := os.Remove(filepath.Join(d.root, name)); err != nil && !errors.Is(err, os.ErrNotExist) {",
        "TestV2RemovingAMissingIndexedFilePoisons/hint",
    ),
    (
        "revocation-unconditional-remove",
        "v2_revocations.go",
        "if _, indexed := s.revocations[agent]; !indexed {",
        "if _, indexed := s.revocations[agent]; false && !indexed {",
        "TestV2ExpiredOnlyRevocationIsANoOp/no-prior-record",
    ),
    (
        "consecutive-escalation",
        "v2_faults.go",
        "s.consecutiveIO >= v2MaxConsecutiveIOFailures",
        "(s.consecutiveIO >= v2MaxConsecutiveIOFailures && false)",
        "TestV2PersistentIOErrorsEscalate/consecutive",
    ),
    (
        "success-no-reset",
        "v2_faults.go",
        "\ts.consecutiveIO = 0\n",
        "",
        "TestV2PersistentIOErrorsEscalate/success-resets",
    ),
    (
        "per-file-escalation",
        "v2_faults.go",
        "s.fileIO[name] >= v2MaxFileIOFailures",
        "(s.fileIO[name] >= v2MaxFileIOFailures && false)",
        "TestV2PersistentIOErrorsEscalate/per-file",
    ),
    (
        "hint-retry-after",
        "v2_directory_http.go",
        "case errors.Is(err, ErrStoreUnavailable) || errors.Is(err, context.Canceled):\n\t\tv2StoreFail(w, err)",
        "case errors.Is(err, ErrStoreUnavailable) || errors.Is(err, context.Canceled):\n\t\tv2Fail(w, 503, CodeUnavailable)",
        "TestV2TransientHintReadRefusesOnlyThatRequest",
    ),
    (
        "clean-write-poisons",
        "v2_faults.go",
        "case !uncertain && v2TransientIO(err):",
        "case false && !uncertain && v2TransientIO(err):",
        "TestV2CleanWriteFailureRefusesOnlyThatRequest",
    ),
    (
        "uncertain-write-retryable",
        "v2_faults.go",
        "case !uncertain && v2TransientIO(err):",
        "case (uncertain || !uncertain) && v2TransientIO(err):",
        "TestV2CleanWriteFailureRefusesOnlyThatRequest",
    ),
    (
        "sync-failure-certain",
        "v2_disk.go",
        "if err = d.beforeSync(name); err != nil {\n\t\t\treturn true, err",
        "if err = d.beforeSync(name); err != nil {\n\t\t\treturn false, err",
        "TestV2CleanWriteFailureRefusesOnlyThatRequest",
    ),
    (
        "write-escalation",
        "v2_faults.go",
        "\ts.consecutiveIO++\n",
        "",
        "TestV2CleanWriteFailuresEscalate",
    ),
]


# Each metadata fixture carries a valid record checksum, so it can only fail at
# the semantic validation it names, not an earlier corrupted-byte refusal.
for label, anchor in [
    ("version", 'r.Version != "tos.service.relay-envelope.v2"'),
    ("client-64", "client != r.Client"),
    ("lane-tag", "!r.Lane.valid(r.Contact)"),
    ("received-zero", "r.Received == 0"),
    ("expires", "r.Expires <= r.Received"),
    ("retention", "r.Expires-r.Received > uint64(MaxTTL/time.Second)"),
    ("size", "r.Size != int64(len(r.Body))"),
    ("checksum", "sha256.Sum256(r.Body) != r.Sum"),
    ("envelope-id", "header.EnvelopeID != r.ID"),
    ("key-id", "header.RecipientKeyID != r.KeyID"),
    ("header-expiry", "header.ExpiresAtUnix < r.Expires"),
]:
    MUTANTS.append(
        (
            "metadata-" + label,
            "v2_store.go",
            anchor,
            "(" + anchor + " && false)",
            "TestV2RecordMetadataRefusals/" + label,
        )
    )


def execute(args):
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
    code, output = execute(["go", "test", "-count=1", "-run", "^TestV2", PACKAGE])
    if code:
        raise RuntimeError("baseline failed\n" + output)
    for name, filename, old, new, test in MUTANTS:
        source = (ROOT / "protocol/pkg/agentpacketrelay" / filename).resolve()
        original = source.read_text()
        if original.count(old) != 1:
            raise RuntimeError("nonunique anchor: " + name)
        with tempfile.TemporaryDirectory(prefix="relay-v2-mutant-") as tmp:
            replacement = Path(tmp) / source.name
            replacement.write_text(original.replace(old, new))
            overlay = Path(tmp) / "overlay.json"
            overlay.write_text(json.dumps({"Replace": {str(source): str(replacement)}}))
            code, output = execute(
                [
                    "go",
                    "test",
                    "-vet=off",
                    "-count=1",
                    "-overlay",
                    str(overlay),
                    "-run",
                    "^" + test + "$",
                    PACKAGE,
                ]
            )
        if code == 0 or "--- FAIL: " + test not in output or "[build failed]" in output:
            raise RuntimeError(
                "mutant did not fail its named test: " + name + "\n" + output
            )
        print("RED " + name + ": " + test, flush=True)
    print(f"RELAY_V2_STORE_MUTANTS_OK: {len(MUTANTS)} controls")


if __name__ == "__main__":
    main()
