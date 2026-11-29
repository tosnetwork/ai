# End-to-end evidence

The live V1-relay drivers formerly under `mcp-buyer`, `mcp-buyer-pilot`,
`provider-buyer` and `provider-mcp-acceptance` are removed with that service.
Their build and launch scripts required the removed command and anonymous
mailbox API; they cannot establish V2 acceptance. Their published receipts
under `spec/deployments` remain immutable historical evidence. The protocol,
SDK, adapter and budget unit/adversarial tests remain in their packages.

Messenger V2 acceptance must use finalized Registry v2 delegations, credentials,
verified hints and independent V2 relays. The coordinated acceptance work reruns
A10/A13 and the one-to-one/room cases; this removal does not claim a live run.
