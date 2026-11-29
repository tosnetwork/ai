# Local Messenger V2 evidence preparation

These four entry points prepare the phase-one evidence on the **existing**
four-validator local PQ network. They do not bootstrap or reset a network, stop
services, submit a transaction, start a relay or generate an identity. There is
no live-execution flag. This is preparation for the attended live run, not an
acceptance record or a substitute for that run.

## Run the dry checks

Set `TOS_ROOT` to the existing node checkout and `EVIDENCE_ROOT` to a fresh
absolute directory outside the repository. M-R1/M-R2 also require an existing
`TOS_OPENMLS_DRIVER` executable built from the checkout's
`messenger/rust/openmls-driver` sources; its hash is recorded. They refuse when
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
python3 -m unittest discover -s protocol/e2e/messenger-v2 -p 'test_*.py'
go test ./messenger/e2e/v2probe
python3 protocol/e2e/messenger-v2/controls.py --output "$EVIDENCE_ROOT/controls"
```

Each invocation requires clean committed sources with the five dependency pins
in `dependencies.json` already merged. Pins were read from Git, not hand-copied;
they remain usable after feature branches are deleted. A future interface change
must update the pins and re-run these checks. No stale local-main checkout is used.

The invocation builds the V2 relay, daemon, owner command, MCP server and probe;
checks the real help flags; obtains schemas, operation names, MCP tool names and
the registry pin from production Go constants; and runs exact named package
drills. A missing, skipped, failed or duplicated test is a refusal. No-test
success is not accepted. All Go commands force `GOWORK=off`.

`preparation.json` holds binary/source hashes, the current public network metadata,
V2 configuration and request templates, separate host state/port assignments,
the A3–A10/A13–A16/A18 live assertions and M-R1/M-R2 steps. It is create-only,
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
- `mr2.py`: room-state-machine drill and the attended authority/member flow.
  The current tagged room fixture still uses a test carriage facade. It does
  **not** establish live builtin V2 room transport; that remains a live gate.

The historical records listed in `scenarios.py` remain byte-identical. Their
hashes are copied to each preparation record, not relabeled as V2 evidence.
The old one-to-one and room scripts create a chain and V1 carriers, so they are
not imported or run. Their scenarios, rather than their bootstrap, are retained.

## Gates before a live run

1. Finish the application migration and V1 removal. Rebuild the application:
   its `go list -deps` must contain `protocol/pkg/agentcarrier` and no
   `messenger/pkg/carrierapi`; no application chat carrier remains. The combined
   preparation checks also compile the provider and buyer adapters from their
   pinned branches. Compilation does not prove their application-level receipts.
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
