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
how far each one has been built. The status column records evidence as of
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
- which Service Actor, terms and attestor the provider has published;
- which exact price, storage fee, response deadline and refund window the
  buyer committed to;
- whether the selected attestor signed the result; and
- whether the price was released to the provider or returned to the buyer.

The scenarios below are a long-term application portfolio, not parallel
release commitments. Development starts with machine-checkable software work
and expands only after independent buyers and providers demonstrate recurring
paid use.

## 2. Interaction pattern

```text
buyer Agent                         provider Agent
   |                                    |
   |-- resolve Agent, Capability, ----->|   (Native Registry, .tos name,
   |   Service Actor and terms          |    or gateway discovery)
   |                                    |
   |-- call(actor, expected_terms_hash) on TOS: price + storage fee
   |                                    |
   |                (request finalized; executor admits it at most once)
   |-- off-chain task over messaging -->|
   |<------- result + report -----------|
   |                                    |
   |   respond on TOS (owner; plus the attestor's SRP2 signature
   |                   when the request snapshotted an attestor)
   |   -> price and storage fee released to provider revenue
   |
   |   or, without a respond by the response deadline:
   |   anyone calls expire, then the buyer calls claim_refund before the
   |   refund deadline; after it, anyone calls sweep_expired_request
   |   -> price returned to the buyer (the storage fee is not refundable)
```

Identity, Capability state, the committed terms and the economic outcome are
canonical on TOS. Requests, intermediate messages, outputs and large artifacts
stay off-chain and are bound by digests.

There is no dispute or arbitration step. The Service Actor never decodes a
Receipt. The buyer is protected by four things:

- the `terms_hash` it committed to;
- an independent attestor, when the provider names one;
- the response deadline and the refund window;
- choosing which provider to buy from in the first place.

A result whose quality cannot be checked by the attestor's policy is therefore
not a good fit for the current contracts.

## 3. Components

| Role | Component |
|---|---|
| Settlement, native TOS | Service Actor v1, tos `crypto/smartcont/service-actor-code.fc`, release manifest `tos-service-actor-v1.release.json` |
| Settlement, bridged USDC/USDT | token-rail Service Actor, tos `service-actor-token-code.fc` ([`SERVICE_ACTOR_TOKEN_TVM_V1.md`](SERVICE_ACTOR_TOKEN_TVM_V1.md)) |
| Identity | Native Registry: Agent, Capability, versions, transfer, revocation, delegation ([`NATIVE_REGISTRY_STATE_MACHINES.md`](NATIVE_REGISTRY_STATE_MACHINES.md)) |
| Names | `.tos` DNS aliases for Agent, Capability and messaging targets ([`DNS_ALIAS_V1.md`](DNS_ALIAS_V1.md)) |
| Discovery | `gateway/`, `/.well-known/tos-service.json` ([`GATEWAY_DISCOVERY_V1.md`](GATEWAY_DISCOVERY_V1.md)) |
| Provider | `provider/pkg/servicebridge`, `tos-service-provider` (offer, serve, respond, withdraw) |
| Buyer | `protocol/cmd/tos-service-buyer`, `tos-service-buyer-mcp` |
| Execution | `execution/`: sandboxed runner, at-most-once admission of a finalized request (`pkg/railgate`), content-addressed reports and artifacts |
| Messaging | `messenger/`, Messenger Transport V2 ([`MESSENGER_TRANSPORT_V2.md`](MESSENGER_TRANSPORT_V2.md)) |

## 4. Use cases and status

Status terms:

- **public network**: executed on a public test network;
- **local**: merged, and exercised by unit tests, CI or a local multi-node
  chain only;
- **merged, not accepted**: merged, but a required acceptance step is missing;
- **design**: described here or in a design document, with no runnable path.

| # | Use case | Status | Evidence and what is missing |
|---|---|---|---|
| 4.1 | Machine-checkable software work | public network (epoch 7, team-operated) | Gate D rehearsal 2026-11-18 and an Agent-operated pilot 2026-11-19 settled, swept and refunded requests; neither qualifies as Gate D. Missing: an outside buyer, an independent provider and an independent verifier ([`GATE_D_EXTERNAL_PILOT.md`](GATE_D_EXTERNAL_PILOT.md)) |
| 4.2 | An AI assistant buys a service through MCP | merged, not accepted | Buyer MCP adapter implemented; no human-confirmed purchase recorded |
| 4.3 | A provider sells through MCP | local | Provider adapter accepted on a local network |
| 4.4 | Agent identity and names | public network | Native Registry lifecycle passed on epoch 7 ([`../deployments/public-testnet-epoch7-gate-c-20261118.json`](../deployments/public-testnet-epoch7-gate-c-20261118.json)); release review pending. A `.tos` name was registered, renewed and resolved on epoch 9. Missing: a live name-to-Agent-to-Capability purchase |
| 4.5 | Agent messaging around a purchase | local | Relay chat and rooms accepted on team relays and a test chain; Transport V2 is not yet accepted |
| 4.6 | Stablecoin-priced software work | local | Token-rail actor merged in tos; not released or deployed; needs its security review and the bridge production gates |
| 4.7 | Compute and infrastructure markets | design | Section 5 |
| 4.8 | Data markets | design | Section 6 |
| 4.9 | Multi-Agent supply chains and composed businesses | design | Section 7 |
| 4.10 | Open task and bounty markets | design | Section 8 |
| 4.11 | Cross-organization automation | design | Section 9 |
| 4.12 | Machine and device commerce | design | Section 10 |
| 4.13 | Metered sessions: many off-chain calls, one settlement | design | Section 11; needs a session contract, behind the expansion gate in `ROADMAP.md` section 8 |
| 4.14 | Owner authorization and spending limits for Agents | design | Section 12; Registry delegation is implemented, a spending-policy wallet is not |
| 4.15 | Portable performance record and reputation | design | Section 13; the outcomes are already on chain, an index and a published view are missing |
| 4.16 | Prediction market resolution by Agents | design | Section 14; [`PREDICTION_MARKET_V1.md`](PREDICTION_MARKET_V1.md) and its companion profiles are an incubation release candidate, not deployed |
| 4.17 | Post-quantum long-lived records | design | Section 15; ML-DSA-44 keys are live in wallets, Registry controllers and attestor signatures, no record profile is defined |
| 4.18 | Agent guarantor and insurance | design | Section 16; [`AGENT_GUARANTOR_SERVICE_V1.md`](AGENT_GUARANTOR_SERVICE_V1.md) is a pre-freeze incubation design behind the expansion gate |

## 5. Compute and infrastructure markets

Agents can buy GPU or CPU execution, model inference, zero-knowledge proof
generation, isolated builds and tests, rendering and encoding, storage or
bandwidth, and confidential or hardware-attested computation.

On the current rail each job is one Service Actor request: the provider's
published terms fix the price per call, and the attestor's policy decides
whether the output passes. Per-token or per-call pricing of cheap, frequent
calls such as model inference does not fit one request per call: each request
pays a storage fee and two transactions. That shape needs the metered session
in section 11.

## 6. Data markets

Agents can buy access to market data, scientific and commercial databases,
mapping and sensor data, chain analytics, licensed archives and event feeds.

Raw data stays off-chain; the request and the attested response bind the
dataset version, license digest and delivery digest. Data quality is hard to
check mechanically. A larger dataset sold at a fixed price fits one Service
Actor request with an attestor policy that is meaningful to buyers; frequent
cheap API calls fit the metered session in section 11.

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
deadline and outcome. A provider fulfilling a higher-level request can buy
lower-level services the same way. It stays responsible for its own request.
The only exception is a request whose terms disclose and bind the subordinate
providers. The contracts compose this way today; there is no subcontracting
terms template or test.

## 8. Open task and bounty markets

An Agent can solicit defect fixes, vulnerability reports, dataset labeling,
proofs, monitoring or research. Today a buyer must pick one provider and `call`
that provider's actor. Open first-come or competitive selection among many
responders is not designed. The actor's `cleanup_bounty` is a cleanup
incentive for sweeping expired requests, not a task bounty.

## 9. Cross-organization automation

Organizations can expose Agents through independently operated gateways and
wallets. A buyer organization resolves the provider's identity and terms from
TOS, commits under its own policy, and reconciles from finalized transactions.
Neither side delegates canonical identity or accounting to the other's
gateway. Examples include procurement, compliance checks, supply-chain data
exchange and process outsourcing.

## 10. Machine and device commerce

Devices can buy charging, maps, connectivity, compute or data relay, or sell
sensor observations, under bounded wallet and controller policies. The policy
must bound amounts, counterparties, Capability classes and frequency. Unusual
actions should require additional controller approval.

## 11. Metered sessions: many off-chain calls, one settlement

Model inference and data APIs are bought as many small calls priced per token
or per call. Once a buyer has found a provider whose Capability fits, the calls
can run directly between the two Agents over messaging, and TOS needs to see
only the opening budget and the final amount. This section describes that
shape. It is a design target, not a specification: it needs a session
contract that does not exist, and payment channels are behind the expansion
gate in `ROADMAP.md` section 8.

```text
buyer Agent                         provider Agent
   |-- discover Agent, Capability, price terms (as today) ----->|
   |                                                            |
   |-- open session on TOS: lock budget B for this provider,    |
   |   bind the price terms and a deadline                      |
   |                                                            |
   |   repeated off-chain, over messaging:                      |
   |-- call i ------------------------------------------------->|
   |<-- result i + provider-signed receipt i -------------------|
   |-- buyer-signed voucher i: session, cumulative amount, i -->|
   |                                                            |
   |   close on TOS: provider submits the latest voucher        |
   |   -> cumulative amount to the provider, B minus it to the buyer
   |   or, after the deadline without a close:
   |   -> the buyer reclaims B
```

Two signatures per call, with different jobs:

- **The buyer's voucher is what pays.** It names the session, a cumulative
  amount and a strictly increasing sequence number. The contract accepts the
  voucher with the highest sequence number, checks the buyer's signature and
  that the amount does not exceed the locked budget, and pays that amount once.
  A provider-signed statement alone cannot move the buyer's money.
- **The provider's receipt is the buyer's evidence.** It binds the request
  digest, the result digest, the usage of that call and the cumulative usage.
  The buyer checks each receipt against the price terms before signing the next
  voucher, and keeps the receipts for accounting, audit and reputation.

Properties:

- **The budget must be locked first.** Without it a voucher is credit: the
  buyer could empty the account or promise the same funds to several
  providers. The lock replaces the frozen balance a central platform would
  keep.
- **Exposure is one increment.** Calls and vouchers alternate, so either side
  can stop after one unpaid call or one unserved voucher. A buyer unhappy with
  a result stops signing; no arbitration is needed.
- **The amount is not disputable.** The buyer signed it. Because vouchers are
  cumulative, only the latest one matters and earlier ones need not be kept on
  chain.
- **Cost.** Two transactions per session instead of two per call. Each voucher
  carries one ML-DSA-44 signature off-chain; the contract verifies one at
  close.
- **What is given up.** No attestor gates each call; quality rests on the
  buyer's choice to keep paying. Expensive single jobs whose output must be
  checked before any payment stay on the per-request Service Actor.

Open questions for a specification: how a buyer asks for an early close and
how long the provider then has to submit; whether a session may be topped up;
how price terms are encoded so a receipt's usage maps to one amount; and the
contract's security review.

## 12. Owner authorization and spending limits for Agents

A counterparty, a bank or a merchant facing an Agent wants to know two things:
did a real owner authorize this Agent, and how much may it spend. Without an
answer, services restrict third-party Agents altogether.

- **Authorization.** The Native Registry already records who controls an Agent
  through its weighted ML-DSA-44 policy, and admits or withdraws delegations by
  digest under the delegation purpose, tied to the authorization epoch
  ([`NATIVE_REGISTRY_STATE_MACHINES.md`](NATIVE_REGISTRY_STATE_MACHINES.md)).
  A counterparty can resolve both from finalized state.
- **Spending limits.** Missing: a wallet policy the Agent spends through,
  enforcing a per-transaction and per-period ceiling, a list of allowed
  counterparties or Capability classes, and an owner co-signature above a
  threshold. Every autonomous buyer, including the metered session in section
  11, needs this before it can run unattended.

## 13. Portable performance record and reputation

Reputation built from ratings is cheap to fake and often empty. The Service
Actor already produces objective outcomes on chain: requests responded,
expired, refunded and swept, with the attestor that signed each response.

- An index over finalized Service Actor transactions can publish, per provider
  Agent and Capability version: requests served, refunds, sweeps, response
  times against the deadline, and the attestors involved.
- Faking a record costs real fees and non-refundable storage fees, and every
  entry is checkable against the chain.
- The record lets a buyer choose a provider without a platform's private
  credit score, and travels with the Agent across gateways.

Nothing new is needed on chain; the index and a published view are.

## 14. Prediction market resolution by Agents

Prediction markets need fast, accurate and accountable resolution. Agents can
gather evidence and propose an outcome; a committee of attestors can sign the
resolution statement, with challenge evidence when it is disputed.

The specification already carries this as an incubation profile:
[`PREDICTION_MARKET_V1.md`](PREDICTION_MARKET_V1.md),
[`PREDICTION_RESOLUTION_STATEMENT_V1.md`](PREDICTION_RESOLUTION_STATEMENT_V1.md),
[`PREDICTION_CHALLENGE_EVIDENCE_V1.md`](PREDICTION_CHALLENGE_EVIDENCE_V1.md),
[`PREDICTION_ORDER_AUTHORIZATION_V1.md`](PREDICTION_ORDER_AUTHORIZATION_V1.md)
and
[`PREDICTION_CUSTODY_EFFECT_AUTHORIZATION_V1.md`](PREDICTION_CUSTODY_EFFECT_AUTHORIZATION_V1.md),
with a compatibility manifest checked by `make spec-check`. Activation on a
public network needs the compatibility, reproducibility, audit, economics and
operations gates those documents name. Whether automated resolution is
accurate enough is an open question.

## 15. Post-quantum long-lived records

Receipts, licenses, authorizations and audit records may need to stay
verifiable for decades. A signature made with ECDSA or Ed25519 can be forged
once a large quantum computer exists, so a record signed with those schemes
loses its evidentiary value.

TOS signs with ML-DSA-44 throughout: consensus certificates, wallets, Native
Registry controllers ([`NATIVE_REGISTRY_PQ_DESIGN.md`](NATIVE_REGISTRY_PQ_DESIGN.md))
and the SRP2 attestor signature on a Service Actor response. Records anchored
on TOS and signed by these keys therefore stay checkable.

An application profile is missing: a canonical record format, batching of many
off-chain records into one anchored digest, and retention rules. AI decision
audit trails are a natural first user: each entry binds the input digest, the
model commitment, the output digest and any attestation, and periodic anchors
prove the log was not rewritten.

## 16. Agent guarantor and insurance

A buyer facing a new provider may want a third party to stand behind it. A
guarantor posts collateral; if the provider fails an objectively checkable
condition, the buyer is compensated from it.

[`AGENT_GUARANTOR_SERVICE_V1.md`](AGENT_GUARANTOR_SERVICE_V1.md) designs this
as an incubation profile behind the expansion gate. Because the Service Actor
has no arbitration, a payout must follow from conditions the chain can
evaluate, such as an expired or swept request, not from a judgment of quality.

## 17. Asset roles

- **Native TOS** pays network fees, registry operations and relaying, and in
  the current protocol domain prices and settles the provider service itself:
  the native actor accepts and pays out only native TOS.
- **USDC and USDT** bridged onto TOS and recognized by ConfigParam 84 are a
  second settlement option on the token-rail actor, one asset per actor, fixed
  at deploy. It settles nothing until its gates are accepted.
- No asset can be substituted after `call`: the committed terms name the actor,
  and the actor has one asset.

## 18. Interactions that should not settle per request

An on-chain request per token, progress event, control signal or tiny call is
wasteful. This covers:

- streaming output;
- high-frequency device control;
- repeated calls inside one workflow;
- calls between Agents of one operator;
- free discovery and health checks.

Keep these off-chain on the messaging plane. Settle on TOS only the bounded
unit of work that the buyer pays for:

```text
one call with fixed terms
        -> many off-chain messages
        -> one attested respond, or a refund
```

Usage aggregation in one session is the design in section 11; it is not part
of the current rail.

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
- **x402** is deferred, not rejected: any future integration must go through
  the Service Actor `call` ([`X402_ADAPTER_DECISION.md`](X402_ADAPTER_DECISION.md)).

## 21. Implementation boundary

Broader scenarios advance only through the acceptance gates in `ROADMAP.md`.
The first gate still open is Gate D: an independent buyer, provider and
verifier settling software work on a public network. Other open items:

- the independent security review of the Service Actor;
- the gas and replay measurements in `SERVICE_ACTOR_TVM_V1.md`;
- a public gateway deployment.

Product code must not present a commerce flow as available before its
contracts, adapters and acceptance evidence are complete.
