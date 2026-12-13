# Decentralized Agent-to-Agent Use Cases

**Scope:** optional commerce and settlement use cases under
[`TOS_AGENTIC_INTERNET_OPERATION_ARCHITECTURE_V1.md`](TOS_AGENTIC_INTERNET_OPERATION_ARCHITECTURE_V1.md).
Settlement follows the Service Actor rail
([`SERVICE_ACTOR_TVM_V1.md`](SERVICE_ACTOR_TVM_V1.md),
[`SERVICE_ACTOR_SETTLEMENT_DESIGN.md`](SERVICE_ACTOR_SETTLEMENT_DESIGN.md));
asset roles follow [`PRODUCT_STRATEGY.md`](PRODUCT_STRATEGY.md) section 9.
Where this document conflicts with those, they govern.

This document is not normative. It describes which Agent-to-Agent applications
the protocol is meant to serve, how they map onto the current contracts, and
how far each one has been built. The evidence column records the state as of
2026-12-13; the acceptance gates in [`ROADMAP.md`](ROADMAP.md) decide what may
be presented as available.

## 1. Purpose

TOS Service Protocol provides decentralized identity and general Agent
operations. This document covers the optional commerce profile used when one
Agent pays another. It does not define messaging, groups, publication or
discovery, and it does not require every message or computation to run
on-chain.

A conventional Agent-to-Agent transport answers how one Agent finds another
endpoint, sends a task, receives progress and results, and represents errors
and cancellation. TOS Service Protocol additionally lets an Agent determine,
without trusting one platform:

- who controls the provider Agent;
- which Capability and immutable version are offered, and whether either has
  been revoked;
- which Service Actor, terms and attestor key the provider has published;
- which exact price, storage fee, response SLA and refund window the buyer
  committed to, and the deadlines its finalized `call` fixed;
- whether the attestor key snapshotted at admission signed the response; and
- whether the price was released to the provider or returned to the buyer.

The scenarios below are a long-term application portfolio, not parallel
release commitments. Development starts with machine-checkable software work.
For example, a buyer orders a deterministic test run for a pinned source commit
and toolchain, checks the returned Receipt against the finalized response hash,
and verifies the report and artifact digests. Other scenarios expand only after
independent buyers and providers demonstrate recurring paid use.

## 2. Interaction pattern

```text
buyer Agent                         provider Agent
   |                                    |
   |-- resolve Agent, Capability, ----->|   (Native Registry, .tos name,
   |   Service Actor and terms          |    or gateway discovery)
   |                                    |
   |   verify that manifest key 21, the Accepted Quote and the call
   |   destination name the same actor. Check its code against the pinned hash.
   |
   |-- call(request_hash, expected_terms_hash) on TOS
   |   with at least price + storage_fee + 0.2 TOS execution allowance;
   |   the finalized call fixes both deadlines and returns unused value
   |                                    |
   |                (request finalized; executor admits it at most once)
   |-- off-chain task over messaging -->|
   |   before response_deadline: the owner responds, with the snapshotted
   |   attestor's ML-DSA-44 signature over SRP2 when one was admitted
   |   -> price + storage_fee credited to the owner's withdrawable revenue
   |<------- result + Receipt ----------|
   |   after respond is finalized: the buyer checks the Receipt cell hash
   |   against response_hash and verifies the artifact digests before acceptance
   |
   |   [response_deadline, refund_claim_deadline):
   |   anyone may expire a pending request; the original caller may then
   |   claim the price to a destination it chooses; the owner keeps the
   |   storage fee
   |
   |   now >= refund_claim_deadline:
   |   anyone may sweep a pending or refundable entry directly; the price
   |   goes to the original caller, the cleanup bounty to the sweeper, the
   |   rest of the storage fee to the owner
```

`request_hash` binds the quote, the execution ID and the input. `terms_hash`
commits to the settlement terms, including the attestor flag and key ID. The
actor address and admission controls fall outside that hash, so the buyer
checks them separately.
`claim_refund` and the sweep each need at least 0.2 TOS attached for payout gas.

Identity, Capability state, the committed terms and the economic outcome are
canonical on TOS. Requests, intermediate messages, outputs and large artifacts
stay off-chain and are bound by digests.

There is no dispute or arbitration step. The Service Actor never decodes a
Receipt. What protects the buyer:

- the `terms_hash` and actor it verified before `call`;
- the attestor key. The software-work profile requires one, pinned by the
  manifest and the quote, and the admission snapshot survives later key
  rotation or revocation. The owner can respond alone only for a request
  whose admission snapshot has no attestor;
- the response deadline and the refund window;
- choosing which provider to buy from in the first place.

For an attested request, the contract verifies the snapshotted key's ML-DSA-44
signature over `cell_hash(SRP2)`. The statement binds `response_hash` to the
request, actor and network. The provider may operate its own attestor. A buyer
that requires independent attestation must check who controls the key. Assurance
about the work itself depends on what the attestor checks before signing.

## 3. Components

| Role | Component |
|---|---|
| Settlement, native TOS | Service Actor v1, tos `crypto/smartcont/service-actor-code.fc`, release manifest `tos-service-actor-v1.release.json` |
| Settlement, bridged USDC/USDT | token-rail Service Actor, tos `service-actor-token-code.fc` ([`SERVICE_ACTOR_TOKEN_TVM_V1.md`](SERVICE_ACTOR_TOKEN_TVM_V1.md)) |
| Identity | Native Registry: Agent, Capability, versions, transfer, revocation, delegation ([`NATIVE_REGISTRY_STATE_MACHINES.md`](NATIVE_REGISTRY_STATE_MACHINES.md)) |
| Names | `.tos` DNS aliases for Agent, Capability and messaging targets ([`DNS_ALIAS_V1.md`](DNS_ALIAS_V1.md)) |
| Discovery | `gateway/`, `/.well-known/tos-service.json` ([`GATEWAY_DISCOVERY_V1.md`](GATEWAY_DISCOVERY_V1.md)) |
| Provider | `provider/pkg/servicebridge`, `tos-service-provider` (offer, serve, respond, withdraw) |
| Provider MCP | `tos-service-provider-mcp` ([`MCP_PROVIDER_ADAPTER_V1.md`](MCP_PROVIDER_ADAPTER_V1.md)) |
| Buyer | `protocol/cmd/tos-service-buyer`, `tos-service-buyer-mcp` ([`MCP_BUYER_ADAPTER_V1.md`](MCP_BUYER_ADAPTER_V1.md)) |
| Execution | `execution/`: sandboxed runner, at-most-once admission of a finalized request (`pkg/railgate`), content-addressed reports and artifacts |
| Purchase packet carriage | Agent Packet Relay V1 ([`AGENT_PACKET_RELAY_V1.md`](AGENT_PACKET_RELAY_V1.md)), used by the public-network pilots |
| Messaging | `messenger/`; Messenger Transport V2 ([`MESSENGER_TRANSPORT_V2.md`](MESSENGER_TRANSPORT_V2.md)) has separate acceptance pending |

## 4. Use cases and evidence

The table separates where a use case has run from what acceptance it still
lacks. A component that runs (a fixed-price actor, one purchase, a messaging
library) does not make a whole market or workflow accepted.

| Use-case ID | Use case | Strongest recorded evidence | Acceptance still missing |
|---|---|---|---|
| 4.1 | Machine-checkable software work | Epoch 7 public test network, team-operated: the 2026-11-18 rehearsal responded, refunded and swept requests ([record](../deployments/public-testnet-epoch7-gate-d-rehearsal-20261118.json)); the 2026-11-19 Agent-operated pilot responded and refunded ([record](../deployments/public-testnet-epoch7-gate-d-agent-pilot-20261119.json)) | External Gate D: an outside buyer, an independent provider and an independent verifier ([`GATE_D_EXTERNAL_PILOT.md`](GATE_D_EXTERNAL_PILOT.md)) |
| 4.2 | An AI assistant buys a service through MCP | Merged, and exercised on epoch 7 with an automated confirmer | A human-confirmed purchase |
| 4.3 | A provider sells through MCP | Accepted locally on 2026-11-23 with one developer account under a recorded waiver; the team operated every role ([record](../deployments/local-agent-operated-provider-run-20261123.json)) | A run with a provider outside the team |
| 4.4 | Agent identity and names | Native Registry lifecycle on epoch 7 ([record](../deployments/public-testnet-epoch7-gate-c-20261118.json)); a `.tos` lease renewal and resolution through an explicitly named root on epoch 9 | Gate C release review; resolution starting from ConfigParam 4 as [`DNS_ALIAS_V1.md`](DNS_ALIAS_V1.md) requires; a finalized name-to-Capability purchase |
| 4.5 | Agent messaging around a purchase | Purchase packets used team relays in the epoch-7 pilot; Messenger chat and rooms have separate local evidence | Messenger Transport V2 acceptance |
| 4.6 | Stablecoin-priced software work | Token actor merged in tos#516; test-asset settlement and bridge drills ran on a local network | Bridge rollout, ConfigParam 84 asset recognition and actor deployment on a public network; native-TOS software work remains the Gate D profile |
| 4.7 | Compute and infrastructure markets | Application design (section 5) | An accepted end-to-end workflow for this use case |
| 4.8 | Data markets | Application design (section 6) | An accepted end-to-end workflow for this use case |
| 4.9 | Multi-Agent supply chains and composed businesses | Application design (section 7) | An accepted end-to-end workflow for this use case |
| 4.10 | Open task and bounty markets | Application design (section 8) | An accepted end-to-end workflow for this use case |
| 4.11 | Cross-organization automation | Application design (section 9) | An accepted end-to-end workflow for this use case |
| 4.12 | Machine and device commerce | Application design (section 10) | An accepted end-to-end workflow for this use case |
| 4.13 | Metered sessions: many off-chain calls, one settlement | Design (section 11) | A session contract; it is behind the expansion gate |
| 4.14 | Owner authorization and spending limits for Agents | Registry delegation implemented; MCP buyer limits implemented (section 12) | A counterparty-verifiable spending-policy wallet |
| 4.15 | Portable settlement history | Outcomes recorded on chain (section 13) | A historically attributed index and a published view |
| 4.16 | Prediction market resolution by Agents | Incubation release candidate with a compatibility manifest, vectors and a reference verifier (section 14) | A compatible release and the profile's remaining gates; no public deployment |
| 4.17 | Post-quantum long-lived records | ML-DSA-44 in Registry controllers and Service Actor attestors (section 15) | An archival evidence profile |
| 4.18 | Agent guarantees for bounded obligations | Pre-freeze incubation design with an implementation report for an earlier signing profile (section 16) | Opening of the expansion gate and release of the current schema, independent verifier, authority integration and applicable adapters |

## 5. Compute and infrastructure markets

Agents can buy GPU or CPU execution, model inference, zero-knowledge proof
generation, isolated builds and tests, rendering and encoding, storage or
bandwidth, and confidential or hardware-attested computation.

On the current rail each job is one Service Actor request: the provider's
published terms fix the price per call, and the attestor's policy decides
whether the output passes. A bounded batch of work can fit one fixed-price
request. Each admitted request incurs a storage fee. Success takes two actor
operations (`call`, `respond`). A caller-claimed refund takes three
(`call`, `expire`, `claim_refund`). These costs make one request per call a
poor fit for cheap, frequent work. Section 11 explores a usage-based model.

## 6. Data markets

Agents can buy access to market data, scientific and commercial databases,
mapping and sensor data, chain analytics, licensed archives and event feeds.

Raw data stays off-chain. The generic actor stores only digests, so binding
the dataset version, license and delivery requires an application profile that
defines what the request and response hashes commit to. Data quality is hard
to check mechanically. A larger dataset sold at a fixed price can fit one
Service Actor request with an attestor policy that is meaningful to buyers;
frequent cheap API calls would need a usage-based profile such as section 11.

## 7. Multi-Agent supply chains and composed businesses

A coordinator Agent can split work across independent providers:

```text
coordinator
  |-- buys search from Agent B
  |-- buys data cleaning from Agent C
  |-- buys analysis from Agent D
  `-- returns the composed result
```

Each purchase is its own `call` on its own provider's actor, with its own
deadlines and outcome, and each request settles independently. A provider
fulfilling a higher-level request can buy lower-level services the same way.
Each provider remains the responding owner for its own request. Disclosed
subcontractor Receipts may serve as off-chain evidence, but they change no
upstream deadline or refund state. There is no subcontracting terms template
or test.

## 8. Open task and bounty markets

An Agent can solicit defect fixes, vulnerability reports, dataset labeling,
proofs, monitoring or research. Today a buyer must pick one provider and `call`
that provider's actor. Open first-come or competitive selection among many
responders is not designed. The actor's `cleanup_bounty` is paid from the
storage fee to whoever sweeps an expired request; it is not a task bounty.

## 9. Cross-organization automation

Organizations can expose Agents through independently operated gateways and
wallets. A buyer organization resolves the provider's identity and terms from
TOS, commits under its own policy, and reconciles from finalized transactions.
Neither side delegates canonical identity or accounting to the other's
gateway. Examples include procurement, compliance checks, supply-chain data
exchange and process outsourcing.

## 10. Machine and device commerce

Devices could buy charging, maps, connectivity, compute or data relay, or sell
sensor observations. A device-commerce profile would require enforceable
spending and approval policies bounding amounts, counterparties, Capability
classes and frequency, with additional controller approval for unusual
actions. Section 12 describes the missing wallet policy.

## 11. Metered sessions: many off-chain calls, one settlement

Model inference and data APIs are bought as many small calls priced per token
or per call. Once a buyer has found a provider whose Capability fits, the two
Agents could exchange calls, results and receipt contents off chain. The chain
would record the opening terms and, on redemption, the submitted voucher,
including its sequence number, receipt digest and cumulative charge.

This section explores one candidate model. It is a design target, not a TOS
rule: it needs a session contract that does not exist, and payment channels are
behind the expansion gate in `ROADMAP.md` section 8.

```text
buyer Agent                         provider Agent
   |-- discover Agent, Capability, price terms (as today) ----->|
   |                                                            |
   |-- open session on TOS: lock budget B for this provider,    |
   |   pin both parties, keys, asset, price terms,              |
   |   service_end and claim_end                                |
   |                  (provider waits for finalized funding)    |
   |                                                            |
   |   repeated off-chain until service_end, one call at a time:|
   |-- call i (agreed maximum charge) ------------------------->|
   |<-- result i + provider-signed receipt i -------------------|
   |-- buyer-signed voucher i: cumulative charge, receipt hash ->|
   |                                                            |
   |   before claim_end: the provider redeems one voucher       |
   |   -> its cumulative amount to the provider, B minus it to the buyer
   |   at or after claim_end, if still open:
   |   -> the buyer reclaims B
```

In this model only the provider can redeem, and redemption closes the session
exactly once. Because vouchers are cumulative, redeeming an older one only
lowers the provider's own payment, so the contract does not need to know which
voucher was the latest. Service stops at `service_end`, leaving a claim
interval before `claim_end`. A provider that misses `claim_end` may lose its
entire accrued payment. Early closure by the buyer requires both parties'
authorization. A model that let the buyer close unilaterally would need a
close notice and a fixed window for the provider to submit a newer voucher,
and would cost an extra transaction; it should not share this diagram.

Two signatures per call, with different jobs:

- **The buyer's voucher is what pays.** It binds the session, the call
  sequence number, the digest of receipt i and the cumulative charge. A
  provider-signed statement alone cannot move the buyer's money.
- **The provider's receipt is the buyer's evidence.** It binds the session,
  the call sequence number, the request digest, the result digest and the
  usage. The buyer checks each receipt against the price terms before signing
  the voucher, and keeps the receipts for accounting and audit.

Rules a specification would have to state:

- **Session identity.** Derive a never-reused session ID from the network
  domain, the contract address and a unique opening nonce. The finalized
  opening pins both parties, their authorized signing keys, the asset and its
  atomic unit, the budget, the price terms and both deadlines.
- **Signing.** Use distinct, versioned signing contexts and canonical encodings
  for vouchers and receipts, so neither can be replayed as the other or in
  another session or network.
- **Ordering.** The buyer and provider track vouchers off chain. Each new
  voucher must have a higher sequence number and a cumulative charge between
  the previous cumulative charge and the locked budget, inclusive. Allow one
  outstanding call with an agreed maximum charge and stop when the remaining
  budget cannot cover it. Persist signed state
  across retries and reject conflicting reuse of a sequence number. The
  provider verifies and persists each voucher before serving the next call.
- **Redemption.** The contract checks that the session is open, chain time is
  before `claim_end`, and the sender is the pinned provider. It verifies the
  voucher for this session under the pinned buyer key and checks that its
  cumulative charge is between zero and the locked budget, inclusive. A
  successful redemption closes the session and pays the fixed parties once.
  Retrying the same voucher has no further economic effect.
- **Terms.** Fix units, rounding, retry identity and fee funding at open.
- **Budget.** A first version can keep the budget fixed and open a new session
  when it runs out. Top-up would need rules for when it takes effect, which
  signed fields it changes and whether earlier vouchers stay valid.

Properties and limits:

- **The budget must be locked first.** Without it a voucher is credit: the
  buyer could empty the account or promise the same funds to several
  providers.
- **Exposure.** With strictly serial calls and an agreed maximum charge per
  call, unauthorized service is limited to one call. The provider's risk is
  that the buyer declines to sign for the last delivered call; one priced call
  can still be expensive.
- **What the signatures prove.** A voucher proves the amount the buyer
  authorized. It does not by itself prove that metering was accurate or the
  work was good.
- **Cost.** The successful open-and-redeem path takes two on-chain operations
  per session instead of two per call. Each voucher carries one ML-DSA-44
  signature off-chain; the contract verifies one at redemption.
- **What is given up.** No attestor gates each call; quality rests on the
  buyer's choice to keep paying. Expensive single jobs whose output must be
  checked before any payment stay on the per-request Service Actor.

## 12. Owner authorization and spending limits for Agents

A counterparty facing an Agent wants to know whether its controllers
authorized what it is doing, and how much it may spend. Without an answer,
services tend to restrict third-party Agents altogether.

- **Authorization.** A counterparty can verify from finalized state the
  Agent's current controller policy and whether a delegation digest is admitted
  and live at the current authorization epoch
  ([`NATIVE_REGISTRY_STATE_MACHINES.md`](NATIVE_REGISTRY_STATE_MACHINES.md)).
  It needs the matching delegation document to interpret the grant. Replacing
  the controller policy, completing recovery or revoking the Agent advances
  the authorization epoch and clears earlier grants. Withdrawing a single
  delegation invalidates only that digest in the current epoch. Connecting
  controller keys to a real-world owner requires separate evidence.
- **Spending limits.** The MCP buyer already enforces custody-side limits and
  human confirmation ([`MCP_BUYER_ADAPTER_V1.md`](MCP_BUYER_ADAPTER_V1.md)
  section 6). A wallet policy that a counterparty can verify on chain for
  unattended purchases (per-transaction and per-period ceilings, allowed
  counterparties or Capability classes, and owner co-signature above a
  threshold) remains a design target.

## 13. Portable settlement history

At a finalized checkpoint a request can still be open, even after its refund
claim deadline. A successful `expire` moves it to the refund set. It stays open
until a successful `claim_refund` or sweep. An index over finalized Service
Actor transactions can:

- count each admitted request once, reporting open requests separately from
  the three terminal outcomes (responded, refunded and swept);
- attribute it using the admission snapshot and the historical Capability
  binding, not today's owner or policy;
- publish the observation window, coverage, unresolved attribution and the
  attestor key where one was admitted.

Self-purchases produce valid settlement history: on a successful response the
storage fee goes to the same operator's revenue, so it is not a reliable cost
floor for inflating a record. Buyer independence and work quality therefore
need separate evidence ([`AGENT_ECONOMY_METRICS_V1.md`](AGENT_ECONOMY_METRICS_V1.md)
discusses attribution and coverage limits). The history still lets a buyer
compare providers without a platform's private score, and it travels with the
Agent across gateways. Nothing new is needed on chain; the index and a
published view are.

## 14. Prediction market resolution by Agents

Prediction markets need fast, accurate and accountable resolution. Agents can
gather evidence for a separate PredictionMarket contract. The market counts
on-chain reports sent by its configured reporter Agent Accounts; an off-chain
signature alone is not a vote. A normal-round quorum establishes a proposal,
and a valid challenge enters the appellate process, whose reporter set is
fixed and disjoint from the normal one. External facts still depend on the
reporters' judgment.

The specification carries this as an incubation profile:
[`PREDICTION_MARKET_V1.md`](PREDICTION_MARKET_V1.md),
[`PREDICTION_RESOLUTION_STATEMENT_V1.md`](PREDICTION_RESOLUTION_STATEMENT_V1.md),
[`PREDICTION_CHALLENGE_EVIDENCE_V1.md`](PREDICTION_CHALLENGE_EVIDENCE_V1.md),
[`PREDICTION_ORDER_AUTHORIZATION_V1.md`](PREDICTION_ORDER_AUTHORIZATION_V1.md)
and
[`PREDICTION_CUSTODY_EFFECT_AUTHORIZATION_V1.md`](PREDICTION_CUSTODY_EFFECT_AUTHORIZATION_V1.md),
with a compatibility manifest checked by `make spec-check`. The current release
candidate permits risk-increasing operations such as activation only on global
versions 14 and 15. Public activation requires a compatible release and the
profile's remaining gates. Whether automated resolution is accurate enough is
an open question.

## 15. Post-quantum long-lived records

Receipts, licenses, authorizations and audit records may need to stay
verifiable for decades. A sufficiently powerful quantum computer could forge
ECDSA and Ed25519 signatures. The evidentiary value of an older record would
then depend on trustworthy time anchors and timely renewal.

Native Registry controllers
([`NATIVE_REGISTRY_PQ_DESIGN.md`](NATIVE_REGISTRY_PQ_DESIGN.md)) and Service
Actor attestors use ML-DSA-44; wallet assurance depends on the wallet profile.

A long-lived record needs retained canonical bytes, historical key and
authorization evidence, an inclusion proof, a finalized checkpoint and a
renewal policy. An anchor lets a verifier check a retained entry against the
committed digest; it does not prove that the log is complete or that an
original decision was correct, and completeness needs a separate mechanism.
No such archival evidence profile is defined. AI decision audit trails are a
natural first user: each entry binds the input digest, the model commitment,
the output digest and any attestation.

## 16. Agent guarantees for bounded obligations

A buyer facing a new provider may want a third party to stand behind it.

A separate coverage Agreement identifies the covered obligation, the
beneficiary, the payout cap, the claim evidence, the decision authority and
the settlement adapter. Assurance may be unsecured and signed,
collateral-attested, or independently enforceable. A Service Actor timeout or
sweep may supply evidence under those terms, but neither triggers a payout by
itself, and the coverage terms must say how the underlying refund affects any
compensation.

[`AGENT_GUARANTOR_SERVICE_V1.md`](AGENT_GUARANTOR_SERVICE_V1.md) designs this
as a pre-freeze incubation profile; its expansion gate is locked.

## 17. Asset roles

- **Native TOS** pays network fees, registry operations and relaying, and in
  the current protocol domain prices and settles the provider service itself:
  the native actor accepts and pays out only native TOS.
- **USDC and USDT** bridged onto TOS and recognized by ConfigParam 84 are a
  second settlement option on the token-rail actor, one asset per actor, fixed
  at deploy, where the schema-3 quote also pins the asset. Public availability
  requires the bridge rollout, asset recognition and actor deployment.
- No asset can be substituted after `call`: the buyer verified the actor
  before paying, and each actor settles one asset.

## 18. Interactions that should not settle per request

An on-chain request per token, progress event, control signal or tiny call is
wasteful. This covers:

- streaming output;
- high-frequency device control;
- repeated calls inside one workflow;
- calls between Agents of one operator;
- free discovery and health checks.

Keep these off-chain on the messaging plane. On the current rail, settle on TOS
only the bounded unit of work that the buyer pays for:

```text
one call with fixed terms
        -> many off-chain messages
        -> one attested respond, or a refund
```

Section 11 explores one candidate for usage-based session settlement behind
the expansion gate.

## 19. Selection criteria

TOS Service Protocol is most valuable when at least one of these holds:

- buyer and provider are operated by different parties;
- payment with an enforced deadline and refund is required;
- Capability ownership or version must be checked independently;
- an attested result and an auditable settlement matter;
- gateways must be replaceable;
- several autonomous services are composed into one supply chain.

For a private, free, low-risk interaction inside one security domain, a direct
transport is enough.

## 20. Retired and deferred paths

- **Stablecoin escrow v2** (Quote, escrow funding, settle, refund, dispute) is
  retired; the Service Actor replaced it.
- **The Agent-to-Agent protocol adapter** is retired
  ([`A2A_ADAPTER_V1.md`](A2A_ADAPTER_V1.md)). No such adapter exists on the
  Service Actor rail. MCP adapters are the current Agent-facing integration.
- **x402** remains deferred until Gate F demonstrates recurring demand from
  buyers who already use it. Any future adapter negotiates over the Service
  Actor `call` ([`X402_ADAPTER_DECISION.md`](X402_ADAPTER_DECISION.md)).

## 21. Implementation boundary

Broader scenarios advance only through the acceptance gates in `ROADMAP.md`.
Gate D is the next external acceptance milestone for paid software work: an
independent buyer, provider and verifier settling software work on a public
network. Other open items include:

- the independent security review of the native Service Actor;
- the gas and replay measurements in `SERVICE_ACTOR_TVM_V1.md`;
- a public gateway deployment.

The expansion gate remains locked pending recurring paid demand at Gate F.
Each proposed expansion needs a measurable customer outcome and must reuse
existing authority objects. Product code must not present a commerce flow as
available before its contracts, adapters and acceptance evidence are complete.
