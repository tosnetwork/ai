#!/usr/bin/env python3
"""Direct-path semantic red controls; compiler failures never count as kills."""

import json
import os
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
CARRIER = "protocol/pkg/agentcarrier/"
DRIVER = "protocol/pkg/adnlpath/"
CONTROLS = [
    (
        "native-info-key-field",
        DRIVER + "client.go",
        'Key    string `json:"adnl_key"`',
        'Key    string `json:"adnl_id_key"`',
        "TestNativeR2Transcript",
    ),
    (
        "native-dial-key-field",
        DRIVER + "client.go",
        'Peer string `json:"peer_adnl_key"`\n\t\tIP',
        'Peer string `json:"peer_adnl_id"`\n\t\tIP',
        "TestNativeR2Transcript",
    ),
    (
        "native-incoming-key-field",
        DRIVER + "client.go",
        '`json:"peer_adnl_key,omitempty"`',
        '`json:"peer_adnl_id,omitempty"`',
        "TestNativeR2Transcript",
    ),
    (
        "successful-ping-clears-reset",
        CARRIER + "direct_session.go",
        "p.misses, p.reset = 0, false",
        "p.misses = 0",
        "TestDirectSuccessfulPingStartsANewMissEpisode",
    ),
    (
        "r2-failed-answer-never-admits",
        CARRIER + "direct_session.go",
        "if answered && ctx.Err() == nil",
        "if ctx.Err() == nil",
        "TestDirectInboundAdmissionWaitsForAnswerSuccess/closed-before-deadline",
    ),
    (
        "r2-short-id-is-not-public-key",
        DRIVER + "client.go",
        "out.IPv4Egress = *result.Egress",
        "out.Local = Key(out.ShortID); out.IPv4Egress = *result.Egress",
        "TestClientCorrelatesRepliesAndRejectsMissingFields",
    ),
    (
        "r2-empty-query",
        DRIVER + "client.go",
        "len(raw) == 0 || len(raw) > limit",
        "len(raw) > limit",
        "TestR2EmptyQueriesAreRefusedBeforeIPC",
    ),
    (
        "r2-oversized-answer-keeps-query",
        DRIVER + "client.go",
        "if len(body) > limit {\n\t\tc.mu.Unlock()",
        "if len(body) > limit {\n\t\tdelete(c.live, id); c.mu.Unlock()",
        "TestR2OversizedAnswerKeepsTheIncomingQueryLive",
    ),
    (
        "r2-hello-before-ping",
        CARRIER + "direct_session.go",
        "answer, err := d.c.Driver.Query(ctx, channel, wire, DirectProbeTimeout, agenttransport.HelloSize)",
        "_, _ = d.c.Driver.Ping(ctx, channel, DirectProbeTimeout); answer, err := d.c.Driver.Query(ctx, channel, wire, DirectProbeTimeout, agenttransport.HelloSize)",
        "TestDirectHelloPrecedesAnyPing",
    ),
    (
        "r2-query-authenticated-keys",
        CARRIER + "direct_session.go",
        "if answer.Binding != binding {",
        "if false && answer.Binding != binding {",
        "TestDirectHelloUsesQueryAuthenticatedKeys",
    ),
    (
        "r2-admit-only-after-answer",
        CARRIER + "direct_session.go",
        "p.state, p.channel, p.binding, p.initiator = DirectProbing, in.Channel, in.Binding, in.Binding.Peer",
        "p.state, p.channel, p.binding, p.initiator = DirectActive, in.Channel, in.Binding, in.Binding.Peer",
        "TestDirectInboundAdmissionWaitsForAnswerSuccess",
    ),
    (
        "r2-reset-needs-fresh-hello",
        CARRIER + "direct_session.go",
        "_, reFresh, reOwnFresh, resetErr = d.exchangeHello(resetCtx, peer, ch, binding, delegation, resetDeadline)",
        "_ = resetDeadline; _ = delegation; reFresh, reOwnFresh = p.fresh, d.ownFresh",
        "TestDirectRestartNeedsAnAnsweredHelloAfterNativeRecovery",
    ),
    (
        "r2-responder-does-not-race-reset",
        CARRIER + "direct_session.go",
        "if p.initiator != d.info.Local {",
        "if false && p.initiator != d.info.Local {",
        "TestDirectResponderWaitsForTheInitiatorsFreshHello",
    ),
    (
        "r2-test-policy-owner-opt-in",
        CARRIER + "direct.go",
        'info.AddressPolicy == "test" && policy.AllowPrivateIPv4 &&',
        'info.AddressPolicy == "test" &&',
        "TestDirectSidecarTestPolicyIsBoundToExplicitApprovedNetwork",
    ),
    (
        "r2-test-policy-pinned-network",
        CARRIER + "direct.go",
        "agenttransport.ValidateApprovedTestNetwork(&nativev1.NetworkDomain{NetworkId: network[0], GenesisRootHash: network[1], GenesisFileHash: network[2]}) == nil",
        "(agenttransport.ValidateApprovedTestNetwork(&nativev1.NetworkDomain{NetworkId: network[0], GenesisRootHash: network[1], GenesisFileHash: network[2]}) == nil || policy.AllowPrivateIPv4)",
        "TestDirectSidecarTestPolicyIsBoundToExplicitApprovedNetwork",
    ),
    (
        "r2-bound-port",
        CARRIER + "publication.go",
        " || entry.Port != 0 && entry.Port != l.direct.info.Port",
        "",
        "TestDirectPublicationRequiresOwnerOptInAndOwnTransportIdentity",
    ),
    (
        "r2-port-from-sidecar",
        CARRIER + "publication.go",
        "c.DirectEntries[i].Port = l.direct.info.Port",
        "c.DirectEntries[i].Port = entry.Port",
        "TestDirectPublicationRequiresOwnerOptInAndOwnTransportIdentity",
    ),
    (
        "r2-inbound-handle-not-dial-handle",
        CARRIER + "direct_delivery.go",
        "if s.state == DirectActive && s.binding == in.Binding {",
        "if s.state == DirectActive && s.channel == in.Channel && s.binding == in.Binding {",
        "TestDirectIncomingHandleSharesOnlyTheAuthenticatedPeerAdmission",
    ),
    (
        "r2-fixed-errors",
        DRIVER + "client.go",
        'case "closed":',
        'case "not-closed":',
        "TestR2ErrorsArePreservedWithoutReflectedText",
    ),
    (
        "r2-positive-answer-refusal-keeps-query",
        DRIVER + "client.go",
        "if !errors.Is(err, ErrInvalid) && !errors.Is(err, ErrCapacity) {",
        "if true {",
        "TestR2RejectedAnswerCanBeCorrected",
    ),
    (
        "inbox-admission-refusal",
        CARRIER + "direct_inbox.go",
        "err = l.config.Store(ctx, raw)\n\tif errors.Is(err, ErrRefused) {",
        "err = l.config.Store(ctx, raw)\n\tif false && errors.Is(err, ErrRefused) {",
        "TestDirectTransientInboxFailureNeverIssuesPermanentReceipt",
    ),
    (
        "receiver-loop",
        CARRIER + "direct.go",
        "go d.runReceiver()",
        "go func(){defer d.wg.Done(); <-d.life.Done()}()",
        "TestDirectReceiverDispatchesHelloDeliveryAndSilentRefusal",
    ),
    (
        "parallel-keepalives",
        CARRIER + "direct_session.go",
        "go func() { results <- d.tickPeer(ctx, peer) }()",
        "results <- d.tickPeer(ctx, peer)",
        "TestDirectStalledKeepaliveDoesNotDelayAnotherSession",
    ),
    (
        "keepalive-cadence",
        CARRIER + "direct_session.go",
        "p.lastPing = started",
        "p.lastPing = now; _ = started",
        "TestDirectKeepaliveCadenceDoesNotAddRoundTripTime",
    ),
    (
        "scheduler-direct-path",
        CARRIER + "scheduler.go",
        "if err := s.tryDirect(ctx, id, route, directTTLKnown);",
        "if err := s.tryDirect(ctx, id, route, false && directTTLKnown);",
        "TestDirectA11ThroughProductionScheduler",
    ),
    (
        "inbox-authority-after-verification",
        CARRIER + "direct_inbox.go",
        'if expectedSender != "" && l.direct != nil && !l.direct.receivable(expectedSender) {',
        'if false && expectedSender != "" && l.direct != nil && !l.direct.receivable(expectedSender) {',
        "TestDirectAuthorityIsRecheckedAfterPacketVerificationBeforeInboxWrite",
    ),
    (
        "absolute-probe-deadline",
        CARRIER + "direct_session.go",
        "if ctx.Err() != nil || !now.Before(deadline) || !now.Before(fresh)",
        "if ctx.Err() != nil || !now.Before(fresh)",
        "TestDirectProbeFiveSecondBudget",
    ),
    (
        "final-session-authority",
        CARRIER + "direct_delivery.go",
        " || !d.localValid(p, peer, now))",
        ")",
        "TestDirectNoLateSendOrReceiptAcrossBlockingRead/freshness",
    ),
    (
        "ambiguous-direct-seal",
        CARRIER + "outbox.go",
        "if g.DirectAttempts != 0 {",
        "if g.DirectOutcome != 0 {",
        "TestDirectAmbiguityCannotSilentlyResealWhenTheOldCardIsRevoked",
    ),
    (
        "socket-custody",
        DRIVER + "client.go",
        "info.Mode().Perm()&0077 != 0",
        "false",
        "TestOpenRequiresPrivateCustodySocket",
    ),
    (
        "socket-parent-custody",
        DRIVER + "client.go",
        "parent.Mode().Perm()&0077 != 0",
        "false",
        "TestOpenRequiresPrivateCustodySocket",
    ),
    (
        "responder-rate",
        CARRIER + "direct_delivery.go",
        "if len(p.requests) >= 60 {",
        "if len(p.requests) > 60 {",
        "TestDirectResponderRateConcurrencyAndBodyBounds/rate",
    ),
    (
        "responder-peer-inflight",
        CARRIER + "direct_delivery.go",
        "p.inFlight >= 4",
        "p.inFlight > 4",
        "TestDirectResponderRateConcurrencyAndBodyBounds/peer-inflight",
    ),
    (
        "responder-lane-inflight",
        CARRIER + "direct_delivery.go",
        "d.inFlight >= 16",
        "d.inFlight > 16",
        "TestDirectResponderRateConcurrencyAndBodyBounds/lane-inflight",
    ),
    (
        "publication-owner-opt-in",
        CARRIER + "publication.go",
        "!l.config.Direct || l.direct == nil",
        "l.direct == nil",
        "TestDirectPublicationRequiresOwnerOptInAndOwnTransportIdentity",
    ),
    (
        "owner-off",
        CARRIER + "direct.go",
        "if !d.c.Enabled || !due ||",
        "if !due ||",
        "TestDirectHelloAndBothOwnerFlags/initiator",
    ),
    (
        "responder-off",
        CARRIER + "direct_session.go",
        "if !d.c.Enabled || !d.info.IPv4Egress ||",
        "if !d.info.IPv4Egress ||",
        "TestDirectHelloAndBothOwnerFlags/responder",
    ),
    (
        "ipv4-egress",
        CARRIER + "direct.go",
        "|| !d.info.IPv4Egress || !d.c.AdmittedContact(peer)",
        "|| !d.c.AdmittedContact(peer)",
        "TestDirectHelloAndBothOwnerFlags/egress",
    ),
    (
        "contact",
        CARRIER + "direct.go",
        "if !d.c.Enabled || !due || !d.info.IPv4Egress || !d.c.AdmittedContact(peer) {",
        "if !d.c.Enabled || !due || !d.info.IPv4Egress {",
        "TestDirectHelloAndBothOwnerFlags/contact",
    ),
    (
        "keepalive",
        CARRIER + "direct.go",
        "DirectKeepalive     = 15 * time.Second",
        "DirectKeepalive     = 16 * time.Second",
        "TestDirectKeepaliveResetCooldownIdleAndRevocation/keepalive",
    ),
    (
        "idle",
        CARRIER + "direct.go",
        "DirectIdle          = 600 * time.Second",
        "DirectIdle          = 601 * time.Second",
        "TestDirectKeepaliveResetCooldownIdleAndRevocation/idle",
    ),
    (
        "refresh",
        CARRIER + "direct.go",
        "DirectRefresh       = 300 * time.Second",
        "DirectRefresh       = 301 * time.Second",
        "TestDirectKeepaliveResetCooldownIdleAndRevocation/revoked",
    ),
    (
        "session-limit",
        CARRIER + "direct.go",
        "d.activeCount() >= MaxDirectSessions",
        "d.activeCount() > MaxDirectSessions",
        "TestDirectBoundsAndCooldownEntryChange",
    ),
    (
        "probe-budget",
        CARRIER + "direct.go",
        "len(d.global) >= MaxDirectProbes",
        "len(d.global) > MaxDirectProbes",
        "TestDirectBoundsAndCooldownEntryChange",
    ),
    (
        "peer-budget",
        CARRIER + "direct.go",
        "if _, ok := d.probes[peer]; ok ||",
        "if _, ok := d.probes[peer]; (false && ok) ||",
        "TestDirectBoundsAndCooldownEntryChange",
    ),
    (
        "probe-deadline",
        CARRIER + "direct.go",
        "timer := d.c.Clock.After(duration)",
        "timer := d.c.Clock.After(duration + time.Second)",
        "TestDirectDeadlineAndCooldownBounds",
    ),
    (
        "two-deliver-failures",
        CARRIER + "direct_delivery.go",
        "p.deliverFailures >= 2",
        "p.deliverFailures >= 3",
        "TestDirectReceiptAndAmbiguousFallback",
    ),
    (
        "one-reset",
        CARRIER + "direct_session.go",
        "if p.reset {",
        "if false && p.reset {",
        "TestDirectTwoMissesResetOnceThenTwoMissesCoolDown",
    ),
    (
        "journal-before-send",
        CARRIER + "direct_outbox.go",
        "if err = l.disk.write(deliveryName(id), r); err != nil {",
        "if err = error(nil); err != nil {",
        "TestDirectCarriageJournalsBeforeSendAndFallsBackIdentically",
    ),
    (
        "receipt-carriage",
        CARRIER + "direct_outbox.go",
        "g.DirectOutcome = outcome",
        "g.DirectOutcome = outcome * 0",
        "TestDirectCarriageJournalsBeforeSendAndFallsBackIdentically",
    ),
    (
        "transient-inbox",
        CARRIER + "direct_inbox.go",
        "if err != nil {\n\t\treturn 0, ErrUnavailable\n\t}\n\treturn agenttransport.ReceiptStored, nil",
        "if err != nil {\n\t\treturn agenttransport.ReceiptRefused, nil\n\t}\n\treturn agenttransport.ReceiptStored, nil",
        "TestDirectTransientInboxFailureNeverIssuesPermanentReceipt",
    ),
    (
        "frame-limit",
        DRIVER + "client.go",
        "n > MaxFrame",
        "n > MaxFrame+1",
        "TestFrameRefusesNonCanonicalAndUnboundedInput",
    ),
    (
        "canonical-base64",
        DRIVER + "client.go",
        " || base64.StdEncoding.EncodeToString(raw) != s",
        "",
        "TestCanonicalBinaryAndTimeoutBounds",
    ),
    (
        "pending-bound",
        DRIVER + "client.go",
        "len(c.pending) >= MaxPending",
        "len(c.pending) > MaxPending",
        "TestPendingAndAnswerBounds",
    ),
    (
        "receipt-bound",
        DRIVER + "client.go",
        "if len(body) > limit {",
        "if false && len(body) > limit {",
        "TestPendingAndAnswerBounds",
    ),
]


def run(args):
    return subprocess.run(
        args,
        cwd=ROOT,
        env={**os.environ, "GOWORK": "off"},
        capture_output=True,
        text=True,
        timeout=90,
        check=False,
    )


def main():
    baseline = run(
        [
            "go",
            "test",
            "-count=1",
            "./protocol/pkg/adnlpath",
            "./protocol/pkg/agentcarrier",
        ]
    )
    if baseline.returncode:
        raise RuntimeError("baseline failed\n" + baseline.stdout + baseline.stderr)
    for name, file, old, new, test in CONTROLS:
        source = ROOT / file
        text = source.read_text()
        if text.count(old) != 1:
            raise RuntimeError("nonunique anchor: " + name)
        with tempfile.TemporaryDirectory(prefix="direct-control-") as temp:
            replacement = Path(temp) / source.name
            replacement.write_text(text.replace(old, new))
            overlay = Path(temp) / "overlay.json"
            overlay.write_text(json.dumps({"Replace": {str(source): str(replacement)}}))
            result = run(
                [
                    "go",
                    "test",
                    "-vet=off",
                    "-count=1",
                    "-timeout=10s",
                    "-overlay",
                    str(overlay),
                    "-run",
                    "^" + test + "$",
                    "./" + str(source.parent.relative_to(ROOT)),
                ]
            )
        output = result.stdout + result.stderr
        if (
            result.returncode == 0
            or "--- FAIL: " + test.split("/")[0] not in output
            or "[build failed]" in output
        ):
            raise RuntimeError("survived or invalid: " + name + "\n" + output)
        print("RED " + name, flush=True)
    print("DIRECT_TRANSPORT_MUTANTS_OK:", len(CONTROLS), flush=True)


if __name__ == "__main__":
    main()
