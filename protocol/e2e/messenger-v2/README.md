# Local Messenger V2 evidence preparation

These entry points prepare the phase-one evidence on the **existing**
four-validator local PQ network. They do not bootstrap or reset a network, stop
services, submit a transaction, start a relay or generate an identity. There is
no live-execution flag. This is preparation for the attended live run, not an
acceptance record or a substitute for that run.

## Phase-1 result

The attended run took place on 2026-11-29/30, and the owner accepted phase 1.
- **Evidence index:** `messenger-v2/PR15-EVIDENCE-RUN-20261129.md` in the team's notes repository, with the acceptance summary at commit `cd1fd5d`. It lists every command record, hash and red/green control.
- **Final statuses:** `matrix.py` prints each item's final status and its gaps (`RESULTS`, and `live_status` / `live_gaps` in the JSON form).
- **Result:** every in-scope item passed its main criterion. The parts that ran only as a substitute, partially or not at all are named per item.
- **Scope:** the run used one host, with relays run by the core team, so it is not public acceptance.

## Run the dry checks

Set `TOS_ROOT` to the existing node checkout and `EVIDENCE_ROOT` to a fresh
absolute directory outside the repository. M-R2 also requires an existing
`TOS_OPENMLS_DRIVER` executable built from the checkout's
`messenger/rust/openmls-driver` sources; its hash is recorded. M-R2 refuses when
it is missing rather than skip the room drill. No Rust build is implicit here.
The existing defaults are
`/data/testnet`, `/data/network.json` and `/data/configs/global.json`. Do not
copy the old harness's chain bootstrap or network-namespace setup.

```sh
export GOWORK=off
python3 protocol/e2e/messenger-v2/relay.py --dry-run --output "$EVIDENCE_ROOT/relay"
python3 protocol/e2e/messenger-v2/first-contact.py --dry-run --output "$EVIDENCE_ROOT/first-contact"
python3 protocol/e2e/messenger-v2/mr1.py --dry-run --output "$EVIDENCE_ROOT/mr1"
python3 protocol/e2e/messenger-v2/mr2.py --dry-run --output "$EVIDENCE_ROOT/mr2"
python3 protocol/e2e/messenger-v2/registry.py --dry-run --output "$EVIDENCE_ROOT/registry"
python3 -m unittest discover -s protocol/e2e/messenger-v2 -p 'test_*.py'
go test ./messenger/e2e/v2probe ./protocol/e2e/messenger-v2/v2drive
python3 protocol/e2e/messenger-v2/controls.py --output "$EVIDENCE_ROOT/controls"
python3 protocol/e2e/messenger-v2/matrix.py > "$EVIDENCE_ROOT/matrix.md"
python3 protocol/e2e/messenger-v2/chain.py --read-only-check --output "$EVIDENCE_ROOT/chain"
```

`matrix.py` prints the live evidence matrix: per in-scope item the scenario,
commands, observable, expected result, duration, extra setup and whether it can
run on this one host. Where it cannot, the row names the closest substitute and
records `substitute_meets_criterion: false`; a substitute is never acceptance.
Phase 1 covers A3–A9, A13–A16 and A18, plus A17 and A19 once Registry v2 Agents
with a positive epoch exist on the chain. A10 was removed from phase 1 (the
retired application stays on an old pin, so A9 uses an ai provider Agent);
A11 and A12 are phase 2. `OUT_OF_SCOPE` in `scenarios.py` keeps them out.

`chain.py --read-only-check` sends JSON-RPC reads only. It requires a strict
majority of the endpoints to report the pinned zero state, and for each
`--account` records the majority state, last transaction and code
representation hash. Use `v2drive locate` to derive an Agent's account address
from the Registry v1 or v2 code; the code hash then shows which registry the
Agent runs. Its record is a preflight observation, not acceptance evidence.

## Attended drivers

None of these runs unless invoked; none takes a secret as an argument.

- `rpccut.py --listen URL --upstream URL` copies bytes between a test relay's
  reader and one node RPC port. `SIGUSR1` cuts (closes open connections and
  every new one), `SIGUSR2` restores. Each test relay reads through its own
  three forwarders (`rpc_forwarders` in the preparation record), so A3/A4 cut a
  relay's chain access without stopping a validator.
- `v2drive flood -mode mailbox|global|tombstone` sends stranger deposits from
  distinct loopback source addresses (127.0.1.1–64 for one mailbox, 127.2.x.y
  for the relay-wide share) with throwaway recipient keys, and prints only
  status counts and refusal lanes (A6, A4's stranger traffic).
- `v2drive probe -check closed|replay|replay-restart|poll` reads the owner's raw
  delegation and 32-byte seed from 0600 files, issues a short-lived list/fetch
  owner credential to an in-memory holder key and records only status codes and
  public refusal codes (A3, A4, A5). Proofs are never written anywhere.
  `-check floor -replay-record FILE` reads floor F from a copy of the relay's
  checked REPLAY record taken while it was stopped, then shows a proof dated at
  or before F refused and a fresh proof after F+1 admitted. The relay does not
  expose its loaded F over HTTP; the record is the value it loads on open.
- `v2drive publish -kind policy|hint` publishes a mailbox policy (under a
  short-lived owner publish credential) or a signed directory hint with an
  operator-chosen `issued_at`: an offset from now or the encoding's maximum (A16),
  and one hint per delegation for A18's slot runs. It prints status codes only.
- `v2drive locate` and `v2drive cellhash` are pure computations.

Registry v2 actions (A3, A17, A19) go through the ai path:
- `v2drive action -kind update-policy|withdraw|delegate` drafts an unsigned
  `NativeActionV1` bound to the Agent's current finalized predecessor;
  `-kind show` writes the current `ControllerPolicyV1`;
- `tos-service-wallet --action` reviews it and signs it in the operator vault;
- `v2drive submit` sends it to the Native RPC gateway, with the bearer token
  taken from the environment.

The pinned tosctl's `native-registry action` body is refused by the deployed
Registry v2 code (`2203 bad_action`), so that route is not used.

## The fresh V2 stack

The evidence runs on a fresh Registry v2 stack beside the existing local
business stack, which stays untouched. It has two systemd relays (S1/S2, 3 h
TTL, directories), a Native RPC gateway for delegation submission, new v2
Agents (host-a, host-b as an ai provider Agent, a buyer and a registry Agent G)
with custody-generated transport seeds, and new provider and buyer units.
`stack_relays` in the preparation record names the two relays. Building the
stack is an attended operator procedure (root steps and chain writes); these
scripts never perform it. Test relays R1/R2 stay separate so that cutting,
restarting, flooding and tampering never touch the stack relays.

Each invocation requires clean committed sources with the six dependency pins
in `dependencies.json` already merged. Pins were read from Git, not hand-copied;
they remain usable after feature branches are deleted. A future interface change
must update the pins and re-run these checks. No stale local-main checkout is used.

The invocation builds the V2 relay, daemon, owner command, MCP server and probe;
checks the real help flags; obtains schemas, operation names, MCP tool names and
the registry pin from production Go constants; and runs exact named package
drills. A missing, skipped, failed or duplicated test is a refusal. No-test
success is not accepted. All Go commands force `GOWORK=off`.

`preparation.json` holds binary/source hashes, the current public network metadata,
V2 per-relay configuration and request templates, separate host state/port assignments,
the in-scope live assertions, M-R1/M-R2 steps, the provisioning interface probe
and the attended provisioning plan. It is create-only,
fsynced, mode 0600 in a 0700 directory. Interrupted/failed output is preserved;
choose a new output directory. Do not change it to a successful live record.
`metadata_only: true` and `chain_identity_verified: false` are intentional.

## What these checks establish

- `relay.py`: finalized-reader/revocation, closed mailbox/replay, stranger shares,
  second-copy, directory, timestamp and hygiene **offline drills**.
- `first-contact.py`: production hint-only resolution, credential exchange and MCP
  outcome checks, with no contact-file bootstrap. MCP remains a runtime client
  without owner keys or transport credentials.
- `mr1.py`: one-to-one carriage drills plus the attended two-host flow.
- `mr2.py`: separately labeled room/M-R2 regression and the attended authority/member flow.
  The current tagged room fixture still uses a test carriage facade. It does
  **not** establish live builtin V2 room transport; that remains a live gate.
- `registry.py`: epoch-cycle and withdrawal drills for A17 and A19. Their live
  half needs Registry v2 Agents and finalized policy-update and withdrawal
  transactions on the local chain.

## Provisioning

Provisioning follows the custody rule for service transport keys: the account
that runs an installation generates its seed with
`tos-service-wallet transport-keygen --seed-out PATH`, which prints only the
public key; the controller operator signs the delegation of that public key with
`transport-delegate --transport-public-key HEX --delegation-out PATH`
(`--purposes relay,hints`, 30-day lifetime on the local network); the custody
account installs the raw 167-byte file. The seed never reaches the operator and
the vault never holds it. `provisioning_plan` in the preparation record lists
these steps per test Agent (host-a, host-b with five directory delegations for
A18, and a dedicated registry Agent for A17/A19), with placeholders only.

`provisioning_interface` records whether the built wallet has this interface.
The keygen probe passes a relative path, which the command refuses before
generating anything, from an empty private directory that must stay empty.
Until the wallet in the evidence checkout has both commands, the gate reads
`pending`.

OpenFox is outside phase 1 and remains on its last ai pin, unsupported on V2
relays. It is not a dependency or an acceptance proxy for the ai-only stack.

A13 and A15 are explicitly `partial_proxy` checks in each preparation record.
Their drills cover only retired V1 404s and credential non-marshalling,
respectively. A13 still needs held-copy store, log and directory metadata dumps;
A15 still needs the private-canary log/argv/URL/filesystem searches and the relay
key/tool inventory. Neither partial drill closes its live acceptance item.

Each M-R1/M-R2 milestone now has a stable step ID, an action, one concrete live
assertion and named JSON evidence artifacts. These are required future receipts,
not files generated by a dry run. Keep them unverified until their assertions
are checked against the captured live data.

All concrete RPC and relay URLs pass the same `local_url` validator. The two
relay configuration templates already have concrete validated ports, rather
than an unchecked URL with a port placeholder.

The historical records listed in `scenarios.py` remain byte-identical. Their
hashes are copied to each preparation record, not relabeled as V2 evidence.
The old one-to-one and room scripts create a chain and V1 carriers, so they are
not imported or run. Their scenarios, rather than their bootstrap, are retained.

## Gates before a live run

1. Finish the V1 removal and the local relay cut-over. The combined
   preparation checks compile the provider and buyer adapters from their pinned
   main commit. Compilation does not prove their application-level receipts.
   No legacy compatibility adapter is introduced here.
2. Obtain a separate GO. A dry run is not authority to fund, deploy, change a
   policy, stop an existing service or replace any installed binary.
3. Provision new test Agents using the Registry v2 release pinned by the built
   probe. Confirm code, positive authorization epoch and each transport/Endpoint
   delegation through strict-majority finalized reads on the existing chain.
   The old node checkout alone does not provide new wallet/custody tooling;
   separately pin the current custody tools and verify their interfaces. Never
   use epoch zero or fabricate a registry read. Never reset this network to make
   a fixture pass.
4. Keep the owner and transport seeds in owner-private files/vaults outside the
   repository. Issue owner/contact credentials through normal authority paths.
   No key, credential or proof belongs in argv, a URL, stdout logs or a record.
5. Create host-a and host-b as non-overlapping private state roots with separate
   sockets and ports. Extra room members/fillers can have separate installation
   subdirectories on those two simulated hosts. Two same-user directories are
   not OS isolation or two independent machines: keep public acceptance false.
6. Start **new test** V2 relay processes only, using the generated `-config`
   template instantiated with verified code BOC, network pins and private TLS
   paths. Give each relay its own store and an external checkpoint file. Its
   finalized reader uses three independent local node endpoints and verifies
   the zero-state binding; do not replace it with mock state for live evidence.
   Use independent read-only RPC forwarders to cut one relay's chain access;
   never stop a validator for A3/A4. Use systemctl for any existing managed
   service, and never touch an existing service without its separate GO.
7. Start one builtin Messenger lane per installation. Use independent transport
   delegations/keys and state, two relays and two directories; `public_contact`
   is explicit owner consent on the recipient. No external carrier sockets.
   Check the instantiated daemon configuration before starting it:

   ```sh
   "$MESSENGERD" -config "$PRIVATE_CONFIG" -check
   "$RELAY_V2" -config "$PRIVATE_RELAY_CONFIG"
   "$MESSENGER_MCP" -runtime-socket "$RUNTIME_SOCKET"
   ```

8. Run the generated first-contact program: MCP resolves only the Agent ID;
   the recipient's owner prepares, signs offline and submits the grant with
   `tos-messenger-owner`. The probe cannot invoke deciding operations. For
   explicit runtime steps, the probe reuses production framing and permissions:

   ```sh
   "$V2PROBE" -call -socket "$RUNTIME_SOCKET" < "$PRIVATE_REQUEST" > "$PRIVATE_RESPONSE"
   ```

   Use `program_templates` as templates, not pre-signed requests: bind the real
   IDs, challenge, expiry and idempotency values. For rooms the owner signs
   create/add/join/remove; application posts use `outbox.compose` with room,
   conversation, membership epoch, media/body, expiry and idempotency. Do not
   invent a `rooms.post` operation or use the MCP runtime as the owner.
9. Carry out every live assertion in `acceptance` and every milestone step.
   M-R1 includes two-way ACKs, relay loss/recovery, offline redeposit and
   supersession, duplicates, crash cuts, refusals, evidence repair and revocation.
   M-R2 includes multipart commits, offline catch-up beyond TTL, future epochs,
   removal, room end and gaps. Record roomtest settings; a production build
   must refuse them. Do not substitute accelerated tests for A14's real 48 min
   and 2 h 24 min measurements.
10. Archive each step immediately: exact commands and binary hashes, transaction
    BOCs and finalized checkpoints, relay store snapshots taken while copies are
    held, request/result times, structured MCP outcomes, delivery/ACK and duplicate
    counters. Reconcile an interrupted chain operation read-only before any next
    action; never blindly repeat it. Keep private raw artifacts outside Git,
    hash the public/sanitized artifacts and record exact removed fields.
11. Verify all five V1 route forms return 404 on deployed V2 relays and inventory
    any separately running old V1 binary; source deletion alone does not retire
    that service. Search exact private canaries for credentials, proofs, secrets,
    lane IDs and plaintext without printing the canaries. Keep all absent or
    unperformed cases `not_verified`, including unavailable application paths.

All production claims still require independently operated relays and the
public-network gates. The local simulated-host run cannot close those gates.
