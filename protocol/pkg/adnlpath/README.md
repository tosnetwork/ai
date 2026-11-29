# Local direct-transport driver

`adnlpath` is the local socket client. The sidecar owns network transport keys;
the carrier owns Agent authorization, its protected transport signer, admission
policy and application inbox. The sidecar never receives a transport seed.

The v1 control protocol is pinned in memo commit
`ddbbe330aeed24d1cf7ef1156ccffe2669cdb3e7`,
`messenger-v2/PHASE2-SIDECAR-API.md`. Frames are a four-byte big-endian size
followed by strict JSON. The maximum frame is 360,448 bytes. Binary bodies use
canonical padded base64 and identifiers use lowercase hexadecimal. Unknown or
duplicate fields, trailing data, invalid types and unmatched replies close the
connection. The private socket and its directory must belong to the caller;
the kernel peer credential must identify the same custody account.

There are at most 64 outstanding operations and 16 incoming requests, at most
four from a peer. Query and delivery bodies are bounded before allocation;
delivery answers are bounded to 256 bytes. Cancellation does not recycle a
request ID. A late response cannot become a different operation's response.
After a disconnected sidecar, close the client and open a new one. A carrier
with a disconnected client continues using relays.

This driver does not start processes, change host networking or select another
transport when its socket fails. The carrier implements the relay fallback.
