# Local V2 relay cut-over (after 14c, 14d-tools and #183)

This is an operator procedure, **not an action performed by this PR**. Do not
execute before 14c, 14d-tools and #183 are merged, the approved binaries and
network manifest are pinned, and the coordinator has recorded the cut-over gate. Keep all three
business units stopped until their own checks pass. No single-relay test setting
is used. Archiving is not deletion and requires no extra owner approval under
the coordinator's decision; it does not authorize a financial replay.

**BLOCKED until both 14d-tools tooling gates are cleared:** provider re-init
must preserve token configuration and buyer V2 adoption/preflight must be
available in the pinned, reviewed binaries (14d-tools PR: [ai #186](https://github.com/tosnetwork/ai/pull/186)).
The pinned wallet must also include service keygen, supplied-public-key
delegation and raw export from that same PR. Provision and confirm all three
Agents' paired seed/delegation files before starting the barrier.
**Do not begin the business-unit stop barrier, replace 8097, move/archive any
relay directory, execute init or restart a business unit before both gates are
cleared.** Safe documentation review is not clearance. The merge/execution order
is: OpenFox #85 (14c), 14d-tools, #183, coordinator-run local cut-over, PR 15
live evidence. This PR does not execute any cut-over step.

## Inputs and custody

Record each unit's actual `User`, `Group`, `ExecStart`, configuration path and
`state_dir` from its installed unit/configuration. Do not infer these from a
unit name or substitute an empty/new state directory. The provider/buyer binary
paths below mean the approved new binaries, not the old installed executables.
Run the business archive/client-CA blocks and every business CLI as **that unit's
recorded custody account and group** (account/TLS provisioning, systemctl and service
installation run as the operator). This keeps the new 0700 relay directory and 0600 CA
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

## Provision relay custody and local TLS (before the stop barrier)

Only after both tooling gates below are cleared, prepare these new paths as the
operator. Existing 8097 is plain HTTP: it supplies no CA to reuse. Choose either
a reviewed existing **local** CA with its signing key available offline, or the
new-CA branch below. Both relays and all three business clients must trust the
same CA. These commands do not replace or stop a service.

Run in Bash with failure stopping execution. Refuse pre-existing accounts or
paths whose ownership or purpose is uncertain; never repurpose another account.
For each existing named account, inspect `getent passwd`/`getent group` and
require its matching primary group, system-only UID, locked password and
`/usr/sbin/nologin` shell before proceeding. For a fresh setup:

```sh
set -euo pipefail
for port in 8097 8098; do
    account="ai-relay-$port"
    if ! getent group "$account" >/dev/null; then
        groupadd --system "$account"
    fi
    if ! getent passwd "$account" >/dev/null; then
        useradd --system --gid "$account" --home-dir "/var/lib/$account" \
          --no-create-home --shell /usr/sbin/nologin "$account"
        passwd --lock "$account"
    fi
    test "$(id -gn "$account")" = "$account"
    test "$(getent passwd "$account" | cut -d: -f7)" = /usr/sbin/nologin
    root="/var/lib/$account"
    test ! -L "$root"
    install -d -o "$account" -g "$account" -m 0700 "$root"
    for part in store reader tls; do
        test ! -L "$root/$part"
        install -d -o "$account" -g "$account" -m 0700 "$root/$part"
    done
    # Both stores/checkpoints must be fresh. Never reset a used store.
    test -z "$(find "$root/store" "$root/reader" -mindepth 1 -print -quit)"
done
test ! -L /etc/ai-relay-v2
install -d -o root -g root -m 0755 /etc/ai-relay-v2
```

`/etc/ai-relay-v2` needs traversal by both distinct relay users; individual
configurations are 0640 root:their-relay-group. Private roots prevent the users
reading each other's TLS keys, stores or checkpoints. No recursive ownership
change touches existing business state. Do not overwrite an existing TLS key.

Set `CA_WORK` to a **fresh private signing workspace on protected operator
storage**, outside every service/state directory. `V2_CA` is the public certificate
path only. The **new-CA path is interactive**: OpenSSL prompts for the passphrase at key
creation and whenever the CA key signs a certificate. The CA key is encrypted; never pass its password in
arguments, configuration, shell history or receipts. New-CA option:

```sh
: "${CA_WORK:?choose a fresh private signing workspace}"
test ! -e "$CA_WORK"
(umask 0077; mkdir -m 0700 -- "$CA_WORK")
openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 \
  -aes-256-cbc -out "$CA_WORK/ca.key"
openssl req -new -x509 -sha256 -days 3650 -key "$CA_WORK/ca.key" \
  -subj /CN=local-packet-relay-ca \
  -addext basicConstraints=critical,CA:TRUE,pathlen:0 \
  -addext keyUsage=critical,keyCertSign,cRLSign -out "$CA_WORK/ca.pem"
CA_CERT="$CA_WORK/ca.pem"
CA_KEY="$CA_WORK/ca.key"
```

Alternatively set `CA_CERT` and `CA_KEY` to the reviewed existing local CA pair
and create a fresh private `CA_WORK` for the leaf requests (instead of running
the new-CA branch):

```sh
: "${CA_CERT:?set the reviewed existing public CA certificate}"
: "${CA_KEY:?set its protected signing key path}"
: "${CA_WORK:?choose a fresh private signing workspace}"
test ! -e "$CA_WORK"
(umask 0077; mkdir -m 0700 -- "$CA_WORK")
```

Verify the CA is a currently valid CA certificate, the key matches it and it is approved for this
use; do not choose a CA merely because a file is present. The encrypted CA key
stays in operator custody and is never installed in `/etc/ai-relay-v2` or any
service root. Require enough CA lifetime to cover the 90-day leaves (renew
before expiry). For either choice:

```sh
openssl x509 -in "$CA_CERT" -checkend 7776000 -noout
openssl x509 -in "$CA_CERT" -noout -ext basicConstraints | grep -F "CA:TRUE"
openssl pkey -in "$CA_KEY" -pubout -out "$CA_WORK/ca-key.pub"
openssl x509 -in "$CA_CERT" -pubkey -noout > "$CA_WORK/ca-cert.pub"
cmp "$CA_WORK/ca-key.pub" "$CA_WORK/ca-cert.pub"
openssl verify -CAfile "$CA_CERT" "$CA_CERT"
for port in 8097 8098; do
    test ! -e "$CA_WORK/server-$port.key"
    (umask 0077
     openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 \
       -out "$CA_WORK/server-$port.key")
    openssl req -new -sha256 -key "$CA_WORK/server-$port.key" \
      -subj "/CN=local-packet-relay-$port" -out "$CA_WORK/server-$port.csr"
    printf '%s\n' 'basicConstraints=critical,CA:FALSE' \
      'keyUsage=critical,digitalSignature' 'extendedKeyUsage=serverAuth' \
      'subjectAltName=IP:127.0.0.1' > "$CA_WORK/server-$port.ext"
    SERIAL="0x01$(openssl rand -hex 15)"
    openssl x509 -req -sha256 -days 90 -in "$CA_WORK/server-$port.csr" \
      -CA "$CA_CERT" -CAkey "$CA_KEY" -set_serial "$SERIAL" \
      -extfile "$CA_WORK/server-$port.ext" -out "$CA_WORK/server-$port.crt"
    openssl verify -CAfile "$CA_CERT" -purpose sslserver \
      -verify_ip 127.0.0.1 "$CA_WORK/server-$port.crt"
    account="ai-relay-$port"
    test ! -e "/var/lib/$account/tls/server.key"
    test ! -e "/var/lib/$account/tls/server.crt"
    install -o "$account" -g "$account" -m 0600 \
      "$CA_WORK/server-$port.key" "/var/lib/$account/tls/server.key"
    install -o "$account" -g "$account" -m 0644 \
      "$CA_WORK/server-$port.crt" "/var/lib/$account/tls/server.crt"
done
test ! -e /etc/ai-relay-v2/ca.pem
install -o root -g root -m 0644 "$CA_CERT" /etc/ai-relay-v2/ca.pem
V2_CA=/etc/ai-relay-v2/ca.pem
# Only after both installed copies and certificate verification succeeded:
for port in 8097 8098; do
    shred -u -- "$CA_WORK/server-$port.key"
done
```

Inspect the certificate constraints and retain public fingerprints and expiry,
not private keys. Keep the protected signing workspace and encrypted CA key offline after
issuance. The plaintext leaf private keys have been removed from `CA_WORK` with
`shred -u`; their installed service-custody copies remain. Retain public
certificates/requests and receipts, never extra plaintext key copies. Later business archive steps install only
`V2_CA` into each custody account's new `relay/ca.pem`. Do not copy either leaf
private key to a business account. A partial provisioning failure is inspected
and resumed explicitly; it does not authorize starting the stop barrier.

## Provision each Agent's transport files (before the stop barrier)

Do this **separately** for `tos-local-usdt-provider-serve`,
`tos-local-usdc-provider-serve` and `tos-local-usdt-buyer`. Use that unit's existing
Agent and state directory. The seed stays in the unit's custody account; only
the public key crosses to the controller operator. Key generation never opens
a vault. The controller key stays in the operator's vault. Do not use the
vault-key mode (`--key-name`): it cannot supply a service seed file.

The following is an attended template, not a live driver. First record the unit
identity and set the public, reviewed inputs. `WALLET` is the approved new
`tos-service-wallet` binary. `STATE` and `AGENT` come from **this** unit's config
(`agent_id` for a provider, `buyer_agent_id` for the buyer). `OP_ROOT` is an
existing 0700 operation directory owned by the controller operator, outside all
service state. Its vault environment and relay token never go to the service.

```sh
set -euo pipefail
: "${UNIT:?choose one of the three named business units}"
case "$UNIT" in
  tos-local-usdt-provider-serve|tos-local-usdc-provider-serve|tos-local-usdt-buyer) ;;
  *) printf '%s\n' 'wrong business unit' >&2; exit 1;;
esac
systemctl show "$UNIT" -p User -p Group
CUSTODY_USER=$(systemctl show "$UNIT" -p User --value)
CUSTODY_USER=${CUSTODY_USER:-root}
CUSTODY_GROUP=$(systemctl show "$UNIT" -p Group --value)
CUSTODY_GROUP=${CUSTODY_GROUP:-$(id -gn "$CUSTODY_USER")}
: "${STATE:?read this unit state_dir}"
: "${AGENT:?read this unit Agent id}"
: "${WALLET:?approved wallet tool}"
: "${OP_ROOT:?existing private controller operation directory}"
STAMP=$(date -u +%Y%m%dT%H%M%SZ)
TRANSPORT_DIR="$STATE/transport-v2"
test ! -L "$TRANSPORT_DIR"
sudo -u "$CUSTODY_USER" -g "$CUSTODY_GROUP" -- install -d -m 0700 "$TRANSPORT_DIR"
SEED="$TRANSPORT_DIR/seed-$STAMP.bin"
DELEGATION="$TRANSPORT_DIR/delegation-$STAMP.bin"
PUBLIC_RECEIPT="$OP_ROOT/$UNIT-$STAMP.public.hex"
(
  umask 0077
  set -o noclobber
  sudo -u "$CUSTODY_USER" -g "$CUSTODY_GROUP" -- \
    env -u VAULT_URL -u TOS_SERVICE_RELAY_TOKEN \
    "$WALLET" transport-keygen --seed-out "$SEED" > "$PUBLIC_RECEIPT"
)
PUBLIC_HEX=$(cat "$PUBLIC_RECEIPT")
test "${#PUBLIC_HEX}" = 64
case "$PUBLIC_HEX" in *[!0-9a-f]*) printf '%s\n' 'invalid public key receipt' >&2; exit 1;; esac
```

Review `User`/`Group`; an empty systemd value means its documented root/default
primary-group semantics, not a guessed unrelated account. The transport
subdirectory is outside `relay/`, so carriage archival cannot move the seed.
Never pass `sudo -E`, the operator's vault environment, or the seed bytes to
`transport-delegate`. The public receipt is safe to retain in the private
operation record. A failed/interrupted keygen never authorizes overwriting its
seed path. If it stopped before yielding a public receipt, preserve that
unissued seed and choose a new name; do not guess or delegate a different key.

As the operator holding the controller vault, set `TRANSPORT_CONFIG` to its
owner-private approved Registry v2 network/read/relay JSON (the wallet README
lists its exact fields). Set `OP_TOSCTL`, `OP_TOSCTL_SHA256`, `OP_TOSCTL_CONFIG`
and `CONTROLLERS` (a Bash array) from that controller vault, not the service's
transport seed. Record the **current positive finalized** authorization epoch
as `AUTHORIZATION_EPOCH`; never assume 1. The tool independently re-reads the
same Agent and refuses an outdated epoch before signing. Lifetime is **30 days**;
relay+hints (mask 3) is required by provider and buyer, though generic delegation
exports may legitimately have other purposes.

```sh
: "${TRANSPORT_CONFIG:?approved operator transport config}"
: "${AUTHORIZATION_EPOCH:?current finalized epoch, not a default}"
ISSUE_JOURNAL="$OP_ROOT/$UNIT-$STAMP.issue"
DELEGATION_TMP="$OP_ROOT/$UNIT-$STAMP.delegation"
DELEGATION_JSON="$OP_ROOT/$UNIT-$STAMP.result.json"
CONTROLLER_ARGS=()
for name in "${CONTROLLERS[@]}"; do CONTROLLER_ARGS+=(--authority-controller "$name"); done
(
  umask 0077
  set -o noclobber
  "$WALLET" transport-delegate --transport-config "$TRANSPORT_CONFIG" \
    --journal "$ISSUE_JOURNAL" --agent "$AGENT" \
    --transport-public-key "$PUBLIC_HEX" --purposes relay,hints \
    --authorization-epoch "$AUTHORIZATION_EPOCH" --lifetime-seconds 2592000 \
    --tosctl "$OP_TOSCTL" --tosctl-sha256 "$OP_TOSCTL_SHA256" \
    --tosctl-config "$OP_TOSCTL_CONFIG" "${CONTROLLER_ARGS[@]}" \
    --delegation-out "$DELEGATION_TMP" > "$DELEGATION_JSON"
)
```

Review the complete action and type its complete hash at the prompt. Do not
pipe an unreviewed confirmation. The existing action relay pays/submits through
its existing token path; no new authority is introduced. Success means fresh
finalized admission, not merely a relay acknowledgement. The raw output is
exactly 167 bytes; JSON on stdout is a public receipt, not the raw file. If a
submission is unknown, keep the same journal and public key and rerun only to
reconcile; never create a second operation automatically. An already existing
`--delegation-out` path refuses: inspect it and use a fresh output name with the
same journal if needed. No seed is exported from any vault.

Install the raw file **under the unit's UID**, with exclusive creation and
sync, so even a substituted service-owned path cannot turn an operator write
into a privileged overwrite. The operator reads only public delegation data:

```sh
cat "$DELEGATION_TMP" | sudo -u "$CUSTODY_USER" -g "$CUSTODY_GROUP" -- \
  python3 -c '
import os, sys
raw = sys.stdin.buffer.read(168)
if len(raw) != 167:
    raise SystemExit("expected the raw 167-byte delegation")
path = sys.argv[1]
fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
with os.fdopen(fd, "wb") as out:
    out.write(raw)
    out.flush()
    os.fsync(out.fileno())
parent = os.open(os.path.dirname(path), os.O_RDONLY | os.O_DIRECTORY)
try:
    os.fsync(parent)
finally:
    os.close(parent)
' "$DELEGATION"
sudo -u "$CUSTODY_USER" -g "$CUSTODY_GROUP" -- \
  test "$(stat -c %a "$DELEGATION")" = 600
```

Record `SEED`, `DELEGATION`, public key, admission receipt and operation journal
for **this Agent only**. Use those two file paths in its later init commands.
Do not print/copy the seed into operator evidence, another service or a vault.
A leaked transport key is revoked alone with Registry v2 withdrawal of its
admitted digest; it never requires giving the service the controller key.
Suspected compromise uses a fresh seed, not same-seed renewal.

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

After the renderer succeeds, install the config ownership and modes explicitly:

```sh
for port in 8097 8098; do
    chown "root:ai-relay-$port" "/etc/ai-relay-v2/relay-$port.json"
    chmod 0640 "/etc/ai-relay-v2/relay-$port.json"
done
```

The configs are root-owned and group-readable only by the corresponding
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

**Provider tooling gate ([ai #186](https://github.com/tosnetwork/ai/pull/186)):** require a binary containing the reviewed
`RunInit` token-preservation fix and the all-section re-init regression. Record
its commit and digest before any stop/archive step. A successful exit alone is
insufficient: compare the snapshot's entire `token` and `provider` sections,
Agent/wallet identities, prices and budgets after init. On unexpected change,
keep the unit stopped and restore the exact original config from its private
snapshot; retain both versions and the archive. Never proceed as a native
provider because a token section disappeared.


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
5. **Buyer tooling gate ([ai #186](https://github.com/tosnetwork/ai/pull/186)):** pin the reviewed buyer binary containing
   transport-only existing-config init and read-only finalized preflight. This
   gate must already be cleared before the stop barrier, not checked only here.
   As this buyer's recorded custody account, set `BUYER`, `CONFIG`,
   `GLOBAL_CONFIG`, `DELEGATION` and `SEED` from its approved deployment. Run:

   ```sh
   BUYER_INIT_ARGS=(--config "$CONFIG" --global-config "$GLOBAL_CONFIG"
     --relay "$RELAY1" --relay "$RELAY2"
     --relay-directory "$RELAY1" --relay-directory "$RELAY2"
     --relay-ca-file "$STATE/relay/ca.pem"
     --transport-delegation-file "$DELEGATION" --transport-seed-file "$SEED")
   "$BUYER" init plan "${BUYER_INIT_ARGS[@]}"
   # Review: existing finalized Agent/wallet, transport-only configuration.
   "$BUYER" init apply "${BUYER_INIT_ARGS[@]}"
   "$BUYER" preflight --config "$CONFIG"
   ```

   Do not pass identity, financial policy or per-asset overrides. Init adopts
   the existing config even without the old registration journal; it does not
   provision a second Agent. An absent/malformed config is not an adoption.
6. No provider `offer` step applies. Require preflight exit 0, both authenticated
   relays/directories and current finalized delegation/epoch checks. Compare the
   entire non-transport configuration and financial reservations to the private
   snapshot. Do not use normal agent startup (which runs financial duties) as
   preflight.
7. Only then `systemctl start tos-local-usdt-buyer` using the existing unit's
   approved `agent --config` invocation. Failure keeps it stopped; do not erase a
   journal or reset a budget to make it start.

## Renewals (do not reset any V2 or financial journal)

Preflight reports delegation days remaining and, over verified TLS, the earliest
certificate expiry in the connection's verified chain. HTTP has no certificate
to report. Inspect these diagnostics before expiry; local delegations last
**30 days**, leaf certificates **90 days**. The expiry checks themselves use
seconds, not rounded display days. An expired or unavailable check is not an
extension. Renew one Agent/relay at a time and retain all old receipts/configs.

### Delegation: same seed, new admission

For routine renewal, keep the exact `SEED` and original `PUBLIC_HEX`. Do **not**
run keygen again, move `relay/`, or recreate carrier/financial state. Read the
current finalized epoch again. As the controller operator, use the same approved
configuration and controller inputs from the provisioning section, but a fresh
operation journal and output names:

```sh
STAMP=$(date -u +%Y%m%dT%H%M%SZ)
ISSUE_JOURNAL="$OP_ROOT/$UNIT-renew-$STAMP.issue"
DELEGATION_TMP="$OP_ROOT/$UNIT-renew-$STAMP.delegation"
NEW_DELEGATION="$TRANSPORT_DIR/delegation-renew-$STAMP.bin"
"$WALLET" transport-delegate --transport-config "$TRANSPORT_CONFIG" \
  --journal "$ISSUE_JOURNAL" --agent "$AGENT" \
  --transport-public-key "$PUBLIC_HEX" --purposes relay,hints \
  --authorization-epoch "$AUTHORIZATION_EPOCH" --lifetime-seconds 2592000 \
  --tosctl "$OP_TOSCTL" --tosctl-sha256 "$OP_TOSCTL_SHA256" \
  --tosctl-config "$OP_TOSCTL_CONFIG" "${CONTROLLER_ARGS[@]}" \
  --delegation-out "$DELEGATION_TMP"
```

Review/type the action hash and require finalized success. If interrupted,
reconcile that same journal; a new journal is for a **new renewal**, never an
automatic retry. Install into `NEW_DELEGATION` using the exclusive custody-UID
install block above, with `DELEGATION` temporarily set to `NEW_DELEGATION`; keep
the old configured `DELEGATION` path separately as `ACTIVE_DELEGATION`.
The new raw file must have the same public key, this Agent/current epoch, both
purposes and a fresh expiry. Stop this business unit; retain a private copy of
the old public delegation, then switch in the same directory atomically:

```sh
systemctl stop "$UNIT"
# ACTIVE_DELEGATION is the exact currently configured delegation path.
: "${ACTIVE_DELEGATION:?record the current configured delegation path}"
sudo -u "$CUSTODY_USER" -g "$CUSTODY_GROUP" -- \
  mv -T -- "$NEW_DELEGATION" "$ACTIVE_DELEGATION"
```

As this unit's custody account, with **its** existing service environment,
run `"$PROVIDER" preflight --rail-config "$CONFIG"` for a provider or
`"$BUYER" preflight --config "$CONFIG"` for the buyer. Require exit 0, the same
seed/public key and fresh remaining days, then `systemctl start "$UNIT"` and
repeat preflight. This stop/start is the unit restart; a failure keeps it
stopped with both public records retained. Do not fall back to revoked data.
After the new admission and runtime are verified, the operator may withdraw
the superseded digest through the existing reviewed Registry v2 action path.
A **compromised** seed instead requires withdrawal plus fresh key generation;
same-seed renewal is not recovery from compromise.

### Certificate: fresh leaf, atomic config switch

Use the same approved local CA; its encrypted key stays outside service custody
and OpenSSL prompts interactively. Run one port at a time, with `port=8097`
then `8098`, and `UNIT` selected from the relay table. Keep the other relay up.
Set `CA_WORK` to a fresh private renewal workspace, and `CA_CERT`/`CA_KEY` to
the protected CA pair. Never reuse a leaf key or overwrite a working name:

```sh
case "$port" in
  8097) RELAY_UNIT=tos-local-token-packet-relay;;
  8098) RELAY_UNIT=tos-local-token-packet-relay-2;;
  *) printf '%s\n' 'wrong relay port' >&2; exit 1;;
esac
: "${CA_WORK:?fresh private renewal workspace}"
test ! -e "$CA_WORK"
(umask 0077; mkdir -m 0700 -- "$CA_WORK")
STAMP=$(date -u +%Y%m%dT%H%M%SZ)
account="ai-relay-$port"
KEY="$CA_WORK/server-$port-$STAMP.key"
CERT="$CA_WORK/server-$port-$STAMP.crt"
test ! -e "$KEY"
test ! -e "$CERT"
(umask 0077
 openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$KEY")
openssl req -new -sha256 -key "$KEY" -subj "/CN=local-packet-relay-$port" \
  -out "$CA_WORK/server-$port-$STAMP.csr"
printf '%s\n' 'basicConstraints=critical,CA:FALSE' \
  'keyUsage=critical,digitalSignature' 'extendedKeyUsage=serverAuth' \
  'subjectAltName=IP:127.0.0.1' > "$CA_WORK/server-$port-$STAMP.ext"
SERIAL="0x01$(openssl rand -hex 15)"
openssl x509 -in "$CA_CERT" -checkend 7776000 -noout
openssl x509 -req -sha256 -days 90 -in "$CA_WORK/server-$port-$STAMP.csr" \
  -CA "$CA_CERT" -CAkey "$CA_KEY" -set_serial "$SERIAL" \
  -extfile "$CA_WORK/server-$port-$STAMP.ext" -out "$CERT"
openssl verify -CAfile "$CA_CERT" -purpose sslserver -verify_ip 127.0.0.1 "$CERT"
```

Stop that relay before installing, and confirm no other writer. Create a fresh
versioned TLS directory. Install the pair **as the relay UID**; the operator
feeds the verified files over stdin, and no privileged destination write can
follow a service-controlled path:

```sh
systemctl stop "$RELAY_UNIT"
LEAF_DIR="/var/lib/$account/tls/leaf-$STAMP"
sudo -u "$account" -g "$account" -- test ! -e "$LEAF_DIR"
sudo -u "$account" -g "$account" -- install -d -m 0700 "$LEAF_DIR"
for kind in key crt; do
    if test "$kind" = key; then SOURCE="$KEY"; else SOURCE="$CERT"; fi
    cat "$SOURCE" | sudo -u "$account" -g "$account" -- python3 -c '
import os, sys
raw = sys.stdin.buffer.read(65537)
if not raw or len(raw) > 65536:
    raise SystemExit("invalid TLS material size")
fd = os.open(sys.argv[1], os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
with os.fdopen(fd, "wb") as out:
    out.write(raw)
    out.flush()
    os.fsync(out.fileno())
parent = os.open(os.path.dirname(sys.argv[1]), os.O_RDONLY | os.O_DIRECTORY)
try:
    os.fsync(parent)
finally:
    os.close(parent)
' "$LEAF_DIR/server.$kind"
done
```

Rather than replacing a cert and key in separate live writes, prepare a config
that points to both new names and atomically switch **that one config file**.
This preserves the store, replay/checkpoint state, URL, reader pins and CA:

```sh
CONFIG="/etc/ai-relay-v2/relay-$port.json"
NEXT_CONFIG="$CONFIG.next-$STAMP"
python3 - "$CONFIG" "$NEXT_CONFIG" "$LEAF_DIR" <<'PY'
import json, os, sys

def unique(pairs):
    out = {}
    for key, value in pairs:
        if key in out:
            raise ValueError("duplicate config field")
        out[key] = value
    return out

with open(sys.argv[1]) as source:
    config = json.load(source, object_pairs_hook=unique)
config["tls_cert"] = sys.argv[3] + "/server.crt"
config["tls_key"] = sys.argv[3] + "/server.key"
fd = os.open(sys.argv[2], os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
with os.fdopen(fd, "w") as out:
    json.dump(config, out, indent=2)
    out.write("\n")
    out.flush()
    os.fsync(out.fileno())
PY
chown "root:$account" "$NEXT_CONFIG"
chmod 0640 "$NEXT_CONFIG"
# Keep the old config privately in the operation record before this switch.
mv -T -- "$NEXT_CONFIG" "$CONFIG"
sync -f /etc/ai-relay-v2
shred -u -- "$KEY"
systemctl start "$RELAY_UNIT"
```

Require the same effective URL, new public certificate fingerprint/expiry,
working authenticated V2 operations and both relays' descriptions. Allow the
existing durable replay F+1 restart floor; never remove a store/checkpoint to
accelerate it. Re-run provider and buyer preflight under their own custody
accounts. If any check fails, keep the affected unit stopped, retain evidence
and investigate. No automatic downgrade or state reset is a renewal step.
Only the encrypted CA signing key stays in the protected CA workspace; leaf
private working copies are removed with `shred -u` after verified installation.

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
