#!/usr/bin/env python3
"""Phase-1 live evidence matrix for the single-host local network.

Prints the matrix (Markdown or JSON) to stdout; it reads nothing and runs
nothing. Each row names the scenario, commands, observable, expected result,
duration and extra setup. A row that cannot meet its criterion on one host
names the closest honest substitute, and `substitute_meets_criterion` is
always false: a substitute is recorded, never counted as acceptance.

Placeholders: S1/S2 are the two stack relays of the fresh V2 stack
(https://127.0.0.1:8098 and :8099, systemd units, 3 h TTL, reading the node
RPC ports directly); R1/R2 are two attended test relays (https://127.0.0.1:18841
and :18842, 1 h TTL, reading through rpccut forwarders) for the items that
cut, restart, flood or tamper with a relay; CA is the local relay CA. The V1
relay on 8097 and the v1 business stack are never touched.
DRIVE is the built v2drive, PROBE the built v2probe; every private input is a
file path, never a value on the command line.
"""

import argparse
import json

from scenarios import LIVE, OUT_OF_SCOPE

FORWARD = "python3 protocol/e2e/messenger-v2/rpccut.py"
OWNER_FILES = "-agent $AGENT -delegation-file $DELEGATION -seed-file $SEED"

MATRIX = {
    "A3": {
        "scenario": "Registry Agent G with a messenger installation; host-a holds a contact credential from G. A first policy update on G; then a second update just after R1's successful read, with R1's three forwarders cut.",
        "setup": [
            "policy update action for G (hand-authored NativeActionV1, signed by tos-service-wallet --action)",
            "rpccut forwarders for R1 (18861-18863) and R2 (18864-18866)",
        ],
        "commands": [
            f"{FORWARD} --listen http://127.0.0.1:1886N --upstream http://127.0.0.1:801N   # six, one per endpoint",
            f"$DRIVE probe -check poll -relay R1 -relay R2 -ca-file CA {OWNER_FILES} -interval 10s -duration 20m > a3-owner-poll.jsonl",
            "host-a: messages.send-direct to G every 30 s through v2probe -call; record each delivery outcome",
            "submit update 1; python3 protocol/e2e/messenger-v2/chain.py --read-only-check --account $G_ADDRESS --output ... (repeat until the new state is majority-finalized: T_read)",
            "re-provision G, wait for R1's next 200; submit update 2; immediately kill -USR1 the three R1 forwarders; keep polling 15 min",
        ],
        "observable": "owner-poll status/code per relay with timestamps; host-a delivery outcomes; chain-check records with lt of each update; hint GET results",
        "expected": "both relays 403 credential_revoked for owner and contact within 300 s of T_read; hints no longer served; after the combined cut R1 refuses within 600 s of its last successful read and never answers 200 again",
        "duration": "about 45 min including two finalized policy updates and re-provisioning",
        "single_host": "yes",
        "substitute": None,
        "notes": "Relay logs carry no request detail by design; read and refusal times come from the client transcripts and chain-check records. Run after the non-destructive items: the update revokes G's delegations.",
    },
    "A4": {
        "scenario": "Cut every chain endpoint of R1 (its three forwarders) while credentialed polls and stranger deposits continue.",
        "setup": ["rpccut forwarders for R1"],
        "commands": [
            "kill -USR1 <the three R1 forwarder pids>   # T0, recorded in their event logs",
            f"$DRIVE probe -check poll -relay R1 -ca-file CA {OWNER_FILES} -interval 15s -duration 14m > a4-poll.jsonl",
            "every 60 s: $DRIVE flood -mode tombstone -relay R1 -ca-file CA -agent $AGENT -count 1 >> a4-stranger.jsonl",
            "kill -USR2 <the three R1 forwarder pids>",
        ],
        "observable": "forwarder cut/restored events; owner-poll statuses; stranger deposit summaries",
        "expected": "200 while the cached pass is under 600 s old, then 503 chain_unavailable; stranger deposits 201 throughout",
        "duration": "about 15 min",
        "single_host": "yes",
        "substitute": None,
        "notes": "The relay's configured endpoints are the forwarders, so this stops every chain endpoint the relay has; validators keep running.",
    },
    "A5": {
        "scenario": "Closed mailbox, replay at the same relay, at the second relay and after a restart; appended credentials; replay table bounds; store record loss; clock rollback and skew.",
        "setup": [
            "a second Agent's delegation and seed for the 403 case",
            "R1 run as an attended child process so it can be restarted",
        ],
        "commands": [
            "$DRIVE probe -check closed -relay R1 -relay R2 -ca-file CA -agent $AGENT -other-agent $OTHER -other-delegation-file $OTHER_DELEGATION -other-seed-file $OTHER_SEED",
            f"$DRIVE probe -check replay -relay R1 -relay R2 -ca-file CA {OWNER_FILES}",
            f"$DRIVE probe -check replay-restart -relay R1 -ca-file CA {OWNER_FILES}   # restart R1 at the prompt; time the restart until the first 200",
            "floor, per relay (R1, R2, S1, S2): stop the relay; copy its store's REPLAY record (as the relay's account for S1/S2) to a private file; start it; at once $DRIVE probe -check floor -relay <relay> -ca-file CA -replay-record <copy> "
            + OWNER_FILES,
            "stop R1; move its replay record aside into the evidence archive; start R1: must refuse; restore the record; corrupt a copy and start R1 on that copy: must refuse",
        ],
        "observable": "probe events (the floor events carry F and each proof's issued_at); relay exit status and stderr on the refused starts; restart-to-first-200 time",
        "expected": "401 without a credential; 403 with another Agent's credential; 403 for the same proof at R1, at R2 and after restart (proof_floor until the floor passes); missing or corrupt record refuses start; on each relay a proof dated at or before F gets 503 proof_floor and a fresh proof after F+1 gets 200; restart delay at most 141 s with aligned clocks",
        "duration": "about 30 min",
        "single_host": "partial",
        "substitute": "Backward clock step, the client 120 s behind (at most 261 s), the high-water-mark rollback control, the 64-entry appended-credential bound and a full replay table need a controllable relay or client clock and a crafted holder; on this host the system clock is shared with the validators. Substitute: TestV2ReplayRestartFloorRollbackAndBounds and TestV2AppendedCredentialsShareDefaultLane (offline drills in preparation.json).",
        "notes": "F is read from the relay's own REPLAY record, taken while the relay is stopped; that is the exact value the relay loads on open. The relay does not expose its loaded F over HTTP (the description has no such field and there is no admin status). Reading it from the live relay would need a public replay_floor field in /v2/relay or an admin status endpoint; that relay API change is not made here. The record is only read and copied, never edited, except for R1's own test-store refusal controls.",
    },
    "A6": {
        "scenario": "Stranger flood from 64 loopback IPv4 sources into one mailbox; a flood over 10,000 Agent IDs; a deposit-and-acknowledge cycle across a relay restart; contacts deposit throughout.",
        "setup": [
            "source addresses 127.0.1.1-64 and 127.2.x.y (loopback /8, no root needed)",
            "R1 without trusted_proxies",
            "host-a sending to the target mailbox throughout",
        ],
        "commands": [
            "$DRIVE flood -mode mailbox -relay R1 -ca-file CA -agent $AGENT -count 1 > a6-mailbox.json",
            "$DRIVE flood -mode global -relay R1 -ca-file CA -count 10000 > a6-global.json",
            "$DRIVE flood -mode tombstone -relay R2 -ca-file CA -agent $AGENT -count 300 > a6-tombstone-1.json; restart R2; repeat > a6-tombstone-2.json",
            "host-a: messages.send-direct during each flood; owner listing through the daemon after each flood (record its byte size)",
        ],
        "observable": "per-status counts, first refusal index and refusal lanes; host-a delivery outcomes; owner listing size",
        "expected": "507 naming the stranger lane after the stranger share (32 per mailbox, 224 more relay-wide); tombstones keep the share closed across restart; every contact deposit succeeds; the maximal 256-entry listing is at most 81,920 bytes and accepted",
        "duration": "about 20 min",
        "single_host": "partial",
        "substitute": "Distinct loopback source addresses on one host stand in for 64 remote IPv4 clients. The relay has no live per-mailbox or global quota counter export: counts come from response codes and the owner listing, not from relay counters. TestV2HTTPLaneFloodLeavesContactReservation covers the counters offline.",
        "notes": "Run against the test relays R1/R2 so the stack relays keep their stranger share for first contact.",
    },
    "A7": {
        "scenario": "G revokes host-a's contact credential while one of host-a's envelopes is held unacknowledged.",
        "setup": [
            "host-b/G daemon paused so the envelope stays held",
            "owner revocation through tos-messenger-owner",
        ],
        "commands": [
            "host-a: send one message to G; confirm it is held at S1 and S2 (G's owner listing count)",
            "G owner: revoke host-a's contact (owner tool; posts the revocation to every hint relay)",
            "host-a: send again; record outcome at both relays",
            "resume G's daemon; confirm the held envelope is delivered and acknowledged",
        ],
        "observable": "owner listings before and after; host-a delivery outcomes; G's application log of the held envelope",
        "expected": "post-revocation deposits refused at every hint relay (credential_revoked); the held envelope stays listed until acknowledged",
        "duration": "about 15 min",
        "single_host": "yes",
        "substitute": None,
        "notes": "",
    },
    "A8": {
        "scenario": "Two relays; stop S2 mid-run; deliveries continue through S1; S2 returns.",
        "setup": [
            "S2 stopped and started by the operator (systemctl)",
            "a stream of host-a to host-b messages",
        ],
        "commands": [
            "host-a: send N messages, one every 10 s; operator: systemctl kill S2's unit after N/3; systemctl start it after 2N/3",
            "before restart: host-b acknowledges a subset through S1 (record their event IDs)",
            "after restart: owner listings at S1 and S2; host-b application log; carrier journals",
        ],
        "observable": "relay store listings before and after restart; host-a carrier journal and single-copy telemetry; host-b application counts",
        "expected": "no loss; each event applied exactly once; pending unexpired deliveries get their second copy at S2 on return; deliveries acknowledged during the outage get none; both ACK stores drain",
        "duration": "about 30 min",
        "single_host": "yes",
        "substitute": None,
        "notes": "Only the stack relay unit S2; never the V1 relay or a v1 business unit.",
    },
    "A9": {
        "scenario": "host-a runs only tos-messengerd and tos-messenger-mcp (no provider install, no contact file); it resolves host-b's ai provider Agent by Agent ID through a directory relay, sends, host-b's owner admits, replies flow both ways.",
        "setup": [
            "host-b: ai provider Agent (Registry v2) with a messenger installation and public_contact",
            "two non-overlapping state roots, sockets and ports",
        ],
        "commands": [
            "host-a MCP: tools/list, then resolve {recipient: $AGENT_B}, then send",
            "host-b: tos-messenger-owner -socket $OWNER_SOCKET_B pending; prepare-grant; sign (offline key file); submit",
            "host-b: $PROBE -call -socket $RUNTIME_SOCKET_B < reply-request.json",
            "host-a MCP: read the reply",
        ],
        "observable": "MCP transcript (structured outcomes), hint records from both directories, owner grant record, both installations' commits and binary hashes",
        "expected": "resolution by Agent ID alone; held only after the recipient's ACK; conversation proceeds both ways",
        "duration": "about 20 min",
        "single_host": "partial",
        "substitute": "Two private state roots under one user on one machine stand in for two hosts. This is not OS isolation or two independent machines; the record keeps qualifies_as_public_acceptance false.",
        "notes": "The application is the ai provider (owner decision 45), not the retired one.",
    },
    "A13": {
        "scenario": "Dump relay store, logs and directory while envelopes are held; third-party hint read; every V1 URL on every deployed relay.",
        "setup": ["envelopes held at S1/S2 (from A7 or A8)"],
        "commands": [
            "copy S1 and S2 store directories while copies are held (cp -a to the private archive)",
            "unauthenticated GET of host-b's hint records at S1, S2 (third party)",
            "for each of S1 S2 R1 R2: the five V1 forms (list, download, ack, deposit, description) with curl --cacert CA; record status",
            "search the dumps and relay logs with the private canaries (A15)",
        ],
        "observable": "store dump manifest (hashes), hint responses, V1 status table",
        "expected": "nothing from section 11's does-not-learn column in dumps or logs; hints only carry the fields section 5.5 lists for the publication setting; all 20 V1 requests 404",
        "duration": "about 15 min",
        "single_host": "yes",
        "substitute": None,
        "notes": "S1/S2 store directories belong to the relay accounts: the operator copies them as that account (sudo -u), never root writing inside them.",
    },
    "A14": {
        "scenario": "Recipient offline across the re-deposit point: 1 h TTL on R1/R2 and 3 h TTL on S1/S2.",
        "setup": [
            "an installation pair whose daemon configuration lists R1/R2 (the stack pair lists S1/S2)",
            "recipient daemons stopped before the send",
        ],
        "commands": [
            "1 h run: host-b daemon stopped; host-a sends one message at T0 through R1/R2; wait 55 min; start host-b",
            "3 h run: same with S1/S2; wait 2 h 30 min",
            "read host-a's carrier journal (generation and re-deposit times) and the relay descriptions (ttl)",
        ],
        "observable": "carrier journal timestamps against relay descriptions; packet expiry against the business deadline",
        "expected": "re-deposit at 48 min (1 h) and 2 h 24 min (3 h); packet expiry equals the business deadline; recipient applies once",
        "duration": "1 h and 2 h 30 min, run in parallel; start first",
        "single_host": "yes",
        "substitute": None,
        "notes": "Accelerated unit time is not a substitute; the real wall-clock times are the evidence.",
    },
    "A15": {
        "scenario": "Exact private canaries (seed, credential, proof, lane value, plaintext) searched across URLs, logs, argv, relay files and dumps.",
        "setup": ["canary file kept outside every searched tree"],
        "commands": [
            "grep -rFc -f $CANARY_FILE over: relay logs, daemon logs, probe and flood outputs, store dumps, the evidence directory, /proc/<pid>/cmdline of every test process",
            "find the relay's private root and list every file; ps -o args for each relay process; confirm no tosctl binary or config is reachable from the relay account",
        ],
        "observable": "match counts only (the canaries are never printed); relay file inventory; process arguments",
        "expected": "zero matches; the relay holds only its TLS key; no tosctl",
        "duration": "about 10 min",
        "single_host": "yes",
        "substitute": None,
        "notes": "For S1/S2 the inventory of the ai-relay accounts' roots is taken by the operator as that account.",
    },
    "A16": {
        "scenario": "Mailbox policy and hint dated UINT64_MAX and +301 s refused; a compromised transport key's policy at +300 s with a zero stranger lane accepted, then voided by the owner's policy update; the owner's new policy with an earlier issued_at accepted.",
        "setup": [
            "v2drive publish (issued_at chosen by the operator; owner tooling never allows that)",
            "G's policy update (shared with A3/A17)",
        ],
        "commands": [
            "$DRIVE publish -kind policy -issued-at-max -relay S1 -relay S2 -ca-file CA -agent $G -delegation-file $D -seed-file $K; again with -issued-at-offset 301; both again with -kind hint",
            "$DRIVE publish -kind policy -issued-at-offset 300 -stranger-count 0 ... (the compromised-key policy); record 204",
            "submit G's policy update (bump); then $DRIVE publish -kind policy -issued-at-offset 0 with the owner's fresh delegation",
        ],
        "observable": "publication statuses and codes; finalized update record",
        "expected": "UINT64_MAX and +301 s refused; +300 s accepted then voided; earlier owner policy accepted after the update",
        "duration": "about 20 min",
        "single_host": "yes",
        "substitute": None,
        "notes": "Only the epoch-network variant runs: the stack is Registry v2 only.",
    },
    "A17": {
        "scenario": "On Registry Agent G: delegation D issued under policy A; update A -> B -> A; separately an update installing identical bytes.",
        "setup": [
            "G registered with Registry v2 code at a positive epoch",
            "hand-authored UpdateAgentPolicy actions",
        ],
        "commands": [
            "chain.py --read-only-check --account $G_ADDRESS (epoch before)",
            "update to B; chain.py; update back to A; chain.py; probe poll with D at R1/R2",
            "re-issue D' under A; update A -> A (identical bytes); chain.py; probe poll with D'",
        ],
        "observable": "chain-check records (epoch and lt per update), probe statuses with the old delegations",
        "expected": "D refused after A -> B -> A; D' refused after the identical-bytes update",
        "duration": "about 30 min (four finalized updates)",
        "single_host": "yes",
        "substitute": "The no-epoch half (the gap on a test network without the epoch) cannot be shown: current tooling is Registry v2 only. Recorded as not run, not as passed.",
        "notes": "Only if Registry v2 Agents exist on the local chain (chain.py shows the v2 code hash).",
    },
    "A19": {
        "scenario": "On G: withdraw then re-add one digest within an epoch; bump and re-add an old-epoch delegation; a crafted E+1 delegation admitted at E; the 384 bound and success after a bump from 128 live / 256 withdrawn; a withdrawn Messaging Endpoint delegation re-added after a bump.",
        "setup": [
            "G at a positive epoch",
            "withdrawal and add actions (wallet transport-delegate / confirm-withdrawal; hand-authored for the crafted E+1 case)",
            "about 400 add/withdraw transactions for the bound case",
        ],
        "commands": [
            "transport-delegate twice (siblings); withdraw one; confirm-withdrawal; re-add same digest (expect refusal); probe poll with the sibling",
            "policy update (bump); re-add the earlier-epoch delegation; VerifyDelegation through probe (expect refusal, check 4)",
            "transport-delegate -authorization-epoch E+1 at E (expect tooling refusal)",
            "bound run: 384 admissions; 385th refused; bump; add succeeds",
        ],
        "observable": "wallet results and journals, confirm-withdrawal outputs, chain-check records, probe statuses",
        "expected": "as A19 lists; each refusal with its registry error code (2218 withdrawn, 2220 not in current epoch)",
        "duration": "2-4 h for the bound run (about 400 finalized transactions), 30 min for the rest",
        "single_host": "yes",
        "substitute": "The crafted E+1 admission needs an action built outside the tooling; if not authored live, only TestBuilderRefusesFutureRegistryEpoch covers it.",
        "notes": "Only if Registry v2 Agents exist on the local chain. Funding about 400 transactions needs the faucet (stop tos-pq-elections in a quiet interval: operator).",
    },
    "A18": {
        "scenario": "Five delegations of host-b's Agent published to S1 and S2 in different orders.",
        "setup": [
            "five custody seeds and delegations for host-b (provisioning_plan slot-1..4 plus messenger)"
        ],
        "commands": [
            "for d in 1..5 at S1, then 5..1 at S2: $DRIVE publish -kind hint -relay <S1|S2> -ca-file CA -agent $AGENT_B -delegation-file $D_d -seed-file $K_d",
            "GET hint records at S1 and S2; a consumer merges both (host-a resolve)",
            "wait until one delegation expires (use a short-lifetime fifth delegation); publish again",
        ],
        "observable": "directory dumps (hint record GETs), publication statuses, merged resolution",
        "expected": "four live records per relay; the fifth refused; no displacement; the merge finds the lane's hint; a slot frees on expiry",
        "duration": "about 20 min plus the short delegation's lifetime",
        "single_host": "yes",
        "substitute": None,
        "notes": "",
    },
}

FIELDS = [
    "scenario",
    "setup",
    "commands",
    "observable",
    "expected",
    "duration",
    "single_host",
    "substitute",
    "notes",
]


# Final phase-1 result of the 2026-11-29/30 single-host run, accepted by the
# owner. The full evidence index (command records, hashes, red/green controls)
# is messenger-v2/PR15-EVIDENCE-RUN-20261129.md in the team's notes
# repository, acceptance summary at commit cd1fd5d. Status is the main
# criterion's; "gaps" names each part that is a substitute, partial or not run.
# None of it is public acceptance: one host, relays run by the core team.
EVIDENCE_INDEX = "messenger-v2/PR15-EVIDENCE-RUN-20261129.md (team notes, cd1fd5d)"
STATUSES = {"pass", "partial", "substitute", "not_run"}
RESULTS = {
    "A3": {
        "status": "pass",
        "gaps": "contact-credential half substitute: Agent G has no Messenger installation; A7 shows contact revocation live",
    },
    "A4": {
        "status": "pass",
        "gaps": "stranger deposits recorded from T0+260 s onward only (the first stranger loop used an older driver and failed)",
    },
    "A5": {
        "status": "pass",
        "gaps": "clock rollback/skew, the 64-entry appended bound and a full replay table substitute (offline drills)",
    },
    "A6": {
        "status": "pass",
        "gaps": "distinct loopback source addresses stand in for 64 IPv4 clients; the relay exports no quota counters (counts come from response codes); contacts throughout the flood and the 256-entry listing substitute (offline drills)",
    },
    "A7": {
        "status": "pass",
        "gaps": "a narrower stored-copy demonstration: the revoker is a Messenger host, not G (owner decisions 55, 61); finding: the holder re-took the revoked credential from pre-revocation frames (fixed in ai #210)",
    },
    "A8": {
        "status": "pass",
        "gaps": "run 5 of five; earlier runs recorded as partial, invalid or void",
    },
    "A9": {
        "status": "pass",
        "gaps": "two state roots on one machine stand in for two hosts",
    },
    "A13": {
        "status": "pass",
        "gaps": "stack-relay store dumps partial: taken with no envelope held",
    },
    "A14": {
        "status": "pass",
        "gaps": "3 h profile live; the 1 h profile substitute (scheduler unit tests, owner decision 63)",
    },
    "A15": {"status": "pass", "gaps": ""},
    "A16": {"status": "pass", "gaps": ""},
    "A17": {
        "status": "pass",
        "gaps": "no-epoch variant not run: the stack is Registry v2 only",
    },
    "A19": {
        "status": "pass",
        "gaps": "Registry-level refusals 2218 and the 385th add substitute: shown as wallet refusals",
    },
    "A18": {
        "status": "pass",
        "gaps": "consumer-side merge of both directories not run",
    },
}


def rows():
    out = {}
    for item, row in MATRIX.items():
        out[item] = {
            **row,
            "criterion": LIVE[item],
            "substitute_meets_criterion": False,
            "live_status": RESULTS[item]["status"],
            "live_gaps": RESULTS[item]["gaps"],
            "evidence_index": EVIDENCE_INDEX,
        }
    return out


def markdown():
    lines = [
        "## Phase-1 result",
        "",
        f"Evidence index: {EVIDENCE_INDEX}. Single host, core-team relays: not public acceptance.",
        "",
        "| Item | Live status | Gaps (substitute, partial or not run) |",
        "|---|---|---|",
    ]
    lines += [
        f"| {item} | {r['status']} | {r['gaps'] or '-'} |"
        for item, r in RESULTS.items()
    ]
    lines += [
        "",
        "## Plan",
        "",
        "| Item | Runs on this host | Duration | Extra setup |",
        "|---|---|---|---|",
    ]
    for item, row in MATRIX.items():
        lines.append(
            f"| {item} | {row['single_host']} | {row['duration']} | {'; '.join(row['setup'])} |"
        )
    for item, row in MATRIX.items():
        lines += ["", f"## {item}", "", f"**Criterion.** {LIVE[item]}", ""]
        lines += [f"**Scenario.** {row['scenario']}", "", "**Commands.**", ""]
        lines += [f"- `{c}`" for c in row["commands"]]
        lines += [
            "",
            f"**Observable.** {row['observable']}",
            "",
            f"**Expected.** {row['expected']}",
            "",
        ]
        if row["substitute"]:
            lines += [
                f"**Substitute (does not meet the criterion).** {row['substitute']}",
                "",
            ]
        if row["notes"]:
            lines += [f"**Notes.** {row['notes']}", ""]
    lines += ["", "## Out of scope", ""]
    lines += [f"- {k}: {v}" for k, v in OUT_OF_SCOPE.items()]
    return "\n".join(lines) + "\n"


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--format", choices=["markdown", "json"], default="markdown")
    args = p.parse_args()
    if args.format == "json":
        print(json.dumps(rows(), indent=2, sort_keys=True))
    else:
        print(markdown(), end="")


if __name__ == "__main__":
    main()
