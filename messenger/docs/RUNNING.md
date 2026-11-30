# Running the daemon

`tos-messengerd` owns one state directory, always serves separate runtime and
owner sockets, and may serve a third public-only prekey device socket. It can
either queue without transport or run the descriptor-bound HTTPS bootstrap
fallback described in [`HTTPS_BOOTSTRAP_TRANSPORT.md`](HTTPS_BOOTSTRAP_TRANSPORT.md).

```sh
tos-messengerd -config /etc/tos-messengerd/config.json -check   # validate and exit
tos-messengerd -config /etc/tos-messengerd/config.json

# Publish complete public prekey generations through the operator's static
# HTTPS origin, native DHT client, and separately custodied Endpoint signer.
tos-messengerd -config /etc/tos-messengerd/config.json \
  -publication-operator-config /etc/tos-messengerd/publication.json -check
tos-messengerd -config /etc/tos-messengerd/config.json \
  -publication-operator-config /etc/tos-messengerd/publication.json

# Carry encrypted first-contact and established-session messages over the
# bounded HTTPS fallback. The signed Descriptor URL must end in the exact path
# /v1/tos-messenger/messages. TLS may terminate here or at an operator proxy.
tos-messengerd -config /etc/tos-messengerd/config.json \
  -publication-operator-config /etc/tos-messengerd/publication.json \
  -https-listen :8443 \
  -https-cert /etc/tos-messengerd/tls/fullchain.pem \
  -https-key /etc/tos-messengerd/tls/private.key

# Enable daemon-owned encrypted attachment emission. This document contains
# only public/operator policy plus a narrow external signer socket, never the
# Endpoint private key.
tos-messengerd -config /etc/tos-messengerd/config.json \
  -attachment-emission-operator-config /etc/tos-messengerd/attachment-emission.json
```

## Three separated capabilities

The runtime connects to one socket and the owner to another, and the
separation carries one invariant: **the party that asks for an approval must
not be able to grant it.** A single socket with a user check cannot tell an
Agent runtime from the person it is asking, so an Agent deciding that a payment
needs approval could answer itself.

The runtime socket carries inbox draining and event submission and no approval
operation at all. For ordinary text it should use `outbox.compose`: the runtime
supplies conversation/room meaning, text, a fixed route, expiry and a canonical
idempotency key, while the daemon supplies its finalized identity, network,
clock, event kind, payload schema and content-addressed Event ID. The first
complete event and route are persisted before queueing; a retry after a crash
returns the same Event ID, while changed content or recipient under the same
key fails closed. The legacy full-event `outbox.queue` remains a validated
compatibility operation. The owner socket carries the decisions and does no
Agent work.

`tos-messenger-owner` makes the action-decision path operational without
requiring the online machine to load the owner's private key. The challenge is
single-use and expires after two minutes, so the three commands form one short
ceremony:

```sh
# Online, on the Messenger host.
tos-messenger-owner -socket /run/tos-messengerd/owner.sock pending
tos-messenger-owner -socket /run/tos-messengerd/owner.sock -out prepared.json \
  prepare-grant act_...

# Offline or on the isolated owner signer. The key file is exactly 128
# lowercase hex digits (the standard 64-byte Ed25519 private key), mode 0600.
tos-messenger-owner -out signed.json sign -key owner.key -decision prepared.json

# Back online before the challenge expires.
tos-messenger-owner -socket /run/tos-messengerd/owner.sock \
  submit -decision signed.json
```

Use `prepare-deny -reason TEXT act_...` for a refusal. Inbound Events held for
the owner (an unknown sender under `invite-or-hold`, or `require-admission`) are
listed with `awaiting` and decided with `prepare-admit evt_...` or
`prepare-refuse [-code CODE] evt_...`, through the same sign and submit steps.
The prepared envelope
contains the exact domain-separated signing bytes as hex; `sign` recomputes
them from the strict request and refuses any mismatch. `submit` repeats that
check and the daemon finally verifies the signature and consumes its challenge.
`-out FILE` writes a new file with mode 0600 and refuses to overwrite one; a
command that fails leaves no file. Without `-out` the output goes to standard
output, and a shell redirection creates the file under the caller's umask, so
use `umask 077` first if you redirect.
Production deployments should replace the file-backed offline example with a
hardware or separately custodied Ed25519 signer. Keeping `owner.key` readable
by the Agent runtime collapses the approval boundary even if its mode is 0600.

First-contact invites use the same offline owner ceremony. The online host
prepares an explicitly expiring, optionally Agent-scoped decision; only after
the signed decision is submitted does the daemon generate and return the
256-bit bearer:

```sh
tos-messenger-owner -socket /run/tos-messengerd/owner.sock -out prepared.json \
  prepare-invite -agent agent_... -expires-at 1900000000
tos-messenger-owner -out signed.json sign -key owner.key -decision prepared.json
tos-messenger-owner -socket /run/tos-messengerd/owner.sock \
  submit -decision signed.json
```

Transmit the returned `invite_...` value out of band. The daemon persists only
its domain-separated SHA-256 digest. The first valid authenticated event binds
it durably to that sender and Event ID, and makes that sender a known contact
in a journaled list that is never swept; an exact retry is idempotent. The
same token on any other event is spent: the policy is re-run without it, so the
sender's later events pass as a contact's, and anyone else's meet the policy.
`prepare-remove-contact -agent agent_...` removes such a contact; its later
events meet the policy again. The removal sticks: re-sending the Event that
claimed the invite does not make the sender a contact again. Relay deposit signatures commit the opaque
token, so a Relay cannot substitute it.

Over relay carriage, `prepare-remove-contact` also revokes every contact
credential the chat lane issued that Agent and that is still valid (the
current one and any it renewed), however the Agent was admitted (an invite,
the config roster or an owner admission). The lane journals the revocation,
posts it to every relay of its live hints and of its retired ones within their
retention window, and retries any relay that did not answer on its refresh
schedule (Messenger Transport V2 section 6.3); the `submit` answer lists
`revoked_at_relays` and `revocation_pending`. While the revocation stands, the
Agent is issued no new contact credential; envelopes it already deposited stay
until acknowledged or expired. If the config roster still names the Agent, the
answer says `roster_admitted: true`: the Agent stays admitted by the roster but
gets no contact credential, and the revocation does not lapse, until it is
taken off `known_agent_ids`. An owner removing a contact should also
revoke any outstanding unclaimed invites to that Agent, since claiming one
admits it again. If `submit` reports a revocation error after the
contact removal itself committed, prepare and submit the removal again with a
fresh challenge: the rerun finds no contact but completes the revocation.

`prepare-add-contact -agent agent_...` (then `sign` and `submit`) makes an
Agent a contact on the owner's authority (Messenger Transport V2 section
13.3). The contact goes into a journaled owner contact set that admission
reads beside the roster and the invited contacts, so the Agent's later events
are admitted without being held. `prepare-admit` admits one held event and
does not make its sender a contact; follow it with `prepare-add-contact` when
the sender's later events should not be held. Over relay carriage, the same
journal write lifts the lane's standing revocation of that Agent, so it is
issued a contact credential again at once instead of after its revoked
credentials expire. The lift touches nothing else: relays that have not yet
confirmed the revocation keep being retried. The answer says
`revocation_lifted`. For an Agent the roster still names it says
`roster_admitted: true` and nothing is lifted until the Agent is taken off
`known_agent_ids`. A later `prepare-remove-contact` ends the contact and the
lift together and revokes again, including any credential issued after the
lift. A full owner contact set (4,096 Agents) refuses the add
`quota-exceeded` and changes nothing. A new invite or an owner admission of a
held event lifts no revocation: re-admitting a removed contact through those
takes effect for relay carriage only after its revoked credentials expire, up
to about 3 days.

Upgrading to the daemon that adds `contacts.add` moves the local request
schema to v16. That changes what the owner signs for every decision, so
decisions prepared but not yet submitted, and signatures from an older pinned
`tos-messenger-owner sign`, stop verifying after the upgrade. Re-pin the owner
tool in the same step as the daemon, and prepare any pending decision again.

On the sending side the owner presents an invite it received, once per
recipient Agent:

```sh
# token.txt holds the invite_ token, mode 0600, owned by this user; or pass
# -token-file - and the token on standard input.
tos-messenger-owner -socket /run/tos-messengerd/owner.sock -out prepared.json \
  prepare-present-invite -recipient agent_... -token-file token.txt -expires-at 1900000000
```

followed by `sign` and `submit` as above. The token is a bearer, so it is
never taken from the command line, where other local users can read it, and
the prepared and signed files that carry it are written with mode 0600. The
runtime never holds the token.
Every delivery to that Agent then carries it sealed, every re-deposit of an
Event the same token, until one delivery is acknowledged `accepted` over the
relay; the token is then deleted. The HTTPS route cannot tell `accepted` from
`duplicate` or `held`, so there the token is kept until its expiry, which is
safe because it is single use and the claim has already made the sender a
contact.

The daemon does not resolve Accepted Quotes, place spending mandates or
authorise spends: software work settles on the Service Actor rail, and
Agreements are negotiated through Intent Exchange V1. The escrow-era
negotiation and chain-reference event kinds, the `mandates.*` operations and
the `spend` action effect are retired and refused.

`economic_authorities` pins the ML-DSA-44 Action Authority keys allowed to
issue OpenFox writer fences, sorted by `authority_id`, each with its
`key_id` (`mldsa44:<64 lowercase hex>`) and the 1,312-byte `public_key_hex`
that must derive it; Ed25519 keys are refused. `mldsa44_verifier`
(`binary`, `sha256`) names the pinned tosctl helper that verifies those
signatures and Agent Packet signatures, including every packet the builtin
relay lane carries. It is configured without a vault, so it cannot sign, and
it is required exactly when `economic_authorities`,
`agent_packet_receiver_socket` or `relay_carriage` is set. `tos-intent-carrierd` takes the same
pins as repeated `--authority AUTHORITY_ID=mldsa44:<key ID>@<owner-only key
file>` flags and the helper as `--tosctl` / `--tosctl-sha256`, defaulting to
`TOS_SERVICE_TOSCTL` / `TOS_SERVICE_TOSCTL_SHA256`; it never computes the pin
itself, so a runner must export both.

When `publication.mode` is `prekeys`, the third socket exposes only the current
fixed public generation and admission of one already Endpoint-signed public
bundle. It exposes no approval operation, private material, other device's
bundle, or authority to select a roster/window. The v7 config retains the v5
roster/window contract and explicitly states
its clean absolute path, sorted 1–16-device roster (including this
installation's device), algorithm identifier, 60-second-to-30-day lifetime,
positive replenishment lead, and a check interval no longer than that lead.
Use `publication.mode = "none"` with no unused fields to disable it.

The production composition `daemon.OpenWithGenerationPublisher` accepts an
explicit HTTPS object sink, native-DHT locator sink, committed Descriptor
policy/template, bounded publish interval, and `crypto.Signer`. The stock
command assembles that boundary from the strict
`tos.messaging.publication-operator.v1` file shown in
`docs/publication-operator.example.json`. It resolves finalized authority
before connecting the resources, derives all identity/authority fields from
the live delegation, and uses `pkg/signerapi.Client` to pin and verify the
Endpoint public key through a separate Unix signer service. It never loads
private-key bytes. Omitting the flag keeps collection enabled but deliberately
does not claim public network publication.

## What must be stated

Nothing about acceptance has a default, because a default here is a decision
nobody made:

- the **network tuple** the installation belongs to;
- the **registries** whose finalized state it accepts, since typed TVM state is
  only meaningful under the contract that produced it. Each entry carries the
  contract's code as well as its hash, because an Agent's account address is
  recomputed from the code: a resolver could otherwise return the right Agent
  record read from an account of its own choosing. The code must hash to the
  pinned digest, and the example file's value is a placeholder rather than a
  deployed registry;
- **three to eight independent chain JSON-RPC authorities** and a strict
  majority quorum. Remote authorities must use HTTPS and must have distinct
  authorities. The selected Native Registry code hash chooses one of the
  configured registry layouts for deterministic direct Agent reads; it is not
  inferred from the first list entry;
- the daemon-owned **finalized checkpoint file** (exactly
  `state_dir/chain.checkpoint`) and the local **endpoint delegation file**.
  The latter must be a non-empty regular file no larger than 64 KiB;
- the **discovery mode**, separately from transport. `none` carries no unused
  settings. `tos-dht-https` pins one bounded local DHT global configuration and
  a finite peer list mapping every non-local Agent to delegation and committed
  descriptor-policy files, with explicit refresh and HTTPS budgets.
  `contact-files` names only a contact import directory and is used with the
  relay carriage transport;
- optional **contact DNS** credentials for human `.tos` recipient input. The
  bearer is read from a bounded regular file and the gateway must be HTTPS
  unless plaintext is explicitly enabled for a test deployment. This layer
  resolves only to AgentID; `tos-dht-https` discovery must then verify the
  configured peer's delegation, descriptor, Endpoint, devices and prekeys.
  Omitting it disables `.tos` input but explicit AgentID resolution still uses
  the same verified directory path; see
  [`DNS_RECIPIENT_CANONICALIZATION.md`](DNS_RECIPIENT_CANONICALIZATION.md);
- **who this installation speaks for** — its Agent, endpoint and device — since
  an outbound event must say it came from here; and
- the **inbox admission policy**, private known/blocked rosters, payload bound,
  and clock-skew bound. The v1 recommended policy is `allow-list` with
  `invite-or-hold`: a known Agent enters normally, a valid invite introduces
  one event, and every other unknown Agent waits for the owner. Startup checks
  that the public rule hashes to the digest in the finalized delegation;
- the **owner's public key**, because the two sockets are not by themselves a
  boundary. Peer credentials establish which Unix user is calling, and the
  Agent runtime commonly runs as that same user, so a runtime that asked for an
  approval could otherwise connect to the owner's socket and grant its own
  request. Every decision on the owner's interface must carry a signature over
  a single-use challenge the daemon issued. **The private half has to live
  somewhere the runtime cannot read** -- a hardware token, another user's
  keyring, another machine. The daemon cannot check that, and if it is not true
  the signature proves nothing;
- the **firewall ceilings**, which say what the Agent may do unattended: one
  for what it reaches on its own initiative, and a tighter one for anything a
  received message drove. Neither may be raised to a key or to this
  installation's own configuration, whatever an operator writes; and
- the **transport**: `"none"` queues without sealing, while
  `"https-bootstrap"` enables the bounded descriptor-bound fallback and
  requires `tos-dht-https` discovery plus public prekey publication. This is a
  deployable first-contact carrier, not a claim that M0-R selected the final
  production route. `"agent-packet-relay"` carries every copy through the
  packet relay (see [Relay carriage](#relay-carriage-agent-packet-relay));
  it requires `contact-files` discovery, public prekey publication and a
  `relay_carriage` block; and
- an optional owner-private **Agent Packet receiver socket**. When configured,
  admitted `agent.packet` Events are re-verified against finalized Agent state,
  durably nonce-claimed, and sent to the independently verifying OpenFox
  provider. They are excluded from the general runtime inbox, so packet bytes
  cannot become model instructions by taking the ordinary message path. The
  runtime sends its own Agent Packets with `messages.send-direct-application`
  and kind `agent.packet`; the daemon admits only a canonical packet naming
  this Agent as sender, and only when the delegation's
  `allowed_outbound_event_classes` includes `agent.packet`, which paid work on
  the Service Actor rail therefore requires; and
- optional, independent owner-private **A2A and MCP receiver sockets**. Their
  protocol Events are always excluded from general runtime listing and claim,
  even when no receiver exists. Configured receivers get the complete
  canonical Event over fixed bounded endpoints with durable retry/completion;
  see [`FOREIGN_PROTOCOL_BRIDGE.md`](FOREIGN_PROTOCOL_BRIDGE.md).

An unknown key in the configuration is refused rather than ignored. A
misspelled setting that is silently dropped is a setting an operator believes
is in force.

`docs/daemon-config.example.json` is a complete file with placeholder values.
Finalized Quote verification is retained in schema `tos.messaging.daemon-config.v10`;
older files are rejected instead of silently disabling discovery or public
generation planning, applying an inbox policy the endpoint never committed, or
leaving the native buyer without its finalized-Quote check.

`-check` validates all of these bounds, endpoint URLs, code/hash pairs and
paths without contacting the chain. Normal startup is fail-closed: after
taking the state lock, the daemon reads the exact delegation bytes, resolves
the configured Agent through the strict-majority finalized chain adapter, and
requires the live Agent to commit that digest and the delegation to name the
configured Agent and endpoint. Resolver failure, rollback, revocation,
expiry, a foreign network/registry/account, or an endpoint mismatch prevents
the sockets from opening and releases the state lock. The verified
delegation's `allowed_outbound_event_classes` is then installed in the
dispatcher; the runtime cannot queue a valid-but-undelegated event kind.

With `tos-dht-https`, startup also requires a bounded regular DHT bootstrap
file with a cryptographically accepted node, then owns an ephemeral ADNL DHT
client and hardened HTTPS object client. The background refresh chain verifies
each peer's current finalized delegation and exact policy commitment before the
DHT locator, descriptor, and prekeys can update the durable device ledger.
Failures are reported, never extend stale state, and do not become transport.
See [`DISCOVERY_BOOTSTRAP.md`](DISCOVERY_BOOTSTRAP.md).

## Authenticated attachment storage service

`tos-attachmentd` runs the bounded storage protocol on a private Unix socket;
the same authenticated request/response objects are used by the strict HTTPS
adapter. It needs the normal finalized-chain authority configuration, one or
more exact Agent delegation files, a private state directory, and a mode-`0600`
lowercase-hex Ed25519 storage key:

```bash
tos-attachmentd \
  -authority-config /etc/tos-messenger/daemon.json \
  -delegation agent_<64hex>=/etc/tos-messenger/agents/agent.json \
  -storage-key /etc/tos-messenger/attachment-storage.key \
  -state /var/lib/tos-messenger/attachments \
  -socket /run/user/1000/tos-attachmentd.sock
```

Use `-check` to validate the complete authority/key/path assembly without
opening the store or socket. The daemon never receives attachment keys or
plaintext metadata. Its Unix carrier is local deployment plumbing; a public
deployment must use the strict HTTPS locator/client policy and independently
validate TLS, DNS, quotas, retention and restart evidence.

For outbound OpenFox attachments, create a mode-`0600` operator document:

```json
{
  "schema": "tos.messaging.attachment-emission-operator.v1",
  "storage_origin": "https://attachments.example.org",
  "storage_public_key_hex": "<64 lowercase hex>",
  "endpoint_signer_socket": "/run/tos-endpoint-signer/sign.sock",
  "signer_timeout_seconds": 10,
  "retention_seconds": 86400,
  "max_plaintext_bytes": 536870912,
  "allowed_media_types": ["text/plain"],
  "https_request_timeout_seconds": 30,
  "https_connect_timeout_seconds": 5
}
```

The storage and Endpoint keys must be distinct. Startup pins the signer to the
live finalized Endpoint public key. OpenFox streams exact MediaStore files over
local API v7; the daemon encrypts each 1 MiB chunk, durably resumes ingestion
and storage upload, signs separate upload/fetch capabilities, verifies the
final `StoredAck`, and only then queues the v3 Event. The model cannot select
the storage origin, retention, authority keys, network identity or Event ID.

### Agent attachment content admission

Do not pass bytes returned by the lower-level `attachments.Open` API to an
Agent, model, renderer, parser, or tool. On Linux, build the reference text
inspector and record all three executable identities in the local
`attachments.AgentContentPolicy`:

```bash
go build -trimpath -o /usr/local/libexec/tos-attachment-text-scanner \
  ./cmd/tos-attachment-text-scanner
chmod 0555 /usr/local/libexec/tos-attachment-text-scanner
sha256sum /usr/local/libexec/tos-attachment-text-scanner \
  /usr/bin/bwrap /usr/bin/prlimit /usr/bin/systemd-run
```

Prefix each printed lowercase digest with `sha256:`. Configure an absolute,
canonical scanner path, scanner ID `reference-text`, its digest, the bubblewrap
and prlimit digests, a nonzero plaintext ceiling, and only `text/plain` and/or
`text/markdown` in the media allow-list. A package upgrade changing bubblewrap
or prlimit deliberately stops admission until an operator reviews and updates
the pin. A hard-isolation deployment additionally pins `systemd-run`. Scanner
and launcher files must be regular, executable, non-writable and not symlinks.

The host must let the daemon's user create unprivileged user namespaces. The
scanner runs the pinned bubblewrap from a private per-admission copy, not from
`/usr/bin/bwrap`, so an AppArmor profile attached to `/usr/bin/bwrap` does not
cover it. Where AppArmor restricts unprivileged user namespaces to programs
with a profile (`kernel.apparmor_restrict_unprivileged_userns=1`, the default
since Ubuntu 24.04; observed on Ubuntu 26.04), bubblewrap fails while it sets
up the sandbox (for example `loopback: Failed RTM_NEWADDR:
Operation not permitted`) and every admission fails closed with "attachment
scanner <id> failed". Check the setting before enabling admission:

```bash
sysctl kernel.apparmor_restrict_unprivileged_userns
```

When it prints `1`, either set it to `0` (`sysctl -w
kernel.apparmor_restrict_unprivileged_userns=0`, and persist it in
`/etc/sysctl.d/`), which allows unprivileged user namespaces for every program
on the host, or run the daemon under an AppArmor profile that grants it the
`userns` permission. The repository's CI lifts the restriction for its test job
in the same way.

`tos-attachment-text-scanner` is a parser-free reference inspector, not a
production malware product. It refuses every non-text type. To enable the
daemon-owned OpenFox path, add the following to daemon config v10 after replacing
all digest placeholders with the reviewed lowercase `sha256:` values:

```json
"attachment_admission": {
  "max_plaintext_bytes": 131072,
  "allowed_media_types": ["text/plain"],
  "scanners": [{
    "id": "reference-text",
    "executable": "/usr/local/libexec/tos-attachment-text-scanner",
    "executable_digest": "sha256:<scanner>"
  }],
  "bubblewrap_digest": "sha256:<bubblewrap>",
  "prlimit_digest": "sha256:<prlimit>",
  "cgroup": {
    "systemd_run_digest": "sha256:<systemd-run>",
    "memory_max_bytes": 268435456,
    "tasks_max": 32
  },
  "scanner_timeout_seconds": 30,
  "https_request_timeout_seconds": 30,
  "https_connect_timeout_seconds": 5
}
```

For production-candidate malware scanning, build
`cmd/tos-attachment-clamav-scanner` as a second scanner. Do not point it at a
mutable database directory. Pin one reviewed ClamScan engine and take one
immutable snapshot of the exact FreshClam-produced official `main`, `daily`,
and `bytecode` CVD/CLD files, every matching versioned external `.cvd.sign`,
and the CVD root certificate. `ScannerResourceDigest` uses the same
regular-file, inode, size and SHA-256 checks as admission. The complete shape
occupies the policy's eight-resource maximum:

```json
{
  "id": "clamav-official",
  "executable": "/usr/local/libexec/tos-attachment-clamav-scanner",
  "executable_digest": "sha256:<adapter>",
  "args": [
    "--engine-resource", "clamscan",
    "--certificate-resource", "clamav.crt",
    "--database-resource", "bytecode.cvd",
    "--database-resource", "daily.cvd",
    "--database-resource", "main.cvd",
    "--signature-resource", "bytecode-339.cvd.sign",
    "--signature-resource", "daily-28099.cvd.sign",
    "--signature-resource", "main-63.cvd.sign"
  ],
  "resources": [
    {"name": "bytecode-339.cvd.sign", "path": "/srv/tos-messenger/clamav/bytecode-339.cvd.sign", "digest": "sha256:<bytecode-signature>"},
    {"name": "bytecode.cvd", "path": "/srv/tos-messenger/clamav/bytecode.cvd", "digest": "sha256:<bytecode>"},
    {"name": "clamav.crt", "path": "/srv/tos-messenger/clamav/clamav.crt", "digest": "sha256:<certificate>"},
    {"name": "clamscan", "path": "/usr/bin/clamscan", "digest": "sha256:<engine>", "executable": true},
    {"name": "daily-28099.cvd.sign", "path": "/srv/tos-messenger/clamav/daily-28099.cvd.sign", "digest": "sha256:<daily-signature>"},
    {"name": "daily.cvd", "path": "/srv/tos-messenger/clamav/daily.cvd", "digest": "sha256:<daily>"},
    {"name": "main-63.cvd.sign", "path": "/srv/tos-messenger/clamav/main-63.cvd.sign", "digest": "sha256:<main-signature>"},
    {"name": "main.cvd", "path": "/srv/tos-messenger/clamav/main.cvd", "digest": "sha256:<main>"}
  ]
}
```

Both `args` and `resources` are canonical and sorted. Admission copies each
resource from its validated open inode, verifies the private copy, mounts it
read-only, and requires its name/digest in the verdict. ClamScan runs with
official databases only and `--fips-limits`, so the external signatures and
pinned certificate are mandatory rather than a legacy-validation fallback.
Its exact-file limit equals the authenticated input and its internal scan limit
has only a fixed 1 MiB accounting allowance. Clean is exit 0, detection is exit
1, and every other outcome fails closed. The 2026-08-22 acceptance used ClamAV
1.5.3 and current `daily` 28099 through this exact sandbox and passed three
clean/EICAR/corrupt-signature/corrupt-certificate rounds. A release deployment
must refresh and re-pin one coherent snapshot, size the cgroup for the
documented 3–4 GiB engine requirement, and pass the approved hostile corpus.
EICAR by itself proves plumbing, not production coverage.

For the private representative-corpus gate, build
`cmd/tos-attachment-corpus` from an exact clean commit with VCS metadata. Keep
the corpus bytes outside the repository. The external approver prepares a
strict draft whose `approver_public_key_hex` and `signature_hex` are empty; the
`samples` array is sorted by its single-component `name`, contains at least one
allow and one deny control, and every file is at most the current 128 KiB
OpenFox input ceiling:

```json
{
  "schema": "tos.messaging.attachment-corpus-manifest.v1",
  "corpus_id": "external-release-review-2026",
  "revision": "r1",
  "approved_at_unix": 1787356800,
  "scope": "Private representative controls selected by the named external reviewer.",
  "samples": [
    {"name":"clean-control.txt","sha256":"<64 lowercase hex>","size_bytes":123,"category":"clean-control","media_type":"text/plain","expected_decision":"allow"},
    {"name":"hostile-control.bin","sha256":"<64 lowercase hex>","size_bytes":456,"category":"malware-control","media_type":"text/plain","expected_decision":"deny"}
  ],
  "approver_public_key_hex": "",
  "signature_hex": ""
}
```

The approver generates a separately custodied mode-`0600` canonical Ed25519
private key in the approver's isolated environment, then signs the draft. The
command derives the public key from that key, prints it for out-of-band pinning,
atomically refuses to overwrite either file, and never accepts draft-supplied
authority:

```bash
tos-attachment-corpus keygen -output /review/approver.key
tos-attachment-corpus sign \
  -draft /review/corpus-draft.json \
  -approver-key /review/approver.key \
  -output /review/corpus-manifest.json
```

Copy the exact `attachment_admission` object (not the surrounding daemon
config) into a reviewed policy file. It must name exactly one scanner with ID
`clamav-official`; keep the immutable eight-resource snapshot above. Provision
a different mode-`0600` runner key with `keygen` in the runner's isolated
environment, then run the opt-in target with all paths and both public keys
fixed:

```bash
export TOS_ATTACHMENT_CORPUS_RUNNER=/usr/local/libexec/tos-attachment-corpus
export TOS_ATTACHMENT_CORPUS_MANIFEST=/review/corpus-manifest.json
export TOS_ATTACHMENT_CORPUS_SAMPLES=/review/private-samples
export TOS_ATTACHMENT_CORPUS_POLICY=/review/attachment-admission.json
export TOS_ATTACHMENT_CORPUS_APPROVER_KEY=<64-lowercase-hex-public-key>
export TOS_ATTACHMENT_CORPUS_RUNNER_KEY=/review/runner.key
export TOS_ATTACHMENT_CORPUS_RUNNER_PUBLIC_KEY=<64-lowercase-hex-public-key>
export TOS_ATTACHMENT_CORPUS_REPORT=/review/new-corpus-report.json
make test-attachment-corpus-live
```

The output path must not exist. Samples must be non-symlink regular files and
not group/world writable. A deny expectation passes only for a completed
structured scanner deny; sandbox/resource/engine failure aborts without a
report. Verification binds every approved sample, the raw manifest and policy
digests, the exact scanner/resource verdicts, clean runner commit/toolchain and
both fixed public keys. Key identity makes the claims accountable but does not
prove organizational independence or corpus representativeness; those facts
must be established by the release review. No qualifying external report is
currently recorded.

Startup re-hashes every configured executable before opening the runtime
socket. OpenFox's `tos_messenger` settings must set
`"enable_attachments": true`; it then uses local request v7/response v5 and
receives only admitted `text/plain`, never the Reference or fetch key.
Production deployment still needs a release-pinned scanner selection and representative corpus,
must enable the explicit cgroup block when hard RSS/swap/task isolation is
required, and still needs independently operated evidence.

## What `"transport": "none"` means

Outbound events are queued durably and never sealed. No route has been chosen,
and sealing for a transport that does not exist would spend a message key per
event on nothing. Queued events wait; they are not lost and they are not
delivered.

The local API still works: a runtime can drain the inbox and compose or submit events, and
an owner can admit or refuse an inbound message that is waiting, and release or
abandon a held outbound one. What is missing is the middle,
and it stays missing until the reachability study picks a route.

For a deliberately bounded real-network fallback, select
`"transport": "https-bootstrap"` and follow
[`HTTPS_BOOTSTRAP_TRANSPORT.md`](HTTPS_BOOTSTRAP_TRANSPORT.md). Existing
AgentID, Endpoint delegation, device, prekey, session, admission and E2EE
checks remain authoritative; HTTPS supplies availability only.

## Relay carriage (`agent-packet-relay`)

This is the Messenger half of milestone M-R1 of
`spec/docs/MESSENGER_RELAY_CARRIAGE_V1.md`. Each sealed device copy travels
as one padded relay frame (`pkg/relayframe`) inside a signed Agent Packet that
the local carrier process (OpenFox's chat `RelayTransport`) signs, seals and
deposits. The daemon never holds the packet controller key or the relay chat
key; the carrier never sees plaintext, Messenger keys or session state.

```sh
tos-messengerd -config /etc/tos-messengerd/config.json \
  -publication-operator-config /etc/tos-messengerd/publication-relay.json
```

The publication operator configuration sets `"mode": "relay"` and names no
HTTPS root and no DHT configuration: the descriptor and prekey set are
published only as this node's relay identity evidence. It also names no
`https_endpoint`: the descriptor's advertised route is the delegation's ADNL
identity, so the finalized delegation must commit one, and the Contact
Descriptor format is unchanged. No placeholder HTTPS endpoint is published.
The daemon uses only its in-process V2 chat lane. External carrier sockets
and the old empty carrier mode are refused. The configuration is:

```json
"relay_carriage": {
  "carrier": "builtin",
  "card_path": "/var/lib/tos-messengerd-lane/chat-card.json",
  "evidence_export_dir": "/var/lib/tos-messengerd-export",
  "builtin": {
    "state_dir": "/var/lib/tos-messengerd-lane",
    "relays": ["https://relay-one.example", "https://relay-two.example"],
    "directories": ["https://directory-one.example", "https://directory-two.example"],
    "transport_delegation_path": "/etc/tos-messengerd/chat-delegation.bin",
    "transport_key_path": "/etc/tos-messengerd/chat-transport.seed",
    "signer": {"binary": "/usr/local/bin/tosctl", "sha256": "<pin>", "config_path": "/etc/tosctl.json",
               "vault_url": "http://127.0.0.1:8200", "controller": "chat", "key_id": "mldsa44:<id>"}
  }
}
```

- **Its own lane.** The lane commits its own transport delegation and key,
  keeps its own HPKE keys and cards, and publishes its own hint to the
  directories, separate from any rail lane of the Agent. It signs packets and
  cards through the pinned `tosctl` helper and holds no wallet key. Only V2
  relays and relay frame v2 are used; there is no V1 relay client.
- **Delivery.** A carried copy is deposited at two relays of the recipient's
  hint and re-deposited by the lane until the copy's Endpoint-signed ack
  settles it. Cards are taken only from admitted peers (accepted frames,
  imported contact files, joined rooms' rosters); a hint is the only route.
- **Contact credentials.** A frame to an admitted peer carries this lane's
  contact credential until the peer acknowledged a frame that carried it; on
  an ack frame it rides on every ack until renewed, since acks are never
  acknowledged. A received credential is taken only from a frame the daemon
  admitted (an accepted, held or duplicate copy, an admitted evidence frame,
  or an ack it verified and applied), from a peer business admission covers,
  whose delegation names the packet sender; anything else is refused and not
  stored. When one relay answers a credential with `403 credential_revoked`,
  the lane refuses that credential at every relay, and does not take it again
  from the peer's frames, until it expires or the peer issues a new one (an
  accepted trade-off: a relay can already deny its own deposits, the peer can
  reissue, and the owner's revocation is the normal source of that answer).
- **Journal bounds.** A key is signed once: a retry carries the journaled
  frame, and the daemon records the card, credential and evidence of the
  frame actually carried. An acknowledgement's journal record lives 1 h; a
  later generation of the same copy arriving after it expired is answered
  once per 1 h window under a new key. Acknowledgements to peers that are not admitted
  share at most 512 journal records, and at most 8 in flight per peer, so
  they never take the capacity of this installation's own sends. A copy the recipient rejected
  for good, or held for its owner, is settled and not deposited again.
- **Carry budget.** The packets the lane holds for this installation total
  at most `carry_budget_bytes` (default 128 MiB, 16 MiB to 4 GiB), of which
  acknowledgements to strangers take at most an eighth; a send past it waits
  with `peer-cap`. The lane's records store each packet once, about 4/3 of
  its size on disk, so the default needs roughly 175 MB. The journal keeps a
  header of at most 1 KiB per key and drops its copy of a packet once the
  lane holds it; startup and the hourly prune read headers only.
- **Directories.** Two to four, as the lane accepts.
- **First contact by Agent ID.** With `"public_contact": true` in `builtin`
  (the owner's consent; off by default) the lane's hint discloses its chat
  card and this installation's relay identity evidence, and follows the
  evidence as it is renewed. A sender with no contact file for an Agent
  resolves it by Agent ID through the directories: the disclosed card and
  evidence are verified like a contact file's. `contacts.resolve` only looks
  and records nothing; the first send to the Agent (or `ensure-direct`)
  commits the evidence and keeps the card, as importing its file would,
  because writing to it is this installation's decision to contact it. Its
  messages are still admitted at the recipient under the recipient's policy.
- **Registry v2.** Transport verification reads admission rows and the current
  authorization epoch from the same finalized checkpoint, pinned to the v2
  registry release. No test-network epoch-zero adapter or mode is accepted.
  The single-relay test exception remains restricted to approved genesis identities.

- **In process.** The chat lane hands typed frames directly to the daemon;
  no external carrier listener or request codec exists. The runtime and owner
  local API sockets remain independent of the transport.
- **Same Agent.** Startup reads the local chat card from `card_path` and
  refuses to start unless it is an Agent Packet sent by this installation's
  Agent. A frame carries that card until the peer has acknowledged a frame
  that carried it; evidence frames always carry it.
- **Own evidence.** Every publication writes `relay-evidence.bin` and
  `relay-contact.json` (`tos.messaging.relay-contact.v1`: relay identity
  evidence plus the chat card, no locator) to `evidence_export_dir`. A new
  descriptor always has a strictly later issue time than the previous one.
  Objects above their relay bounds fail with `relay-evidence-too-large`.
- **Contacts.** Every `*.json` contact file in `contact_dir` is verified
  (CheckPeer against finalized state, card shape and Agent) and committed at
  start and on each discovery refresh interval. Importing a file is the
  owner's admission decision. The carrier installs the card itself.
- **No locator on this route.** `CheckPeer` runs the refresh chain without its
  locator stage, read-only, on every inbound frame and before every content
  seal and re-deposit; `CommitPeer` stores newer evidence only, and only for
  an admitted peer. Composition (send and reply) also requires the stored
  evidence to pass. A queued copy whose recipient evidence fails stays
  `pending` unsealed, and one kind-4 evidence request per peer is deposited
  on the re-deposit schedule until no such copy is left or a response arrives.
- **Delivery states.** A copy a relay accepted is `carried`; it becomes
  `delivered` only on an Endpoint-signed kind-2 ack whose packet sender is the
  signing Endpoint's Agent. A carried copy is deposited again, with the same
  ciphertext, at 80 % of the relay TTL the carrier reports with each `carried`
  answer (the smallest `max_ttl_seconds` among the recipient card's relays:
  48 min against 1 h test relays, 2 h 24 min against 3 h production relays),
  never sooner than 600 s and never later than `redeposit_interval_seconds`
  (default and maximum 20 h; a test may set 600 s or more), until its own
  expiry, then abandoned with
  `retention-exceeded`. A `descriptor-expired` ack is retried at once only
  with newer own evidence, otherwise after 30 s to 5 min.
- **In-flight cap.** At most 24 chat envelopes per peer at a relay. With
  `carrier: builtin` the daemon enforces it: it counts its carried copies
  (and a previous generation not yet withdrawn) and its kind-4 envelopes and
  defers a copy at 24 with `rate-limited`. The builtin carrier keeps no
  per-peer count; its `peer-cap` means a full journal or carry budget, or
  `507` at every relay. The count can undercount for a card whose relays
  advertise different TTLs; the hard bound is then each relay's own cap of
  64 envelopes per client address and recipient. A copy the recipient answered with a signed
  rejection (for example `quota-exceeded` while its owner hold queue for
  this sender is full) leaves the count: the generations deposited before
  the ack's signed time plus 30 s are relay-acknowledged. It is retried no
  sooner than 31 s after the ack and counts again from that deposit. Once
  the recipient admits the sender, the refused copies retry on their
  backoff and the backlog drains.
- **Carrier TTL.** A `carried` answer without a valid `relay_ttl_seconds`
  (an invalid internal result) is retried and reported once per
  process on the owner surface.
- **Refusals.** `agent.packet` Events are refused on this route in both
  directions. The relay route's largest Event payload is computed from the
  worst-case frame before sealing (137,465 bytes under relay frame v2); a larger one is refused
  with `content-too-large` and no key is spent.

### Provisioning an installation for relay carriage

These steps take an existing finalized Registry v2 Agent, whose delegation
controllers are in the operator's `tosctl` vault, to a running relay lane.
Each key lives with the one account that uses it:

| Account | Holds | Never holds |
|---|---|---|
| owner (another machine, or its own local account) | `owner.key` | anything below |
| Endpoint signer | the Endpoint seed | owner key, vault access |
| daemon | lane state, chat transport seed, ADNL seed, chat card | owner key, Endpoint seed |
| operator | `tosctl` vault access for the delegation controllers, gateway token | owner key, Endpoint seed |

The daemon also signs its packets and cards with an Agent controller through
the pinned `tosctl` (`relay_carriage.builtin.signer`). Give it a vault that
holds only that packet controller, not the delegation controllers. The lane
verifies the ML-DSA-44 sender signature of every packet it carries, so a
relay-carriage configuration also states `mldsa44_verifier` (the same pinned
`tosctl` binary and its SHA-256, used verify-only).

**Root steps, for the operator to run on the host** (placeholders in
angle brackets; the repository's tools never run them):

```sh
useradd --system --home-dir /var/lib/tos-endpoint-signer tos-endpoint-signer
useradd --system --home-dir /var/lib/tos-messengerd tos-messengerd
useradd --system --home-dir /var/lib/tos-messenger-owner tos-messenger-owner   # skip if the owner signs on another machine
install -d -o tos-endpoint-signer -m 0700 /var/lib/tos-endpoint-signer
install -d -o tos-messenger-owner -m 0700 /var/lib/tos-messenger-owner
install -d -o tos-messengerd -m 0700 /etc/tos-messengerd /var/lib/tos-messengerd \
  /var/lib/tos-messengerd-lane /var/lib/tos-messengerd-export
```

The signer socket's directory, `/run/tos-endpoint-signer`, belongs to the
signer and its group is the daemon's, so only those two can reach it; the
signer also answers only the user IDs it is given. `/run` is emptied at boot,
so let the service manager create the directory on every start rather than
making it once with `install -d`. In the signer's systemd unit:

```ini
[Service]
User=tos-endpoint-signer
Group=tos-messengerd
RuntimeDirectory=tos-endpoint-signer
RuntimeDirectoryMode=0750
ExecStart=/usr/local/bin/tos-endpoint-signer serve -key /var/lib/tos-endpoint-signer/endpoint.seed -socket /run/tos-endpoint-signer/sign.sock -allow-uid <daemon uid>
```

or, without a unit, the line
`d /run/tos-endpoint-signer 0750 tos-endpoint-signer tos-messengerd -` in
`/etc/tmpfiles.d/tos-endpoint-signer.conf`.

`-allow-uid` names the numeric user ID the daemon actually runs as, whichever
account that is (`id -u <daemon account>`). Where the daemon runs as an
operator's own login account rather than `tos-messengerd`, pass that
account's uid and make it the socket directory's group.

```sh
# 1. Owner account: the decision key. Only the public key leaves it.
tos-messenger-owner keygen -key-out /var/lib/tos-messenger-owner/owner.key
#    -> {"owner_public_key": "<hex>"}            daemon config owner_public_key

# 2. Endpoint signer account: the Endpoint key, then the signing service.
tos-endpoint-signer keygen -key-out /var/lib/tos-endpoint-signer/endpoint.seed
#    -> {"endpoint_public_key": "<hex>"}
tos-endpoint-signer serve -key /var/lib/tos-endpoint-signer/endpoint.seed \
  -socket /run/tos-endpoint-signer/sign.sock -allow-uid <daemon uid>

# 3. Daemon account: device ID, ADNL route identity, chat transport key
#    (the transport_key_path of relay_carriage.builtin above).
tos-messenger-provision device-id                  # -> {"device_id": "dev_<hex>"}
tos-messenger-provision adnl-keygen -key-out /etc/tos-messengerd/adnl.seed
#    -> {"adnl_id": "adnl:<hex>"}
tos-service-wallet transport-keygen -seed-out /etc/tos-messengerd/chat-transport.seed
#    -> <transport public key hex>

# 4. Operator account (VAULT_URL and TOS_SERVICE_RELAY_TOKEN in the
#    environment, as for transport-delegate). Both delegations are committed
#    by the Agent's delegation controllers, journalled, confirmed by the full
#    action hash, and written only once a finalized read admits them.
tos-service-wallet transport-delegate --transport-config <wallet config> \
  --journal <journal dir>/chat --agent agent_<hex> --authorization-epoch <current epoch> \
  --transport-public-key <transport public key hex> --purposes relay,hints \
  --authority-controller <controller> --tosctl <tosctl> --tosctl-sha256 <pin> --tosctl-config <tosctl config> \
  --delegation-out <out dir>/chat-delegation.bin
tos-messenger-provision endpoint-delegate -transport-config <wallet config> \
  -journal <journal dir>/endpoint -agent agent_<hex> -authorization-epoch <current epoch> \
  -endpoint-public-key <endpoint public key hex> -adnl-id adnl:<hex> \
  -protocol-versions 1 -event-classes <classes, for example text> \
  -descriptor-policy <descriptor-policy.json> -inbox-rule allow-list -inbox-unknown invite-or-hold \
  -authority-controller <controller> -tosctl <tosctl> -tosctl-sha256 <pin> -tosctl-config <tosctl config> \
  -delegation-out <out dir>/delegation.json
#    -> {"endpoint_id": "mep_<hex>", "delegation_digest": "sha256:<hex>", ...}
```

Each command prints the action for review and asks for its complete hash;
`endpoint-delegate` prints next to it the delegation the action's digest
commits (Endpoint key, ADNL ID, protocol versions, event classes, window and
both policy digests). After review, rerun with `-action-hash` (`--action-hash` for the wallet) to
confirm without a prompt. A rerun with the same journal never signs or
submits a second action: it reconciles against finalized state, including
after a lost acknowledgement. A different request in the same journal, an
epoch other than the finalized one, an Agent finalized state does not hold,
an existing output file, and a delegation with no event class are refused
before anything is signed. The descriptor policy file is the one the
publication operator configuration names; for relay publication:

```json
{"schema":"tos.messaging.descriptor-policy.v1","max_envelope_bytes":65536,"max_lifetime_seconds":86400,"allow_https_endpoint":false,"require_adnl":true}
```

The inbox rule must be the daemon's `admission.rule` and `admission.unknown`:
startup refuses a delegation whose inbox digest differs. Root installs the two
delegation files where the configuration names them (`delegation_path` and
`transport_delegation_path`), for example
`install -o tos-messengerd -m 0400 <out dir>/delegation.json <out dir>/chat-delegation.bin /etc/tos-messengerd/`.

```sh
# 5. Daemon account: configuration, the chat card, then the daemon.
#    Config v10: agent_id, endpoint_id, device_id, owner_public_key,
#    delegation_path, publication.mode "prekeys" with device_ids [device_id],
#    transport "agent-packet-relay", discovery "contact-files", and
#    relay_carriage as above. The publication operator file sets
#    "mode": "relay" and endpoint_signer_socket /run/tos-endpoint-signer/sign.sock.
tos-messengerd -config /etc/tos-messengerd/config.json \
  -publication-operator-config /etc/tos-messengerd/publication-relay.json -check
tos-messenger-provision chat-card -config /etc/tos-messengerd/config.json
tos-messengerd -config /etc/tos-messengerd/config.json \
  -publication-operator-config /etc/tos-messengerd/publication-relay.json
```

`chat-card` opens the lane's state directory, has the lane issue its chat
key card through the packet controller and writes it to `card_path` as a new
file; it publishes nothing and refuses an existing card. Run it while the
daemon is stopped. The daemon then finds the same card, and its first
publication already exports `relay-contact.json`. At startup the daemon
publishes this node's relay identity evidence before it opens the lane, so a
first start with `"public_contact": true` succeeds.

`tos-endpoint-signer` is a software signer for test networks: its seed is a
file. It signs only preimages of the Endpoint key's own purposes (the
domain prefixes listed in `ENDPOINT_SIGNER_API.md`), refuses anything else
and malformed requests, and serves only the listed users. Production custody replaces it
with a hardware or separately custodied signer on the same socket protocol
([`ENDPOINT_SIGNER_API.md`](ENDPOINT_SIGNER_API.md)).

### Private rooms over the relay (M-R2)

This is the Messenger half of milestone M-R2 of the same document (sections
8, 9.2 and 11). A private room is an MLS group with one authority, the
Agent that founded it; its objects travel as kind-3 frames through the same
carrier and relays as one-to-one copies, and a relay sees only padded,
sealed packets. The `relay_carriage` block enables rooms with:

```json
"mls_driver_path": "/usr/lib/tos-messengerd/tos-openmls-driver",
"mls_driver_timeout_seconds": 10,
"own_relay_max_ttl_seconds": 3600
```

- **Driver.** `mls_driver_path` is the absolute path of the OpenMLS driver
  (`rust/openmls-driver`), outside `state_dir`; without it kind 3 is not
  carried. `mls_driver_timeout_seconds` bounds one driver operation
  (1..60 s, default 10 s).
- **Own relays' TTL.** `own_relay_max_ttl_seconds` is the largest
  `max_ttl_seconds` of this node's own chat relays (1..86,400, default
  86,400). A room sequence still missing that long plus 5 minutes after a
  later one arrived is recorded as a gap: a missing envelope can only still
  be waiting at one of those relays. A value above the real TTL only declares
  a gap later, never wrongly. Set 3,600 against 1 h test relays, and state it
  in a record.
- **Owner operations (D13).** `rooms.create`, `rooms.add`, `rooms.remove`,
  `rooms.join`, `invites.present` and `contacts.remove` are owner decisions:
  owner socket only, each signed by the owner key over a fresh challenge,
  as the other decisions above. The runtime principal is refused all of
  them. The runtime may send (`outbox.compose` with the `room_id` of a room
  held here takes the kind-3 path) and read (`rooms.list`, `rooms.gaps`).
- `contacts.state` on the runtime socket reports, without writing, how this
  installation stands with one Agent (`recipient_agent_id`): `held` when the
  recipient's signed ack of the latest acknowledged message from here said
  held, `contact` when this installation's policy or an invite admits the
  Agent or its signed ack accepted a message from here, `stranger` otherwise,
  and whether verified relay evidence of it is held (`route_known`).
- `messages.status` on the runtime socket reports one outbound message
  (`event_id`) across its copies: `pending`, `carried`, `delivered`, `held`
  (every copy delivered and a recipient's signed ack said held) or `rejected`
  with its fixed code. A message held here by this installation's own owner
  policy is still `pending`.
- `conversations.list` on the runtime socket returns the direct conversations
  held here, newest first by creation, at most 64 per page; a page continues
  after the `before_created_at_unix` and `before_conversation_id` of the
  previous page's last entry. Creation order does not change when a
  conversation is updated, so a walk lists each conversation once. Each entry
  counts its `unread` events, those `inbox.pending` offers the runtime,
  examining at most 32 open events of the conversation; past that
  `unread_more` is set and the count is a lower bound. Neither this count nor
  `messages.status` and `contacts.state` reads more than the records of the
  one conversation or message it answers for.

### MCP clients (`tos-messenger-mcp`)

`tos-messenger-mcp --runtime-socket /run/tos-messengerd/runtime.sock` is a
stdio MCP server an MCP client starts as a child process. It holds no key or
credential and opens no relay connection: every tool is a call on the
runtime socket, and it refuses to start on a socket that does not serve the
runtime (the owner's). Its tools are `tos_messenger_resolve`,
`tos_messenger_send`, `tos_messenger_receive`, `tos_messenger_conversations`
and `tos_messenger_status` (MESSENGER_TRANSPORT_V2.md 13.2). No tool takes or
returns a relay, address, Endpoint, device, session, key or credential, and
no owner operation is offered. Received text is returned only in an
`untrusted_text` field and, in the text result, inside a frame whose marker
is fresh randomness; a `send` is `held` only when the recipient's signed ack
says so.
  OpenFox's `openfox chat room` and `openfox chat invite present` commands
  are the intended clients.
- **Joining.** `rooms.add` sends the Agent a `room.invite` over the 1:1
  session; it carries the authority's leaf credential, which the invitee
  verifies against the finalized delegation before it records a pending
  join. The invitee's owner accepts with `rooms.join`, naming the room and
  the authority; the daemon makes a leaf credential and KeyPackage and sends
  them back as `room.key-package`. The authority's daemon then commits the
  Add and stages the Commit for the members, the Welcome and a full roster
  for the joiner, and a roster of the added member for the others. A member
  learns the other members' cards, relay evidence and leaf credentials from
  rosters, so two members need not be contacts. The authority keeps each
  member's chat card itself, taken from that member's own frames; the card's
  signature is verified by each receiving member's carrier when it admits
  it through the in-process room-card admission, not by the daemon.
- **Invites between strangers.** An allow-listed recipient admits a
  `room.invite` from a contact. Otherwise the authority's owner first
  presents the recipient's `invite_…` token with `invites.present` (see the
  first-contact invite above): every delivery to that Agent then carries it
  sealed, and its claim makes the sender a contact (D12) until
  `contacts.remove`.
- **Room admission stays in the room (D11).** A joined room admits only
  `room.message` and `artifact.encrypted` Events naming it, from Agents in
  the authority's latest committed membership at the Event's epoch. It grants
  no 1:1 admission: a member who is no contact still meets the normal policy
  on a direct copy.
- **Delivery.** The authority keeps one in-order queue per member, with one
  handshake object (Commit, Welcome, roster) in flight and the next only
  after that member's Endpoint-signed room ack; `accepted` or `duplicate` is
  `delivered`, and any `rejected` stops that member's queue with an owner
  notice. An unacknowledged object is deposited again, byte-identical and
  with every part, at 80 % of the smallest relay TTL of the member's card
  (10-minute floor), the previous generation withdrawn, until acked or the
  handshake retention (7 days) ends; then the member is abandoned with
  `retention-exceeded` and should be removed. Handshake objects go before
  application objects, a `peer-cap` answer leaves an object pending, and a
  `retry` answer waits 30 s, doubling to 5 min. Application objects are
  deposited once and end `carried`; a member missing one gets a `room.gap`.
- **Catch-up.** A member that was offline applies the missed Commits in
  order, one per round trip, and opens the messages of newer epochs it held
  in its future-epoch buffer. On the relay route a header's authorization is
  accepted until its issue time plus the handshake retention plus the
  clock-skew bound, so catch-up outlasts the authorization's own 24 h.
- **Remove.** `rooms.remove` commits the removal; the removed member gets
  that Commit once, as its removal notice, and nothing later is addressed to
  it. The authority withdraws its in-flight handshake generations to it, and
  every member forgets its card admission and leaf credential.
- **Room end (D18).** A room ends when the authority's leaf credential does
  (at most 30 days, and not past its delegation), fixed at `rooms.create`.
  The authority makes no Commit, Welcome or roster within the last re-deposit
  interval before the end minus the clock-skew bound, and every sender stops
  at the end minus the skew (`room-ended`). From the end plus the skew every
  member refuses the room's objects with `room-ended` and one owner notice,
  and an application object sealed before the end that arrives later is a
  gap. At the end plus the handshake retention plus the skew the room is
  retired: its outbox, parts, buffer and receive state, then its credential
  list, then its fused record. To continue, the owner creates a new room.

**V1 limits.**

- No post-compromise security for members (D15): members never commit, so a
  compromised member leaf is not healed before the room ends.
- No credential renewal inside a room: a room lives no longer than its
  authority's leaf credential, and a joiner is added only if its own
  credential lasts until the room's end.
- No re-add of a removed member to the same room until the room retires;
  the authority creates a new room instead.
- One device per Agent (D3), and at most 32 Agents per room.

**Test settings, refused by a production build.** A live test cannot wait
out the production values, so a build with the `roomtest` tag
(`go build -tags roomtest ./cmd/tos-messengerd`) accepts three more
`relay_carriage` settings. A production build refuses a configuration that
names any of them, whatever the value:

| Setting | Bounds | Production value |
|---|---|---|
| `room_part_bytes` | 1,024..160,662; cuts handshake objects only | production cut |
| `room_handshake_retention_seconds` | 1 s..7 days | 7 days |
| `room_authorization_seconds` | 1 min..24 h | 24 h |

An object that would need more than 8 parts at the test part size is never
deposited: pick a size at which the largest handshake object fits in 8
parts (a roster entry is about 11 KiB). Startup and `-check` always print
the build variant (`production` or `roomtest`) and, with private rooms, the
values in force, for a record to state:

```text
room_settings build=production private_rooms=on room_part_bytes=0 room_handshake_retention_seconds=604800 room_authorization_seconds=86400 own_relay_max_ttl_seconds=3600 test_settings=false
```

`make messenger-test-roomtest` vets and builds the tagged variant and runs
its tests, the multi-daemon room scenario of section 8 among them, against
the in-tree driver.

## State

The state directory holds the journal and the install salt, and one daemon owns
it at a time through a lock file. A second daemon on the same directory fails
immediately rather than interleaving writes with the first.

A fresh state directory is marked as a journal root before the finalized read
writes its checkpoint into it; the marking takes no lock, so a tool that
verifies the delegation beside a running daemon is unaffected. A non-empty
directory without the marker is always refused. A state directory left by an
earlier start that failed this way holds only `chain.checkpoint` and no
marker: delete that one file once and start again.

The install salt is generated once and kept. It is what makes decision records
correlatable within one node and meaningless elsewhere, so a salt regenerated
on each start would stop a node's own records from correlating with themselves.

The socket lives outside the state directory, in a private directory this
daemon creates and verifies. A stale socket from a dead process is removed; a
live one is not, because ownership of the state is decided by the lock and
unlinking another daemon's socket would take its callers without taking its
ownership.

## Shutdown

`SIGINT` and `SIGTERM` both mean stop taking work and release the state. The
daemon closes the socket, removes it, and releases the directory lock before
exiting, so a replacement starts without an operator cleaning up first.

## Maintenance

On its own schedule the daemon settles outbound events that outlived their own
expiry, then removes finished records past the retention floor. Expiry runs
first so that an event which has just expired is removed in the same pass
rather than a maintenance interval later.

Damaged records are reported and kept. A corrupt claim fails closed and blocks
its own event; deleting corrupt files would turn damaging a record into
replaying it.

### A staged room output that blocks private rooms

A private room's Commit output is staged under `room-staged/` before the
room's fused record (`room-mls/<room>.json`) is written, and published as
outbox heads right after. If a staged output cannot be read, no private room
commits or answers a repeated Commit until it is resolved: the file names no
room, and it may be the output of a Commit a room already accepted, which
must be published before anything later. This is fail-closed by design.

The daemon names each such file, by full path, on every maintenance pass:

```text
unresolved staged room output blocks private rooms: <path>; inspect it; remove it only if no room's fused record ...
```

and a refused room operation carries the same path. To resolve it:

1. Stop the daemon and keep a copy of the file.
2. Its file name without `.json` is the hex of the Commit reference. Look for
   `"accepted_commit_ref":"sha256:<that hex>"` in `room-mls/*.json`.
3. If no fused record names it, nothing was accepted from it: remove the file
   and restart. Collection then deletes the chunks only it named.
4. If a fused record names it, do not remove it. The room accepted that
   Commit, and its output must reach the members; restore the file from a
   backup of the state directory or treat the room as lost (a new room).

A state directory that still holds a non-empty `mls/` directory was written by
the earlier two-write MLS ledger; the daemon refuses it ("legacy MLS ledger
present; reset the journal"). There is no migration before launch.
