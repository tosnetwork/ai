#!/usr/bin/env python3
"""Read-only strict-majority checks of the existing local chain.

Only runs with --read-only-check. It sends JSON-RPC reads (masterchain info and,
optionally, account state) to numeric loopback endpoints. It never submits,
signs or changes anything. Results are a create-only private record; they are
preflight observations, not acceptance evidence.

The zero state must match the pinned global configuration on a strict
majority of endpoints. For each --account the record holds the majority
state, last transaction and code representation hash, so a reviewer can see
whether an Agent account runs the pinned Registry v1 or v2 code.
"""

import argparse
import base64
import hashlib
import json
import sys
import time
import urllib.request
from collections import Counter
from pathlib import Path

from prepare import durable_json, local_url, private_directory, run

DEFAULT_RPC = [f"http://127.0.0.1:{8010 + i}" for i in range(1, 7)]
MAX_RESPONSE = 1 << 20


def rpc(endpoint, method, params, timeout=5):
    body = json.dumps(
        {"jsonrpc": "2.0", "id": 1, "method": method, "params": params}
    ).encode()
    request = urllib.request.Request(
        local_url(endpoint) + "/jsonRPC",
        data=body,
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    with urllib.request.urlopen(request, timeout=timeout) as response:
        raw = response.read(MAX_RESPONSE + 1)
    if len(raw) > MAX_RESPONSE:
        raise ValueError("RPC response exceeds bound")
    reply = json.loads(raw)
    if "result" not in reply:
        raise ValueError("RPC error response")
    return reply["result"]


def majority(values, total):
    counts = Counter(json.dumps(v, sort_keys=True) for v in values if v is not None)
    if not counts:
        return None, 0
    text, count = counts.most_common(1)[0]
    if count * 2 <= total:
        return None, count
    return json.loads(text), count


def pinned_zero_state(global_config):
    z = json.loads(Path(global_config).read_text())["validator"]["zero_state"]
    if z.get("seqno") != 0 or z.get("workchain") != -1:
        raise ValueError("invalid zero-state locator")
    return {"root_hash": z["root_hash"], "file_hash": z["file_hash"]}


def read_all(endpoints, method, params, reader):
    values, errors = [], 0
    for endpoint in endpoints:
        try:
            values.append(reader(rpc(endpoint, method, params)))
        except (OSError, ValueError, KeyError, TypeError):
            values.append(None)
            errors += 1
    return values, errors


def code_hash(code_base64, hasher):
    if not code_base64:
        return None
    raw = base64.b64decode(code_base64, validate=True)
    return {
        "boc_sha256": hashlib.sha256(raw).hexdigest(),
        "cell_hash": hasher(code_base64),
    }


def go_cell_hash(code_base64):
    # The representation hash needs a BOC parser; reuse the module's Go one.
    r = run(
        ["go", "run", "./protocol/e2e/messenger-v2/v2drive", "cellhash"],
        timeout=300,
        stdin=code_base64,
    )
    if r.returncode:
        raise ValueError("cell hash computation failed")
    return r.stdout.strip()


def check(args, hasher=go_cell_hash):
    endpoints = [local_url(e) for e in args.rpc]
    if len(endpoints) < 3 or len(set(endpoints)) != len(endpoints):
        raise ValueError("three or more distinct endpoints required")
    total = len(endpoints)
    pinned = pinned_zero_state(args.global_config)

    def masterchain(result):
        return {
            "init": {
                "root_hash": result["init"]["root_hash"],
                "file_hash": result["init"]["file_hash"],
                "seqno": result["init"]["seqno"],
            },
            "last_seqno": result["last"]["seqno"],
        }

    infos, errors = read_all(endpoints, "getMasterchainInfo", {}, masterchain)
    inits = [x and x["init"] for x in infos]
    init, agreeing = majority(inits, total)
    zero_ok = (
        init is not None
        and init["seqno"] == 0
        and init["root_hash"] == pinned["root_hash"]
        and init["file_hash"] == pinned["file_hash"]
    )
    record = {
        "schema": "tos.messenger.v2.chain-check.v1",
        "read_only": True,
        "checked_unix": int(time.time()),
        "endpoints": endpoints,
        "endpoint_errors": errors,
        "zero_state": {
            "pinned": pinned,
            "majority": init,
            "agreeing": agreeing,
            "matches_pin": zero_ok,
        },
        "last_seqnos": [x and x["last_seqno"] for x in infos],
        "accounts": {},
        "qualifies_as_acceptance_evidence": False,
    }
    for address in args.account:

        def account(result):
            return {
                "state": result.get("state"),
                "last_lt": result["last_transaction_id"]["lt"],
                "code": result.get("code", ""),
            }

        values, errors = read_all(
            endpoints, "getAddressInformation", {"address": address}, account
        )
        value, agreeing = majority(values, total)
        entry = {"agreeing": agreeing, "endpoint_errors": errors, "state": None}
        if value is not None:
            entry.update(
                state=value["state"],
                last_lt=value["last_lt"],
                code=code_hash(value["code"], hasher),
            )
        record["accounts"][address] = entry
    return record


def parser():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--read-only-check", action="store_true", required=True)
    p.add_argument("--rpc", action="append", default=None)
    p.add_argument(
        "--global-config", type=Path, default=Path("/data/configs/global.json")
    )
    p.add_argument("--account", action="append", default=[])
    p.add_argument("--output", type=Path, required=True)
    return p


def main():
    args = parser().parse_args()
    args.rpc = args.rpc or DEFAULT_RPC
    try:
        directory = private_directory(args.output)
        record = check(args)
        durable_json(directory / "chain-check.json", record)
    except (ValueError, OSError, KeyError, json.JSONDecodeError) as e:
        sys.exit(f"chain check refused: {e}")
    summary = {
        "zero_state_matches_pin": record["zero_state"]["matches_pin"],
        "agreeing": record["zero_state"]["agreeing"],
        "accounts": {
            a: {"state": v["state"], "code": (v.get("code") or {}).get("cell_hash")}
            for a, v in record["accounts"].items()
        },
    }
    print(json.dumps(summary, sort_keys=True))
    if not record["zero_state"]["matches_pin"]:
        sys.exit(1)


if __name__ == "__main__":
    main()
