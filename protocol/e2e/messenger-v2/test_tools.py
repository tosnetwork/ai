import asyncio
import json
import os
import signal
import socket
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from pathlib import Path
from types import SimpleNamespace
from typing import ClassVar
from unittest.mock import patch

import chain
import matrix
import rpccut
from scenarios import CHECKS, LIVE, OUT_OF_SCOPE

HERE = Path(__file__).resolve().parent


class MatrixTests(unittest.TestCase):
    def test_matrix_covers_exactly_the_in_scope_items(self):
        self.assertEqual(set(matrix.MATRIX), set(LIVE))
        self.assertEqual(set(matrix.MATRIX), set(CHECKS))
        self.assertFalse(set(matrix.MATRIX) & set(OUT_OF_SCOPE))
        self.assertEqual(set(matrix.RESULTS), set(matrix.MATRIX))

    def test_every_row_is_complete_and_no_substitute_claims_the_criterion(self):
        for item, row in matrix.rows().items():
            with self.subTest(item=item):
                self.assertEqual(set(matrix.FIELDS) - set(row), set())
                for field in ["scenario", "observable", "expected", "duration"]:
                    self.assertGreater(len(row[field]), 10)
                self.assertTrue(row["commands"])
                self.assertIn(row["single_host"], {"yes", "partial", "no"})
                self.assertFalse(row["substitute_meets_criterion"])
                # The recorded phase-1 result; a gap is named for every item
                # whose single-host row needs a substitute.
                self.assertIn(row["live_status"], matrix.STATUSES)
                self.assertTrue(row["evidence_index"])
                if row["single_host"] != "yes":
                    self.assertTrue(row["live_gaps"])
                if row["single_host"] != "yes":
                    self.assertTrue(row["substitute"])

    def test_commands_take_private_inputs_from_files_only(self):
        text = json.dumps(matrix.MATRIX)
        for forbidden in [
            " --seed ",
            " -seed ",
            "VAULT_URL=",
            "RELAY_TOKEN=",
            " -credential ",
            " -proof ",
        ]:
            self.assertNotIn(forbidden, text)

    def test_markdown_lists_every_item_and_out_of_scope(self):
        md = matrix.markdown()
        for item in list(matrix.MATRIX) + list(OUT_OF_SCOPE):
            self.assertIn(item, md)
        self.assertIn("does not meet the criterion", md)


class ChainTests(unittest.TestCase):
    PIN: ClassVar[dict] = {"root_hash": "ROOT", "file_hash": "FILE"}

    def info(self, root="ROOT", seqno=10):
        return {
            "init": {"root_hash": root, "file_hash": "FILE", "seqno": 0},
            "last": {"seqno": seqno},
        }

    def run_check(self, replies, accounts=()):
        def fake(endpoint, method, params, timeout=5):
            value = replies[endpoint][method]
            if isinstance(value, Exception):
                raise value
            return value

        with (
            tempfile.TemporaryDirectory() as tmp,
            patch.object(chain, "rpc", side_effect=fake),
        ):
            config = Path(tmp) / "global.json"
            config.write_text(
                json.dumps(
                    {
                        "validator": {
                            "zero_state": {"seqno": 0, "workchain": -1, **self.PIN}
                        }
                    }
                )
            )
            args = SimpleNamespace(
                rpc=list(replies), global_config=config, account=list(accounts)
            )
            return chain.check(args, hasher=lambda code: "tvm-cell-sha256:x")

    def endpoints(self, n=3):
        return [f"http://127.0.0.1:{8010 + i}" for i in range(1, n + 1)]

    def test_zero_state_needs_a_strict_majority_matching_the_pin(self):
        eps = self.endpoints(4)
        good = {e: {"getMasterchainInfo": self.info()} for e in eps}
        self.assertTrue(self.run_check(good)["zero_state"]["matches_pin"])
        split = dict(good)
        for e in eps[:2]:
            split[e] = {"getMasterchainInfo": self.info(root="OTHER")}
        self.assertFalse(self.run_check(split)["zero_state"]["matches_pin"])
        down = dict(good)
        for e in eps[:2]:
            down[e] = {"getMasterchainInfo": OSError("down")}
        record = self.run_check(down)
        self.assertFalse(record["zero_state"]["matches_pin"])
        self.assertEqual(record["endpoint_errors"], 2)
        wrong = {e: {"getMasterchainInfo": self.info(root="OTHER")} for e in eps}
        self.assertFalse(self.run_check(wrong)["zero_state"]["matches_pin"])

    def test_account_state_and_code_hash_are_majority_reads(self):
        account = {
            "state": "active",
            "last_transaction_id": {"lt": "5"},
            "code": "AAAA",
        }
        replies = {
            e: {"getMasterchainInfo": self.info(), "getAddressInformation": account}
            for e in self.endpoints()
        }
        got = self.run_check(replies, ["0:" + "ab" * 32])["accounts"]["0:" + "ab" * 32]
        self.assertEqual(got["state"], "active")
        self.assertEqual(got["code"]["cell_hash"], "tvm-cell-sha256:x")
        self.assertFalse(self.run_check(replies)["qualifies_as_acceptance_evidence"])

    def test_remote_or_too_few_endpoints_are_refused(self):
        with self.assertRaises(ValueError):
            self.run_check({e: {} for e in self.endpoints(2)})
        with self.assertRaises(ValueError):
            self.run_check(
                {"http://192.0.2.1:8011": {}, **{e: {} for e in self.endpoints(2)}}
            )

    def test_check_flag_is_required(self):
        with (
            self.assertRaises(SystemExit),
            patch("sys.stderr", new_callable=lambda: open(os.devnull, "w")),
        ):
            chain.parser().parse_args(["--output", "/unused"])


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


class ForwarderTests(unittest.TestCase):
    def test_forward_cut_and_restore(self):
        upstream = socket.socket()
        upstream.bind(("127.0.0.1", 0))
        upstream.listen()
        up_port = upstream.getsockname()[1]

        def echo():
            while True:
                try:
                    conn, _ = upstream.accept()
                except OSError:
                    return
                with conn:
                    data = conn.recv(64)
                    conn.sendall(data)

        threading.Thread(target=echo, daemon=True).start()
        port = free_port()
        holder = {}
        ready = threading.Event()

        def started(forwarder, stop, loop):
            holder.update(forwarder=forwarder, stop=stop, loop=loop)
            ready.set()

        args = SimpleNamespace(
            listen=f"http://127.0.0.1:{port}", upstream=f"http://127.0.0.1:{up_port}"
        )
        thread = threading.Thread(
            target=lambda: asyncio.run(rpccut.serve(args, ready=started)), daemon=True
        )
        with patch("builtins.print"):
            thread.start()
            self.assertTrue(ready.wait(5))

            def exchange():
                deadline = time.time() + 5
                while True:
                    try:
                        with socket.create_connection(("127.0.0.1", port), 2) as c:
                            c.sendall(b"ping")
                            try:
                                return c.recv(64)
                            except ConnectionResetError:
                                return b""
                    except ConnectionRefusedError:
                        if time.time() > deadline:
                            raise
                        time.sleep(0.05)

            self.assertEqual(exchange(), b"ping")
            loop = holder["loop"]
            loop.call_soon_threadsafe(holder["forwarder"].set_cut, True)
            time.sleep(0.1)
            self.assertEqual(exchange(), b"")
            self.assertEqual(holder["forwarder"].refused, 1)
            loop.call_soon_threadsafe(holder["forwarder"].set_cut, False)
            time.sleep(0.1)
            self.assertEqual(exchange(), b"ping")
            loop.call_soon_threadsafe(holder["stop"].set)
            thread.join(5)
        upstream.close()

    def test_signals_drive_a_real_process(self):
        upstream_port = free_port()
        port = free_port()
        proc = subprocess.Popen(
            [
                sys.executable,
                str(HERE / "rpccut.py"),
                "--listen",
                f"http://127.0.0.1:{port}",
                "--upstream",
                f"http://127.0.0.1:{upstream_port}",
            ],
            stdout=subprocess.PIPE,
            text=True,
        )
        try:
            self.assertEqual(json.loads(proc.stdout.readline())["event"], "listening")
            proc.send_signal(signal.SIGUSR1)
            self.assertEqual(json.loads(proc.stdout.readline())["event"], "cut")
            proc.send_signal(signal.SIGUSR2)
            self.assertEqual(json.loads(proc.stdout.readline())["event"], "restored")
            proc.send_signal(signal.SIGTERM)
            self.assertEqual(json.loads(proc.stdout.readline())["event"], "stopped")
            self.assertEqual(proc.wait(5), 0)
        finally:
            if proc.poll() is None:
                proc.kill()
                proc.wait()
            proc.stdout.close()

    def test_a_cut_during_connection_setup_refuses_the_connection(self):
        class Writer:
            def __init__(self):
                self.closed = False

            def close(self):
                self.closed = True

        class Reader:
            async def read(self, _):
                raise AssertionError("a byte was piped after the cut")

        forwarder = rpccut.Forwarder("127.0.0.1", 1)
        client, upstream = Writer(), Writer()

        async def opening(*_):
            # SIGUSR1 arrives while the upstream connection is being opened.
            forwarder.set_cut(True)
            return Reader(), upstream

        with (
            patch("builtins.print"),
            patch.object(rpccut.asyncio, "open_connection", opening),
        ):
            asyncio.run(forwarder.handle(Reader(), client))
        self.assertTrue(client.closed)
        self.assertTrue(upstream.closed)
        self.assertEqual(forwarder.forwarded, 0)
        self.assertEqual(forwarder.refused, 1)
        self.assertEqual(forwarder.connections, set())

    def test_non_loopback_addresses_are_refused(self):
        for value in ["http://192.0.2.1:8011", "http://127.0.0.1", "file:///x"]:
            with self.subTest(value=value), self.assertRaises(ValueError):
                rpccut.endpoint(value)


if __name__ == "__main__":
    unittest.main()
