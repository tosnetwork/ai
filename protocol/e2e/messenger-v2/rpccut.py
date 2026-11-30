#!/usr/bin/env python3
"""Cuttable read-only RPC forwarder for one test relay (A3/A4 evidence).

A test relay's finalized reader is pointed at three of these forwarders
instead of the node RPC ports. Cutting them removes that relay's chain access
without stopping a validator. The forwarder copies bytes only; it never parses
or logs request or response content. Events go to stdout as JSON lines.

Nothing listens until this command is invoked. SIGUSR1 cuts (open
connections are closed, new ones are closed on accept), SIGUSR2 restores,
SIGINT/SIGTERM exits.
"""

import argparse
import asyncio
import json
import signal
import sys
import time

from prepare import local_url


def event(kind, **fields):
    print(
        json.dumps({"event": kind, "unix": round(time.time(), 3), **fields}),
        flush=True,
    )


class Forwarder:
    def __init__(self, upstream_host, upstream_port):
        self.upstream = (upstream_host, upstream_port)
        self.cut = False
        self.connections = set()
        self.refused = 0
        self.forwarded = 0

    def set_cut(self, value):
        self.cut = value
        if value:
            for writer in list(self.connections):
                writer.close()
        event("cut" if value else "restored", refused=self.refused)

    async def pipe(self, reader, writer):
        try:
            while data := await reader.read(65536):
                writer.write(data)
                await writer.drain()
        except (ConnectionError, asyncio.CancelledError):
            pass
        finally:
            writer.close()

    async def handle(self, reader, writer):
        if self.cut:
            self.refused += 1
            writer.close()
            return
        try:
            up_reader, up_writer = await asyncio.wait_for(
                asyncio.open_connection(*self.upstream), timeout=5
            )
        except (TimeoutError, OSError):
            writer.close()
            return
        # A cut that arrived while the upstream connection was opening found
        # neither writer registered: refuse here, before any byte is piped.
        if self.cut:
            self.refused += 1
            up_writer.close()
            writer.close()
            return
        self.forwarded += 1
        self.connections.update({writer, up_writer})
        try:
            await asyncio.gather(
                self.pipe(reader, up_writer), self.pipe(up_reader, writer)
            )
        finally:
            self.connections.difference_update({writer, up_writer})


def endpoint(value):
    url = local_url(value)
    host, _, port = url.split("://", 1)[1].rstrip("/").rpartition(":")
    return host.strip("[]"), int(port)


async def serve(args, ready=None):
    host, port = endpoint(args.listen)
    forwarder = Forwarder(*endpoint(args.upstream))
    server = await asyncio.start_server(forwarder.handle, host, port)
    loop = asyncio.get_running_loop()
    stop = asyncio.Event()
    if ready is None:
        loop.add_signal_handler(signal.SIGUSR1, forwarder.set_cut, True)
        loop.add_signal_handler(signal.SIGUSR2, forwarder.set_cut, False)
        loop.add_signal_handler(signal.SIGTERM, stop.set)
        loop.add_signal_handler(signal.SIGINT, stop.set)
    else:
        ready(forwarder, stop, loop)
    event("listening", listen=args.listen, upstream=args.upstream)
    async with server:
        await stop.wait()
    event("stopped", forwarded=forwarder.forwarded, refused=forwarder.refused)


def parser():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--listen", required=True, help="numeric loopback URL to listen on")
    p.add_argument("--upstream", required=True, help="numeric loopback node RPC URL")
    return p


def main():
    args = parser().parse_args()
    try:
        asyncio.run(serve(args))
    except ValueError as e:
        sys.exit(f"rpccut refused: {e}")


if __name__ == "__main__":
    main()
