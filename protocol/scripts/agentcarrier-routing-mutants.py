#!/usr/bin/env python3
"""Semantic carrier refusal/order controls; compile failure is not a kill."""

import json
import os
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
PACKAGE = "./protocol/pkg/agentcarrier"
CONTROLS = []


def add(name, file, old, new, test):
    CONTROLS.append((name, file, old, new, test))


add(
    "two-directories",
    "resolution.go",
    "len(c.Directories) < 2",
    "false",
    "TestResolverRequiresTwoDirectoriesAndProductionRelays",
)
add(
    "production-relays",
    "resolution.go",
    "(!r.config.TestSingleRelay || !singleRelayTestNetwork(r.lane)) && len(hint.Record.Hint.Relays) < 2",
    "false",
    "TestResolverRequiresTwoDirectoriesAndProductionRelays",
)
add(
    "resolution-commit-freshness",
    "resolution.go",
    "!now.Before(hint.FreshUntil)",
    "(false && !now.Before(hint.FreshUntil))",
    "TestResolutionCarriesFreshnessThroughCardVerification",
)
add(
    "both-directory-indexes",
    "resolution.go",
    "p.LastRelays...), r.config.Directories...)",
    "p.LastRelays...), r.config.Directories[:1]...)",
    "TestResolutionUsesVerifiedCacheThenContactThenBothDirectories",
)
add(
    "routing-state-identity",
    "routing_store.go",
    "i.Identity != s.identity",
    "false",
    "TestRoutingInventoryRefusesMissingUsedRecordAndMixedIdentity",
)
add(
    "routing-record-hole",
    "routing_store.go",
    "len(expected) != 0",
    "false",
    "TestRoutingInventoryRefusesMissingUsedRecordAndMixedIdentity",
)


add(
    "contact-admission",
    "credential_manager.go",
    "if e = m.admitted(ctx, peer); e != nil {",
    "if e = error(nil); e != nil {",
    "TestContactIssueRequiresAdmissionAndRenewsTheSameLane",
)
add(
    "owner-lifetime",
    "credential_manager.go",
    "duration = 3600",
    "duration = 7200",
    "TestOwnerCredentialRefreshAndPrivateCustody",
)
add(
    "owner-credential-journal",
    "credential_manager.go",
    "if e = m.writeCredential(ctx, name, record); e != nil {",
    "if e = error(nil); e != nil {",
    "TestOwnerCredentialRefreshAndPrivateCustody",
)
add(
    "contact-import-admission",
    "credential_manager.go",
    "if e = m.admitted(ctx, p.SenderAgentID); e != nil {",
    "if e = error(nil); e != nil {",
    "TestContactImportVerifiesPacketIssuerAdmissionAndRoute",
)
add(
    "contact-import-packet",
    "credential_manager.go",
    "if e = m.config.VerifyPacket(ctx, p); e != nil {",
    "if e = error(nil); e != nil {",
    "TestContactImportVerifiesPacketIssuerAdmissionAndRoute",
)
add(
    "contact-import-issuer",
    "credential_manager.go",
    "d.AgentID() != p.SenderAgentID",
    "(false && d.AgentID() != p.SenderAgentID)",
    "TestContactImportVerifiesPacketIssuerAdmissionAndRoute",
)
add(
    "contact-relay-attenuation",
    "credential_manager.go",
    "[]agenttransport.Caveat{agenttransport.RelayCaveat(relay)}",
    "[]agenttransport.Caveat{}",
    "TestContactImportVerifiesPacketIssuerAdmissionAndRoute",
)
add(
    "contact-half-life",
    "credential_manager.go",
    "threshold := (previous.Until - previous.Issued) / 2",
    "threshold := uint64(0)",
    "TestContactIssueRequiresAdmissionAndRenewsTheSameLane",
)
add(
    "two-copy-stop",
    "scheduler.go",
    "copies(r) >= 2",
    "copies(r) >= 4",
    "TestTwoCopiesStopBeforeAThirdRelayAndJournalBeforeTransport",
)
add(
    "generation-force-resolution",
    "scheduler.go",
    "forced := generationDue && m.ResolvedGeneration != m.NextGeneration",
    "forced := false",
    "TestNoRouteBackoffAndDueGenerationAreDurable",
)
add(
    "no-route-abandonment",
    "scheduler.go",
    'r.State = "abandoned"',
    "// leave pending",
    "TestNoRouteBackoffAndDueGenerationAreDurable",
)
add(
    "generation-counter",
    "outbox.go",
    "number := r.GenerationCounter",
    "var number uint32",
    "TestGenerationWithdrawalAndCounterSurviveManyDeposits",
)
add(
    "hint-half-life",
    "publication.go",
    "(h.Hint.ExpiresAt-h.Hint.IssuedAt)/2",
    "(h.Hint.ExpiresAt-h.Hint.IssuedAt)",
    "TestPublicationIsJournalledAndReducedBeforeAnyRelaySeesIt",
)

manager = (ROOT / "protocol/pkg/agentcarrier/credential_manager.go").read_text()
start = manager.index("func (m *CredentialManager) authority(")
end = manager.index("\nfunc ", start + 1)
authority = manager[start:end]
add(
    "credential-issuance-authority",
    "credential_manager.go",
    authority,
    authority.replace(
        "d, until, e := m.config.Verifier.VerifyDelegationUntil(ctx, m.config.Delegation, agenttransport.Relay)",
        "d,e:=agenttransport.DecodeDelegation(m.config.Delegation);until:=m.config.Now().Add(agenttransport.RefuseAfter)",
    ),
    "TestCredentialIssuerRefusesWrongKeyAndRevokedAuthority",
)

source = (ROOT / "protocol/pkg/agentcarrier/publication.go").read_text()
start = source.index("\tif !reuse {")
end = source.index("\n\ttargets :=", start)
block = source[start:end]
add(
    "publication-before-network",
    "publication.go",
    block,
    block.replace(
        'if e = p.store.write(routingName("current"), current); e != nil {',
        "if e = error(nil); e != nil {",
    ),
    "TestPublicationIsJournalledAndReducedBeforeAnyRelaySeesIt",
)

source = (ROOT / "protocol/pkg/agentcarrier/scheduler.go").read_text()
start = source.index("\t\tretry.After =")
end = source.index("\n\t\tresult, err :=", start)
block = source[start:end]
add(
    "retry-before-network",
    "scheduler.go",
    block,
    block.replace("if e = s.save(m); e != nil {", "if e = error(nil); e != nil {"),
    "TestTwoCopiesStopBeforeAThirdRelayAndJournalBeforeTransport",
)

add(
    "driver-deadline-wake",
    "scheduler.go",
    "next := r.Deadline",
    "next := uint64(1 << 62)",
    "TestRetryWakeNeverOutlivesDelivery",
)
add(
    "restart-saved-resolution-wake",
    "scheduler.go",
    "next = min(next, max(now, m.ResolveAfter))",
    "next = next",
    "TestRestartReportsThePersistedNoRouteRetry",
)
add(
    "unset-generation-is-not-a-deadline",
    "scheduler.go",
    "if m.NextGeneration != 0 && m.ResolvedGeneration != m.NextGeneration {",
    "if m.ResolvedGeneration == 0 || m.ResolvedGeneration != m.NextGeneration {",
    "TestFirstSealUnavailableKeepsThirtySecondRetry",
)
add(
    "generation-unavailable-retries",
    "scheduler.go",
    "if errors.Is(e, ErrUnavailable) || errors.Is(e, ErrNoRoute) {",
    "if errors.Is(e, ErrNoRoute) {",
    "TestDueGenerationUnavailableWaitsAndRecovers",
)
add(
    "due-resolution-keeps-generation-deadline",
    "scheduler.go",
    "if len(r.Generations) == 0 && (m.NextGeneration == 0 || now >= m.NextGeneration) {",
    "if m.NextGeneration == 0 || now >= m.NextGeneration {",
    "TestDueGenerationUnavailableWaitsAndRecovers",
)


add(
    "rotation-finalized-admission",
    "credential_manager.go",
    "if _, _, err := c.Verifier.VerifyDelegationUntil(ctx, c.Delegation, agenttransport.Relay); err != nil {",
    "if err := error(nil); err != nil {",
    "TestTransportRotationRequiresFinalizedAdmissionAndKeepsTheLane",
)
add(
    "rotation-refresh-grants",
    "credential_manager.go",
    "bytes.Equal(previousDelegation, m.config.Delegation) && previous.Until > seconds",
    "previous.Until > seconds",
    "TestTransportRotationRequiresFinalizedAdmissionAndKeepsTheLane",
)
add(
    "rotation-republish-hint",
    "publication.go",
    "sha256.Sum256(append(fingerprintBytes, p.lane.config.Delegation...))",
    "sha256.Sum256(fingerprintBytes)",
    "TestNewDelegationRepublishesEvenAnUnchangedReducedHint",
)
add(
    "lookup-remembers",
    "resolution.go",
    "return r.resolve(ctx, agent, contact, false)",
    "return r.resolve(ctx, agent, contact, true)",
    "TestLookupLeavesTheRouteCacheUnchanged",
)
add(
    "lookup-rewrites-a-cached-card",
    "resolution.go",
    "if keep && !bytes.Equal(route.CardPacket, p.Cards[cacheKey(raw)]) {",
    "if !bytes.Equal(route.CardPacket, p.Cards[cacheKey(raw)]) {",
    "TestLookupOfACachedPeerWithANewerCardWritesNothing",
)
add(
    "lookup-remembers-a-contact-hint",
    "resolution.go",
    "e := r.verify(cached, agent, contact.HintRecord, contact.CardPacket); e == nil {\n\t\tif keep {",
    "e := r.verify(cached, agent, contact.HintRecord, contact.CardPacket); e == nil {\n\t\tif true {",
    "TestLookupThroughAContactHintStoresNothing",
)
add(
    "lookup-remembers-a-directory-hint",
    "resolution.go",
    "e := r.verify(ctx, agent, raw, contact.CardPacket); e == nil {\n\t\t\tif keep {",
    "e := r.verify(ctx, agent, raw, contact.CardPacket); e == nil {\n\t\t\tif true {",
    "TestLookupLeavesTheRouteCacheUnchanged",
)
add(
    "cache-private-card",
    "resolution.go",
    "cards[key] = bytes.Clone(route.CardPacket)",
    "cards[key] = nil",
    "TestPrivateContactHintKeepsItsVerifiedCardAcrossResolution",
)
add(
    "accepted-ttl-cannot-grow",
    "scheduler.go",
    "m.TTL = min(m.TTL, ttl)",
    "m.TTL = ttl",
    "TestTTLIncreaseCannotExtendCopiesAlreadyAccepted",
)
add(
    "generation-minimum-interval",
    "scheduler.go",
    "max(uint64(600), ttl*4/5)",
    "(ttl*4/5)",
    "TestTinyTTLNeverForcesGenerationsMoreOftenThanTenMinutes",
)
add(
    "generation-eighty-percent",
    "scheduler.go",
    "ttl*4/5",
    "ttl",
    "TestTTLIncreaseCannotExtendCopiesAlreadyAccepted",
)
add(
    "schedule-retention",
    "scheduler.go",
    "now >= m.Deadline+uint64(KeyRetention/time.Second)",
    "now >= m.Deadline",
    "TestSchedulePruningWaitsForTheFullRetentionHorizon",
)


add(
    "issued-credential-retention",
    "credential_manager.go",
    "retire += 86400 + 300",
    "retire += 0",
    "TestCredentialPruningKeepsIssuedLanesThroughRelayRetention",
)


add(
    "same-second-hint-order",
    "publication.go",
    "issued = old.Hint.IssuedAt + 1",
    "issued = now",
    "TestPublicationOrdersSameSecondChangesAndPolicyAcrossDelegations",
)
add(
    "same-second-policy-order",
    "publication.go",
    "policyIssued = previous.Policy.IssuedAt + 1",
    "policyIssued = now",
    "TestPublicationOrdersSameSecondChangesAndPolicyAcrossDelegations",
)


add(
    "holder-seed-length",
    "credential_manager.go",
    "len(seed) != ed25519.SeedSize",
    "(false && len(seed) != ed25519.SeedSize)",
    "TestContactImportVerifiesPacketIssuerAdmissionAndRoute",
)


add(
    "hint-publication-final-deadline",
    "publication.go",
    "if e = pass.validAt(p.lane.config.Now()); e != nil {",
    "_ = pass; if e = error(nil); e != nil {",
    "TestPublicationEnforcesPassAfterItsLastBlockingStep/hint-freshness",
)
add(
    "hint-publication-object-expiry",
    "publication.go",
    "if e = pass.validAt(p.lane.config.Now()); e != nil {",
    "_ = pass; if e = error(nil); e != nil {",
    "TestPublicationEnforcesPassAfterItsLastBlockingStep/hint-expiry",
)
add(
    "policy-publication-final-deadline",
    "publication.go",
    "if e = pass.check(p.lane.config.Now()); e != nil {",
    "_ = pass; if e = error(nil); e != nil {",
    "TestPublicationEnforcesPassAfterItsLastBlockingStep/policy-freshness",
)
add(
    "owner-grant-return-deadline",
    "credential_manager.go",
    "if e := pass.check(now); e != nil {",
    "if e := error(nil); e != nil {",
    "TestOwnerGrantDoesNotEscapeAfterItsStorageWriteOutlivesAuthority",
)

add(
    "hint-expiry-is-not-revocation",
    "outbox.go",
    "return resolvedRoute{}, ErrNoRoute\n\t}\n\tif verified.Record",
    "return resolvedRoute{}, ErrPeerRevoked\n\t}\n\tif verified.Record",
    "TestHintExpiryDuringDescriptionWaitsForRepublication",
)
add(
    "hint-no-route-retries",
    "scheduler.go",
    "if errors.Is(e, ErrUnavailable) || errors.Is(e, ErrNoRoute) {",
    "if errors.Is(e, ErrUnavailable) {",
    "TestHintExpiryDuringDescriptionWaitsForRepublication",
)
add(
    "finalized-revocation-is-terminal",
    "outbox.go",
    "if errors.Is(err, agenttransport.ErrDelegationRevoked) {",
    "if false {",
    "TestOnlyFinalizedDelegationRevocationIsTerminal",
)
add(
    "directory-source-timeout",
    "resolution.go",
    "context.WithTimeout(ctx, r.sourceTimeout)",
    "context.WithTimeout(ctx, CallTimeout)",
    "TestRetiredRelaysCannotStarveDirectoryQueries",
)
add(
    "cached-card-discovery-budget",
    "resolution.go",
    "context.WithTimeout(ctx, 2*r.sourceTimeout)",
    "context.WithTimeout(ctx, 2*CallTimeout)",
    "TestSlowCachedCardCannotSpendDirectoryBudget",
)
add(
    "import-aged-resolution-pass-is-unavailable",
    "credential_manager.go",
    "if now.Unix() < 0 || !now.Before(fresh) {\n\t\treturn ErrUnavailable\n\t}\n\tfor _, url",
    "if now.Unix() < 0 || !now.Before(fresh) {\n\t\treturn ErrRefused\n\t}\n\tfor _, url",
    "TestContactImportAgedPassIsRetryable/resolution",
)
add(
    "import-aged-storage-pass-is-unavailable",
    "credential_manager.go",
    "if now.Unix() < 0 || !now.Before(fresh) {\n\t\treturn ErrUnavailable\n\t}\n\tif uint64(now.Unix()) >= until",
    "if now.Unix() < 0 || !now.Before(fresh) {\n\t\treturn ErrRefused\n\t}\n\tif uint64(now.Unix()) >= until",
    "TestContactImportAgedPassIsRetryable/storage-lock",
)

add(
    "resolver-test-genesis-bound",
    "resolution.go",
    "c.TestSingleRelay && !singleRelayTestNetwork(l)",
    "false",
    "TestSingleRelayExceptionStaysBoundToApprovedGenesis",
)
add(
    "publisher-test-genesis-bound",
    "publication.go",
    "c.TestSingleRelay && !singleRelayTestNetwork(l)",
    "false",
    "TestSingleRelayExceptionStaysBoundToApprovedGenesis",
)

add(
    "hint-expiry-persists-no-route",
    "scheduler.go",
    "noRoute := errors.Is(e, ErrNoRoute)",
    "noRoute := false",
    "TestHintExpiryDuringDescriptionWaitsForRepublication",
)


def execute(arguments):
    result = subprocess.run(
        arguments,
        cwd=ROOT,
        env={**os.environ, "GOWORK": "off"},
        capture_output=True,
        text=True,
        errors="replace",
        timeout=180,
        check=False,
    )
    return result.returncode, result.stdout + result.stderr


def main():
    names = [control[0] for control in CONTROLS]
    if len(names) != len(set(names)):
        raise RuntimeError("duplicate control name")
    code, output = execute(["go", "test", "-count=1", PACKAGE])
    if code:
        raise RuntimeError("baseline failed\n" + output)
    for name, file, old, new, test in CONTROLS:
        source = ROOT / "protocol/pkg/agentcarrier" / file
        text = source.read_text()
        if text.count(old) != 1:
            raise RuntimeError("nonunique anchor: " + name)
        changed = text.replace(old, new)
        if name == "hint-relays-only":
            changed += "\nfunc chosenUnusedRelays(raw []byte)[]string {p,e:=agentpacket.DecodeJSON(raw);if e!=nil{return nil};c,e:=agentpacketseal.DecodeKeyCard(p.Payload);if e!=nil{return nil};return c.Relays}\n"
        with tempfile.TemporaryDirectory(prefix="carrier-mutant-") as temp:
            replacement = Path(temp) / source.name
            replacement.write_text(changed)
            overlay = Path(temp) / "overlay.json"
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
        if (
            code == 0
            or "--- FAIL: " + test.split("/")[0] not in output
            or "[build failed]" in output
        ):
            raise RuntimeError(
                "control did not fail its named test: " + name + "\n" + output
            )
        print("RED " + name + ": " + test, flush=True)
    print(f"AGENTCARRIER_MUTANTS_OK: {len(CONTROLS)} controls")


if __name__ == "__main__":
    main()
