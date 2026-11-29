"""Evidence inventory: offline drills are never substituted for live assertions."""

RELAY = "./protocol/pkg/agentpacketrelay"
CARRIER = "./protocol/pkg/agentcarrier"
DAEMON = "./messenger/pkg/daemon"
MCP = "./messenger/pkg/mcpmessenger"
TRANSPORT = "./messenger/pkg/transport"
# Package, exact test, optional build tag. Missing/skipped tests are failures.
CHECKS = {
    "A3": [
        (RELAY, "TestV2ChainRevocationInvalidatesMailboxesAndHintsAtBothRelays", "")
    ],
    "A4": [(RELAY, "TestV2HTTPStoppedEndpointsBecomeUnavailableAt600Seconds", "")],
    "A5": [
        (RELAY, "TestV2HTTPClosedReadsAndNoV1Route", ""),
        (RELAY, "TestV2ReplayRestartFloorRollbackAndBounds", ""),
        (RELAY, "TestV2AppendedCredentialsShareDefaultLane", ""),
    ],
    "A6": [
        (RELAY, "TestV2HTTPLaneFloodLeavesContactReservation", ""),
        (RELAY, "TestV2HTTPTombstoneFloodSurvivesRestart", ""),
        (RELAY, "TestV2MaximalListingAndOversizeBug", ""),
    ],
    "A7": [(RELAY, "TestV2RevocationStopsDescendantsButKeepsStoredEnvelopes", "")],
    "A8": [
        (CARRIER, "TestTwoRealV2RelaysRecoverTheirSecondCopyAndAdmitOnce", ""),
        (CARRIER, "TestAcknowledgedDuringOutageNeverGetsASecondCopy", ""),
    ],
    "A9": [
        (TRANSPORT, "TestAPublicContactIsResolvedByAgentIDAlone", ""),
        (DAEMON, "TestFirstContactByAgentIDThroughTheHint", ""),
        (MCP, "TestResolveReportsTheDaemonsStandingAndOpensNothing", ""),
        (MCP, "TestSendReportsHeldOnlyFromTheRecipientsAck", ""),
    ],
    "A10": [(DAEMON, "TestRoomTestFourDaemonsWalkTheGate", "roomtest")],
    "A13": [(RELAY, "TestV2HTTPClosedReadsAndNoV1Route", "")],
    "A14": [
        (CARRIER, "TestTwoCopiesRetrySameEnvelopeAcrossRestart", ""),
        (CARRIER, "TestTTLIncreaseCannotExtendCopiesAlreadyAccepted", ""),
    ],
    "A15": [(CARRIER, "TestCredentialsCannotBePrintedOrMarshalled", "")],
    "A16": [
        (RELAY, "TestV2DirectoryRefusesPoisonedTimeAndSignature", ""),
        (RELAY, "TestV2RotatedOwnerCanReplaceFuturePolicyWithEarlierTimestamp", ""),
    ],
    "A18": [(RELAY, "TestV2DirectorySlotsConflictAndPersistence", "")],
}
SCENARIOS = {
    "relay": ["A3", "A4", "A5", "A6", "A7", "A8", "A13", "A14", "A15", "A16", "A18"],
    "first-contact": ["A9", "A15"],
    "mr1": ["A7", "A8", "A9", "A10", "A13", "A14", "A15"],
    "mr2": ["A8", "A10", "A13", "A14", "A15"],
}
LIVE = {
    "A3": "Policy-update transaction at one finalized checkpoint; both relays refuse owner/contact at 300 s; update immediately after pass then cut that relay's RPC proxy and refuse by 600 s; hints disappear.",
    "A4": "Cut only a relay's private RPC forwarder, never validators; after 600 s record 503 chain_unavailable for credentialed requests while stranger deposits continue.",
    "A5": "Record 401/403 closed reads, cross-relay and same-relay replay, rollback/high-water/restart cuts, lost/corrupt replay record refusals, full table and no eviction; measure 141/261 s bounds.",
    "A6": "64 loopback-bound clients flood stranger lane; 10000 Agent names hit global stranger share; tombstone cycle survives relay restart; contacts succeed and maximal listing stays <=81920 bytes.",
    "A7": "Revoke a contact at every hint relay and show stored ciphertext remains until ack; record refusal without destroying the retained copy.",
    "A8": "Stop one owned relay child mid-run; pending unexpired messages acquire second copy on return, exactly-once application; acknowledged messages never redeposit; both ACK stores drain.",
    "A9": "Host a has no application install or contact file: MCP resolve Agent ID via directory, send to host b, owner admits, reply in both directions; archive hints and MCP structured outcomes.",
    "A10": "Rebuild the application against the merged library; go list confirms agentcarrier and excludes carrierapi; redo M-R1/M-R2 with builtin transport, no chat carrier sockets.",
    "A13": "Snapshot relay store/logs/directory while holding copies, inspect only public metadata; all five retired V1 URL forms return 404 without leaking mailbox state.",
    "A14": "Measure 1 h test retention redeposit at 48 min and 3 h profile at 2 h 24 min; retain business deadline and exact generation/withdrawal times, not accelerated unit time.",
    "A15": "Search process argv, URLs, logs and snapshots using private exact canaries for seeds/credentials/proofs/lane/plaintext; relay holds only TLS key and no custody tool.",
    "A16": "Refuse UINT64_MAX and +301 s policies/hints; accept +300 s policy, revoke delegation, accept earlier fresh-owner policy; keep all timestamps and outcomes.",
    "A18": "Publish five positive-epoch delegations to two directories in different orders; exactly four live, fifth refused, no displacement; merge yields correct lane; expiry frees slot.",
}
MR1 = [
    "hint-only first contact and owner grant",
    "conversation both ways and verified ACK",
    "relay outage and second-copy repair",
    "offline recipient across redeposit and superseded generation",
    "older duplicate after newer event",
    "recipient crash before/after durable application",
    "evidence pull and renewed descriptor retry",
    "revocation, payload bounds and metadata/hygiene",
]
MR2 = [
    "authority on host a; members on host b in distinct private state dirs",
    "owner-signed create/add/join via local owner socket",
    "application fanout, epoch and transcript equality",
    "offline member beyond relay TTL and ordered catch-up",
    "multipart commit, future epoch, duplicate and equivocation refusals",
    "remove member: one removal notice, no later object",
    "room end, gap and retention with roomtest values recorded",
    "control: production build refuses roomtest-only settings",
]
RECORDS = [
    "local-messenger-relay-one-to-one-20261116.json",
    "messenger-relay-one-to-one-20261116.json",
    "local-messenger-relay-rooms-20261119.json",
    "local-messenger-relay-rooms-item20-20261120.json",
    "messenger-relay-rooms-20261120.json",
    "messenger-relay-rooms-card-20261120.json",
    "messenger-relay-rooms-end-20261120.json",
]
