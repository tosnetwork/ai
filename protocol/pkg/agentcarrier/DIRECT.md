# Opt-in direct carriage

Phase 2 is gated on Phase 1 acceptance. Fake-sidecar evidence does not claim
public-network A11/A12 acceptance.

`Config.Direct` defaults to false. When true, supply `DirectOptions` with a
private `adnlpath.Driver`, a local nonblocking `AdmittedContact` lookup and a
`DirectSigner`. `CredentialManager` already implements that signer without
exporting its key. Close the lane before closing its credential manager.
Never populate these options from a peer card or hint. Each lane has its own
driver, identity, session limits and admission policy.

`PublicationConfig.DirectEntries` is owner configuration. It is refused unless
direct is enabled, every entry names the driver's full public key and actual
bound port, and the ordinary hint builder accepts the address and delegation.
A zero configured port is filled from the sidecar; a conflicting port is refused.
Without this configuration no
address is advertised. A disabled responder silently refuses direct hellos.

The scheduler starts an asynchronous five-second dial/hello probe while
the current envelope continues through relays. Both sides verify the existing
402-byte hello, the direct-purpose delegation, authenticated channel public keys
and business admission. Crossed dials retain the smaller initiator identity.
The lane keeps at most 64 sessions, probes a peer at most once per ten minutes
and makes at most 16 probes per minute. IPv6 and NAT-to-NAT upgrade are absent.

Probing is dial followed by the hello query, never a ping before the hello.
Only an answered hello commits inbound admission. Keepalives run every 15
seconds. Two missed keepalives allow the initiator one reset and a fresh hello,
retaining the public-key binding; another two misses close the session. The
next successful keepalive clears the reset flag for a later miss episode. The
responder waits for that hello. A responder restart or driver reconnect clears
admission; a reset or pong alone does not restore it. Delegations are
rechecked every 300 seconds. Idle sessions close after 600 seconds. Failures
back off for one hour, doubling up to 24 hours; a changed direct entry clears
that cooldown. Direct state is memory-only and every restart begins in RELAY.
An owner must call `DirectContactChanged` synchronously when admission ends;
every send and receive independently checks the same local admission lookup.

The scheduler seals and journals before any direct send. A valid signed
`stored`, `duplicate` or permanent `refused` receipt marks the generation
carried, not business-complete, and leaves the normal acknowledgement and
re-deposit schedule in place with the smallest advertised relay TTL. It does
not invent relay copies. Missing, invalid or late receipts fall through to
relays immediately with the exact persisted seal. Two consecutive delivery
failures enter cooldown. The total attempt budget is five seconds plus the
envelope length at 32 KiB/s, bounded by 13 seconds including verification.

Relay polling stays active in every direct state. Direct and relay inputs use
the same serialized `VerifyPacket` / durable `Store` path. The application must
keep its durable packet replay check: after a restart its duplicate write is a
success with no second execution. In-memory settled IDs let later relay copies
be acknowledged without downloading. A crash after the inbox write but before
the receipt therefore costs a relay duplicate, never a lost packet.

Finalized-read deadlines and delegation expiry are carried through blocking
operations and rechecked locally immediately before delivery or answering. No
receipt is issued for a transient storage failure. The responder permits at
most 60 deliveries per minute per peer, four in flight per peer and 16 per lane.

Focused checks: `go test -race ./protocol/pkg/adnlpath
./protocol/pkg/agentcarrier`; semantic red controls:
`python3 protocol/scripts/direct-transport-mutants.py`.
