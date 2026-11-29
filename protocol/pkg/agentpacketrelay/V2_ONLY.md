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

## Mandatory local cut-over after merge

Merge only after 14c and 14d-tools ([ai #186](https://github.com/tosnetwork/ai/pull/186)). The coordinator then follows
[the per-unit local cut-over procedure](CUTOVER_LOCAL.md), before PR 15 live
evidence. Do not begin the stop barrier, replace 8097 or archive carriage until
both tooling gates are cleared in the pinned binaries.
It retains the old state in UTC-named archives and provisions **two** independent
V2 relays at `https://127.0.0.1:8097` and `https://127.0.0.1:8098`, both hint
directories and both using the same local TLS CA. Every provider and buyer must
name both relay and directory URLs; no single-relay test setting is permitted.

The linked procedure separately covers the two provider units and the buyer,
including whole-directory `mv`, peers/CA disposition, transport provisioning,
token offer export, preflight and restart gates. Provider token-preservation
and buyer V2 init/preflight are prerequisites supplied by 14d-tools; successful
review of this removal alone does not clear either operational gate.
No live unit is modified by this PR. Nothing is deleted: archiving needs no
extra owner approval under the coordinator's decision. Financial state and
journals remain in place and ambiguous operations are never replayed.
