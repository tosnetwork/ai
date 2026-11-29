"""Evidence inventory: offline drills are never substituted for live assertions."""

RELAY = "./protocol/pkg/agentpacketrelay"
CARRIER = "./protocol/pkg/agentcarrier"
DAEMON = "./messenger/pkg/daemon"
MCP = "./messenger/pkg/mcpmessenger"
TRANSPORT = "./messenger/pkg/transport"
AGENTTRANSPORT = "./protocol/pkg/agenttransport"
NATIVECORE = "./protocol/pkg/nativecore"
IDENTITY = "./messenger/pkg/identity"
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
    # A17 and A19 need a Registry v2 Agent with a positive authorization epoch
    # on the local chain; the offline drills never stand in for its transactions.
    "A17": [
        (AGENTTRANSPORT, "TestPolicyCyclesNeverResurrectOldEpoch", ""),
        (NATIVECORE, "TestFrozenRegistryEpochLifecycle", ""),
    ],
    "A19": [
        (AGENTTRANSPORT, "TestWithdrawalAndReadmissionAreScopedByEpoch", ""),
        (AGENTTRANSPORT, "TestBuilderRefusesFutureRegistryEpoch", ""),
        (AGENTTRANSPORT, "TestFinalizedSetBounds", ""),
        (NATIVECORE, "TestFinalizedWithdrawalConfirmsBothConcurrentOrderings", ""),
        (IDENTITY, "TestEndpointDelegationRequiresFinalizedEpoch", ""),
    ],
}
# Not phase-1 live evidence: A10 was removed (the retired application stays on
# an old pin) and A11/A12 are phase 2. They must not reappear here silently.
OUT_OF_SCOPE = {
    "A10": "removed from phase 1; the retired application stays on an old pin",
    "A11": "phase 2 direct path",
    "A12": "phase 2 direct path",
}
REGRESSIONS = {
    "room_mr2": [(DAEMON, "TestRoomTestFourDaemonsWalkTheGate", "roomtest")],
}
SCENARIO_REGRESSIONS = {"mr2": ["room_mr2"]}
OFFLINE_SCOPE = {
    "A13": {
        "classification": "partial_proxy",
        "covers": ["retired V1 route 404 responses"],
        "missing": [
            "relay store, log and directory metadata dumps while copies are held"
        ],
    },
    "A15": {
        "classification": "partial_proxy",
        "covers": ["credential non-marshalling"],
        "missing": [
            "log, argv, URL and filesystem private-canary search",
            "relay key and installed-tool inventory",
        ],
    },
    "A17": {
        "classification": "offline_drill",
        "covers": ["verifier epoch cycle", "frozen registry epoch lifecycle"],
        "missing": [
            "policy A -> B -> A and identical-bytes update transactions on a Registry v2 Agent",
            "relay refusal of the old delegation after each finalized update",
            "the no-epoch gap run: not reproducible, current tooling is Registry v2 only",
        ],
    },
    "A19": {
        "classification": "offline_drill",
        "covers": [
            "epoch-scoped withdrawal",
            "future-epoch builder refusal",
            "finalized set bounds",
        ],
        "missing": [
            "withdraw, re-add, epoch-bump and 384-bound transactions on a Registry v2 Agent",
            "registry contract tests in the node repository at the pinned commit",
        ],
    },
}
SCENARIOS = {
    "relay": ["A3", "A4", "A5", "A6", "A7", "A8", "A13", "A14", "A15", "A16", "A18"],
    "first-contact": ["A9", "A15"],
    "mr1": ["A7", "A8", "A9", "A13", "A14", "A15"],
    "mr2": ["A8", "A13", "A14", "A15"],
    "registry": ["A17", "A19"],
}
LIVE = {
    "A3": "Policy-update transaction at one finalized checkpoint; both relays refuse owner/contact at 300 s; update immediately after pass then cut that relay's RPC proxy and refuse by 600 s; hints disappear.",
    "A4": "Cut only a relay's private RPC forwarder, never validators; after 600 s record 503 chain_unavailable for credentialed requests while stranger deposits continue.",
    "A5": "Record 401/403 closed reads, cross-relay and same-relay replay, rollback/high-water/restart cuts, lost/corrupt replay record refusals, full table and no eviction; measure 141/261 s bounds.",
    "A6": "64 loopback-bound clients flood stranger lane; 10000 Agent names hit global stranger share; tombstone cycle survives relay restart; contacts succeed and maximal listing stays <=81920 bytes.",
    "A7": "Revoke a contact at every hint relay and show stored ciphertext remains until ack; record refusal without destroying the retained copy.",
    "A8": "Stop one owned relay child mid-run; pending unexpired messages acquire second copy on return, exactly-once application; acknowledged messages never redeposit; both ACK stores drain.",
    "A9": "Host a has no application install or contact file: MCP resolves an ai provider Agent by Agent ID via a directory relay, sends to host b, the owner admits, replies flow both ways; archive hints and MCP structured outcomes.",
    "A13": "Snapshot relay store/logs/directory while holding copies, inspect only public metadata; all five retired V1 URL forms return 404 without leaking mailbox state.",
    "A14": "Measure 1 h test retention redeposit at 48 min and 3 h profile at 2 h 24 min; retain business deadline and exact generation/withdrawal times, not accelerated unit time.",
    "A15": "Search process argv, URLs, logs and snapshots using private exact canaries for seeds/credentials/proofs/lane/plaintext; relay holds only TLS key and no custody tool.",
    "A16": "Refuse UINT64_MAX and +301 s policies/hints; accept +300 s policy, revoke delegation, accept earlier fresh-owner policy; keep all timestamps and outcomes.",
    "A18": "Publish five positive-epoch delegations to two directories in different orders; exactly four live, fifth refused, no displacement; merge yields correct lane; expiry frees slot.",
    "A17": "On a Registry v2 Agent: issue under policy A, update A -> B -> A and once with identical bytes; after each finalized update the old delegation is refused by both relays and VerifyDelegation.",
    "A19": "On a Registry v2 Agent: withdraw then re-add a digest in one epoch (refused, siblings verify); bump and re-add an old-epoch delegation (refused, check 4); craft and admit E+1 at E (refused), withdraw, bump, re-add; fill to the 384 bound.",
}
MR1 = [
    {
        "id": "mr1-01",
        "action": "hint-only first contact and owner grant",
        "assertion": "With no contact file supplied, the directory hint names the same sender Agent that appears in the receiver's one owner-granted contact.",
        "evidence": ["mcp-transcript.json", "hint-record.json", "owner-grant.json"],
    },
    {
        "id": "mr1-02",
        "action": "conversation both ways and verified ACK",
        "assertion": "Each of the two submitted event IDs, one per direction, has exactly one receiver application and one sender-verified business ACK.",
        "evidence": [
            "direct-events.json",
            "receiver-applications.json",
            "verified-acks.json",
        ],
    },
    {
        "id": "mr1-03",
        "action": "relay outage and second-copy repair",
        "assertion": "Every still-pending unexpired event sent during relay 2's outage has two retained copies after relay 2 returns, with its receiver application count still 1.",
        "evidence": [
            "relay-outage-times.json",
            "relay-store-snapshots.json",
            "receiver-applications.json",
        ],
    },
    {
        "id": "mr1-04",
        "action": "offline recipient across redeposit and superseded generation",
        "assertion": "After reconnecting beyond the redeposit time, the receiver applies each submitted event ID exactly once from the newest valid generation.",
        "evidence": ["generation-times.json", "receiver-applications.json"],
    },
    {
        "id": "mr1-05",
        "action": "older duplicate after newer event",
        "assertion": "Replaying the older event after the newer event leaves both receiver application counts unchanged.",
        "evidence": [
            "duplicate-submission.json",
            "applications-before.json",
            "applications-after.json",
        ],
    },
    {
        "id": "mr1-06",
        "action": "recipient crash before/after durable application",
        "assertion": "For each crash cut, the submitted event ID ends with exactly one durable receiver application and one verified business ACK.",
        "evidence": [
            "crash-cuts.json",
            "receiver-applications.json",
            "verified-acks.json",
        ],
    },
    {
        "id": "mr1-07",
        "action": "evidence pull and renewed descriptor retry",
        "assertion": "After the recorded evidence pull and descriptor refresh, the retry reaches one verified ACK without a second application of its event ID.",
        "evidence": [
            "evidence-pull.json",
            "descriptor-refresh.json",
            "receiver-applications.json",
            "verified-acks.json",
        ],
    },
    {
        "id": "mr1-08",
        "action": "contact revocation and retained ciphertext",
        "assertion": "Both relays refuse a post-revocation contact deposit as credential_revoked while retaining the pre-revocation ciphertext until its ACK.",
        "evidence": [
            "revocation-checkpoint.json",
            "deposit-refusals.json",
            "relay-store-snapshots.json",
        ],
    },
    {
        "id": "mr1-09",
        "action": "payload bounds",
        "assertion": "An envelope one byte above the advertised max_envelope_bytes is refused and creates no new relay envelope.",
        "evidence": [
            "relay-description.json",
            "oversize-refusal.json",
            "relay-counts-before-after.json",
        ],
    },
    {
        "id": "mr1-10",
        "action": "metadata and hygiene",
        "assertion": "Private-canary searches of held-copy dumps, logs, argv, URLs and relay files have zero forbidden matches, and the relay key inventory contains only its TLS key.",
        "evidence": [
            "metadata-dump-manifest.json",
            "canary-search-counts.json",
            "relay-inventory.json",
        ],
    },
]
MR2 = [
    {
        "id": "mr2-01",
        "action": "authority on host a and members on host b",
        "assertion": "Every installation's canonical state and socket paths are distinct, private, and beneath its assigned host root.",
        "evidence": ["installation-paths-and-modes.json"],
    },
    {
        "id": "mr2-02",
        "action": "owner-signed create/add/join via local owner socket",
        "assertion": "After create/add/join, the members' committed epoch and member-ID set equal the authority's owner-signed membership record.",
        "evidence": ["owner-decisions.json", "membership-records.json"],
    },
    {
        "id": "mr2-03",
        "action": "application fanout and transcript equality",
        "assertion": "All eligible online members have the same ordered submitted event IDs and transcript hash at the same committed epoch.",
        "evidence": ["submitted-events.json", "member-transcripts.json"],
    },
    {
        "id": "mr2-04",
        "action": "offline member beyond relay TTL and ordered catch-up",
        "assertion": "The member reconnecting after the recorded relay TTL recovers the expected event-ID sequence in order, each exactly once.",
        "evidence": [
            "offline-times-and-ttl.json",
            "expected-events.json",
            "recovered-events.json",
        ],
    },
    {
        "id": "mr2-05",
        "action": "multipart, future-epoch, duplicate and equivocation probes",
        "assertion": "Partial, premature, duplicate and conflicting probes do not change the committed room-state hash; one complete valid commit advances its epoch exactly once.",
        "evidence": ["room-probes.json", "committed-state-before-after.json"],
    },
    {
        "id": "mr2-06",
        "action": "remove a member",
        "assertion": "The removed member receives exactly one removal notice and zero subsequent application objects.",
        "evidence": ["removal-commit.json", "removed-member-inbox.json"],
    },
    {
        "id": "mr2-07",
        "action": "room end, explicit gaps and retention",
        "assertion": "Recipients record the same terminal event ID, and each deliberately missing retained interval is reported as an explicit gap rather than fabricated content.",
        "evidence": [
            "roomtest-settings.json",
            "room-end-records.json",
            "gap-responses.json",
        ],
    },
    {
        "id": "mr2-08",
        "action": "production control for roomtest-only settings",
        "assertion": "The production daemon's configuration check exits nonzero for each roomtest-only setting accepted by the tagged fixture.",
        "evidence": ["production-config-checks.json", "roomtest-settings.json"],
    },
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
