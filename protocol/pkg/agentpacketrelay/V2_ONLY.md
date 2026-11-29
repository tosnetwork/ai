# V2-only inventory and cut-over gate

The V1 HTTP routes, client, `Store`, disk/memory backends, command and deployment
are removed. V2 retains its own store, finalized reader, replay high-water mark,
listener bounds and quota primitives. No V2 path reads or migrates old state.
The daemon has only its builtin chat carrier. Its typed in-process outcomes and
raw card/acknowledgement bytes have no socket, JSON request codec or V1 schema.

## Remaining references

A whole-repository grep for `carrierapi`, `/v1/mailboxes`, `/v1/relay` and the old
command name has these intentional categories, not runtime users:

- Negative A13/source controls: old URLs and names must be refused or absent.
- The frozen relay/carriage documents and historical deployment receipts retain
  old names and URLs. V2 still references unchanged encryption/room rules, not
  the retired HTTP or external-carrier surface.
- Other `*.v1` schema names, the native service protocol, the packet/encryption
  formats and local owner/runtime APIs are independent versioned formats. They
  are not V1 relay fallback paths and are not changed by this removal.
- The remaining source consumer is in the separate external application and
  must complete its coordinated migration (14c) before this change merges.
  The provider/buyer integrations are already on main.
- Outside that application, the known remaining deployment users are the local
  V1 relay and its token-provider/buyer units named below. No live-unit changes
  are performed here. Historical deployment receipts also name older relay
  installations; their current status is not inferred from those receipts and
  must be inventoried by the operator before cut-over.

The source inventory test walks every Go file in the five runtime trees and
refuses retired imports/declarations. A13 sends all five removed operations,
with and without credential headers and at empty/prefixed bases, to a real V2
handler and requires fixed 404 errors; a V2 description is the positive control.
The old V1-only live purchase harnesses are retired rather than left building a
missing command. Their business logic remains covered by SDK/provider tests.
`make v2-removal-mutants` reopens a retired route, admits the implicit carrier,
accepts removed socket fields and bypasses the source inventory; every mutation
must fail its named test. The two V1 download/acknowledgement mutation controls
are retired with the V1 store; all V2 store controls remain. Historical receipts are retained; no V2 live evidence is claimed.

## Mandatory local cut-over before merge

These are operator instructions, not actions performed by this change.

1. Merge the coordinated external consumer migration (14c) first; the reviewed
   provider/buyer V2 migration is already on main. Build the approved V2 relay, provider and buyer
   artifacts and pin their revisions/digests. Inventory every dependent unit,
   including `tos-local-token-packet-relay`, `tos-local-usdt-provider-serve`,
   `tos-local-usdc-provider-serve` and `tos-local-usdt-buyer`.
2. Pause new purchases/provider work and reconcile every existing operation
   against finalized financial state and its original journal. Drain old
   carriage or explicitly record its loss and the corresponding refund/expiry
   path. Never replay an ambiguous financial operation. Preserve financial
   journals, balances and allocations; replacing transport is not authority
   to move funds or reset purchase history.
3. Verify the approved genesis and frozen Registry v2 release on the actual
   chain. If the required v2 identities/admissions do not exist, stop and use
   the reviewed provisioning procedure first; do not infer epochs or map old
   identities. Provision fresh transport keys/delegations and fresh V2 hints,
   credentials and contact state. Do not copy V1 keys, cards or outboxes into V2.
4. Provision independent V2 relay and finalized-reader state directories with
   private permissions. The finalized-reader checkpoint is outside the store.
   Configure 3–8 distinct authenticated read endpoints, the approved network
   tuple, and frozen v2 registry code. Preserve replay/checkpoint records across
   later restarts; an initialized store with missing records must refuse.
5. Stop the old relay and dependent provider/buyer units during the coordinated
   switchover. Change the relay command to
   `tos-service-packet-relay-v2 -config <reviewed-config>`; keep the local
   listener on `127.0.0.1:8097` only with native TLS or a controlled TLS proxy.
   Its configured external URL is HTTPS and is the exact proof-bound URL used
   by all clients. Pin the local CA; never disable TLS verification.
6. Configure at least two relay/directory targets and publish verified hints.
   A single-relay exception is only an explicitly reviewed test setting for a
   code-pinned approved genesis, never a runtime identity override. Reconfigure
   providers/buyers to their V2 state and exact relay URL/CA/registry identity.
   Check finalized actor ownership, each asset, balances and budgets before
   admitting new work. Do not delete or replace actors as a side effect.
7. Start the relay, allow its replay restart floor to pass, then start the V2
   provider/buyer units. Require authenticated list/fetch, a two-copy delivery
   with one business execution, and A13 404 receipts on every former V1 URL.
   Confirm no process uses the old command, sockets or state directories.
   Retain public revision/hash/receipt evidence without credentials or keys.
8. If any check fails, keep affected work paused and report it. No automatic
   downgrade, V1 fallback or state migration is available. This PR stays blocked
   until the coordinator records successful local cut-over and both dependency
   migrations; the separate V2 acceptance work supplies live A10/M-R evidence.
