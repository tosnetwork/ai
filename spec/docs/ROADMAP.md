# TOS Service Protocol Implementation Roadmap

Messenger V2 phase 1 runs ai binaries only (owner decision 45). OpenFox stays
on its last ai pin, unsupported on V2 relays and outside the migration and
acceptance scope. V1 code removal does not migrate existing Registry v1 Agents or stop their
pinned services. PR 15 evidence uses fresh Registry v2 Agents and new deployment
paths (owner decision 47); there is no external-application prerequisite. Earlier
application delivery records below do not add a Messenger V2 gate.


This roadmap defines implementation order and acceptance gates. Product
priority is defined by `PRODUCT_STRATEGY.md`. Authority boundaries are defined
by `TOS_AGENTIC_INTERNET_OPERATION_ARCHITECTURE_V1.md` and `ARCHITECTURE.md`;
Agent and Capability transitions are defined by
`NATIVE_REGISTRY_STATE_MACHINES.md`.

No later gate may weaken an earlier authority or security invariant.

The Agent relay/sponsorship profile enables each service-mode/assurance-level
pair from current owner configuration and required capabilities. Prior
production deployment or a completed conformance campaign is not an enablement
gate. Portable finality proofs, rollback-resistant checkpoint high-water,
atomic terminal evidence/signing-epoch commitment and two independent Provider
failure domains remain necessary only for the corresponding portable-finality
or `autonomous-decentralized` claim, as defined by
`AGENT_GAS_SPONSORSHIP_AND_TRANSACTION_RELAY_V1.md`.

The historical Gates A--G below primarily measure the Native Registry and the
first software-work commerce profile. Their evidence remains valid for those
scopes, but none of those gates alone establishes completion of the root
Agentic Internet operation, propagation, messaging, group, publication, or
spam-resistance architecture.

## Status convention

- ✅ Complete: implemented and supported by repository evidence.
- 🟡 Partial: implementation or design exists, but the task or its acceptance
  evidence is incomplete.
- ⬜ Pending: not implemented, or no qualifying evidence was found.

## Root Gate O — Agentic Internet operations

Deliver:

- ⬜ frozen canonical Agent Operation Envelope, signature domains, replay
  identity, opcode namespace, extension rules, and bounded negative corpus;
- ⬜ independent codecs and verifiers;
- ⬜ direct message, mail, group, post, reply, revision, withdrawal, and
  content-reference profiles;
- ⬜ at least two independent Carrier paths for public operations and a local
  projection rebuild after one Carrier and its database are removed;
- ⬜ per-profile size, expiry, retention, fan-out, inbox, membership, fee,
  proof-of-work, bond, and local admission controls;
- ⬜ telemetry separating validity, admission, delivery, indexing, ranking,
  trust, authorization, and execution;
- ⬜ OpenFox policy gates for operation rate, tools, credentials, resources,
  spending, and owner approval; and
- ⬜ materially different applications composed without category-specific core
  opcodes or coordinator state machines.

Accept when two independent runtimes exchange multiple operation families over
two independent Carrier paths, remain resource-bounded under the adversarial
corpus, recover signed objects and finalized authority after a Carrier outage,
and demonstrate that AI interpretation cannot bypass deterministic owner or
custody policy.

**Gate status: ⬜ Pending.** Existing Messenger, Packet, Intent, Gift, Registry,
and settlement designs provide components, but the common envelope, opcode
registry, cross-profile admission model, independent Carrier evidence, and
cross-implementation conformance suite are not frozen or complete.

### 2026-08-15 protocol-domain migration

The repository and wire domain were renamed before production launch from the
pre-release names to TOS Service Protocol. The current identifier is
`tos_service_v1`, the protobuf package is `tos.service.v1`, and all current
media types and signature domains use `tos.service.*`.

This is intentionally a breaking reset. Protocol strings participate in
identifiers, signatures, manifest digests, Quote commitments, and execution
claims. Consequently, every deployment record created before this migration is
archived under `deployments/archive/pre-tos-service-v1/` and is historical
evidence only. It cannot satisfy a current Gate C, D, E, or F acceptance item.
No transaction hash, object ID, or settlement record may be relabeled as if it
were produced under `tos_service_v1`.

A gate is complete only when every delivery item and its acceptance condition
are complete. The final 2026-08-14 independent Gate B review evaluated
`spec/` commit `e72bab245a47b0f87a82977629cc03b1dfc64995`, `tos` commit
`a787cb02dd6bc386be053ab233d0581cc1a14ef3`, and `protocol/` commit
`7a21c070c1160fc0a4278e1a086c0682eb2d3d31`. It found no P0, P1, or P2,
confirmed the chain-time recovery remediation and crash-safe relay journal, and
independently reproduced the complete Native Registry TVM lifecycle matrix.
Gate C deployment evidence must continue to bind exact reviewed commits and
release hashes.

The current-domain Gate C deployment record is
`deployments/public-testnet-epoch7-gate-c-20261118.json` (epoch-7 public
testnet, 2026-11-18). The archived pre-migration record was published by
`spec/` commit `7a6cc02360e4cc8c2d95f80d433704cd72b0dc32`. Persistent validator JSON-RPC
configuration is in `tos` commit
`145bf7de195ac6105c630510ab51912f4b9e92ca`; the production quorum checker,
live-node transaction response compatibility, and diagnostic-only quorum error
detail are in `protocol/` commit
`6bb42b8968d4bbc374a89b7b61ea2c0e958d91ca`. These operational additions do
not change the frozen Registry BOC, action encoding, authorization, state
machine, or quorum decision rule reviewed at Gate B.

The pre-escrow Gate D design and test-evidence baseline is `spec/` commit
`11464a84d0dec985f22636a8a94b3770c0cc2418`, `tos` commit
`dc71dc8712f58e3d11ed973f4980ff6ae71de845`, and `protocol/` commit
`6bb42b8968d4bbc374a89b7b61ea2c0e958d91ca`. It freezes the first
software-work manifest and Accepted Quote encodings, records the finalized
Capability binding and test-only stablecoin deployment, and provides
`tosctl`-generated Ed25519 test identities. It intentionally makes no escrow,
Quote-acceptance, execution, Receipt, or settlement claim; the implementation
status below supersedes that historical baseline and must be bound to new exact
commit hashes before public deployment.

The shared Gate E execution-admission implementation is `protocol/` commit
`92d8d1f114f984c5a1348318f7859b564428a3b4` and `execution/` commit
`7456cc22c22cc5105c9fe5beac48a3513a91fb4c`. It adds canonical Accepted Quote
decode, finalized escrow/Agent/Capability verification, one atomic durable
purchase-intent record shared by transports, monotonic three-object finality
evidence, and official A2A JSON-RPC and MCP streamable-HTTP bindings. This is
implementation evidence, not the fresh external interoperability evidence
required to accept Gate E. **Retired with the escrow rail:** the escrow
execution Gate was removed in `protocol/` commit
`b9ad8e17c92532721ffca4fd7d2e639fbc586c53`, and the A2A and MCP bindings built
on it were removed in `execution/` commit
`0d0dfc22d357c04ef128e4d1f68fde7d09d43c5c`; execution on the Service Actor
rail is admitted by `execution/pkg/railgate`.

The production buyer funding boundary is `tos` commit
`d9d725534cb1a9120b1e49854b360c01f043c22a` and `protocol/` commit
`d1a845eb7808365a413106d075c7c6316be67e27`. The SDK validates one exact
`tosctl`-signed stablecoin funding message before acquiring its one-way
broadcast lease, then submits those same bytes without rebuilding or
re-signing. This closes the implementation item; fresh-buyer acceptance
evidence remains outstanding. The same-host three-validator rehearsal in
`deployments/archive/pre-tos-service-v1/local-gate-e-tosctl-buyer-funding-2026-08-15.json` additionally
proves that a `tosctl`-native V1R3 wc=0 buyer can fund the exact new escrow and
reach three-vote finalized funded state; it is not the complete public buyer
session and does not establish external independence.

Finalized buyer asset resolution is implemented in `protocol/` commit
`57f6429f2a0dc21b3292de8a27fa5d3a26255dd4`. It derives the exact buyer wallet
from the authenticated stablecoin master's wallet-code preimage and verifies
both accounts, balance, ownership, network genesis, strict-majority finality,
and a durable monotonic checkpoint. The live three-node result is attached to
the local Gate E buyer-funding record.

Direct buyer-side Native resolution and the full live Buyer SDK revalidation
are implemented in `protocol/` commit
`a18162af3df971af265bf101ae9d40396e3c1370`. The SDK reproduced the finalized
Capability/manifest binding, Quote commitment, deterministic escrow, buyer
stablecoin wallet, and funded amount from the three-node chain at checkpoint
`143512` without a gateway or another broadcast. This is integration and
idempotency evidence; the documented fresh-buyer acceptance session remains
outstanding.

The OpenFox autonomous orchestration implementation is recorded in
[`OPENFOX_AUTONOMOUS_MESSENGER_ECONOMY_PLAN.md`](OPENFOX_AUTONOMOUS_MESSENGER_ECONOMY_PLAN.md).
OpenFox `8d52b817`, `42268bd3`, and `ab356fc1` add bounded observe-only
finalized discovery and an opt-in policy-gated projection onto the existing
authoritative buyer journal. OpenFox `129ec08d`/`d3a64104` and
`protocol/` `284fc3a` pin autonomous `tosctl` executable identity,
execute the opened descriptor, pass pinned configuration by descriptor, scrub
ambient environment, and require production provider signer custody. Protocol
`3809bb7` supplies the reviewed prepare/sign/apply Capability and immutable
manifest publication command; `22eed2a` requires its private Gateway credential
to be operator-owned. These close local implementation items only;
the external Gate D/E parties and finalized live settlement evidence remain
mandatory.

Gateway-local Capability search is defined in `spec/` commit
`c3ed72086798275021e1a45964f3b7d6d9d3eb5c`, implemented in `protocol/`
commit `f3223ed7f9ceca54fd03298ce60aabd666b1e76c`, and exposed by `gateway/` commit
`2981f6484e5310d2176717649cf41c50828c99ab`. Every result freshly resolves finalized Registry state and keeps its
chain-selected version and manifest digest separate from explicitly local
manifest metadata and match score. Pagination is Capability-ID ordered, so no
gateway ranking becomes a cursor or protocol fact.

The public-interface discovery example is implemented by
`protocol/cmd/tos-service-discovery` at commit
`96bb82a3670270169650324a1c54397110b17e72`. It publishes, lists, searches,
and retrieves manifests only through authenticated Connect methods, reads its
credential from the environment, has no catalog-directory option, and is
covered by the full race/vet/build suite. No operator database edit or hidden
control service is part of the example.

The shared A2A/MCP public listener boundary is implemented in `execution/` commit
`97ef0cb31f598c298923f73b5959016603c54287`. The supported public constructors
require TLS 1.3, a strong constant-time-checked bearer credential, protected
certificate files, bounded request bodies/headers/concurrency/read time, and
default rejection of browser-origin requests. Optional client-CA configuration
enforces mTLS. This closes listener hardening; it is not fresh interoperability
or external operator evidence.

Local cross-transport acceptance is implemented in `execution/` commit
`2dcb7d9210f8163224459ee21644a7acc75e6636`. Official A2A JSON-RPC and MCP
streamable-HTTP clients connect to separate TLS 1.3 servers through the
hardened boundary. A2A claims and executes one purchase; the same Quote/escrow
submitted through MCP reaches the shared Gate but not the runner, yielding
exact counters `gate=2` and `runner=1`. This closes the local protocol-switch
replay test, not the fresh external interoperability requirement.

**Retired.** The A2A and MCP adapters, the shared public listener boundary
(`pkg/adapterhttp`) and the cross-transport acceptance test described in the
two paragraphs above were removed with the escrow rail in `execution/` commit
`0d0dfc22d357c04ef128e4d1f68fde7d09d43c5c`. They are history, not current
code or evidence. An MCP buyer adapter on the Service Actor rail is a Gate D
item, designed in `docs/MCP_BUYER_ADAPTER_V1.md` and implemented (ai #57 to
#91); section 4 states what is merged and what Gate D still needs.

## 1. Gate A — Registry protocol freeze

Deliver:

- ✅ clean `tos.service.v1` schema;
- ✅ network domain, identifiers, action cells, policies, and state cells;
- ✅ deterministic Agent and Capability registration vectors, including
  independently reproduced identifiers, addresses, action hashes, and BOCs;
- ✅ stable typed errors and a frozen cross-implementation negative mutation
  corpus; and
- ✅ explicit repository ownership.

Accept when two independent implementations reproduce every frozen registry
digest and reject all negative mutations.

**Gate status: ✅ Complete.** `nativecore` and the independent
`internal/referencecodec` implementation reproduce the frozen Agent and
Capability vector and reject every frozen negative mutation without sharing
protocol encoding code.

## 2. Gate B — Registry implementation assurance

Deliver:

- ✅ deterministic Agent and Capability accounts;
- ✅ complete state machines;
- ✅ live policy authorization;
- ✅ atomic Capability transfer;
- ✅ direct typed-state resolution;
- ✅ internal contract and `nativecore` review and remediation;
- 🟡 independent contract and `nativecore` security review, including the
  chain-time recovery preflight and crash-safe relay journal remediations;
- ✅ adversarial encoder, resolver, relay, mutation-corpus, release-hash,
  source-cleanliness, and recovery-policy-binding lifecycle checks; and
- ✅ independent full-lifecycle TVM emulator evidence covering every Agent and
  Capability transition, including negative and atomic-transfer cases.

Accept when the full lifecycle passes on a local chain, the exported code hash
matches frozen vectors, and independent review finds no unauthorized or partial
transition.

**Gate status: 🟡 Migration delta review pending.** Implementation, frozen
conformance, reproducible contract release, and full lifecycle tests pass under
the new domain. The prior independent review remains relevant to the unchanged
contract state machines, but Gate B requires a focused independent review of
the renamed domains, generated protobuf, vectors, and cross-repository imports
before it can be accepted for `tos_service_v1`.

## 3. Gate C — Public testnet authority

Deliver:

- ✅ reproducible contract build, frozen release BOC, code hash, release
  manifest, and two-build comparison;
- ✅ build/source separation that leaves generated `.fif` and embedded `.cpp`
  intermediates outside the source tree and verifies this invariant in CI;
- ✅ C++ consensus VM and Rust emulator `SHA256C` differential coverage using
  the same version-14 canonical snake vector;
- ✅ designated initial public-testnet ConfigParam 8 at global version 16 or
  later, which provides `PQCHECKSIG_MLDSA44` for ML-DSA-44 controller
  signatures (`NATIVE_REGISTRY_PUBLIC_TESTNET_GATE.md`, initial profile);
- ✅ current-domain public-testnet deployment record binding network domain, contract
  address, deployed code BOC, code hash, transaction, and exact source commit
  (`deployments/public-testnet-epoch7-gate-c-20261118.json`);
- ✅ current-domain three-validator strict-majority finalized
  resolution through the production typed-state resolver;
- ✅ wallet action signing and semantic confirmation, including exact action-hash
  confirmation and fee-payer destination, amount, body, and StateInit binding;
- ✅ registry typed-state checker with machine-readable three-endpoint quorum
  evidence; and
- ✅ recovery, transfer, former-owner rejection, and revocation drills on the
  designated initial public test network (epoch 7, designated by the owner
  2026-11-18; `deployments/public-testnet-epoch7-gate-c-20261118.json`).

Accept the initial profile when distinct controller keys register, update,
transfer, revoke, and resolve objects through validator-backed quorum without
trusting the reference gateway. Independent operators and public HTTPS are
required by Gates F and G.

**Gate status: initial profile accepted on the owner-designated epoch-7
network; the independent review of release `d3bb66d0` pending.** The epoch-7 record of
2026-11-18 deploys fresh objects and completes the quorum lifecycle under
`tos_service_v1`
(`deployments/public-testnet-epoch7-gate-c-20261118.json`). The owner
designated that network as the initial public test network for Gate C on
2026-11-18. The 2026-08-14 deployment
is archived pre-migration evidence and cannot establish authority for
`tos_service_v1`. The public SC-01/SC-02
Native Registry runs of 2026-11-07 (team memo STATUS 13.338) were
same-operator rehearsals on a public testnet that has since been halted
(STATUS 13.559); they are not deployment records and do not close any Gate C
item.

## 4. Gate D — First commercial lifecycle

This gate is the highest product priority after Registry assurance. It covers
one machine-checkable software-work profile only.

**Rail change (owner decision 2026-11-07).** The profile settles in native TOS
on the Service Actor contract (`docs/SERVICE_ACTOR_TVM_V1.md`,
`docs/SERVICE_ACTOR_SETTLEMENT_DESIGN.md`). Stablecoin escrow v2 is removed
from tos main and retired here. Items marked superseded below were delivered on
the escrow rail; their evidence is archived pre-migration history and is not
evidence for this gate.

Deliver on the Service Actor rail:

- 🟡 Service Actor contract change for D1 (ML-DSA-44 attestor), D3 (sweep
  returns the price to the caller) and D10 (request snapshot message) — merged
  on tos main (tosnetwork/tos#429, merge `fc5e7723e`) with its sandbox tests;
  the both-VM replay, gas and size measurements of the design's section 9 and
  an independent security review are not recorded;
- ✅ published Service Actor release manifest and code hash —
  `crypto/smartcont/tos-service-actor-v1.release.json` (tosnetwork/tos#430,
  `4f5307523`, merge `bb34c656c`), code hash
  `tvm-cell-sha256:0594f9a5743440f9c5f63913ab790c0ea6f4fd5c627d9962d63e09428e42aa0c`;
- ✅ vectors generated from contract execution for `NSM1`, `NSR1`, the
  Accepted Quote rail cell, `terms_hash`, SRP2, the request snapshot and key
  ids — produced by the tos sandbox from the release code, published as
  `test-vectors/service-actor-conformance-vectors.json` (#48), and reproduced
  byte for byte by `nativecore` from its identical testdata copy
  (`TestSpecServiceActorVectorsEqualTestdata` keeps the two equal) and by the
  independent `internal/referencecodec`;
- ✅ manifest key 21 vector and negative corpus —
  `test-vectors/software-work-manifest-v1-service-actor.json` (#48),
  generated by `nativecore` (`TestSoftwareWorkManifestServiceActorVector`) and
  reproduced by the independent
  `scripts/reproduce-software-work-manifest-v1-service-actor.py`, which
  `make spec-check` runs;
- 🟡 resolver for both verification procedures of the design's section 2.4 —
  implemented as `protocol/pkg/serviceactor` (`VerifyAdmission`,
  `VerifyExistingRequest`); not independently reviewed;
- 🟡 one v16 local-network lifecycle per terminal state (responded, refunded,
  swept) reconstructed by a second resolver — a same-host three-validator
  lifecycle covering all three terminal states is recorded in
  `deployments/local-service-actor-settlement-lifecycle-20261114.json`
  (`qualifies_as_public_acceptance: false`); reconstruction by a second
  resolver is not recorded;
- ✅ MCP buyer adapter, so that an MCP client can buy without an Agent
  runtime — designed in `docs/MCP_BUYER_ADAPTER_V1.md` (local stdio server
  without custody; payment only after a human confirms it from a separate
  custody account; a long-running buyer agent for delivery and refunds);
  implemented, with no human-confirmed purchase recorded (the one
  public-network run, below, used an automated confirmer). Merged on main (the adapter's pull requests from ai #57
  to #91, through merge `bde3b791`):
  - the custody-side agent core, the confirmer (`tos-service-buyer confirm`)
    and the refund duties;
  - the stdio MCP server (`tos-service-buyer-mcp`) with all nine tools: search
    and quote at one finalized checkpoint, from gateway and catalog sources
    (ai #81), and prepare, request-payment, withdraw, status, purchases,
    refund and result;
  - the Quote-carried provider key card, the relay carriage check, task
    delivery, relay polling and Receipt acceptance;
  - `tos-service-buyer agent`, and `tos-service-buyer init plan|apply` with
    its follow-ups (ai #80, #84: send deadlines and their margin, and the
    gateway and catalog flags);
  - the buyer's evidence export `tos-service-buyer evidence` and the
    third-party verifier `tos-service-verify` (ai #83,
    `docs/PURCHASE_EVIDENCE_V1.md`).

  - the bound on a Quote's lifetime and the search and quote rate limits
    (ai #85, merge `69feee99`); and
  - the end-to-end harness against an OpenFox provider on a local network
    (ai #91, merge `bde3b791`, `protocol/e2e/mcp-buyer/`).

  An agent-operated pilot used the adapter on the epoch-7 public test network
  on 2026-11-19 (ai #89, merge `1ddf88a1`;
  `deployments/public-testnet-epoch7-gate-d-agent-pilot-20261119.json`,
  verdict `AGENT_OPERATED_PILOT_PASSED`, `qualifies_as_gate_d: false`): the
  core team held all three roles and an automated policy, not a human,
  confirmed the payments. The buyer's user guide is
  `docs/MCP_BUYER_GUIDE.md`. No Gate D acceptance item is met by this work
  alone.
- ✅ MCP provider adapter, so that an MCP client can operate a provider node
  without OpenFox — implemented and accepted locally
  (`docs/MCP_PROVIDER_ADAPTER_V1.md`): the library prerequisites (ai #131),
  the provider agent and the confirmer (ai #132), and the MCP server
  `tos-service-provider-mcp` with its user guide `docs/MCP_PROVIDER_GUIDE.md`.
  Accepted locally on 2026-11-23
  (`deployments/local-agent-operated-provider-run-20261123.json`) with one
  developer account under the owner's waiver in section 12 of the adapter
  spec; not Gate D evidence. In that run of section 10.2 Claude Code and
  Codex each operated a provider and each bought, and the core team
  operated every role.

Token-rail settlement in USDC and USDT (owner decision 2026-11-24, team memo
STATUS 13.580, amended 13.583; design `docs/USDC_SETTLEMENT_V1.md`, whose
section 8 lists T1-T18). It adds a second rail beside the native one and does
not change this gate's acceptance rule:

- 🟡 T1 reported-transfer and balance-report bridge wallet — merged on tos
  main (tosnetwork/tos#512, merge `c447cf68d`); not deployed. No external audit gates it (owner decision
  2026-11-27; settlement design 4.7);
- 🟡 T2 ConfigParam 84 — merged on tos main (tosnetwork/tos#513, merge
  `e40d28737`); no value is proposed on any network;
- 🟡 T3 token-rail Service Actor — implemented in tosnetwork/tos#516
  (final head `7a32aa402944bb944a1c778197e491605f909df4`, code hash
  `4e797ecf…085a`; review record
  https://github.com/tosnetwork/tos/pull/516#issuecomment-7168420438, final
  non-author APPROVE at that head), with
  sandbox tests on both engines, measured gas and contract-execution vectors;
  not merged, released or deployed;
- 🟡 T6 normative specification — `docs/SERVICE_ACTOR_TOKEN_TVM_V1.md`; the T3
  vectors copied byte for byte to
  `test-vectors/service-actor-token-conformance-vectors.json` (provenance and
  digest in its `.source.json`, checked by
  `scripts/verify-service-actor-token-vector-copy.py`), reproduced
  independently with the negative corpus
  `test-vectors/service-actor-token-negative-v1.json` by
  `scripts/reproduce-service-actor-token-v1.py` (both in `make spec-check`);
  manifest key 20 token form, Accepted Quote schema 3, Receipt schema 2 and the
  Quote Proposal fields 18-19 specified, and refused on a native proposal by
  `nativecore.ParseServiceActorQuoteRail` (`ErrTokenRailFieldsOnNativeQuote`,
  also through `quoteexchange.Validate`). Pending: recopy at the merged release
  commit, and the production Go encoders, vectors and negatives of T7;
- ⬜ T4 `tosctl`, T5 test USDC, T7-T9 `ai` implementation,
  T10 live lifecycles, T11 relayer, T12 bridge production rollout, T14
  monitoring, T15-T18 USDT. There is no external audit or security review
  (owner decision 2026-11-27).

Delivered earlier:

- ✅ immutable software-work Capability manifest profile — canonical CBOR,
  bounds, positive vector, eight-case negative corpus, production Go encoder,
  and independent stdlib-only Python reproducer are frozen (that vector
  predates keys 20 and 21 of the current profile and is kept as history; the
  current profile's vector is the key 21 item above);
- ✅ deterministic Accepted Quote commitment, vector, and TOS transaction — the
  TVM cell, exact tUSDT identity, typed transport, execution authorization,
  escrow and dispute preimages, production encoder, independent vector, and
  finalized public escrow StateInit are recorded; *(superseded by the Service Actor rail; the escrow rail is retired)*
- ✅ exact endpoint and execution-signer binding — Capability version `1.1.0`
  and the finalized Accepted Quote bind the typed transport and execution
  authorization commitments;
- ✅ test-only TOS-network stablecoin deployment with exact master-contract
  identity, six-decimal metadata, controlled wc=0 buyer wallet, reproducible
  code hashes, and three-endpoint state evidence; *(superseded by the Service Actor rail; the escrow rail is retired)*
- ✅ TOS-network stablecoin escrow with bounded native TOS network fees — the
  fixed-price contract and frozen `0.1 TOS` wallet-call budget are implemented,
  emulator-tested, and deployed as the finalized Accepted Quote StateInit; *(superseded by the Service Actor rail; the escrow rail is retired)*
- ✅ isolated compilation, deterministic emulator tests, and reproducible-build
  execution for the frozen escrow BOC; *(superseded by the Service Actor rail; the escrow rail is retired)*
- ✅ canonical Receipt binding input, toolchain, result, artifacts, evidence,
  provider, and charged amount;
- ✅ objective fixed-price release and timeout-refund transfer initiation,
  including replay-blocking pending states and initial-wallet bounce recovery; *(superseded by the Service Actor rail; the escrow rail is retired)*
- ✅ narrowly defined dispute evidence where an automatic outcome is
  impossible — V1 freezes an objective no-arbiter policy and exact evidence
  preimage rather than introducing a gateway-controlled decision maker;
- ✅ content-addressed artifact delivery — bounded immutable storage,
  deterministic report/artifact construction, tamper detection, exact
  manifest-to-executor mapping, and crash-safe at-most-once execution are
  implemented; the reproducible Go 1.26.5 OCI toolchain is frozen at index
  digest `sha256:9624bca74096f810c5b24e489521dde124fadcfa1808581648b38bdc1ba1b105`,
  two builds were byte-identical, and its live containerd workspace
  conformance passed; and
- ✅ independently resolvable Quote, escrow, Receipt, and settlement — one
  finalized 25,000,000 atomic `tUSDT` software-work transaction, its immutable
  artifact and report, the provider-wallet credit, and matching escrow state
  from three validator-backed endpoints are recorded in
  `deployments/archive/pre-tos-service-v1/initial-public-testnet-paid-software-work-2026-08-14.json`. *(superseded by the Service Actor rail; the escrow rail is retired)*

Accept when a buyer outside the core development team pays an independent
provider on a public TOS network and another resolver reconstructs the complete
history without a private gateway database.

Do not block this gate on general marketplace ranking, generalized arbitration,
multiple verticals, cross-chain support, or per-message settlement.

**Gate status: 🟡 Service Actor contract merged and released; team-operated
public-chain runs recorded; independent external acceptance pending.** The
settlement rail
changed to the Service Actor on 2026-11-07. The contract change is merged
(tos `fc5e7723e`, #429) and released (#430, code hash `0594f9a5…`); the
remaining items are listed above. Two team-operated runs on the epoch-7
public test network are recorded: the rehearsal of 2026-11-18
(`deployments/public-testnet-epoch7-gate-d-rehearsal-20261118.json`) and the
agent-operated pilot of 2026-11-19
(`deployments/public-testnet-epoch7-gate-d-agent-pilot-20261119.json`). Both
state `qualifies_as_gate_d: false`; the external acceptance is still
pending. The public Service Actor run of 2026-11-07
(case `scsa`, team memo STATUS 13.353) was a same-operator rehearsal with the
discovery catalog and quote transport as local stand-ins, on a public testnet
that has since been halted (STATUS 13.559); it is not Gate D evidence.
The escrow-rail summary that follows is archived history:
Accepted Quote primitives, the test-only `tUSDT` asset recorded in
`deployments/archive/pre-tos-service-v1/initial-public-testnet-tusdt-2026-08-14.json`, the fixed-price
escrow, canonical Receipt, objective transfer transitions, reproducible BOC,
and finalized typed escrow-state resolver now exist. The archived same-host
transaction proves the pre-migration implementation only. A fresh
`tos_service_v1` Capability, Quote, escrow, Receipt, and settlement must be
recorded before the external buyer/provider/resolver acceptance session.

## 5. Gate E — Developer usability and protocol adapters

Deliver:

- ✅ provider SDK and deployment template — the first Go publication SDK and
  dedicated private-containerd template are implemented; a fresh same-host
  provider identity and Capability were published with newly generated
  controller custody and real signed Native actions, recorded in
  `deployments/archive/pre-tos-service-v1/local-gate-e-fresh-native-publication-2026-08-15.json`; an
  externally operated provider onboarding session is still required;
- ✅ buyer SDK and wallet budget flow — canonical purchase preflight and the
  crash-safe bounded funding journal and production `tosctl` stablecoin sender
  are implemented and have been revalidated end to end against live finalized
  state; a fresh same-host buyer used new custody to purchase the newly
  published software-work Capability for 25,000,000 atomic `tUSDT`, recorded
  in `deployments/archive/pre-tos-service-v1/local-gate-e-fresh-buyer-purchase-2026-08-15.json`; its
  canonical Receipt subsequently authorized the exact 25,000,000-atomic
  settlement at a later finalized checkpoint; an externally operated buyer
  working session remains;
- ✅ minimal finalized-state Capability index and manifest retrieval — the
  bounded derived catalog, fresh-finality listing, canonical content store,
  protobuf service, and gateway handlers are implemented; a clean public
  same-host deployment published, searched, and retrieved the fresh
  Capability exclusively through the public Connect API without catalog file
  edits, recorded in
  `deployments/archive/pre-tos-service-v1/local-gate-e-fresh-buyer-purchase-2026-08-15.json`; a second
  same-host Gateway with separate storage and credentials correctly returned
  no result before provider publication and independently retrieved the exact
  manifest afterward, recorded in
  `deployments/archive/pre-tos-service-v1/local-gate-e-role-isolated-simulation-2026-08-15.json`; an
  independently operated cross-gateway retrieval test remains;
- ⬜ A2A task and result adapter — **retired**: the adapter below was built on
  the escrow execution Gate and removed with the escrow rail in `execution/`
  commit `0d0dfc22`; no A2A adapter exists on the Service Actor rail. The
  retired implementation: the official A2A 1.0 Go types, exact
  request/result mapping, shared production finalized-chain execution Gate,
  synchronous JSON-RPC server binding, and negative tests were implemented;
  the public listener and local cross-transport single-execution test were
  complete; a fresh funded purchase was admitted from a strict-majority
  finalized chain view and executed through the public TLS transport in
  `deployments/archive/pre-tos-service-v1/local-gate-e-live-chain-adapter-acceptance-2026-08-15.json`;
- ⬜ MCP tool adapter — **retired**: the provider-side tool below was built on
  the escrow execution Gate and removed with the escrow rail in `execution/`
  commit `0d0dfc22`; an MCP buyer adapter on the Service Actor rail is a
  Gate D item, designed in `docs/MCP_BUYER_ADAPTER_V1.md` and partly
  implemented (section 4). The retired implementation: official MCP
  2026-07-28 typed tool registration,
  committed input/result mapping, shared production finalized-chain execution
  Gate, stateless streamable-HTTP binding, and negative tests were implemented;
  the public listener and local cross-transport single-execution test were
  complete; replaying the same live funded purchase after its A2A execution
  reached the shared chain Gate but never the runner, as recorded in
  `deployments/archive/pre-tos-service-v1/local-gate-e-live-chain-adapter-acceptance-2026-08-15.json`;
- ⏸ optional x402 payment-negotiation adapter — deliberately deferred until
  Gate F demonstrates recurring buyer demand. `docs/X402_ADAPTER_DECISION.md`
  forbids a parallel facilitator-owned settlement path and limits any future
  adapter to representation over the existing finalized TOS escrow lifecycle;
- ✅ gateway-local search with chain-derived fields kept separate; and
- ✅ examples that require no operator database edits or hidden control service.

Accept when a new provider publishes and sells the software-work Capability and
a new buyer purchases it using public documentation in one working session.

Adapters must map into the same Agent, Capability, Accepted Quote, Receipt, and
chain-reference objects. They cannot create parallel protocol facts.

**Gate status: 🟡 Engineering migration complete except the retired adapters;
current-domain live and external acceptance pending.** Unit and race tests
pass under the new imports and domains. The A2A and MCP adapters and their
cross-transport test were retired with the escrow rail (`execution/`
`0d0dfc22`), so no Gate E protocol adapter is currently implemented (the MCP
buyer adapter of section 4 is a Gate D item); the buyer and
provider onboarding runbooks still describe the escrow rail and await a
Service Actor rewrite. The archived same-host role-isolated
run is pre-migration evidence. A fresh current-domain live session must precede
the independently operated provider and buyer acceptance sessions.

## 6. Gate F — Open gateway and market evidence

Deliver:

- ✅ gateway discovery document — `docs/GATEWAY_DISCOVERY_V1.md` freezes the
  bounded `/.well-known/tos-service.json` locator and its non-authority,
  expiry, failover, downgrade, credential, and SSRF rules; `gateway/` commit
  `657bd4a` implements the explicit-origin well-known response without trusting
  request forwarding headers, and `protocol/` commit `4e7b45c` adds strict
  client validation with bounded reads, authority-domain matching, redirect
  rejection, HTTPS enforcement, address filtering, and DNS-pinned dialing;
- ✅ interoperable search and Quote Proposal exchange —
  `docs/GATEWAY_FEDERATION_V1.md` freezes authority-neutral client-side search
  composition and content-addressed manifest failover; `protocol/` commit
  `ec145a9` implements bounded multi-Gateway aggregation, source preservation,
  malformed peer isolation, and exact-digest retrieval. `protocol/` commit
  `aedc832` adds the `RequestQuoteProposal` wire method and strict complete-
  preimage validator; `gateway/` commit `1e2a812` adds the authenticated provider
  source boundary and rejects conflicting packages. `protocol/` commit
  `6a9582d` constructs packages only from freshly finalized provider-owned
  Capability state, and `gateway/` commit `7f88298` loads bounded commercial policy
  from owner-private files. Two isolated local Gateways returned independently
  validated packages and Gateway B continued after Gateway A stopped, recorded
  in `deployments/archive/pre-tos-service-v1/local-gate-f-federated-quote-conformance-2026-08-15.json`;
- ✅ canonical error and retry semantics — `docs/PUBLIC_ERRORS_V1.md` freezes
  codes `2300..2308`, Connect mappings, bounded backoff, fail-closed parsing,
  and mandatory resolution after ambiguous mutations. `protocol/` commit
  `5c091f9` implements creation/parsing and private Native classification;
  `gateway/` commit `7a0b58f` applies it to every public Gateway boundary and
  verifies detail survival across the Connect wire;
- ✅ pre-acceptance routing and post-acceptance failover rules —
  `docs/SAFE_HANDOFF_V1.md` froze the portable boundary for escrow version 1
  (retired with that escrow on 2026-10-05); the production
  verifier reconstructs Quote, Accepted Quote, Receipt, and settlement intent
  solely from owner-held inputs and finalized escrow, covers funded and
  release-pending recovery, and fails closed on every authority boundary. The
  `native-safe-handoff-check` CLI that emitted quorum-bound external evidence
  with zero Gateway inputs was removed with escrow version 1 (`protocol/`
  commit `3a4ceca9`) and is not in this repository yet for the current rail;
- 🟡 public relay, resolver, Quote, and Receipt conformance tests — local relay
  and resolver tests exist; public Quote conformance and portable Receipt
  conformance now exist locally. `protocol/` commits `f000e6d` and `b83515b`
  added the strict bundle packer, quorum checker, and parser negative tests
  (removed with escrow version 1 in `3a4ceca9`);
  `spec/` commits `92129a5` and `e0ea5c6` publish the template and operator
  runbook. The live two-process failover rehearsal is recorded in
  `deployments/archive/pre-tos-service-v1/local-gate-f-safe-handoff-conformance-2026-08-15.json`.
  An independently operated public Receipt session still does not exist;
- ⬜ at least two independently operated gateways;
- ⬜ at least three independently operated providers; and
- ⬜ at least ten useful, purchasable Capabilities in the proven profile.

Accept when either gateway can disappear at every safe handoff point without
loss of identity, ownership, accepted terms, artifacts, Receipt, or settlement,
and buyers outside the core team demonstrate recurring paid use.

**Gate status: ⬜ Not accepted.** Multi-operator deployment and recurring paid-use
evidence do not exist. All remaining Gate F work is external acceptance, not
unimplemented protocol engineering.

## 7. Gate G — Production readiness

Deliver:

- ⬜ independent contract and protocol audits;
- 🟡 production key custody, wallet recovery, and bounded spending policy —
  operational baseline is defined in `docs/PRODUCTION_READINESS_RUNBOOK_V1.md`;
- 🟡 endpoint diversity and finality incident procedures — runbook baseline
  exists; multi-operator exercise remains;
- ⬜ load, storage, denial-of-service, and fee-budget evidence;
- ⬜ TOS-network stablecoin accounting and operator compliance controls — for
  the token rail, the bridge production rollout (T12) and the per-asset
  monitoring (T14) of `docs/USDC_SETTLEMENT_V1.md` section 8;
- 🟡 monitoring for code, state, quorum, finality, and economic divergence —
  required signals and stop-the-line rules are defined in the runbook;
- 🟡 reproducible releases and signed deployment artifacts — repository-level
  reproducibility exists; production signing and release ceremony remain; and
- 🟡 operator runbooks for degraded and emergency states — baseline published
  in `docs/PRODUCTION_READINESS_RUNBOOK_V1.md`.

Accept only after a multi-operator exercise completes discovery, Quote
acceptance, paid software execution, Receipt checking, settlement, gateway
failure, provider failure, endpoint disagreement, refund, and client recovery.

**Gate status: 🟡 Operational baseline drafted; production acceptance pending.**
The runbook closes the documentation/design gap, but independent audits,
production custody, endpoint diversity, load/DoS evidence, accounting evidence,
signed release ceremony, and the multi-operator exercise remain.

## 8. Expansion gate

Data APIs, model inference, GPU markets, provider composition, payment channels,
additional assets, and additional networks are eligible only after Gate F shows
recurring paid demand. Each expansion needs a measurable customer outcome and
must reuse the existing authority objects.

**Status: ⬜ Locked.** Gate F has not demonstrated recurring paid demand.

### 8.1 Incubation designs

An incubation design may be drafted and reviewed before its gate opens, so that
the authority and reuse questions are settled early. It carries no gate status,
consumes no gate capacity, and may not be cited as acceptance evidence for any
gate item.

- [Decentralized Agent-Native Messenger V1](AGENT_NATIVE_MESSENGER_V1.md)
  describes an off-chain OpenFox-to-OpenFox messaging plane over the existing
  DHT, ADNL, RLDP, Overlay, and TOS Sites
  primitives, reusing finalized Agent identity, delegation digests, and the
  Quote, escrow, Receipt, and settlement objects rather than introducing a
  second authority. **Status: 🟡 Incubation implementation in progress.** M0
  primitives, reviewed cryptographic suites, daemon-owned Contact Descriptor
  discovery, and an AgentID-first OpenFox proactive-send boundary now have
  repository implementation and tests. A `.tos` input is resolved once to a
  finalized canonical AgentID; the alias never becomes messaging, session,
  routing, authorization, commerce, or receipt authority. On the direct
  transport, the current proactive path still requires an operator-established
  direct route/session, and live arbitrary first-contact transport plus the
  M0-R reachability evidence remain incomplete. Over the Agent Packet relays
  ([`MESSENGER_RELAY_CARRIAGE_V1.md`](MESSENGER_RELAY_CARRIAGE_V1.md)), first
  contact (by contact file in M-R1, by invite in M-R2), one-to-one chat (M-R1)
  and private rooms (M-R2, accepted 2026-11-20) are accepted on relays and a
  test chain the core team operated (`qualifies_as_public_acceptance: false`
  in every record). This
  status is incubation evidence only: it does not open the
  expansion gate, reorder Gate D--F work, or establish product acceptance.
  Mailbox Relay and attachment storage service profiles remain expansion work
  under this gate and inherit the lock above.
- [Agent Packet Relay V1](AGENT_PACKET_RELAY_V1.md) defines an
  end-to-end-encrypted store-and-forward Carrier for exact signed Agent
  Packets: HPKE (MLKEM768-X25519, HKDF-SHA256, AES-256-GCM) to a recipient key
  published in a signed Encryption Key Card, deposited at a relay the recipient
  names, deleted only with an acknowledgement secret carried inside the
  ciphertext. The relay has no keys, no chain access and no authority; inner
  packets are verified against finalized state exactly as on every other
  Carrier. **Status: ⬜ Design, reference codec, frozen vectors, relay program
  and Go client library.** The relay daemon (`tos-service-packet-relay`) and
  client (`protocol/pkg/agentpacketrelay`) exist with single-host tests. The
  OpenFox client exists, and team-operated two-host and one-relay-down sales
  are recorded in `AI_SERVICE_PROVIDER_IMPLEMENTATION_STATUS.md`. A second
  independent implementation of the corpus and the live adversarial and quota
  evidence of its section 12 do not exist. It supplies no gate evidence until
  that evidence exists against independent deployments.
- [Messenger Transport V2](MESSENGER_TRANSPORT_V2.md) is the successor
  carrier design: relay-first store-and-forward with an optional direct ADNL
  upgrade gated by the M0-R measurements, credentialed relay mailboxes whose
  Ed25519 transport key is delegated by the finalized Agent and re-checked
  against finalized state, stranger and contact quota lanes, signed
  reachability hints in relay directories, and a carrier library run by
  `tos-messengerd` with an MCP server, so Agents without OpenFox can chat. A V2
  relay reads finalized state (read only, no keys, no authority). Until a
  registry change adds a per-Agent authorization epoch and a
  withdraw-delegation action, it is limited to test networks. **Status:
  🟡 Delegation boundary implemented; transport not accepted.** The
  delegation codec and finalized verifier have frozen vectors and synthetic
  epoch/cache tests (`protocol/pkg/agenttransport`). Production configuration
  refuses; registry epoch support, the other transport surfaces and live
  evidence remain absent. It supplies no gate evidence.
- [Agent Intent Exchange V1](AGENT_INTENT_EXCHANGE_V1.md) defines a generic
  signed bulletin and Agent-to-Agent negotiation layer. A small signed
  Discovery Card exposes coarse category, keyword, approximate value, time,
  region, and fulfillment fields so OpenFox can filter cheaply before fetching
  detail for AI interpretation. Deterministic owner policy controls contact,
  execution, disclosure, and payment. Discovery does not require a new schema
  per business category or mandatory escrow. Trusted Gifts, direct transfers,
  TOS escrow, and external settlement remain explicit adapter choices with
  different evidence. **Status: 🟡 Implementation-complete release candidate;
  external production acceptance pending.** The frozen reference schema,
  production codec, independent reference verifier, generic OpenFox
  coordinator, and local conformance evidence are available. Independent
  public Carrier operation, public-network acceptance, and any selected
  settlement profile's external gates remain incomplete. This
  release-candidate profile does not open or reorder Gate D--G, and its optional
  Paid Demand escrow profile remains subject to every existing commercial-rail
  gate.
- [Agent Trusted Capability and Owner Control V1](AGENT_TRUSTED_CAPABILITY_AND_OWNER_CONTROL_V1.md)
  defines portable executable-artifact, admission, promotion, revocation,
  report, owner-projection, device-session, and command evidence for Agent
  runtimes. **Status: ⬜ Design candidate with coordinated implementation
  surfaces; formal Phase 0, Gate S, and Gate M have not passed.** Machine
  schemas and registries, exact local vectors, a code-independent reference
  verifier, a production codec, and bounded runtime enforcement surfaces now
  exist as recorded in the
  [implementation report](AGENT_TRUSTED_CAPABILITY_AND_OWNER_CONTROL_V1_IMPLEMENTATION.md).
  Source presence and local tests do not release the profile: two independent
  reproductions, the complete release corpus and claim evidence, Gate S,
  physical Web/iOS/Android Gate M evidence, independent operation, and formal
  campaign acceptance remain missing. It receives no Gate D--G credit and
  cannot enable a capability unsupported by the current released tuple.
  Earlier campaign runs are diagnostic input; formal reruns follow the
  profile's Phase 0--3, Gates S/M, and Campaigns 1--6. No catalog, model,
  report, projection, UI, or campaign result becomes authority.
- [Decentralized Agent Gas Sponsorship and Transaction Relay V1](AGENT_GAS_SPONSORSHIP_AND_TRANSACTION_RELAY_V1.md)
  defines an optional supply-Intent and generic-Agreement profile for ordinary
  native-TOS top-up and byte-exact submission of an already authorized client
  transaction. It introduces no relayer registry, shared market database,
  global action head, privileged Gateway, or chain opcode. **Status: 🟡
  Incubation release candidate.** Normative objects, schema, frozen vectors,
  and an independent reference verifier exist. Service modes are orthogonal to
  `trusted-local`, `authorized-single-provider`, and
  `autonomous-decentralized` assurance levels. Relay selects
  `validator_finality` or lower `provider_corroborated` independently from
  sponsorship's `validator_finality` or lower `client_corroborated`. The
  released direct path may enable immediately when the complete current tuple
  passes: network, transaction-profile URI/digest, `payment.direct` action
  kind, mode, assurance, selected relay and sponsorship class/profile,
  sponsorship release profile, and owner policy. Missing, stale, substituted,
  or unknown dependencies fail only that exact tuple closed. The current TOS
  RPC source is lower-assurance only and cannot support an
  `autonomous-decentralized` claim. Autonomous service requires validator
  finality for every selected component plus its currently configured
  independent Providers, portable verification, rollback-resistant state, and
  mode-specific recovery. Production deployment, transaction count, campaign,
  certification, and calendar age are quality evidence only and are never
  enablement inputs. Sponsorship remains single-route after admission in V1,
  while autonomous `relay_exact` has the released route successor. Missing
  strongest-level capabilities do not block a separately supported lower-
  assurance tuple. This profile does not open or reorder Gate D--G and cannot
  by itself supply root-gate acceptance evidence.
- [Decentralized Agent Guarantor Service V1](AGENT_GUARANTOR_SERVICE_V1.md)
  defines an optional profile for a third-party Agent to assume a bounded
  contingent payment obligation over exact obligations in another Agreement.
  It reuses ordinary signed Intents, generic Agreement authorization,
  Messenger carriage, replaceable Carriers, stable action identities, and
  selected settlement/collateral Adapters. It introduces no global Guarantor
  registry, canonical market head, industry-specific root opcode, consensus
  change, or TOS-operated claims authority. **Status: ⬜ Pre-freeze incubation
  design; expansion gate locked.** Generic Intent observation may continue, but
  no Guarantor-profile conformance or side-effecting assurance tuple may enable
  before the expansion gate opens and the profile's schema, verifier, authority,
  and Adapter prerequisites are released. Campaign and local-network evidence
  motivate the design but do not establish acceptance or reorder Gates D--G.
- [TOS Edge CDN Architecture V1](EDGE_CDN_ARCHITECTURE_V1.md) defines a standard
  HTTP CDN backed by an open market of verified Provider and Worker Agents.
  Customer→Provider and Provider→Worker purchases remain separate; the
  Scheduler, DNS, cache index, traffic logs and dashboards remain replaceable
  non-canonical state; high-frequency delivery is aggregated off-chain into
  bounded evidence windows. **Status: 🟡 Incubation architecture only.** The
  canonical profiles, Worker/Scheduler implementation, metered settlement,
  independent operators and live customer evidence do not exist. It consumes
  no gate capacity and remains locked behind Gate F recurring-use acceptance.

## 9. Work ordering rules

- Registry mutations require finalized typed-state authority first.
- The first commercial lifecycle precedes broad marketplace features.
- Execution follows a finalized Service Actor `call` under the Accepted Quote.
- Settlement follows Receipt checking.
- Convenience projections follow typed-state decoding.
- Adapters follow one working direct protocol path.
- Open federation follows one conforming gateway and one real transaction path.
- Off-chain Agent packets require finalized sender/recipient identity and
  replay protection; transport discovery never becomes semantic authority.
- Incubation designs may be written before their gate opens, but they never
  reorder gate work and never supply gate evidence.
- Expansion follows recurring paid use.

## 10. Immediate work

1. ✅ Close the independent Registry contract and `nativecore` audit — the
   final 2026-08-14 review found no P0, P1, or P2 and accepted the chain-time,
   atomic slot-intent, and broadcast-lease remediations.
2. ✅ Produce independent full-lifecycle TVM emulator evidence for every Agent
   and Capability transition — the final review independently reproduced the
   ten-test Agent/Capability matrix with no unauthorized or partial transition.
3. ✅ Add a Capability registration vector and second vector implementation.
4. ✅ Freeze and continuously reproduce the Registry BOC, code hash, release
   manifest, negative corpus, and clean source/build boundary.
5. ✅ Deploy the frozen Registry code to the operator-designated initial public
   TOS testnet and publish the complete deployment record.
6. ✅ Implement wallet-native action signing and exact semantic confirmation.
7. ✅ Record the complete finalized Agent and Capability lifecycle and resolve
   it through three validator-backed JSON-RPC endpoints with quorum two.
8. 🟡 **Active Gate D workstream:**
   1. ✅ freeze the bounded software-work manifest schema, canonical byte
      encoding, media type, digest rule, positive vector, and negative corpus;
   2. ✅ implement the manifest in `spec/`, `protocol/`, and one
      independent vector implementation, then bind its digest to a Capability
      version on the initial public test network — the non-revoked Capability
      and three-endpoint evidence are recorded in
      `deployments/archive/pre-tos-service-v1/initial-public-testnet-software-work-capability-2026-08-14.json`;
   3. ✅ freeze the Accepted Quote TVM cell and vector using an exact
      TOS-network stablecoin contract identity, endpoint commitment, typed
      execution signer authorization, typed escrow terms, dispute terms, price,
      and expiry; the cell encoding, actual Capability ID, asset identity,
      signer key preimage, and escrow terms preimage. The manifest now binds
      typed transport digest `dca9babc…6c44c` and the objective no-arbiter
      dispute-policy digest `1b42dbb0…d76345`; Capability version `1.1.0` is
      finalized at generation 1, sequence 2, and the regenerated Quote
      commitment is `3143417c…23ce57`; *(superseded by the Service Actor rail; the escrow rail is retired)*
   4. ✅ deploy the escrow StateInit containing the complete Accepted Quote,
      finalize that TOS transaction, and resolve both the transaction and typed
      escrow state without gateway-private data; this transaction is the
      canonical Quote acceptance event — escrow `0:ee6918da…a4241f7a`,
      transaction `2e02dd6c…1f19db`, and identical typed data hash
      `c7cbb362…cda4eb` are recorded from all three endpoints in
      `deployments/archive/pre-tos-service-v1/initial-public-testnet-escrow-2026-08-14.json`. *(superseded by the Service Actor rail; the escrow rail is retired)*
9. ✅ Deploy a test-only TOS-network stablecoin and controlled wc=0 buyer
   wallet. The exact `tUSDT` master identity is
   `0:ca11200a7d4a3c6822af077f035131868584f40f48fb1b7b7b1889ae51f9926a`;
   this is test infrastructure, not a claim on real USDT reserves. *(superseded by the Service Actor rail; the escrow rail is retired)*
10. ✅ Implement the TOS-network stablecoin escrow contract, reproducible
    release artifact, exact StateInit builder, and finalized typed resolver. *(superseded by the Service Actor rail; the escrow rail is retired)*
11. ✅ Freeze the canonical software-work Receipt and implement objective
    release and refund transitions. Five TVM emulator groups cover full release,
    timeout refund, source/amount/signature rejection, buyer/deadline/replay
    rejection, malformed Receipt rejection, and wallet-bounce recovery through
    the actual frozen test stablecoin wallet code. Standard-wallet `excesses`
    is explicitly non-authoritative; terminal settlement resolution remains in
    item 13's multi-account transaction proof. *(superseded by the Service Actor rail; the escrow rail is retired)*
12. ✅ Integrate the bounded executor and content-addressed artifact delivery —
    `execution/` now maps the provider-fixed image, invocation, workspace, and
    limits into containerd; safely extracts source archives; produces
    deterministic reports and USTAR artifacts; stores and reverifies immutable
    SHA-256 objects; and journals at-most-once execution across crashes. The
    reproducible Go 1.26.5 OCI image is frozen at index digest
    `sha256:9624bca74096f810c5b24e489521dde124fadcfa1808581648b38bdc1ba1b105`;
    two build archives were byte-identical and the pinned image passed the live
    containerd workspace test under the production isolation policy. The
    provider-local executor also rejects non-canonical, symlinked, non-private,
    foreign-owned, or oversized privileged input paths; raw containerd access
    remains isolated from gateways and signing custody.
13. ✅ Complete one independently resolvable paid software-work transaction —
    Capability `cap_c1745824…e657` version `1.2.0` was sold for 25,000,000
    atomic `tUSDT`; the pinned OCI job completed successfully; the canonical
    Receipt committed the result, artifact, report, source, toolchain, and
    sandbox; and the release credited the provider wallet. Three endpoints
    independently report the same finalized escrow and wallet state in
    `deployments/archive/pre-tos-service-v1/initial-public-testnet-paid-software-work-2026-08-14.json`. *(superseded by the Service Actor rail; the escrow rail is retired)*

The escrow-rail implementation items above were complete; on the Service Actor
rail the Gate D items listed in section 4 are open. A same-operator public
rehearsal of the paid loop on the epoch-7 testnet (gateway Quotes, relay-only
packets, responded/refunded/swept sales) is recorded in
`deployments/public-testnet-epoch7-gate-d-rehearsal-20261118.json`; it is not
Gate D evidence. The next Gate D acceptance
task is an external pilot with a buyer outside the core team, an independent
provider, and an independently operated resolver or endpoint set. The
same-host transaction is reproducible deployment evidence, not grounds to mark
Gate D accepted. `docs/GATE_D_EXTERNAL_PILOT.md` is the Service Actor
runbook for that pilot: the roles and independence rules, the execution
sequence, the acceptance items, the evidence record and its verdict, and what
a record must not claim. No independent pilot under it has run. An
agent-operated pilot (runbook section 8.5), with all three roles held by the
core team, ran on 2026-11-19 and is recorded in
`deployments/public-testnet-epoch7-gate-d-agent-pilot-20261119.json`; it is
not Gate D evidence. The two prerequisites the runbook's section 10 lists as
unmerged are merged (ai #85 and ai #91), so the next step is the independent
external pilot itself, together with the owner decision on endpoint
independence that the runbook's section 3 leaves open. The escrow-rail
version of
that runbook (strict verification command, two-stage Receipt signing) is git
history. On the escrow rail a fresh local preflight exercised
that flow through a second 25,000,000 atomic `tUSDT` settlement and proved the
provider balance increase between finalized checkpoints; its evidence is
`deployments/archive/pre-tos-service-v1/initial-public-testnet-gate-d-local-preflight-2026-08-14.json`.
Multi-operator HTTPS endpoint diversity remains required in Gates F and G and
is not implied by Gate C's initial profile.

14. 🟡 **Gate E external acceptance:** the public Native client, provider SDK and
    deployment template, plus the buyer's canonical purchase preflight and
    crash-safe bounded funding journal, plus the minimal authority-neutral
    Capability catalog/manifest API, local search, and public-interface
    discovery CLI are implemented. On the retired escrow rail the
    authority-gated A2A task/result mapping, MCP tool adapter, shared
    production chain execution-claim Gate, official server bindings and
    hardened public listener were also implemented, and a fresh funded
    purchase passed the live 2-of-3 chain execution Gate over A2A/TLS, its MCP
    replay was rejected with one runner call, and its exact Receipt settled on
    chain (archived:
    `deployments/archive/pre-tos-service-v1/local-gate-e-live-chain-adapter-acceptance-2026-08-15.json`).
    Those adapters and that Gate were removed with the escrow rail
    (`protocol/` `b9ad8e17`, `execution/` `0d0dfc22`), so engineering is not
    complete: an MCP buyer adapter on the Service Actor rail is a Gate D
    item, implemented (section 4; design
    `docs/MCP_BUYER_ADAPTER_V1.md`, buyer guide `docs/MCP_BUYER_GUIDE.md`), and
    the onboarding runbooks need a Service Actor
    rewrite. After that, the remaining Gate E task is one independently
    operated provider/buyer working session using the public onboarding docs.
    The optional x402 adapter has been evaluated and
    deferred under `docs/X402_ADAPTER_DECISION.md` until Gate F supplies real
    demand. In parallel, deploy and cross-check discovery
    and run the fresh provider/buyer sessions from
    `docs/GATE_E_PROVIDER_ONBOARDING.md` and
    `docs/GATE_E_BUYER_ONBOARDING.md`. The combined OpenFox record may use
    `docs/OPENFOX_PHASE_E_EVIDENCE_TEMPLATE.md`, but only when all stated
    independent roles actually sign it. Gate D external acceptance continues
    independently and is not being claimed by this work.
15. 🟡 **Active Gate F external acceptance only:** client-side federated Capability search,
    exact-digest manifest failover, complete-preimage Quote Proposal exchange,
    finalized provider-state construction, and local two-Gateway failover are
    complete. Canonical public error/retry details are also complete. The
    portable safe-handoff verifier, the bundle packer
    (`native-safe-handoff-pack`), and the quorum checker
    (`native-safe-handoff-check`) were built for escrow version 1 and removed
    with it; they are not in this repository yet for the current rail
    (see `spec/deployments/README.md`). Once they exist, the next executable task
    is an independent buyer/provider/resolver session: create a complete
    bundle, stop the original Gateway, and verify it against three validator
    endpoints. Then recruit two independently operated Gateways,
    three providers, ten useful Capabilities, and recurring buyers. Until that
    evidence exists, Gate F must remain not accepted.
16. ✅ **Chain-authenticated off-chain Agent messaging:** `protocol/` commits
    `7aa6f86`, `9603c9d`, `ee25dea`, `e689536`, `79ab13d`, and `2537154`
    implement the signed Agent Packet, strict JSON wire format, replay guard,
    direct HTTPS/loopback HTTP transport, signed Contact Card discovery,
    network-tuple binding, and bounded Contact Card issuance lifetime.
    `spec/` commits `41e01a9`, `4306efe`, `54e2b4d`, `df9194c`, and
    `804ba08` define the envelope, locator, wire exchange, and security
    boundary. Payloads remain off-chain; finalized Agent policy authorizes
    keys; no Gateway, Managed mode, or arbitrary on-chain message store is
    introduced. Follow-up is integration into a production Agent runtime after
    Gate D/E/F external sessions, not a new consensus feature.
17. ⏸ **Parked external application bridge:** OpenFox stays on its last ai
    pin and is not migrated or supported on V2 relays (owner decision 45).
    The historical OpenFox buyer/provider
    integration contract is frozen in `docs/OPENFOX_ECONOMIC_BRIDGE_V1.md`.
    The responsibility split, first-contact Messenger dependency, bounded
    observe-only opportunity scheduler, policy-gated commercial state machine
    and independent acceptance sequence are specified in
    `docs/OPENFOX_AUTONOMOUS_MESSENGER_ECONOMY_PLAN.md`.
    The scoped Phase A--E repository implementation is complete: route-free
    direct messaging, a strict Descriptor-bound HTTPS fallback, observe-only
    finalized opportunity discovery, opt-in policy-gated commerce, hardened
    custody/provider publication, a production OpenFox Messenger runner, strict
    transcript verifier, canonical signed operator attestations and two-host
    runbook are merged and locally green.
    OpenFox submits only recipient/reply intent, while Messenger owns
    canonicalization, verified device sessions, fan-out, admission, durable
    cryptography and transport authority. The former M0-R
    multi-operator route and public-network application evidence remain
    historical open items, outside Messenger V2 phase 1 and its completion
    denominator. This completed implementation scope was the narrow
    Messenger/Capability/software-work bridge; it does not claim the generic
    Intent-first autonomous business loop in
    `docs/AGENT_INTENT_EXCHANGE_V1.md` or
    `docs/OPENFOX_AUTONOMOUS_EARNING_IMPLEMENTATION_PLAN.md`, which remain
    incubation work under Section 8.1.
18. 🟡 **Agent economy metrics:** `docs/AGENT_ECONOMY_METRICS_V1.md` defines
    exact-asset network, Agent, and Capability statistics derived only from
    finalized escrow, Receipt, and stablecoin settlement evidence. It includes
    gross Agent value, provider receipts, job counts, unique buyer wallets,
    terminal release and refund rates, settlement latency, active Registry
    supply, rankings,
    coverage, and
    separately labelled operational availability. The **deterministic
    network-level aggregator** was implemented for the escrow rail in
    `protocol/` `pkg/economic` (commit `f6639b6`) and removed with that rail in
    `protocol/` commit `7db001135604cca6ca98b621f47423440047f656`; no
    aggregator exists for the Service Actor rail. As implemented, it consumed the verification layer's
    verified job records and computed, per exact asset over a half-open
    window, released cash flow and its attributed / unattributed /
    attribution-unresolved partition with the value identity, the
    accepted / funded / released / attributed / refunded counts, the unique
    buyer, quote-named-provider, and attributed-provider counts, the terminal
    release and refund rates (floor parts-per-million, null on a zero
    denominator), and funding-to-terminal median and nearest-rank p95
    latency — with 256-bit overflow invalidation, per-asset separation, and
    deterministic ordering, covered by unit tests and a frozen input→output
    vector. **Still unimplemented:** the finalized transaction and historical
    Registry indexes and the terminal-chain and provider anti-spoofing
    attribution that produce the verified job records (these need a live
    chain); the per-Agent and per-Capability metrics, rankings, coverage and
    set-commitment digests, and the Registry supply snapshot; the
    separately-labelled operational-availability signals; the canonical
    protobuf/Connect export; and the independent-indexer comparison.
