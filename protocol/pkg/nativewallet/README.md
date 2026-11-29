# Wallet transport delegation issuance

`tos-service-wallet transport-delegate` delegates a supplied transport public key
or creates a dedicated vault transport key, builds the
existing 167-byte delegation, submits `DelegateAgentV1` with the existing relay
client and token, then waits for finalized membership before printing a public
JSON result. It does not introduce a controller authority or a registry opcode.
The `--action` review/sign command requires `--registry-config` and
`--registry-checkpoint` for delegation adds and withdrawals. It rechecks the
finalized predecessor and epoch after confirmation and before custody signs.

This command requires a reviewed test-network tuple and the frozen Registry v2
code hash. Pass the positive current finalized epoch with
`--authorization-epoch`. The wallet checks the epoch before signing, binds it
in both the delegation and the action, and confirms live admission at that
epoch using finalized state. Use the separately pinned December release to
reconcile any outstanding Registry v1 journal.

The journal, confirmation, signing, single dispatch and finalized
reconciliation are one shared run (`DelegationRun` with a `DelegationDocument`).
The transport delegation is one document kind; the Messaging Endpoint
delegation (`tos-messenger-provision endpoint-delegate`) is the other, with its
own journal file and the same rules.

## Custody

Use `--tosctl`, `--tosctl-sha256`, and `--tosctl-config` as for action signing.
The controller signer always uses the existing vault through tosctl; controller
private keys never enter this program. Choose exactly one transport-key mode:

- **Service custody (provider and buyer):** as the service's custody account,
  run `tos-service-wallet transport-keygen --seed-out /private/new.seed`. The
  private parent must already exist and belong to that account. It generates a
  fresh 32-byte Ed25519 seed with crypto/rand; creates the file exclusively,
  never follows an existing file/symlink, sets 0600 and syncs the file and parent
  before printing **only** the lowercase public-key hex. It never opens a vault.
  Do not reuse it for packet encryption, controllers or another signature scheme.
  As the controller operator, pass that public hex with
  `transport-delegate --transport-public-key ...`. The issuing process receives
  no seed, never calls transport-key vault custody and journals the supplied
  public key before signing. Do not pass `--key-name` or transport vault-helper
  flags in this mode. The controller's vault environment stays with the operator.
- **Vault-held transport mode:** supply `--key-name`, `--vault-helper` and
  `--vault-helper-sha256`. The existing encrypted-key CLI creates a fresh,
  non-extractable Ed25519 key under a journalled random vault ID. Only its public
  key is read. This mode cannot supply the seed file that provider and buyer
  require. Both modes together, or neither, are refused. Helper errors do not
  disclose credentials.

`--delegation-out /private/new.delegation` writes the raw 167-byte document
**only after finalized verification**, using exclusive creation, 0600, file
and directory sync. JSON remains on stdout. Existing destinations and symlinks
refuse before signing. A creation race or a crash after exporting never permits
an overwrite: inspect the retained output; if necessary reconcile the same
journal into a fresh output name. Never start a new operation just to retry an
unknown submission. A partial write stays private and is not reported as success.
The generic export allows every protocol purpose; provider and buyer specifically
need `--purposes relay,hints` (mask 3). Direct-only exports are valid for other
consumers and are not silently broadened.

A leaked service transport seed is revoked through Registry v2 withdrawal of
its delegation digest, without replacing the controller policy. A compromise
requires a new seed; ordinary renewal may retain the same seed and admit a new
document in a fresh operation journal. Files and V2 financial/carrier journals
are different things: never reset the latter during renewal.

## Configuration and invocation

`--transport-config` is an absolute, owner-private regular JSON file containing:

- `network`: `network_id` (`tos:global-id:2` or `tos:global-id:3`) and the exact
  approved bare-hex `genesis_root_hash` / `genesis_file_hash`;
- `rpc`: three to eight independent endpoints, and `quorum`: a strict majority;
- `registry_code_boc_base64` and independently pinned `registry_code_hash`;
- `min_finalized_checkpoint`: the operator's known checkpoint floor;
- `relay_url`, with `insecure_relay` only for an explicitly selected plaintext
  test relay. `TOS_SERVICE_RELAY_TOKEN` supplies the existing relay bearer token.

The existing quorum-backed direct resolver reads deterministic registry
accounts. These are quorum reads, **not new cryptographic proof verification**.
The tuple and registry pin are checked by the transport verifier; the native
locator/action boundary uses the same genesis with `sha256:` hash prefixes.
The relay acknowledgement is never treated as finalized state.

Pass `--agent`, one of `--transport-public-key` / `--key-name`, `--journal` (one absolute owner-private directory
per operation), repeated `--authority-controller`, and optional
`--purposes` (comma-separated relay/hints/direct or mask 1..7, default 7), `--lifetime-seconds` (default 86400, maximum
31536000), `--max-credential-seconds` (default 21600, maximum 604800).
The full native action is reviewed and its complete action hash must be typed
before controller signing. `--timeout` defaults to ten minutes, maximum thirty.
The timeout also cancels a blocked confirmation prompt; input is capped at
256 bytes. The command has one prompt reader which ends on input or process
exit after cancellation. No success or delegation is printed before a fresh
`VerifyDelegation` passes.
The result contains the delegation's canonical base64 and digest, and a vault
key ID (`key_name`) only in vault mode. No seed is printed.
Transport keys remain separate from packet encryption and controller keys.

## Confirming withdrawal

After submitting the original signed action, run `confirm-withdrawal` with
the same action JSON, the Registry config and checkpoint fence, and the exact
prior finalized block tuple from which the action was built
(`--prior-checkpoint`, `--prior-root`, `--prior-file`). The command reads the
authenticated predecessor and a fresh finalized post-state. It reports
`withdrawn` for a digest withdrawn in the same epoch or
`cleared_by_epoch_bump` for an absent formerly live digest after a proven bump.
It issues no signature or submission. Reconcile the exact action before
deciding whether to retry. After a finalized policy rotation, issue a fresh
delegation for the new epoch before reconnecting.

## Crash and retry rules

Keep the controller vault, operation journal and the service seed (or transport
vault in vault mode). Repeat the **same arguments and journal**,
including the original supplied public key or `--key-name` label; the returned random vault ID is for
future transport signing, not a replacement label for this command:

1. The request/network and supplied public key (or vault label and fresh
   internal vault ID) are saved before signing or key-custody access.
2. The exact delegation and unsigned action (including nonce) are saved before
   controller signing. A declined prompt can be resumed without changing them.
3. The signed submission is atomically saved and synced before dispatch.
4. Expiry is checked before and again after the final finalized read, immediately
   before the dispatch marker. A delegation that has expired by then is never
   submitted; the journal is marked `expired`, and every rerun refuses without
   reading, signing, or sending. Start a new operation in a fresh journal.
5. A dispatching marker is synced before calling the relay. Every later rerun
   only reconciles; it neither signs again nor resubmits. A lost acknowledgement
   can become success only through a fresh finalized read and live-delegation
   verification, never a cached prior success.
6. The marker is written only while the caller's deadline still leaves the
   submit budget (`SubmitBudget`, 2 s by default: one small request to the
   relay, with room for a slow link). With less time left, or a cancelled call,
   nothing is marked or sent: the journal stays `prepared` and the error says
   to rerun with the same journal and a longer deadline, which dispatches
   normally.

A crash after the dispatch marker but before the RPC actually leaves is
intentionally unresolved. The same holds when the caller's deadline runs out in
that window, after the budget check: the marker is written and the request may
never leave. Both are safe, because a rerun only reconciles against finalized
state and never sends again. The tool cannot distinguish it from a lost send.
It will time out without success and will not pay for another attempt. Preserve
the record for read-only/operator reconciliation; do not delete it or create a
second operation as an automatic retry. This phase does not implement automatic
re-voting or a delegation-withdrawal workflow. An expired or revoked delegation
cannot be reported as a successful live delegation, even on a completed rerun.

Records and locks are owner-private; a process-wide nonblocking OS lock rejects
concurrent use of the operation directory. Saves use a private temporary file,
file sync, atomic replacement, and directory sync. A process dying releases the
OS lock; never delete the stable lock file. Local storage rollback, deletion or
multiple independently chosen journals is outside this single-operation guard.

## Verification

CI builds the vault helper alongside its already pinned tosctl. For local Go
and make runs, set `GOWORK=off`, `TOS_SERVICE_TOSCTL`, its
`TOS_SERVICE_TOSCTL_SHA256`, `TOS_SERVICE_TOKEN_CLI_REPO`, and optionally
`TOS_SERVICE_VAULT_HELPER` (otherwise the test looks for `secrets-vault-cli`
beside tosctl). Missing custody helpers fail, never skip.

The tests include real encrypted-key storage and a real controller signature
through shared custody, plus a finalized-state harness, strict config/network
refusals, epoch bounds, journal ordering, concurrent-lock refusal, and lost-ack
reruns. They are not live relay or production registry acceptance evidence.
The wire is unchanged: section 17 item 2's frozen delegation vectors and
independent reproducer remain the conformance evidence.

### Reviewed non-interactive transport confirmation

For a supplied public key, run `transport-delegate --transport-public-key HEX`
with all planned inputs and a private `--journal` first. With stdin closed the
command prints the drafted review but refuses signing. Review its action hash.
Rerun with **the same journal and inputs**, adding `--action-hash H`. This flag
authorizes exactly the journalled action hash without reading stdin; a mismatch
refuses before signing. Do not create a new journal to bypass an uncertain send.
The raw `--delegation-out` is still written only after finalized verification.
