#!/usr/bin/env python3
"""Probe the published Postgres socket without repeated Docker daemon calls."""
import json
from pathlib import Path
import socket
import struct
import subprocess
import sys
import time


def mapped_port(container):
    output = subprocess.check_output(
        ["docker", "port", container, "5432/tcp"], text=True, timeout=30)
    for line in output.splitlines():
        host, port = line.rsplit(":", 1)
        if host == "127.0.0.1" and 0 < int(port) < 65536:
            return int(port)
    raise ValueError("Postgres fixture has no IPv4 loopback port mapping")


def receive(sock, count):
    data = b""
    while len(data) < count:
        part = sock.recv(count - len(data))
        if not part:
            raise OSError("Postgres closed the startup connection")
        data += part
    return data


def probe(port, timeout):
    # Authentication is enough for pg_isready semantics; a startup ErrorResponse
    # (including the final server still starting) must be retried. No credentials
    # are sent, and the image's temporary Unix-socket-only init server cannot pass.
    params = b"user\0persona\0database\0persona_test\0\0"
    with socket.create_connection(("127.0.0.1", port), timeout=timeout) as sock:
        sock.sendall(struct.pack("!II", len(params) + 8, 196608) + params)
        header = receive(sock, 5)
        length = struct.unpack("!I", header[1:])[0]
        return header[:1] == b"R" and length in (8, 12, 23) and struct.unpack("!I", receive(sock, 4))[0] in (0, 3, 5, 10)


def wait_ready(port, timeout=45):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        try:
            if probe(port, min(2, deadline - time.monotonic())):
                return
        except OSError:
            pass
        time.sleep(min(0.25, max(0, deadline - time.monotonic())))
    raise TimeoutError("Postgres readiness TIMEOUT (host TCP startup probe)")


def main(argv=None):
    container, destination = sys.argv[1:] if argv is None else argv
    port = mapped_port(container)
    wait_ready(port)
    path = Path(destination)
    path.touch(mode=0o600)
    path.chmod(0o600)
    path.write_text(json.dumps({"database_url": f"postgres://persona:ci-only@127.0.0.1:{port}/persona?sslmode=disable"}))
    print("PASS isolated Postgres fixture (host TCP)")


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        sys.exit(f"FAIL Postgres readiness: {error}")
