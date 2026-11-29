# Buyer Registry v2 transport configuration

`tos-service-buyer init plan|apply` accepts repeated `--relay-directory`,
`--transport-delegation-file` and `--transport-seed-file`, plus `--relay` and
`--relay-ca-file`. Both URL lists require two to four distinct URLs; directories
otherwise default to the relay list. Private delegation and seed files belong
in a dedicated owner-private transport directory.

Existing configurations must already name finalized Registry v2 Agents.
Registry v1 Agents are not migrated; their services stay on pinned binaries.
Fresh V2 deployments use new Agents and new state paths.

For an existing Registry v2 configuration, init adopts only these transport fields. All
assets, per-asset and native budgets, wallet, controller, Agent, purchases and
financial journals stay unchanged. It verifies the existing identity at finalized
state and does not register another Agent, create a wallet or send a message,
even when the old registration journal is absent. Malformed journals refuse.
If an older configuration omits `chain_global_config_file`, supply the existing
approved `--global-config`; its network tuple must still match. Identity and
budget overrides are refused rather than silently ignored.

Run as the existing custody account, with the same custody environment:

```sh
tos-service-buyer init plan --config "$BUYER_CONFIG" \
  --global-config "$GLOBAL_CONFIG" \
  --relay https://127.0.0.1:8098 --relay https://127.0.0.1:8099 \
  --relay-directory https://127.0.0.1:8098 --relay-directory https://127.0.0.1:8099 \
  --relay-ca-file "$RELAY_CA" \
  --transport-delegation-file "$DELEGATION" --transport-seed-file "$SEED"
```

Review the plan, then repeat with `init apply`. Fresh bootstrap may omit the
transport files until the Agent exists and a delegation has been finalized;
preflight will refuse that incomplete setup. Re-run init with both files before
starting the buyer.

`tos-service-buyer preflight --config "$BUYER_CONFIG"` performs no purchase,
signature or financial state write. It checks owner-private seed/delegation files,
the matching key, current finalized admission and epoch for both relay and hint
purposes, pinned network and registry identity, the local CA and TLS handshake,
and every V2 relay/directory description. It rechecks authority freshness and
expiry after blocking reads. Missing or unavailable evidence refuses. Timeout
is 30 seconds by default and cannot exceed two minutes. A successful check is a
point-in-time observation, never authority to bypass runtime checks.

Provider re-init likewise retains its complete token configuration. The
all-section regression compares canonical serialized sections before and after
re-init; it covers token pins, actors, monitoring configuration and the other
configured sections.

Red controls: `GOWORK=off python3 -I protocol/scripts/cutover-tools-mutants.py`
with the normal integration helper environment. Overlays never alter sources;
missing anchors, build failures and timeouts are errors, not successful catches.
