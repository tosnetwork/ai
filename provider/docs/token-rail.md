# Token provider management

The provider program can deploy and manage token actors without an external
host application. Each actor has one pinned master and one
operator-chosen asset label. Token prices, revenue and liability bounds are
canonical decimal strings in atomic units; TOS amounts are nanoTOS. Labels are
local monitor identifiers, never authority to replace an asset pin.

Use the normal owner-private rail configuration and agent socket described in
[the provider guide](../README.md). Deployment adds a `token` object to the
rail configuration:

- `pins`: independent `toschain.TokenAssetPin` records, including the master,
  wallet/minter/bridge code hashes, bridge address and parameter, source chain
  and token, and decimals. At most two assets are configured.
- `actors`: at most 64 records. Each names `address`, `code_hash`, `asset_id`,
  `master`, `capability_id`, `version`, and an absolute `manifest_file`.
- Each actor also requires `min_price_atomic`, `max_price_atomic`,
  `max_liability_atomic`, `max_storage_fee_nanotos`,
  `max_cleanup_bounty_nanotos`, `min_actor_free_nanotos`, and
  `min_wallet_nanotos`. Every bound is positive and below `2^120`.
- `monitor_report`: the absolute path to the trusted settlement monitor's
  owner-private `report.json`. `max_report_age_seconds` defaults to 300 and
  cannot exceed 3600.

Keep this configuration and action input files private. The monitor's
`tos-settlement-report/1` report must include its checkpoint and
`provider_pause_assets`; missing, stale, future or malformed reports refuse
admission and resume. This is a trusted local monitoring input, not a proof.
The asset labels must match the monitor configuration exactly. One master cannot
have multiple labels. Unconfigured labels never authorize changes to an actor.

## Commands and human confirmation

Initialize the provider's Registry v2 Agent first. Choose an existing custody
attestor controller. If the rail already has a provider, use its attestor.
Create an owner-private deployment input (mode 0600) with these fields:

| Field | Value |
| --- | --- |
| `asset` | The independently verified `TokenAssetPin` record with the field names of that type. The command checks it against finalized recognition. |
| `asset_id`, `monitor_report` | The monitor's label and absolute report path. Use the same report as any existing token actors on the rail. |
| `actor_code_boc`, `wallet_code_boc` | Base64 BOCs for the frozen actor release and the pinned asset's wallet code, respectively. Copy the actor BOC from `crypto/smartcont/tos-service-actor-token-v1.boc.base64`. |
| `test_profile` | Set to `true` to use the separate frozen test artifact, `tos-service-actor-token-v1-test.boc.base64`, on the local fixture network. Omit for the release profile. |
| `policy` | The six policy fields listed below. The initial price, liability cap, storage fee and cleanup bounty also set the local operator bounds. |
| `version`, `retention_seconds`, `rate_limit_per_day` | The Capability's version, manifest retention and on-chain call limit. |
| `attestor_controller`, `deploy_funding_nanotos` | Existing custody controller name and integer native funding attached to deployment. |
| `executor_socket` | Absolute socket path for the first offer on a provider-only rail. Omit to add token configuration while preserving an existing provider or buyer selection. |
| `min_actor_free_nanotos`, `min_wallet_nanotos` | Positive decimal strings for the local actor and token-wallet admission floors. |

Preview, review the actor, asset, prices, budgets and total attachments, then
stop `serve` and apply the reviewed digest:

```sh
tos-service-provider token deploy-actor --rail-config "$RAIL_CONFIG" --input "$DEPLOY_INPUT"
tos-service-provider token deploy-actor --rail-config "$RAIL_CONFIG" --input "$DEPLOY_INPUT" \
  --yes --confirmed-digest "$REVIEWED_DIGEST"
```

Apply deploys the actor with admission closed, registers its Capability under
the configured Agent, then binds the manifest metadata and opens admission in
one policy update. It writes the token configuration after all three effects
finalize. With an executor socket, the first deployment also selects that
offer for serving. A rail serves one selected offer.

After interruption, repeat with the same input and digest. The journal
reconciles finalized effects before sending and waits while a previous wallet
message can still be included. The preview shows the actor's derived token
wallet. To initialize that wallet, transfer the pinned asset from an existing
token wallet to the **actor address** with zero forward amount. On the local
fixture network, the funding command below can target the actor address with a
separate fresh state. The token credit is surplus. Once deployed, the derived
wallet can receive a native top-up to reach its separate floor. Offer export
and admission require that floor and a current asset monitor report.

Build the programs with `go build ./provider/cmd/...`. Read-only inspection:

```sh
tos-service-provider token --rail-config "$RAIL_CONFIG" --inspect status --actor "$ACTOR"
tos-service-provider token --rail-config "$RAIL_CONFIG" --inspect offer --actor "$ACTOR"
tos-service-provider token --rail-config "$RAIL_CONFIG" --inspect export-offer --actor "$ACTOR"
```

`offer` validates the published registry/manifest binding, current recognition,
operator bounds, ownership and both floors at one finalized checkpoint.
`export-offer` emits the existing public offer-file format. The library's
`BuildTokenManifest` uses the shared canonical protocol encoder.

An owner-private action input, for example a withdrawal, is:

```json
{
  "actor": "0:<64 lowercase hexadecimal digits>",
  "operation": "withdraw-revenue",
  "token_amount": "1000000",
  "tos_amount_nanotos": "100000000",
  "idempotency_key": "withdrawal-operation-0001"
}
```

Replace the illustrative address before use. Omit a revenue amount to leave it
untouched, or use `all_tokens` / `all_tos` instead of the respective amount.
Preview, review the exact amounts and envelope, then explicitly confirm its digest:

```sh
tos-service-provider token --rail-config "$RAIL_CONFIG" --input "$ACTION_INPUT"
tos-service-provider token --rail-config "$RAIL_CONFIG" --input "$ACTION_INPUT" \
  --yes --confirmed-digest "$REVIEWED_DIGEST"
```

Other operations are `recover-surplus` (`token_amount`), `recheck-payout` and
`abandon-payout` (`id`), `update-policy` (`policy`), `pause` and `resume`.
Policy fields are `price_atomic`, `storage_fee_nanotos`,
`cleanup_bounty_nanotos`, `max_liability_atomic`, `response_sla_seconds` and
`refund_claim_window_seconds`. Updates preserve all unspecified on-chain policy
fields. The shared protocol builder enforces the reference sender, payout kind,
amount, cap, sequence and funding prechecks; age warnings remain warnings as in
the reference CLI.

The MCP tools are `tos_provider_token_preview`,
`tos_provider_token_offer_describe` and `tos_provider_token_status`.
Payout IDs on the socket are decimal **strings**, so a client cannot truncate a
64-bit ID. A preview is not permission to sign: the existing custody-side
`confirm` flow must approve it. A changed preview expires. Direct `pause` is an
operator command; monitoring pauses are automatic authority reductions.

## Recovery and safeguards

A token action is journaled under the same setup lock as other custody changes,
before broadcast. Preparation records also precede signing and cannot broadcast. Keep the same input and idempotency key after interruption:
repeating the command observes the original finalized transaction and payout;
it never blindly signs or sends again. Agent `actions` refreshes unresolved
token records. The payout is `paying` until a matching outcome, `returned`,
`delivered`, `failed` or `abandoned` is proven. Unavailable or incomplete history
keeps it unresolved. There is no automatic expiry-based resend.

An unresolved action blocks further independent actions for that actor;
recheck, abandon and emergency pause remain available subject to protocol
prechecks. Do not edit or delete an unresolved journal to bypass this rule. The journal
refuses new actions above 4096 records; archive only resolved records under
operator custody.
Token revenue and TOS revenue remain separate. The wallet balance alone is not
compared with attributed principal: payouts in transit are part of the token
accounting invariant.

Offer/status/preflight reads use shared protocol sessions. Admission is held
below either the actor's locked backing plus operating reserve plus configured
free floor, or its token wallet's TOS floor. A restored floor removes only the
derived hold; it never removes an operator pause. TOS withdrawals cannot breach
the actor floor. Existing recovery actions remain available under a hold.

## Fund a new buyer on the local test network

Initialize a separate V2 buyer and use its raw workchain-zero wallet address.
On the approved fixture network, run the existing funding command from the
operations checkout with the matching bridge state for the test asset:

```sh
python3 local/scripts/local-pq-service-token.py fund-work-buyer \
  --destination "$BUYER_ADDRESS" --state "$FRESH_FUNDING_STATE" \
  --data "$NETWORK_DATA" --bridge-state "$ASSET_BRIDGE_STATE" \
  --running-tos "$RUNNING_TOS" --tools-tos "$TOOLS_TOS" \
  --fixture "$TOKEN_ACTOR_FIXTURE"
```

The operator must have access to the fixture funding custody and bridge state.
Use a fresh private funding state for each buyer and asset, then keep that
state for retries of the same destination. This step funds the buyer with
6 TOS and transfers 3,000,000 atomic units of the selected bridge mint from
its fixed bridge buyer. Choose the bridge state by the configured asset master.
The evidence is written to `evidence/tokens-work-buyer.json` under that funding
state. Add the corresponding independent asset pin and atomic spending limits
to the V2 buyer, with a separate native fee budget.

The agent polls the monitor once per configured service interval, including
when no native offer is configured. A freeze, pause or destroy hook signs the
owner's `update_policy(active=false)` for each configured actor of that asset.
The durable operation key coalesces repeated polls. Other assets are untouched;
cleared alarms never automatically re-enable an actor. Human-confirmed resume
requires current recognition, clear monitoring and both floors.

## Verification boundary

The token tests extend the adapter's confirmation, custody separation,
interruption, redaction, floor, offer and outcome cases using shared production
protocol builders and finalized-session fixtures. They do not claim a live
network acceptance run. The token paid-work execution loop and the full local
buyer/provider lifecycle and recorded release acceptance remain separate
integration gates; the existing native paid-work loop is not relabelled as a
token executor. Do not advertise this management path as a production token
service before those gates pass.

## Alarm delivery and stale monitoring

A stale or unreadable monitor **does not clear on-chain `active`**. It refuses
local offer inspection, preflight and resume and raises a runtime diagnostic;
an already-active actor remains active until a signed pause is included. The
separate paid-work execution gate refuses stale or missing reports and latched
emergency assets even while the actor is still active on chain; non-emergency
alarms do not block execution.

Emergency pause needs only the owned actor's release, master and current
policy; a missing token wallet cannot prevent it. Policy updates replace the
whole policy. A pause therefore waits for an in-flight owner policy update to
finalize or expire and then copies the latest finalized fields, changing only
`active`. If a wallet has already emitted an internal policy message that is
still unresolved past its external-message TTL, the runtime raises an alarm
and holds the pause; it cannot safely declare that internal message dead.

Custody checks run before fencing. Preparation cannot broadcast; its interrupted
journal resolves as `never_sent`. Before exact broadcast the owner-private
journal stores the message hash, finalized wallet seqno and anchor, and the
signed `valid_until`. Expiry with unchanged finalized seqno, or an anchored
wallet history proving no matching send, permits a new emergency-pause attempt.
A still-valid unknown send is never retried. The low-level exact-BOC transport
is used only after this application's network, envelope and journal checks;
it is not exposed as an unpinned client tool. Actor refusals are reported as
refusals with their exit code and raise an alarm. Repeated refused pauses do not
silently become successful or retry indefinitely.

Balance queries use the id from the actor's `provide_balance` output, distinct
from the owner's inbound query id. A bounced query or a proven replacement
after its TTL is terminal. Settlement reads only the anchored action suffix;
it does not require the actor's lifetime history. Custody confirmation displays
and commits to the shared builder's age and surplus-lower-bound warnings.

The custody envelope reader supports the expiring wallet formats used by the
native adapter (`V3R2`, `V4R2`, `V5R1`). Other or unreported wallet formats refuse
before signing; there is no fallback to another identity or a non-expiring send.

Custody build-only output must be `tosctl.wallet-prepared-send.v2`, with a
numeric u32 `valid_until` equal to the expiry decoded from the exact signed BOC.
V1, missing/malformed expiry and unknown fields are refused before broadcast.
The provider currently lets custody choose the expiry, then verifies the signed
value against its local and finalized signing windows; it does not supply an
explicit expiry flag.

## Paid software work

`token deploy-actor` creates the manifest and publishes its binding for a new
actor. For an already deployed actor, `tos-service-provider manifest
--token-config <provider-config>` builds the manifest for manual publication.
The selected actor release, independently pinned asset and finalized Capability
must match. Inspect the binding with `token --inspect offer` or `export-offer`.

`serve` carries the task through the same finalized-request and at-most-once
execution gate as native work. Admission and the execution recheck require a
fresh configured monitor report without that asset in the latched emergency
`provider_pause_assets` set (`bridge_frozen`, `token_paused`, `destroyed_funds`,
`token_deprecated`,
`unexplained_decrease`, `backing_shortfall`). Non-emergency T14 alarms do not
stop execution. A missing or stale
report refuses execution even when the request is already funded. The buyer's
refund deadlines still apply. Do not clear an alarm to force execution; reconcile
the request and let its ordinary lifecycle finish. A native-only provider refuses
a token task, and a token provider refuses a native task.

Token records retain the asset master and atomic price. The receipt uses the
token receipt schema and the response is signed through `service-token` with
the actor's pinned code profile. Use the token inspection commands to check the
published binding and token status.

These adapters have no upstream counterpart; inherited node and VM code is
unchanged.


### Local refusal evidence

Receiver refusal integration uses a separate, independently pinned local test
namespace, admitted by normal ConfigParam 84 governance. It never replaces an
account's code or bypasses recognition. The unsigned fixture helper accepts the
four supported bridge slots so a test namespace does not replace an existing
asset's bridge configuration. No provider or buyer production path accepts a
new asset merely because it appears in ConfigParam 84: independent pins are
still mandatory. The operations runbook records the R abort, S refusal, returned
entry and claim. The 30-day returned-entry sweep deadline stays unchanged.

A safety refusal between admission and execution leaves the slot admitted and
retryable. The runtime retries while the execution and response budgets still
fit before the response deadline; only a finalized not-pending request or an
exhausted response window abandons it. Nothing is
executed during the hold.

## Two assets on one bridge

Configure independent USDC and USDT pins and separate actors/manifests; one
actor still has exactly one immutable master. Each actor has its own
`max_liability_atomic`. The local test pair uses six decimals and slot 81,
with different source tokens and derived masters even when their release code
hashes match. Use the governance receipt for deployment pins: unit-test pins
are not deployment configuration, and no production USDT pin is enabled by
this repository.

The asset label is only the join to the trusted monitor report. A USDT
suspension or alarm must not be applied to a USDC actor. Bridge-wide alarms can
cover both explicitly. Offers, execution and revenue remain bound to the
actor's pinned master; matching tickers, code hashes or decimals cannot merge
or substitute assets. The buyer-side policy and budget rules are documented in
[the token buyer guide](../../protocol/docs/token-buyer-adapter.md#two-independently-pinned-assets).
