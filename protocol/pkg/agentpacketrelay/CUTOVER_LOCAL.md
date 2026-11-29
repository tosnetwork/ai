# Local V2 relay cut-over (after 14c)

This is an operator procedure, **not an action performed by this PR**. Do not
execute before 14c is merged, the approved binaries and network manifest are
pinned, and the coordinator has recorded the cut-over gate. Keep all three
business units stopped until their own checks pass. No single-relay test setting
is used. Archiving is not deletion and requires no extra owner approval under
the coordinator's decision; it does not authorize a financial replay.

**BLOCKED pending tooling decisions:** provider init currently drops token
configuration, and the buyer has no V2 adoption/preflight command. The concrete
gates below must be resolved before executing any init or business restart.
The archive and two-relay recipes do not waive those gates.

## Inputs and custody

Record each unit's actual `User`, `Group`, `ExecStart`, configuration path and
`state_dir` from its installed unit/configuration. Do not infer these from a
unit name or substitute an empty/new state directory. The provider/buyer binary
paths below mean the approved new binaries, not the old installed executables.
Run the archive/CA filesystem blocks and every business CLI as **that unit's
recorded custody account and group** (only systemctl and service installation
run as the operator). This keeps the new 0700 relay directory and 0600 CA
readable by the correct service, without changing financial ownership. Use its existing vault
environment; never put the vault URL or a seed on the command line or in evidence.
Preserve the existing Agent, wallet, controller, actor, assets, prices, budgets,
provider section, purchases, inbox and financial journals. Reconcile ambiguous
financial operations from finalized state before changing carriage; never send
them again as part of this procedure.

Provision one fresh, finalized relay+hint transport delegation and its matching
32-byte Ed25519 seed **per Agent**, as owner-private 0600 files outside the
retired relay directory. Verify the current finalized authorization epoch and
Agent identity. A delegation file is the raw encoded delegation, not the wallet
command's JSON output. Do not reuse the V1 transport state or peer cards.

Use these two URLs everywhere, without a path suffix:

```sh
RELAY1=https://127.0.0.1:8097
RELAY2=https://127.0.0.1:8098
```

Both relay processes are hint directories (`directory: true`). Both client
`relay_urls`/`relays` and `relay_directories` must contain **both** URLs. There is
no `TestSingleRelay`/single-relay override. Use the same reviewed local CA for
both; the certificates must cover the numeric loopback address and server use.
Verify certificate chains and expiry before starting either process.

## Stop barrier before replacing any relay

After pausing new work and reconciling the recorded financial operations, the
operator stops all three business writers individually and confirms each is
inactive. This barrier precedes every archive move and the 8097 replacement:

```sh
systemctl stop tos-local-usdt-provider-serve
systemctl stop tos-local-usdc-provider-serve
systemctl stop tos-local-usdt-buyer
```

Then `systemctl stop tos-local-token-packet-relay` and confirm the old V1
process is inactive and port 8097 is free. Check 8098 is unused too; do not kill
an unrelated listener. Only now install the new relay unit/configuration files.
The per-unit stop steps below repeat this check intentionally. Failure leaves
the affected business writers stopped, with their journals and archives intact.

## Two relay services and their exact layout

Use the approved `tos-service-packet-relay-v2` at
`/usr/local/libexec/tos-service-packet-relay-v2`. The operator installs the two
configs and units below during cut-over, never while this PR is being reviewed.

| Unit | Listen / proof-bound URL | Custody account | Config | Private root |
| --- | --- | --- | --- | --- |
| `tos-local-token-packet-relay.service` (replace V1 ExecStart) | `127.0.0.1:8097` / `https://127.0.0.1:8097` | `ai-relay-8097` | `/etc/ai-relay-v2/relay-8097.json` | `/var/lib/ai-relay-8097` |
| `tos-local-token-packet-relay-2.service` (new) | `127.0.0.1:8098` / `https://127.0.0.1:8098` | `ai-relay-8098` | `/etc/ai-relay-v2/relay-8098.json` | `/var/lib/ai-relay-8098` |

Each root is owned by its respective account, mode 0700. Its **fresh** `store/`
is V2-only. `reader/registry.checkpoint` is outside that store and is never shared
with the other relay. Keep `tls/server.crt` and its private 0600 `server.key`
outside the store too. Issue each server certificate from the same local CA;
keep the CA signing key offline/outside these services. Do not overwrite or
reuse `/data/service-token-packet-relay-t18`: retain the entire stopped V1 relay
store as evidence. No copying or re-baselining of V1 data into either V2 store.

Render both configs from an approved JSON input, called `READER_JSON` below,
containing exactly `network`, `endpoints`, `code_base64`, `code_hash`. Those
values come from the reviewed deployment manifest: bare genesis hashes, frozen
Registry v2 code/representation hash, and 3–8 distinct authenticated registry
RPC endpoints. A responding endpoint is not the source of these pins.
The following is a **cut-over-only** renderer; it refuses existing destination
files rather than overwrite configuration:

```sh
umask 0077
python3 - "$READER_JSON" <<'PY'
import json, pathlib, sys

def unique(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError("duplicate reader field")
        result[key] = value
    return result

reader = json.loads(pathlib.Path(sys.argv[1]).read_text(), object_pairs_hook=unique)
if set(reader) != {"network", "endpoints", "code_base64", "code_hash"}:
    raise ValueError("unexpected or missing reviewed reader input")
for port in (8097, 8098):
    root = f"/var/lib/ai-relay-{port}"
    config = dict(reader, directory=True, directory_agents=4096,
                  listen=f"127.0.0.1:{port}", url=f"https://127.0.0.1:{port}",
                  tls_cert=f"{root}/tls/server.crt", tls_key=f"{root}/tls/server.key",
                  state_dir=f"{root}/store", checkpoint=f"{root}/reader/registry.checkpoint",
                  global_entries=16384, global_bytes=1073741824, ttl_seconds=10800)
    path = pathlib.Path(f"/etc/ai-relay-v2/relay-{port}.json")
    with path.open("x") as output:
        json.dump(config, output, indent=2)
        output.write("\n")
PY
```

Install the configs root-owned and group-readable only by the corresponding
relay account (0640). Do not log requests, credentials or proof headers. The
service templates are identical except for `User`, `Group`, `ExecStart` config
and `ReadWritePaths`:

```ini
[Unit]
Description=Local credentialed packet relay 8097
After=network-online.target
Wants=network-online.target

[Service]
User=ai-relay-8097
Group=ai-relay-8097
ExecStart=/usr/local/libexec/tos-service-packet-relay-v2 -config /etc/ai-relay-v2/relay-8097.json
Restart=on-failure
RestartSec=5
UMask=0077
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
ReadWritePaths=/var/lib/ai-relay-8097

[Install]
WantedBy=multi-user.target
```

For `tos-local-token-packet-relay-2.service`, replace every `8097` in that template
with `8098`. This gives a distinct account, config, TLS key, store and checkpoint;
only the CA is shared. Confirm both effective units use V2, then run:

```sh
systemctl daemon-reload
systemctl enable tos-local-token-packet-relay tos-local-token-packet-relay-2
systemctl start tos-local-token-packet-relay
systemctl start tos-local-token-packet-relay-2
```

Require both starts to succeed and verify each effective binary/config/listener.
Allow each durable replay F+1 restart floor to pass. A missing or
corrupt record on a previously used store must refuse, never trigger recreation.

## Archive one business unit's V1 carriage

Run this sequence separately for each unit in the following sections, with
`STATE` equal to that unit's recorded `state_dir`. `STAMP` is UTC, including
seconds. Stop the named unit first and confirm it is inactive; ensure no CLI or
other process is writing the same state. Make a private, read-only configuration
snapshot for comparison. Do not run this while `serve` or the buyer agent runs.

```sh
set -euo pipefail
: "${STATE:?set STATE from the stopped unit configuration}"
case "$STATE" in /*) ;; *) printf '%s\n' 'state_dir must be absolute' >&2; exit 1;; esac
test "$STATE" != /
STAMP=$(date -u +%Y%m%dT%H%M%SZ)
ARCHIVE="$STATE/relay.v1-retired-$STAMP"
test -d "$STATE/relay"
test ! -L "$STATE/relay"
test ! -e "$ARCHIVE"
mv -T -- "$STATE/relay" "$ARCHIVE"
chmod 0700 "$ARCHIVE"
install -d -m 0700 "$STATE/relay"
```

The whole-directory move includes `keys`, `peers`, every other V1 file, hidden
files and old transport journals; no glob can silently leave a legacy key.
**Never** move `provider/`, `purchases/`, `inbox/`, setup/init journals, budget or
financial journals, or any other path outside `relay/`. Do not overwrite an
existing archive or rerun blindly after interruption: inspect the stopped
state, configuration and archive first. A partial cut-over stays stopped.

Archive `peers` permanently; do not copy it to the new lane. For `ca.pem`, keep
a working copy only when it is the exact reviewed CA used by **both** new relays:
compare its digest/bytes to the approved public CA. If it differs, install the
approved V2 CA instead. In either case retain the original in the archive:

```sh
# V2_CA is the absolute path of the approved public CA bundle, not its key.
if test -f "$ARCHIVE/ca.pem" && cmp -s "$ARCHIVE/ca.pem" "$V2_CA"; then
    install -m 0600 "$ARCHIVE/ca.pem" "$STATE/relay/ca.pem"
else
    install -m 0600 "$V2_CA" "$STATE/relay/ca.pem"
fi
```

Use the new `relay/ca.pem` explicitly when pinning client trust; never restore
`peers` or keys. Provider init may create its content-addressed CA copy beside
it. Compare the final CA pin and both URLs with the reviewed config before start.

## Provider and buyer steps

The per-unit command sequences below must be completed before restart. They are
not interchangeable: native `offer` is not token offer export, and buyer
provisioning `init` is not provider adoption. Pending tool gaps are a hard gate,
not a reason to discard financial state or invent unsupported command flags.

### Shared provider command inputs

For **each** provider separately, take `CONFIG`, `STATE`, `RPCS` (a Bash array),
`QUORUM`, `GLOBAL_CONFIG`, `NETWORK_LABEL`, `TOSCTL`, `TOSCTL_SHA256`,
`TOSCTL_CONFIG`, `WALLET`, `CONTROLLER`, `REGISTRY_CODE_BOC`, `ACTOR_CODE_HASH`
and `RECEIVER_SOCKET` verbatim from that provider's existing reviewed config.
The corresponding JSON fields are `state_dir`, `rpc_endpoints`, `quorum`,
`chain_global_config_file`, `network.network_id`, `tosctl.binary`, `tosctl.sha256`,
`tosctl.config_path`, `wallet_name`, `packet_controller`, `registry_code_boc_file`,
`actor_code_hash`, `receiver_socket`. Do not use the other asset's configuration.
`PROVIDER` is the newly pinned provider binary. `DELEGATION` and `SEED` name
that Agent's fresh finalized transport files. `TOKEN_ACTOR` is the existing
address in its token configuration, not a new deployment address.

**Current tooling gate:** `RunInit` presently does not carry the existing
`Token` section into its replacement config. Do not execute this adoption or
restart a token provider until that preservation is fixed and regression-tested,
or a reviewed transport-only config procedure is approved. A successful exit
alone is insufficient: compare the snapshot's entire `token` and `provider`
sections, Agent/wallet identities, prices and budgets after init. On any
unexpected change, keep the unit stopped and restore the exact original config
from its private snapshot; retain both versions and the relay archive. Never
proceed as a native provider because a token section disappeared.


The exact provider adoption invocation is:

```sh
RPC_ARGS=()
for endpoint in "${RPCS[@]}"; do RPC_ARGS+=(--rpc "$endpoint"); done
INIT_ARGS=(--rail-config "$CONFIG" --state-dir "$STATE"
  "${RPC_ARGS[@]}" --quorum "$QUORUM"
  --global-config "$GLOBAL_CONFIG" --network-label "$NETWORK_LABEL"
  --tosctl "$TOSCTL" --tosctl-sha256 "$TOSCTL_SHA256"
  --tosctl-config "$TOSCTL_CONFIG" --wallet "$WALLET"
  --packet-controller "$CONTROLLER" --registry-code-boc "$REGISTRY_CODE_BOC"
  --actor-code-hash "$ACTOR_CODE_HASH" --receiver-socket "$RECEIVER_SOCKET"
  --transport-delegation-file "$DELEGATION" --transport-seed-file "$SEED"
  --relay-url "$RELAY1" --relay-url "$RELAY2"
  --relay-directory "$RELAY1" --relay-directory "$RELAY2"
  --relay-ca-file "$STATE/relay/ca.pem")
"$PROVIDER" init "${INIT_ARGS[@]}"
# Review the preview: existing Agent/controller/wallet only, no new financial
# operation or actor. Apply only that reviewed adoption:
"$PROVIDER" init "${INIT_ARGS[@]}" --yes
```


For these token providers, **offer means token offer export**, not the native
`offer --price ...` deployment path. With serve still stopped, write to a fresh
owner-private output path (never truncate the existing offer before success):

```sh
(
  umask 0077
  set -o noclobber
  "$PROVIDER" token --rail-config "$CONFIG" --inspect export-offer \
    --actor "$TOKEN_ACTOR" > "$NEW_OFFER"
) && "$PROVIDER" preflight --rail-config "$CONFIG"
```

Check the exported offer's existing actor, asset and exact manifest digest
against the snapshot/finalized binding. Atomically install the checked offer
at its configured path only after success. Do not replace the actor or convert
its price. A failed export/preflight keeps serve stopped and the old offer intact.

### `tos-local-usdt-provider-serve`

1. `systemctl stop tos-local-usdt-provider-serve`; confirm inactive and no other
   writer. Record this unit's config/state and take its private config snapshot.
2. Set `STATE` to **this** config's `state_dir`. Perform the whole-directory `mv`
   into `relay.v1-retired-<UTC timestamp>/` above. Leave `provider/`, purchases,
   inbox, setup and financial journals in place.
3. Retire all peers. Install `relay/ca.pem` by the CA comparison procedure above;
   use the same approved local CA as both V2 relay services.
4. After the tooling gate is cleared, run the exact provider init preview/apply
   above, with this Agent's delegation/seed and both URLs/directories. Compare
   identities and the entire token/provider configuration to its snapshot.
5. While serve remains stopped, run the token offer export above for **this**
   actor, then install only the checked output.
6. Run `"$PROVIDER" preflight --rail-config "$CONFIG"`; require exit 0 and all
   required checks passing with both relay URLs and valid delegation.
7. Only then `systemctl start tos-local-usdt-provider-serve`. Record the effective
   binary/config pins and verify V2 carriage without creating a new purchase.

### `tos-local-usdc-provider-serve`

1. `systemctl stop tos-local-usdc-provider-serve`; confirm inactive and no other
   writer. Independently record its config/state and private config snapshot.
2. Set `STATE` to **this** config's `state_dir`. Move its whole `relay/` to its own
   `relay.v1-retired-<UTC timestamp>/` with the procedure above. Do not move its
   provider, purchases, inbox, setup or financial journals.
3. Archive peers; retain a working CA copy only after comparison to the approved
   shared V2 CA, otherwise install that V2 CA at its new `relay/ca.pem`.
4. After the tooling gate is cleared, run the exact provider init preview/apply
   with **this** Agent's transport delegation/seed, both relay URLs and both
   directory URLs. Require unchanged token/provider configuration and identities.
5. Export **this** actor's token offer while serve is stopped and verify the
   unchanged asset/actor/manifest before installing it.
6. `"$PROVIDER" preflight --rail-config "$CONFIG"` must pass all required checks.
7. Only then `systemctl start tos-local-usdc-provider-serve`; retain its own
   receipts, never the other provider's state or credentials.

### `tos-local-usdt-buyer`

1. `systemctl stop tos-local-usdt-buyer`; confirm inactive and no other writer.
   Record its `--config` and `state_dir`, custody account, Agent/wallet identities,
   per-asset budgets and private config snapshot. Do not select a new state root.
2. Move that state's entire `relay/` to its own
   `relay.v1-retired-<UTC timestamp>/` with `mv`, as above. Keep purchases, inbox,
   budget reservations, init/setup records and financial journals in place.
3. Archive peers. Keep a public CA copy only if it matches the common V2 CA;
   otherwise install the reviewed V2 CA at `STATE/relay/ca.pem`.
4. The buyer config's exact transport fields must become:

   ```json
   {
     "relays": ["https://127.0.0.1:8097", "https://127.0.0.1:8098"],
     "relay_directories": ["https://127.0.0.1:8097", "https://127.0.0.1:8098"],
     "relay_ca_file": "<existing state_dir>/relay/ca.pem",
     "transport_delegation_file": "<this buyer's owner-private finalized delegation>",
     "transport_seed_file": "<this buyer's owner-private 32-byte seed>"
   }
   ```

   These are an update to those five fields of the existing strict config,
   **not a replacement config**. Preserve `token_assets`, budgets, wallet,
   Agent, manifests, endpoints and every other field exactly. Do not copy
   another Agent's delegation/seed or old relay contacts.
5. **Current tooling gate:** `tos-service-buyer init plan|apply` has neither V2
   delegation/seed flags nor an adoption guarantee for a handcrafted existing
   config without its original init journal. There is no standalone buyer
   `preflight` command. Do not invent these flags, rerun provisioning, or use
   normal agent startup (which runs financial duties) as a read-only preflight.
   A reviewed transport-only config update plus a no-financial-send preflight,
   or reviewed init/preflight support, is required before this step can run.
   Providers' init/preflight commands cannot substitute for the buyer's.
6. No provider `offer` step applies to the buyer. Once the reviewed buyer path
   exists, require its exact config/delegation/epoch checks and both authenticated
   relay/directory checks, with unchanged per-asset budgets and reservations.
7. **Only after that gate passes:** `systemctl start tos-local-usdt-buyer` using
   the existing unit's approved `agent --config` invocation. Until then leave
   it stopped; do not erase a journal or reset a budget to make it start.

## Completion evidence

Require both V2 relay descriptions; authenticated list/fetch; hint publication
and resolution through both configured directories; A8 two-copy deposit with one
business execution; all five V1 URLs returning 404 on **both** relay URLs; and
restart/replay-floor checks. Confirm each business config names both URLs and
that no old process, key, peer card or outbox was reused. Retain binary/config
hashes, archive inventory and public receipts without credentials or keys.
A tooling gate, failed preflight, missing evidence or unexpected configuration
change keeps the affected units stopped. No deletion, automatic downgrade,
state migration, financial resend or balance reset is an abort remedy.
