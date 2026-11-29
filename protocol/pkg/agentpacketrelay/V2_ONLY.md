# V2-only source inventory and deployment scope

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
- OpenFox is parked at its last ai pin, is not supported on V2 relays, and
  is not migrated. It is not a merge prerequisite. Provider/buyer integrations
  are already on main.
- Existing V1 deployment receipts describe pinned old services, not runtime
  users of this branch. This source removal does not modify or stop them.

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

## Fresh deployments only

Existing Registry v1 Agents are not migrated; a V2 deployment starts from fresh Registry v2 Agents. Old V1 services keep running on their pinned binaries until retired separately.

PR 15 ([ai #189](https://github.com/tosnetwork/ai/pull/189)) provisions the fresh
V2 evidence stack in new paths. It does not adopt old Agent identities, reset
old journals, archive business state or replace the V1 relay. No in-place
procedure is supplied or authorized by this PR.
