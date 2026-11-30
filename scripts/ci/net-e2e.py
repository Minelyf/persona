#!/usr/bin/env python3
"""End-to-end check for tunnels between computers (#18406, phase 1).

Builds personad, persona-hub, persona-manager, persona-node and persona-link from a checkout
(default: this one) with server/build-tags.txt, starts a disposable postgres:18-alpine container
and an isolated hub + built-in manager on free loopback ports with a clean environment and its own
hub.json and token, pairs three nodes (alpha, beta, gamma as trust=work) in separate isolated homes
without systemd, starts target loopback services for beta (an unprivileged sshd with ephemeral keys,
an HTTP server with a known file, and an unexposed TCP listener), and verifies:

- beta exposes its sshd and HTTP ports (`persona-node net expose`) and alpha lists them (`net ls`);
- ssh-proxy (ssh command execution and scp file transfer to beta.persona);
- forward (`persona-node net forward` + HTTP GET of the known file);
- socks (`persona-node net socks` + `curl --socks5-hostname` to beta.persona);
- refusals with their codes: unexposed port (`net_not_exposed`), local SOCKS5 refusals for IPv4/IPv6
  and non-.persona names (no manager audit row), a work computer connecting both ways (trust is no tunnel gate), pending
  computer both ways (`net_pending`), and offline target (`net_offline`);
- beta becoming trust=work at run time ends no tunnel as `net_work` and leaves beta reachable
  and when beta's link credential is revoked (`cut`/`net_credential_revoked`);
- audit rows via `GET /api/v1/net/audit` and `persona-node net audit` on alpha.

Nothing of this computer's own hub, node, Persona Link or ~/.persona is read or touched; every
process started by the script is stopped by its own PID in finally (also on Ctrl-C and timeout).
Every wait has a timeout, and the script ends with one verdict line: PASS, FAIL or TIMEOUT.

    python3 scripts/ci/net-e2e.py [--checkout <dir>] [--work <dir>] [--bindir <dir>]
        [--harness-only] [--keep] [--timeout <seconds>]

Needs Go, Docker (DOCKER names another client), OpenSSH (/usr/sbin/sshd, ssh, scp, ssh-keygen),
curl, and Python 3.9+.
"""
import argparse
import getpass
import http.server
import json
import os
import re
import secrets
import select
import shutil
import signal
import socket
import socketserver
import struct
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
DOCKER = os.environ.get("DOCKER", "docker")
POSTGRES_IMAGE = "postgres:18-alpine"
PROGRAMS = ("personad", "persona-hub", "persona-manager", "persona-node", "persona-link")

# RFC 1928 SOCKS5 constants used by the raw local-refusal probes.
SOCKS5_VER = 0x05
SOCKS5_CMD_CONNECT = 0x01
SOCKS5_ATYP_IPV4 = 0x01
SOCKS5_ATYP_DOMAIN = 0x03
SOCKS5_ATYP_IPV6 = 0x04
SOCKS5_REP_NOT_ALLOWED = 0x02
SOCKS5_REP_ADDR_NOT_SUPP = 0x08


class Failed(Exception):
    pass


class TimedOut(Exception):
    pass


class Interrupted(Exception):
    pass


class Deadline:
    def __init__(self, seconds):
        self.end = time.monotonic() + seconds

    def remaining(self, limit):
        left = self.end - time.monotonic()
        if left <= 0:
            raise TimedOut("overall --timeout")
        return min(limit, left)


def check(cond, why):
    if not cond:
        raise Failed(why)


class Reporter:
    def __init__(self):
        self.rows = []
        self.failed = 0

    def record(self, name, ok, detail=""):
        self.rows.append({"name": name, "ok": bool(ok), "detail": detail})
        word = "PASS" if ok else "FAIL"
        if not ok:
            self.failed += 1
        suffix = f" ({detail})" if detail else ""
        print(f"{word} {name}{suffix}", flush=True)
        return ok

    def require(self, name, cond, detail=""):
        if not self.record(name, cond, detail):
            raise Failed(f"{name}: {detail}" if detail else name)


def listening_ports():
    """TCP ports currently listening on this host (via ss -ltn), so we never collide with them."""
    ports = set()
    try:
        r = subprocess.run(["ss", "-ltn"], capture_output=True, text=True, timeout=10)
        if r.returncode != 0:
            return ports
        for line in r.stdout.splitlines()[1:]:
            parts = line.split()
            if len(parts) < 4:
                continue
            local = parts[3]
            if ":" in local:
                raw_port = local.rsplit(":", 1)[1]
                if raw_port.isdigit():
                    ports.add(int(raw_port))
    except (OSError, subprocess.SubprocessError):
        pass
    return ports


def pick_free_port(reserved):
    """Pick an unused loopback TCP port not in reserved or currently listening on the host."""
    in_use = listening_ports() | reserved
    for _ in range(64):
        with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
            s.bind(("127.0.0.1", 0))
            port = s.getsockname()[1]
        if port not in in_use:
            reserved.add(port)
            return port
    raise Failed("could not find a free loopback port")


def go_env_defaults():
    """Read Go cache locations from the host's Go toolchain without leaking any PERSONA_* vars."""
    out = {}
    for key in ("GOCACHE", "GOMODCACHE", "GOPATH"):
        if key in os.environ and os.environ[key]:
            out[key] = os.environ[key]
            continue
        r = subprocess.run(["go", "env", key], capture_output=True, text=True, timeout=15)
        if r.returncode == 0 and r.stdout.strip():
            out[key] = r.stdout.strip()
    return out


def clean_env(home, tmp_dir, *, for_go=False, extra=None):
    """Build an isolated environment that never sees the host's ~/.persona, hub, node or engines."""
    home = Path(home)
    persona_home = home / ".persona"
    xdg_config = home / ".config"
    xdg_runtime = home / ".run"
    for d in (home, persona_home, xdg_config, xdg_runtime, tmp_dir):
        d.mkdir(parents=True, exist_ok=True)
    base_path = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
    if for_go:
        go_bin = shutil.which("go")
        if go_bin:
            go_dir = str(Path(go_bin).resolve().parent)
            if go_dir not in base_path.split(":"):
                base_path = f"{go_dir}:{base_path}"
    env = {
        "PATH": base_path,
        "HOME": str(home),
        "PERSONA_HOME": str(persona_home),
        "XDG_CONFIG_HOME": str(xdg_config),
        "XDG_RUNTIME_DIR": str(xdg_runtime),
        "TMPDIR": str(tmp_dir),
        "LANG": "C.UTF-8",
        "LC_ALL": "C.UTF-8",
        "USER": getpass.getuser(),
        "LOGNAME": getpass.getuser(),
        # Keep nodes away from any terminal engine running on this computer.
        "HERDR_SOCKET_PATH": str(home / "no-herdr.sock"),
        "HC_SOCKET": str(home / "no-hc.sock"),
    }
    if for_go:
        for k, v in os.environ.items():
            if k.startswith("GO") or k == "CGO_ENABLED":
                env[k] = v
        for k, v in go_env_defaults().items():
            env.setdefault(k, v)
        env["GOTMPDIR"] = str(tmp_dir)
    if extra:
        env.update(extra)
    return env


def run(args, timeout, **kw):
    try:
        return subprocess.run(args, timeout=timeout, capture_output=True, text=True, **kw)
    except subprocess.TimeoutExpired:
        raise TimedOut(" ".join(map(str, args[:4])))


def wait_for(what, seconds, probe, interval=0.5):
    deadline = time.monotonic() + seconds
    last_err = None
    while True:
        try:
            res = probe()
            if res:
                return res
        except (OSError, urllib.error.URLError, json.JSONDecodeError) as e:
            last_err = e
        if time.monotonic() >= deadline:
            suffix = f" ({last_err})" if last_err else ""
            raise TimedOut(f"{what}{suffix}")
        time.sleep(interval)


def stop_proc_group(proc, name, timeout=15):
    """Stop one subprocess started with start_new_session=True, strictly by its own PID."""
    if proc is None:
        return None
    if proc.poll() is not None:
        return proc.returncode
    try:
        os.killpg(proc.pid, signal.SIGTERM)
    except ProcessLookupError:
        return proc.poll()
    try:
        return proc.wait(timeout=timeout)
    except subprocess.TimeoutExpired:
        try:
            os.killpg(proc.pid, signal.SIGKILL)
        except ProcessLookupError:
            pass
        try:
            return proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            raise Failed(f"{name} (pid {proc.pid}) did not exit after SIGKILL")


def build_programs(checkout, bindir, tmp_dir, deadline):
    server_dir = checkout / "server"
    tags_file = server_dir / "build-tags.txt"
    tags = tags_file.read_text().strip() if tags_file.exists() else ""
    bindir.mkdir(parents=True, exist_ok=True)
    build_home = bindir.parent / "build-home"
    env = clean_env(build_home, tmp_dir, for_go=True)
    cmd = ["go", "build"]
    if tags:
        cmd += ["-tags", tags]
    cmd += ["-trimpath", "-o", str(bindir) + "/"]
    cmd += [f"./cmd/{p}" for p in PROGRAMS]
    r = run(cmd, deadline.remaining(900), cwd=server_dir, env=env)
    if r.returncode != 0:
        raise Failed("go build: " + (r.stderr or r.stdout).strip()[-2000:])
    for p in PROGRAMS:
        check((bindir / p).is_file(), f"missing built binary {bindir / p}")


def recv_exact(sock, n):
    buf = bytearray()
    while len(buf) < n:
        chunk = sock.recv(n - len(buf))
        if not chunk:
            raise EOFError(f"short SOCKS5 read: got {len(buf)} of {n} bytes")
        buf.extend(chunk)
    return bytes(buf)


def socks5_connect_reply(proxy_port, atyp, dst_bytes, dst_port, cmd=SOCKS5_CMD_CONNECT, timeout=10):
    """Perform an RFC 1928 no-auth SOCKS5 handshake and return the reply code byte."""
    with socket.create_connection(("127.0.0.1", proxy_port), timeout=timeout) as sock:
        sock.settimeout(timeout)
        sock.sendall(bytes([SOCKS5_VER, 1, 0x00]))
        greet = recv_exact(sock, 2)
        check(greet == b"\x05\x00", f"unexpected SOCKS5 greeting reply: {greet!r}")
        req = struct.pack("!BBBB", SOCKS5_VER, cmd, 0x00, atyp) + dst_bytes + struct.pack("!H", dst_port)
        sock.sendall(req)
        hdr = recv_exact(sock, 4)
        check(hdr[0] == SOCKS5_VER, f"unexpected SOCKS5 reply version: {hdr!r}")
        rep = hdr[1]
        rep_atyp = hdr[3]
        if rep_atyp == SOCKS5_ATYP_IPV4:
            recv_exact(sock, 4 + 2)
        elif rep_atyp == SOCKS5_ATYP_IPV6:
            recv_exact(sock, 16 + 2)
        elif rep_atyp == SOCKS5_ATYP_DOMAIN:
            dlen = recv_exact(sock, 1)[0]
            recv_exact(sock, dlen + 2)
        return rep


def socks5_domain_bytes(name):
    raw = name.encode("ascii")
    return bytes([len(raw)]) + raw


class DisposablePostgres:
    def __init__(self, name):
        self.name = name
        self.password = secrets.token_hex(12)
        self.url = ""
        self.started = False

    def start(self, deadline):
        cmd = [
            DOCKER, "run", "--detach", "--name", self.name,
            "-e", "POSTGRES_USER=persona",
            "-e", f"POSTGRES_PASSWORD={self.password}",
            "-e", "POSTGRES_DB=persona",
            "-p", "127.0.0.1::5432",
            POSTGRES_IMAGE,
            "-c", "fsync=off",
            "-c", "synchronous_commit=off",
            "-c", "full_page_writes=off",
        ]
        r = run(cmd, deadline.remaining(180))
        if r.returncode != 0:
            raise Failed("start postgres container: " + (r.stderr or r.stdout).strip())
        self.started = True

        def ready():
            if run([DOCKER, "exec", self.name, "pg_isready", "-U", "persona", "-d", "persona"], 10).returncode != 0:
                return False
            return run([DOCKER, "exec", self.name, "psql", "-h", "127.0.0.1", "-U", "persona", "-d", "persona",
                        "-c", "select 1"], 10).returncode == 0

        wait_for("disposable postgres readiness", deadline.remaining(90), ready, interval=0.5)
        pr = run([DOCKER, "port", self.name, "5432/tcp"], 10)
        if pr.returncode != 0 or not pr.stdout.strip():
            raise Failed("docker port 5432/tcp: " + pr.stderr.strip())
        port = pr.stdout.strip().splitlines()[0].rsplit(":", 1)[1]
        self.url = f"postgres://persona:{self.password}@127.0.0.1:{port}/persona?sslmode=disable"
        return self.url

    def psql(self, sql, db_name="persona", timeout=20):
        r = run([DOCKER, "exec", self.name, "psql", "-v", "ON_ERROR_STOP=1", "-h", "127.0.0.1",
                 "-U", "persona", "-d", db_name, "-Atc", sql], timeout)
        if r.returncode != 0:
            raise Failed(f"psql ({db_name}): {(r.stderr or r.stdout).strip()}")
        return r.stdout.strip()

    def stop(self):
        if not self.started:
            return
        try:
            subprocess.run([DOCKER, "rm", "-fv", self.name], capture_output=True, text=True, timeout=60)
        finally:
            self.started = False


class DisposableHub:
    def __init__(self, bindir, work, tmp_dir, http_port, tls_port, db_url):
        self.bindir = bindir
        self.work = work
        self.tmp_dir = tmp_dir
        self.home = work / "hub-home"
        self.persona_dir = self.home / ".persona"
        self.http_port = http_port
        self.tls_port = tls_port
        self.base = f"http://127.0.0.1:{http_port}"
        self.token = secrets.token_hex(24)
        self.db_url = db_url
        self.log = work / "hub.log"
        self.proc = None
        self._log_file = None
        self._session_filter_state = False

    def env(self, **extra):
        merged = {"PERSONA_LOCAL_NODE": "0"}
        merged.update(extra)
        return clean_env(self.home, self.tmp_dir, extra=merged)

    def manager_config_path(self):
        return self.persona_dir / "managers/assistant/manager.json"

    def write_config(self):
        self.persona_dir.mkdir(parents=True, exist_ok=True)
        self.persona_dir.chmod(0o700)
        cfg = self.persona_dir / "hub.json"
        data = {
            "listen": f"127.0.0.1:{self.http_port}",
            "token": self.token,
            "public_url": self.base,
            "name": "Net E2E Hub",
            "database_url": self.db_url,
            "machines": [],
            "public": {"tls_listen": f"127.0.0.1:{self.tls_port}"},
        }
        cfg.write_text(json.dumps(data, indent=2) + "\n")
        cfg.chmod(0o600)

    def start(self, deadline):
        self.write_config()
        self._log_file = open(self.log, "w")
        self.proc = subprocess.Popen(
            [str(self.bindir / "persona-hub"), "run"],
            cwd=self.work,
            env=self.env(),
            stdout=self._log_file,
            stderr=subprocess.STDOUT,
            start_new_session=True,
        )

        def healthy():
            check(self.proc.poll() is None, f"hub exited ({self.proc.returncode}) before healthy")
            status, body = self.api("GET", "/api/v1/health", auth=False)
            return status == 200 and json.loads(body).get("ok") is True

        wait_for("disposable hub health", deadline.remaining(90), healthy, interval=0.5)

        mod_re = re.compile(r"modules: loaded (.+)$", re.M)

        def manager_ready():
            check(self.proc.poll() is None, f"hub exited ({self.proc.returncode}) before manager ready")
            if not self.log.exists() or not mod_re.search(self.log.read_text()):
                return False
            mgr_cfg = self.manager_config_path()
            if not mgr_cfg.is_file():
                return False
            try:
                raw = json.loads(mgr_cfg.read_text())
            except json.JSONDecodeError:
                return False
            from_hub = raw.get("machines_from_hub") or {}
            return from_hub.get("own") is True

        wait_for("built-in manager ready and own-list active", deadline.remaining(120), manager_ready, interval=0.5)

    def api(self, method, path, body=None, token=None, auth=True, timeout=15):
        headers = {}
        data = None
        if auth:
            headers["Authorization"] = f"Bearer {token if token is not None else self.token}"
        if body is not None:
            data = json.dumps(body).encode("utf-8")
            headers["Content-Type"] = "application/json"
        req = urllib.request.Request(self.base + path, data=data, headers=headers, method=method)
        try:
            with urllib.request.urlopen(req, timeout=timeout) as resp:
                return resp.status, resp.read().decode("utf-8")
        except urllib.error.HTTPError as e:
            return e.code, e.read().decode("utf-8")

    def pair_link(self, machine_id, add=True, deadline=None):
        cmd = [str(self.bindir / "personad"), "hub", "pair", "--machine", machine_id]
        if add:
            # Give a display name distinct from id so hub nameAfterSystem never overwrites it with the host's OS hostname.
            cmd += ["--add", "--name", machine_id.capitalize()]
        limit = deadline.remaining(30) if deadline else 30
        r = run(cmd, limit, cwd=self.work, env=self.env())
        if r.returncode != 0:
            raise Failed(f"hub pair --machine {machine_id}: {(r.stderr or r.stdout).strip()[-1000:]}")
        url = r.stdout.strip().splitlines()[-1].strip() if r.stdout.strip() else ""
        check(url.startswith("persona://link?"), f"unexpected pair link for {machine_id}: {url!r}")
        return url

    def create_device_token(self, name="net-e2e-device", kind="phone"):
        status, body = self.api("POST", "/api/v1/auth/tokens", body={"name": name, "kind": kind})
        check(status == 200, f"create device token: HTTP {status} {body[:300]}")
        tok = json.loads(body).get("token", "")
        check(tok.startswith("jd_"), f"unexpected device token response: {body[:200]}")
        return tok

    def pair_link_pending(self, machine_id, device_token):
        """Add a link computer through a full device token so it starts in trust=pending."""
        status, body = self.api(
            "POST",
            "/api/v1/auth/pair-codes",
            body={"add": {"id": machine_id, "name": machine_id.capitalize()}},
            token=device_token,
        )
        check(status == 200, f"pending pair-code for {machine_id}: HTTP {status} {body[:300]}")
        data = json.loads(body)
        check(data.get("trust") == "pending", f"expected trust=pending for {machine_id}, got {data.get('trust')!r}")
        url = data.get("pair_url", "")
        check(url.startswith("persona://link?"), f"unexpected pending pair_url for {machine_id}: {url!r}")
        return url

    def confirm_machine(self, machine_id):
        status, body = self.api("POST", f"/api/v1/machines/{machine_id}/confirm", body={})
        check(status == 200, f"confirm {machine_id}: HTTP {status} {body[:300]}")

    def wait_manager_knows(self, machine_id, deadline, timeout=30, interval=0.25):
        """Wait until the manager has machine_id in its own list. A computer added and confirmed through the hub reaches
        the manager a moment later (its configuration handover): until then every per-machine route the manager answers
        is 404 "unknown machine". GET .../herdr answers 404 only for that (it does not look at the computer's engine), so
        it is the probe; any answer other than 200 or 404 fails at once. Returns how many reads it took."""
        tries = [0]
        last = [""]

        def probe():
            tries[0] += 1
            status, body = self.api("GET", f"/api/v1/machines/{machine_id}/herdr")
            if status == 200:
                return tries[0]
            check(status == 404, f"GET herdr state of {machine_id}: HTTP {status} {body[:300]}")
            last[0] = body[:300]
            return None

        try:
            return wait_for(f"manager knows machine {machine_id}", deadline.remaining(timeout), probe, interval=interval)
        except TimedOut as e:
            raise TimedOut(f"{e}: last answer HTTP 404 {last[0]}") from None

    def disable_herdr_autostart(self, machine_id, deadline):
        """Turn off herdr_autostart so disposable e2e nodes never spawn detached herdr daemons. Waits first until the
        manager knows the computer (wait_manager_knows), then requires the switch to be accepted."""
        reads = self.wait_manager_knows(machine_id, deadline)
        status, body = self.api("PUT", f"/api/v1/machines/{machine_id}/herdr", body={"autostart": False})
        check(status == 200, f"disable herdr autostart for {machine_id}: HTTP {status} {body[:300]}")
        state = json.loads(body)
        check(state.get("autostart") is False, f"herdr autostart for {machine_id} is still on: {body[:300]}")
        return reads

    def machines(self):
        status, body = self.api("GET", "/api/v1/machines")
        check(status == 200, f"GET /api/v1/machines: HTTP {status} {body[:300]}")
        return json.loads(body).get("machines") or []

    def wait_machine_online(self, machine_id, deadline, want_online=True, want_trust=None, timeout=60):
        def probe():
            check(self.proc.poll() is None, f"hub exited ({self.proc.returncode}) while waiting for {machine_id}")
            for m in self.machines():
                if m.get("id") != machine_id:
                    continue
                if bool(m.get("online")) != want_online:
                    return None
                if want_trust is not None and (m.get("trust") or "") != want_trust:
                    return None
                return m
            return None

        return wait_for(
            f"machine {machine_id} online={want_online}" + (f" trust={want_trust!r}" if want_trust is not None else ""),
            deadline.remaining(timeout),
            probe,
            interval=0.5,
        )

    def find_active_link_token_id(self, machine_id):
        status, body = self.api("GET", "/api/v1/auth/tokens")
        check(status == 200, f"GET /api/v1/auth/tokens: HTTP {status} {body[:300]}")
        tokens = json.loads(body).get("tokens") or []
        for t in tokens:
            if t.get("kind") == "link" and t.get("machine_id") == machine_id and not t.get("revoked_at"):
                return t["id"]
        raise Failed(f"no active link token found for {machine_id!r}")

    def revoke_token(self, token_id):
        status, body = self.api("DELETE", f"/api/v1/auth/tokens/{token_id}")
        check(status == 200, f"DELETE /api/v1/auth/tokens/{token_id}: HTTP {status} {body[:300]}")

    def net_audit(self, machine="", limit=200):
        qs = {"limit": str(limit)}
        if machine:
            qs["machine"] = machine
        path = "/api/v1/net/audit?" + urllib.parse.urlencode(qs)
        status, body = self.api("GET", path)
        check(status == 200, f"GET {path}: HTTP {status} {body[:300]}")
        data = json.loads(body)
        rows = data.get("rows")
        check(isinstance(rows, list), f"GET {path}: expected rows list, got {body[:300]}")
        return rows

    def wait_net_audit(self, what, predicate, deadline, machine="", limit=200, timeout=15):
        def probe():
            rows = self.net_audit(machine=machine, limit=limit)
            return predicate(rows)

        return wait_for(what, deadline.remaining(timeout), probe, interval=0.2)

    def set_machine_trust(self, machine_id, trust, deadline):
        """Set machines[].trust (e.g. 'work' or '') in the manager's own list and trigger a live handover.

        Editing manager.json alone takes effect at the hub's next devices.config handover
        (docs/assistant/managers.md, "Each manager's computers"); toggling the hub-level
        persona-session-filter setting calls devicesConfigChanged(), delivering devices.config
        within ~200 ms without restarting the hub or manager.
        """
        cfg_path = self.manager_config_path()
        check(cfg_path.is_file(), f"manager.json missing at {cfg_path}")
        raw = json.loads(cfg_path.read_text())
        machines = raw.get("machines")
        check(isinstance(machines, list), f"manager.json has no machines list: {cfg_path}")
        found = False
        for entry in machines:
            if isinstance(entry, dict) and entry.get("id") == machine_id:
                if trust:
                    entry["trust"] = trust
                else:
                    entry.pop("trust", None)
                found = True
                break
        check(found, f"machine {machine_id!r} not found in {cfg_path}")
        tmp_path = cfg_path.with_suffix(".json.tmp")
        tmp_path.write_text(json.dumps(raw, indent=2) + "\n")
        tmp_path.chmod(0o600)
        os.replace(tmp_path, cfg_path)

        # Trigger devicesConfigChanged() on the running hub so the manager calls Configure -> withOwnList.
        self._session_filter_state = not self._session_filter_state
        status, body = self.api("PUT", "/api/v1/machines/persona-session-filter",
                                body={"on": self._session_filter_state})
        check(status == 200, f"trigger devices.config handover: HTTP {status} {body[:300]}")

    def wait_reported_trust(self, pg, machine_id, want_trust, deadline, timeout=30):
        """Wait until the hub records the manager's reported entry for machine_id with the expected trust."""
        def probe():
            out = pg.psql("SELECT value::text FROM hub_settings WHERE key = 'hub.machine_entries'")
            if not out:
                return False
            data = json.loads(out)
            for entries in data.values():
                if not isinstance(entries, dict) or machine_id not in entries:
                    continue
                cfg = (entries[machine_id] or {}).get("cfg") or {}
                got = cfg.get("trust", "")
                if got == want_trust:
                    return True
            return False

        wait_for(f"hub reported entry {machine_id} trust={want_trust!r}", deadline.remaining(timeout), probe, interval=0.5)

    def stop(self):
        try:
            code = stop_proc_group(self.proc, "persona-hub", timeout=30)
            self.proc = None
            return code
        finally:
            if self._log_file is not None:
                self._log_file.close()
                self._log_file = None


class IsolatedNode:
    def __init__(self, machine_id, bindir, work, tmp_dir):
        self.id = machine_id
        self.bindir = bindir
        self.work = work
        self.tmp_dir = tmp_dir
        self.home = work / f"node-{machine_id}"
        self.persona_dir = self.home / ".persona"
        self.node_log = work / f"node-{machine_id}.log"
        self.link_log = work / f"link-{machine_id}.log"
        self.link_stdio = work / f"link-{machine_id}-stdio.log"
        self.node_proc = None
        self.link_proc = None
        self._node_log_f = None
        self._link_stdio_f = None

    def env(self, **extra):
        return clean_env(self.home, self.tmp_dir, extra=extra)

    def pair(self, pair_url, deadline):
        r = run([str(self.bindir / "persona-link"), "pair", pair_url],
                deadline.remaining(60), cwd=self.work, env=self.env())
        if r.returncode != 0:
            raise Failed(f"persona-link pair ({self.id}): {(r.stderr or r.stdout).strip()[-1000:]}")
        check((self.persona_dir / "link.json").is_file(), f"{self.id}: link.json missing after pair")
        check(not (self.persona_dir / "hub.json").exists(), f"{self.id}: unexpected hub.json in node home")

    def start_node(self, deadline):
        self._node_log_f = open(self.node_log, "a")
        self.node_proc = subprocess.Popen(
            [str(self.bindir / "persona-node"), "node", "--attach"],
            cwd=self.work,
            env=self.env(),
            stdout=self._node_log_f,
            stderr=subprocess.STDOUT,
            start_new_session=True,
        )
        attach_sock = self.persona_dir / "node-attach.sock"
        node_sock = self.persona_dir / "node.sock"

        def socks_ready():
            check(self.node_proc.poll() is None, f"persona-node ({self.id}) exited ({self.node_proc.returncode})")
            return attach_sock.exists() and node_sock.exists()

        wait_for(f"node {self.id} sockets", deadline.remaining(30), socks_ready, interval=0.2)

    def start_link(self, deadline):
        self._link_stdio_f = open(self.link_stdio, "a")
        self.link_proc = subprocess.Popen(
            [str(self.bindir / "persona-link"), "run", "--log", str(self.link_log)],
            cwd=self.work,
            env=self.env(),
            stdout=self._link_stdio_f,
            stderr=subprocess.STDOUT,
            start_new_session=True,
        )
        time.sleep(0.2)
        check(self.link_proc.poll() is None, f"persona-link ({self.id}) exited ({self.link_proc.returncode})")

    def start(self, deadline):
        self.start_node(deadline)
        self.start_link(deadline)

    def run_net(self, args, deadline, timeout=30):
        cmd = [str(self.bindir / "persona-node"), "net", *args]
        return run(cmd, deadline.remaining(timeout), cwd=self.work, env=self.env(), stdin=subprocess.DEVNULL)

    def start_net_bg(self, args, log_path):
        log_f = open(log_path, "w")
        proc = subprocess.Popen(
            [str(self.bindir / "persona-node"), "net", *args],
            cwd=self.work,
            env=self.env(),
            stdin=subprocess.DEVNULL,
            stdout=log_f,
            stderr=subprocess.STDOUT,
            start_new_session=True,
        )
        return proc, log_f

    def wait_net_ls_ports(self, target_id, want_ports, deadline, absent_ids=(), timeout=20):
        want_str = ",".join(str(p) for p in sorted(want_ports)) if want_ports else "-"

        def probe():
            r = self.run_net(["ls"], deadline, timeout=15)
            if r.returncode != 0:
                return None
            rows = parse_table(r.stdout)
            for absent in absent_ids:
                if any(row.get("ID") == absent for row in rows):
                    raise Failed(f"net ls from {self.id} unexpectedly listed {absent!r}:\n{r.stdout}")
            for row in rows:
                if row.get("ID") == target_id and row.get("ONLINE") == "yes" and row.get("PORTS") == want_str:
                    return r.stdout
            return None

        return wait_for(f"net ls on {self.id} showing {target_id} ports={want_str}",
                        deadline.remaining(timeout), probe, interval=0.3)

    def stop_node(self):
        try:
            stop_proc_group(self.node_proc, f"persona-node ({self.id})", timeout=15)
            self.node_proc = None
        finally:
            if self._node_log_f is not None:
                self._node_log_f.close()
                self._node_log_f = None

    def stop_link(self):
        try:
            stop_proc_group(self.link_proc, f"persona-link ({self.id})", timeout=15)
            self.link_proc = None
        finally:
            if self._link_stdio_f is not None:
                self._link_stdio_f.close()
                self._link_stdio_f = None

    def stop(self):
        self.stop_link()
        self.stop_node()


def parse_table(text):
    """Parse tabwriter-aligned CLI tables (header row + whitespace-separated columns)."""
    lines = [ln.strip() for ln in text.splitlines() if ln.strip()]
    if not lines:
        return []
    headers = lines[0].split()
    out = []
    for ln in lines[1:]:
        parts = ln.split(None, len(headers) - 1)
        row = {h: (parts[i] if i < len(parts) else "") for i, h in enumerate(headers)}
        out.append(row)
    return out


class TargetServices:
    """Loopback services for beta: an isolated sshd, an HTTP file server, and an unexposed TCP listener."""

    def __init__(self, work, tmp_dir, ssh_port, http_port, unexposed_port):
        self.work = work
        self.tmp_dir = tmp_dir
        self.ssh_port = ssh_port
        self.http_port = http_port
        self.unexposed_port = unexposed_port
        self.ssh_dir = work / "beta-ssh"
        self.www_dir = work / "beta-www"
        self.http_filename = "net-e2e-check.txt"
        self.http_body = f"persona-net-e2e-{secrets.token_hex(12)}\n"
        self.sshd_log = work / "beta-sshd.log"
        self.sshd_proc = None
        self._sshd_log_f = None
        self.http_server = None
        self.unexposed_server = None
        self.client_key = self.ssh_dir / "client_ed25519"
        self.known_hosts = self.ssh_dir / "known_hosts"

    def start(self, deadline):
        self.ssh_dir.mkdir(parents=True, exist_ok=True)
        self.ssh_dir.chmod(0o700)
        self.www_dir.mkdir(parents=True, exist_ok=True)
        (self.www_dir / self.http_filename).write_text(self.http_body)

        host_key = self.ssh_dir / "host_ed25519"
        authorized = self.ssh_dir / "authorized_keys"
        for key_path in (host_key, self.client_key):
            r = run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", str(key_path)],
                    deadline.remaining(30))
            if r.returncode != 0:
                raise Failed(f"ssh-keygen {key_path.name}: {(r.stderr or r.stdout).strip()}")
        authorized.write_text((self.client_key.with_suffix(".pub")).read_text())
        authorized.chmod(0o600)

        host_pub = (host_key.with_suffix(".pub")).read_text().strip()
        self.known_hosts.write_text(
            f"[127.0.0.1]:{self.ssh_port} {host_pub}\n"
            f"[beta.persona]:{self.ssh_port} {host_pub}\n"
            # gamma's loopback is this same sshd (every node of the run shares the host): its tunnel reaches it too.
            f"[gamma.persona]:{self.ssh_port} {host_pub}\n"
        )
        self.known_hosts.chmod(0o600)

        user = getpass.getuser()
        sshd_cfg = self.ssh_dir / "sshd_config"
        sshd_cfg.write_text(
            f"ListenAddress 127.0.0.1:{self.ssh_port}\n"
            f"Port {self.ssh_port}\n"
            f"HostKey {host_key}\n"
            f"PidFile {self.ssh_dir / 'sshd.pid'}\n"
            f"AuthorizedKeysFile {authorized}\n"
            "PasswordAuthentication no\n"
            "KbdInteractiveAuthentication no\n"
            "PubkeyAuthentication yes\n"
            "UsePAM no\n"
            "StrictModes no\n"
            f"AllowUsers {user}\n"
            "Subsystem sftp internal-sftp\n"
        )
        sshd_cfg.chmod(0o600)

        sshd_bin = "/usr/sbin/sshd" if os.path.exists("/usr/sbin/sshd") else shutil.which("sshd")
        check(bool(sshd_bin), "sshd binary not found (/usr/sbin/sshd)")
        self._sshd_log_f = open(self.sshd_log, "w")
        sshd_env = {
            "PATH": "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
            "HOME": str(self.work / "sshd-home"),
            "TMPDIR": str(self.tmp_dir),
            "LANG": "C.UTF-8",
        }
        (self.work / "sshd-home").mkdir(parents=True, exist_ok=True)
        self.sshd_proc = subprocess.Popen(
            [sshd_bin, "-D", "-e", "-f", str(sshd_cfg)],
            cwd=self.work,
            env=sshd_env,
            stdout=self._sshd_log_f,
            stderr=subprocess.STDOUT,
            start_new_session=True,
        )

        def ssh_banner():
            check(self.sshd_proc.poll() is None, f"sshd exited ({self.sshd_proc.returncode})")
            with socket.create_connection(("127.0.0.1", self.ssh_port), timeout=2) as s:
                s.settimeout(2)
                data = s.recv(64)
                return data.startswith(b"SSH-")

        wait_for("beta sshd banner", deadline.remaining(30), ssh_banner, interval=0.2)

        www_dir = str(self.www_dir)

        class QuietHandler(http.server.SimpleHTTPRequestHandler):
            def __init__(self, *a, **kw):
                super().__init__(*a, directory=www_dir, **kw)

            def log_message(self, *a):
                pass

        self.http_server = http.server.ThreadingHTTPServer(("127.0.0.1", self.http_port), QuietHandler)
        self.http_server.daemon_threads = True
        threading.Thread(target=self.http_server.serve_forever, daemon=True).start()

        class UnexposedHandler(socketserver.BaseRequestHandler):
            def handle(self):
                try:
                    self.request.sendall(b"UNEXPOSED\n")
                except OSError:
                    pass

        class ThreadedTCPServer(socketserver.ThreadingMixIn, socketserver.TCPServer):
            allow_reuse_address = True
            daemon_threads = True

        self.unexposed_server = ThreadedTCPServer(("127.0.0.1", self.unexposed_port), UnexposedHandler)
        threading.Thread(target=self.unexposed_server.serve_forever, daemon=True).start()

    def verify_local(self, deadline):
        """Sanity-check all three target services directly on 127.0.0.1."""
        user = getpass.getuser()
        r = run(
            [
                "ssh",
                "-F", "/dev/null",
                "-o", "BatchMode=yes",
                "-o", "StrictHostKeyChecking=yes",
                "-o", f"UserKnownHostsFile={self.known_hosts}",
                "-o", "IdentitiesOnly=yes",
                "-o", "ConnectTimeout=10",
                "-i", str(self.client_key),
                "-p", str(self.ssh_port),
                f"{user}@127.0.0.1",
                "echo ssh-local-ok",
            ],
            deadline.remaining(30),
        )
        check(r.returncode == 0 and r.stdout.strip() == "ssh-local-ok",
              f"direct ssh check failed (exit {r.returncode}): {(r.stderr or r.stdout).strip()[:400]}")

        with urllib.request.urlopen(f"http://127.0.0.1:{self.http_port}/{self.http_filename}", timeout=10) as resp:
            got = resp.read().decode("utf-8")
            check(resp.status == 200 and got == self.http_body, f"direct HTTP mismatch: status={resp.status} body={got!r}")

        with socket.create_connection(("127.0.0.1", self.unexposed_port), timeout=5) as s:
            s.settimeout(5)
            got = s.recv(64)
            check(got == b"UNEXPOSED\n", f"direct unexposed listener mismatch: {got!r}")

    def stop(self):
        if self.unexposed_server is not None:
            try:
                self.unexposed_server.shutdown()
                self.unexposed_server.server_close()
            finally:
                self.unexposed_server = None
        if self.http_server is not None:
            try:
                self.http_server.shutdown()
                self.http_server.server_close()
            finally:
                self.http_server = None
        try:
            stop_proc_group(self.sshd_proc, "beta sshd", timeout=15)
            self.sshd_proc = None
        finally:
            if self._sshd_log_f is not None:
                self._sshd_log_f.close()
                self._sshd_log_f = None


def write_alpha_ssh_config(work, bindir, services):
    cfg_path = work / "alpha-ssh-config"
    user = getpass.getuser()
    cfg_path.write_text(
        "Host *.persona\n"
        f"    ProxyCommand {bindir / 'persona-node'} net ssh-proxy %h %p\n"
        f"    User {user}\n"
        f"    IdentityFile {services.client_key}\n"
        "    IdentitiesOnly yes\n"
        f"    UserKnownHostsFile {services.known_hosts}\n"
        "    StrictHostKeyChecking yes\n"
        "    BatchMode yes\n"
        "    ConnectTimeout 20\n"
    )
    cfg_path.chmod(0o600)
    return cfg_path


def ssh_echo(node, ssh_config, host, ssh_port, word, work, deadline):
    """Log in to host (<machine>.persona) through `persona-node net ssh-proxy` run as node, and echo word there."""
    r = run(["ssh", "-F", str(ssh_config), "-p", str(ssh_port), host, f"echo {word}"], deadline.remaining(30),
            cwd=work, env=node.env(), stdin=subprocess.DEVNULL)
    check(r.returncode == 0 and r.stdout.strip() == word,
          f"ssh {node.id} -> {host} failed (exit {r.returncode}): stdout={r.stdout!r} stderr={r.stderr.strip()[:400]!r}")


def start_live_ssh_tunnel(alpha_node, ssh_config, ssh_port, work, deadline, bg_procs):
    """Open a long-lived ssh session through ssh-proxy and wait until remote stdout prints TUNNEL_READY.

    The remote command runs `echo TUNNEL_READY; exec cat` while Python holds stdin open, so when the
    manager cuts the tunnel both ssh and the remote cat exit immediately with no orphan sleep process.
    """
    proc = subprocess.Popen(
        [
            "ssh",
            "-T",
            "-F", str(ssh_config),
            "-p", str(ssh_port),
            "beta.persona",
            "echo TUNNEL_READY; exec cat",
        ],
        cwd=work,
        env=alpha_node.env(),
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        start_new_session=True,
    )
    bg_procs.append(("live-ssh", proc, None))
    end = time.monotonic() + deadline.remaining(25)
    while time.monotonic() < end:
        if proc.poll() is not None:
            err = proc.stderr.read() if proc.stderr else ""
            out = proc.stdout.read() if proc.stdout else ""
            raise Failed(f"live ssh tunnel exited early ({proc.returncode}): {(err or out).strip()[:400]}")
        ready, _, _ = select.select([proc.stdout], [], [], 0.2)
        if ready:
            line = proc.stdout.readline()
            if line.strip() == "TUNNEL_READY":
                return proc
            if line == "":
                err = proc.stderr.read() if proc.stderr else ""
                raise Failed(f"live ssh tunnel closed stdout before ready: {err.strip()[:400]}")
    raise TimedOut("live ssh tunnel TUNNEL_READY")


def close_live_proc_pipes(proc):
    for stream in (proc.stdin, proc.stdout, proc.stderr):
        if stream is not None:
            try:
                stream.close()
            except OSError:
                pass


def assert_refusal_stderr(res, expected_code, what):
    combined = (res.stderr or "") + (res.stdout or "")
    check(res.returncode == 1, f"{what}: expected exit 1, got {res.returncode} ({combined.strip()[:300]})")
    check(f"({expected_code})" in res.stderr,
          f"{what}: expected ({expected_code}) in stderr, got: {res.stderr.strip()[:300]!r}")
    return res.stderr.strip().splitlines()[-1]


def run_phase_b_checks(rep, hub, pg, nodes, services, bindir, work, tmp_dir, reserved, deadline, bg_procs):
    alpha = nodes["alpha"]
    beta = nodes["beta"]
    gamma = nodes["gamma"]
    ssh_port = services.ssh_port
    http_port = services.http_port
    unexposed_port = services.unexposed_port

    # 1. beta exposes sshd and HTTP ports, the work computer gamma its sshd port (every node of this run shares one
    # loopback, so gamma's 127.0.0.1:<ssh> is the same sshd); alpha's `net ls` lists both, gamma included: a work
    # computer is no different for tunnels.
    r = beta.run_net(["expose", str(ssh_port), str(http_port)], deadline)
    check(r.returncode == 0, f"beta net expose failed (exit {r.returncode}): {(r.stderr or r.stdout).strip()[:400]}")
    exposed_lines = [ln.strip() for ln in r.stdout.splitlines() if ln.strip()]
    want_sorted = [str(p) for p in sorted((ssh_port, http_port))]
    check(exposed_lines == want_sorted, f"beta net expose stdout={exposed_lines!r}, want {want_sorted!r}")
    r = gamma.run_net(["expose", str(ssh_port)], deadline)
    check(r.returncode == 0, f"gamma net expose failed (exit {r.returncode}): {(r.stderr or r.stdout).strip()[:400]}")
    alpha.wait_net_ls_ports("beta", (ssh_port, http_port), deadline)
    alpha.wait_net_ls_ports("gamma", (ssh_port,), deadline)
    rep.record("expose and net ls", True,
               f"beta exposed {','.join(want_sorted)}; work computer gamma listed by alpha with {ssh_port}")

    # 2. ssh-proxy: ssh login + command, and scp file transfer.
    ssh_cfg = write_alpha_ssh_config(work, bindir, services)
    r = run(
        ["ssh", "-F", str(ssh_cfg), "-p", str(ssh_port), "beta.persona", "echo ssh-proxy-ok"],
        deadline.remaining(30),
        cwd=work,
        env=alpha.env(),
        stdin=subprocess.DEVNULL,
    )
    check(r.returncode == 0 and r.stdout.strip() == "ssh-proxy-ok",
          f"ssh-proxy login failed (exit {r.returncode}): stdout={r.stdout!r} stderr={r.stderr.strip()[:400]!r}")
    rep.record("ssh-proxy ssh", True, f"beta.persona:{ssh_port} -> ssh-proxy-ok")

    scp_src = work / "scp-src.bin"
    scp_dst = work / "scp-dst.bin"
    scp_payload = (f"persona-scp-{secrets.token_hex(16)}\n" * 64).encode("utf-8")
    scp_src.write_bytes(scp_payload)
    r = run(
        ["scp", "-F", str(ssh_cfg), "-P", str(ssh_port), str(scp_src), f"beta.persona:{scp_dst}"],
        deadline.remaining(30),
        cwd=work,
        env=alpha.env(),
        stdin=subprocess.DEVNULL,
    )
    check(r.returncode == 0 and scp_dst.is_file() and scp_dst.read_bytes() == scp_payload,
          f"ssh-proxy scp failed (exit {r.returncode}): {(r.stderr or r.stdout).strip()[:400]}")
    rep.record("ssh-proxy scp", True, f"copied {len(scp_payload)} bytes to beta.persona:{ssh_port}")

    # 3. forward: `persona-node net forward beta:<http> --listen 127.0.0.1:<free>` + HTTP GET.
    fwd_port = pick_free_port(reserved)
    fwd_log = work / "forward.log"
    fwd_proc, fwd_log_f = alpha.start_net_bg(["forward", f"beta:{http_port}", "--listen", f"127.0.0.1:{fwd_port}"], fwd_log)
    bg_procs.append(("net-forward", fwd_proc, fwd_log_f))
    try:
        wait_for(
            "net forward listening",
            deadline.remaining(15),
            lambda: (check(fwd_proc.poll() is None, f"net forward exited ({fwd_proc.returncode}): {fwd_log.read_text()[-400:]}"),
                     "listening on " in fwd_log.read_text())[1],
            interval=0.1,
        )
        with urllib.request.urlopen(f"http://127.0.0.1:{fwd_port}/{services.http_filename}", timeout=15) as resp:
            got = resp.read().decode("utf-8")
            check(resp.status == 200 and got == services.http_body,
                  f"forward HTTP GET mismatch: status={resp.status} body={got!r}")
        rep.record("forward", True, f"127.0.0.1:{fwd_port} -> beta:{http_port}/{services.http_filename} ({len(got)} bytes)")
    finally:
        stop_proc_group(fwd_proc, "net-forward", timeout=10)
        fwd_log_f.close()

    # 4. socks: `persona-node net socks --listen 127.0.0.1:<free>` + curl --socks5-hostname.
    socks_port = pick_free_port(reserved)
    socks_log = work / "socks.log"
    socks_proc, socks_log_f = alpha.start_net_bg(["socks", "--listen", f"127.0.0.1:{socks_port}"], socks_log)
    bg_procs.append(("net-socks", socks_proc, socks_log_f))
    try:
        wait_for(
            "net socks listening",
            deadline.remaining(15),
            lambda: (check(socks_proc.poll() is None, f"net socks exited ({socks_proc.returncode}): {socks_log.read_text()[-400:]}"),
                     "listening on " in socks_log.read_text())[1],
            interval=0.1,
        )
        r = run(
            [
                "curl", "-fsS", "--max-time", "20",
                "--socks5-hostname", f"127.0.0.1:{socks_port}",
                f"http://beta.persona:{http_port}/{services.http_filename}",
            ],
            deadline.remaining(30),
            cwd=work,
            env=alpha.env(),
        )
        check(r.returncode == 0 and r.stdout == services.http_body,
              f"socks curl failed (exit {r.returncode}): stdout={r.stdout!r} stderr={r.stderr.strip()[:400]!r}")
        rep.record("socks", True, f"curl --socks5-hostname beta.persona:{http_port}/{services.http_filename} ({len(r.stdout)} bytes)")

        # 5a. Refusal: unexposed port (via ssh-proxy stderr and via socks reply 0x02).
        r = alpha.run_net(["ssh-proxy", "beta", str(unexposed_port)], deadline)
        msg_unexp = assert_refusal_stderr(r, "net_not_exposed", "unexposed port (ssh-proxy)")
        rep_unexp = socks5_connect_reply(socks_port, SOCKS5_ATYP_DOMAIN, socks5_domain_bytes("beta.persona"), unexposed_port)
        check(rep_unexp == SOCKS5_REP_NOT_ALLOWED,
              f"socks unexposed port reply=0x{rep_unexp:02x}, want 0x{SOCKS5_REP_NOT_ALLOWED:02x}")
        rep.record("refusal net_not_exposed", True, f"stderr={msg_unexp!r}; socks reply=0x{rep_unexp:02x}")

        # 5b. Local SOCKS5 refusals: 127.0.0.1, IPv4, IPv6, non-.persona domain (never reaches manager).
        audit_before = len(hub.net_audit(limit=500))
        rep_lo_v4 = socks5_connect_reply(socks_port, SOCKS5_ATYP_IPV4, socket.inet_aton("127.0.0.1"), http_port)
        check(rep_lo_v4 == SOCKS5_REP_ADDR_NOT_SUPP, f"socks 127.0.0.1 IPv4 reply=0x{rep_lo_v4:02x}, want 0x08")
        rep_ip_v4 = socks5_connect_reply(socks_port, SOCKS5_ATYP_IPV4, socket.inet_aton("192.0.2.1"), 80)
        check(rep_ip_v4 == SOCKS5_REP_ADDR_NOT_SUPP, f"socks 192.0.2.1 IPv4 reply=0x{rep_ip_v4:02x}, want 0x08")
        rep_ip_v6 = socks5_connect_reply(socks_port, SOCKS5_ATYP_IPV6, socket.inet_pton(socket.AF_INET6, "::1"), 80)
        check(rep_ip_v6 == SOCKS5_REP_ADDR_NOT_SUPP, f"socks ::1 IPv6 reply=0x{rep_ip_v6:02x}, want 0x08")
        rep_lo_dom = socks5_connect_reply(socks_port, SOCKS5_ATYP_DOMAIN, socks5_domain_bytes("127.0.0.1"), http_port)
        check(rep_lo_dom == SOCKS5_REP_NOT_ALLOWED, f"socks '127.0.0.1' domain reply=0x{rep_lo_dom:02x}, want 0x02")
        rep_ext = socks5_connect_reply(socks_port, SOCKS5_ATYP_DOMAIN, socks5_domain_bytes("example.com"), 80)
        check(rep_ext == SOCKS5_REP_NOT_ALLOWED, f"socks example.com reply=0x{rep_ext:02x}, want 0x02")
        audit_after = len(hub.net_audit(limit=500))
        check(audit_after == audit_before,
              f"local SOCKS refusals should not reach manager: audit count {audit_before} -> {audit_after}")
        rep.record("refusal socks local", True,
                   "127.0.0.1=0x08/0x02, 192.0.2.1=0x08, ::1=0x08, example.com=0x02, 0 manager audit rows")
    finally:
        stop_proc_group(socks_proc, "net-socks", timeout=10)
        socks_log_f.close()

    # 5c. A work computer connects both ways (trust is no tunnel gate): gamma -> beta and alpha -> gamma ssh logins,
    # and gamma's own `net ls` lists its peers.
    ssh_echo(gamma, ssh_cfg, "beta.persona", ssh_port, "work-to-personal-ok", work, deadline)
    ssh_echo(alpha, ssh_cfg, "gamma.persona", ssh_port, "personal-to-work-ok", work, deadline)
    gamma.wait_net_ls_ports("beta", (ssh_port, http_port), deadline)
    rep.record("work computer connects both ways", True,
               "gamma->beta ssh (work-to-personal-ok), alpha->gamma ssh (personal-to-work-ok), gamma net ls lists beta")

    # 5d. Refusal: pending computer both directions (delta -> beta and alpha -> delta).
    dev_tok = hub.create_device_token(name="net-e2e-phone", kind="phone")
    delta_pair = hub.pair_link_pending("delta", dev_tok)
    delta = IsolatedNode("delta", bindir, work, tmp_dir)
    nodes["delta"] = delta
    delta.pair(delta_pair, deadline)
    delta_known = hub.disable_herdr_autostart("delta", deadline)
    delta.start(deadline)
    hub.wait_machine_online("delta", deadline, want_online=True, want_trust="pending", timeout=60)
    r_d2b = delta.run_net(["ssh-proxy", "beta", str(http_port)], deadline)
    assert_refusal_stderr(r_d2b, "net_pending", "pending initiator delta -> beta")
    r_a2d = alpha.run_net(["ssh-proxy", "delta", str(http_port)], deadline)
    assert_refusal_stderr(r_a2d, "net_pending", "pending target alpha -> delta")
    rep.record("refusal net_pending both directions", True,
               f"delta->beta (net_pending), alpha->delta (net_pending); delta known after {delta_known} read(s), "
               "herdr autostart off")

    # 5e. Refusal: offline target (stop beta's node by PID -> net_offline, then start again).
    beta.stop_node()
    hub.wait_machine_online("beta", deadline, want_online=False, timeout=30)
    r_off = alpha.run_net(["ssh-proxy", "beta", str(http_port)], deadline)
    assert_refusal_stderr(r_off, "net_offline", "offline target alpha -> beta")
    beta.start_node(deadline)
    hub.wait_machine_online("beta", deadline, want_online=True, timeout=60)
    alpha.wait_net_ls_ports("beta", (ssh_port, http_port), deadline, absent_ids=("delta",))
    rep.record("refusal net_offline", True, "alpha->beta refused (net_offline) while stopped, recovered online")

    # 6a. beta becomes trust=work at run time while a tunnel to it is live. The tunnel layer does not look at trust, so
    # nothing ends as net_work. Whether a changed entry makes the manager connect to beta again is the device manager's
    # business: if it does, the live tunnel ends with its connection (net_offline); either way beta, now a work
    # computer, is reachable at once afterwards.
    live_work = start_live_ssh_tunnel(alpha, ssh_cfg, ssh_port, work, deadline, bg_procs)
    try:
        open_work = hub.wait_net_audit(
            "open audit row for the live tunnel to beta",
            lambda rows: next((r for r in rows if r.get("from_machine") == "alpha" and r.get("to_machine") == "beta"
                               and r.get("port") == ssh_port and r.get("state") == "open"), None),
            deadline,
            machine="beta",
            timeout=15,
        )
        tun_work_id = open_work["id"]
        hub.set_machine_trust("beta", "work", deadline)
        hub.wait_reported_trust(pg, "beta", "work", deadline, timeout=30)
        hub.wait_machine_online("beta", deadline, want_online=True, timeout=60)
        alpha.wait_net_ls_ports("beta", (ssh_port, http_port), deadline, absent_ids=("delta",))
        ssh_echo(alpha, ssh_cfg, "beta.persona", ssh_port, "work-beta-ok", work, deadline)
        live_after = "still open" if live_work.poll() is None else f"ended (ssh exit {live_work.returncode})"
    finally:
        close_live_proc_pipes(live_work)
        stop_proc_group(live_work, "live-ssh-work", timeout=5)
    work_row = hub.wait_net_audit(
        f"audit row {tun_work_id} ended",
        lambda rows: next((r for r in rows if r.get("id") == tun_work_id and r.get("state") != "open"), None),
        deadline,
        machine="beta",
        timeout=10,
    )
    work_code = (work_row.get("failure") or {}).get("code") or ""
    check(work_code != "net_work", f"the live tunnel to beta ended as net_work: {work_row}")
    check(work_row.get("state") in ("done", "failed") or (work_row.get("state") == "cut" and work_code == "net_offline"),
          f"unexpected end of the live tunnel to beta after it became trust=work: {work_row}")
    rep.record("beta -> trust=work at run time", True,
               f"live tunnel {live_after} through the change, its row {work_row.get('state')}"
               f"{'/' + work_code if work_code else ''} (never net_work); new ssh to work beta ok")

    # Restore beta to personal and wait for it to be connected and re-report its exposed ports.
    hub.set_machine_trust("beta", "", deadline)
    hub.wait_reported_trust(pg, "beta", "", deadline, timeout=30)
    hub.wait_machine_online("beta", deadline, want_online=True, timeout=60)
    alpha.wait_net_ls_ports("beta", (ssh_port, http_port), deadline, absent_ids=("delta",))

    # 6b. Live cut: revoke beta's link credential through the hub's API, measure cut time.
    beta_tok_id = hub.find_active_link_token_id("beta")
    live_rev = start_live_ssh_tunnel(alpha, ssh_cfg, ssh_port, work, deadline, bg_procs)
    try:
        open_rev = hub.wait_net_audit(
            "open audit row for beta credential revoke live tunnel",
            lambda rows: next((r for r in rows if r.get("id") != tun_work_id and r.get("from_machine") == "alpha"
                               and r.get("to_machine") == "beta" and r.get("port") == ssh_port
                               and r.get("state") == "open"), None),
            deadline,
            machine="beta",
            timeout=15,
        )
        tun_rev_id = open_rev["id"]
        t0 = time.monotonic()
        hub.revoke_token(beta_tok_id)
        try:
            rc = live_rev.wait(timeout=deadline.remaining(15))
        except subprocess.TimeoutExpired:
            raise TimedOut("live ssh tunnel did not close when beta link credential was revoked")
        cut_rev_s = time.monotonic() - t0
    finally:
        close_live_proc_pipes(live_rev)
        stop_proc_group(live_rev, "live-ssh-revoke", timeout=5)
    check(rc != 0, f"expected non-zero ssh exit when cut by credential revocation, got {rc}")
    check(cut_rev_s < 10.0, f"credential revoke live cut took {cut_rev_s:.2f}s (want < 10s)")
    cut_rev_row = hub.wait_net_audit(
        f"audit row {tun_rev_id} cut/net_credential_revoked",
        lambda rows: next((r for r in rows if r.get("id") == tun_rev_id and r.get("state") != "open"), None),
        deadline,
        machine="beta",
        timeout=10,
    )
    check(
        cut_rev_row.get("state") == "cut"
        and (cut_rev_row.get("failure") or {}).get("code") == "net_credential_revoked"
        and bool(cut_rev_row.get("ended_at")),
        f"unexpected audit row for credential revoke cut: {cut_rev_row}",
    )
    rep.record("cut live tunnel on beta credential revoke", True,
               f"ended in {cut_rev_s:.2f}s, state=cut, code=net_credential_revoked, bytes={cut_rev_row.get('bytes_out')}/{cut_rev_row.get('bytes_in')}")

    # 7. Audit verification: GET /api/v1/net/audit and `persona-node net audit` on alpha.
    rows = hub.wait_net_audit(
        "all audit rows closed",
        lambda rs: rs if rs and not any(r.get("state") == "open" for r in rs) else None,
        deadline,
        limit=500,
        timeout=10,
    )

    def has_row(**want):
        code = want.pop("code", None)
        need_bytes = want.pop("need_bytes", False)
        matched = []
        for r in rows:
            if any(r.get(k) != v for k, v in want.items()):
                continue
            if code is not None and (r.get("failure") or {}).get("code") != code:
                continue
            if not r.get("started_at") or not r.get("ended_at"):
                continue
            if need_bytes and not (r.get("bytes_out", 0) > 0 and r.get("bytes_in", 0) > 0):
                continue
            matched.append(r)
        return matched

    ssh_done = has_row(from_machine="alpha", to_machine="beta", port=ssh_port, via="ssh-proxy", state="done", need_bytes=True)
    check(len(ssh_done) >= 2, f"expected >=2 done ssh-proxy rows with bytes & times, got {len(ssh_done)}: {ssh_done}")
    fwd_done = has_row(from_machine="alpha", to_machine="beta", port=http_port, via="forward", state="done", need_bytes=True)
    check(len(fwd_done) >= 1, f"expected >=1 done forward row with bytes & times, got {fwd_done}")
    socks_done = has_row(from_machine="alpha", to_machine="beta", port=http_port, via="socks", state="done", need_bytes=True)
    check(len(socks_done) >= 1, f"expected >=1 done socks row with bytes & times, got {socks_done}")

    expected_refusals = [
        ("net_not_exposed ssh-proxy", dict(from_machine="alpha", to_machine="beta", port=unexposed_port, via="ssh-proxy", state="refused", code="net_not_exposed")),
        ("net_not_exposed socks", dict(from_machine="alpha", to_machine="beta", port=unexposed_port, via="socks", state="refused", code="net_not_exposed")),
        ("net_pending delta->beta", dict(from_machine="delta", to_machine="beta", port=http_port, state="refused", code="net_pending")),
        ("net_pending alpha->delta", dict(from_machine="alpha", to_machine="delta", port=http_port, state="refused", code="net_pending")),
        ("net_offline alpha->beta", dict(from_machine="alpha", to_machine="beta", port=http_port, state="refused", code="net_offline")),
    ]
    for label, crit in expected_refusals:
        check(bool(has_row(**crit)), f"missing audit refusal row for {label}; rows={json.dumps(rows)[:1000]}")

    for label, crit in [("work gamma->beta", dict(from_machine="gamma", to_machine="beta", port=ssh_port, state="done")),
                        ("work alpha->gamma", dict(from_machine="alpha", to_machine="gamma", port=ssh_port, state="done"))]:
        check(bool(has_row(need_bytes=True, **crit)), f"missing done audit row with bytes for {label}")
    check(not any((r.get("failure") or {}).get("code") == "net_work" for r in rows),
          "an audit row has net_work, which is no longer produced")
    check(bool(has_row(id=tun_rev_id, state="cut", code="net_credential_revoked", need_bytes=True)),
          f"missing cut/net_credential_revoked audit row {tun_rev_id} with bytes & times")
    refused_count = sum(1 for r in rows if r.get("state") == "refused")
    cut_count = sum(1 for r in rows if r.get("state") == "cut")
    rep.record(
        "audit GET /api/v1/net/audit",
        True,
        f"{len(rows)} rows total: done(ssh={len(ssh_done)},fwd={len(fwd_done)},socks={len(socks_done)}), {refused_count} refused, {cut_count} cut",
    )

    # `persona-node net audit` on alpha shows only alpha's own rows.
    r_aud = alpha.run_net(["audit", "--limit", "100"], deadline)
    check(r_aud.returncode == 0, f"alpha net audit failed (exit {r_aud.returncode}): {(r_aud.stderr or r_aud.stdout).strip()[:400]}")
    aud_rows = parse_table(r_aud.stdout)
    check(len(aud_rows) >= 10, f"expected >=10 rows in alpha net audit, got {len(aud_rows)}:\n{r_aud.stdout}")
    for row in aud_rows:
        check(row.get("FROM") == "alpha" or row.get("TO") == "alpha",
              f"alpha net audit leaked non-alpha row: {row}")
    for needle in ("ssh-proxy", "forward", "socks", "net_not_exposed", "net_pending", "net_offline", "net_credential_revoked"):
        check(needle in r_aud.stdout, f"alpha net audit missing {needle!r}:\n{r_aud.stdout}")
    rep.record("audit persona-node net audit on alpha", True, f"{len(aud_rows)} own rows, no gamma->beta or delta->beta leakage")


def tail_logs(work):
    for name in ("hub.log", "beta-sshd.log", "forward.log", "socks.log",
                 "node-alpha.log", "link-alpha.log",
                 "node-beta.log", "link-beta.log",
                 "node-gamma.log", "link-gamma.log",
                 "node-delta.log", "link-delta.log"):
        p = work / name
        if p.is_file():
            text = p.read_text(errors="replace").strip()
            if text:
                sys.stderr.write(f"=== {name} (tail) ===\n{text[-1500:]}\n")


def main():
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--checkout", type=Path, default=ROOT, help="repository checkout to build (default: this checkout)")
    ap.add_argument("--work", type=Path, default=None,
                    help="work directory (created if missing, removed on exit unless --keep; default: mkdtemp under TMPDIR)")
    ap.add_argument("--bindir", type=Path, default=None,
                    help="use pre-built binaries from this directory instead of running go build")
    ap.add_argument("--harness-only", action="store_true",
                    help="run only the harness bring-up and teardown (skip tunnel checks)")
    ap.add_argument("--keep", action="store_true", help="keep the work directory (logs, isolated homes) after teardown")
    ap.add_argument("--timeout", type=int, default=900, help="overall timeout in seconds (default: 900)")
    args = ap.parse_args()

    def handle_alarm(*_):
        raise TimedOut(f"whole check ({args.timeout}s)")

    def handle_interrupt(signum, _):
        raise Interrupted(f"signal {signum}")

    signal.signal(signal.SIGALRM, handle_alarm)
    signal.signal(signal.SIGINT, handle_interrupt)
    signal.signal(signal.SIGTERM, handle_interrupt)
    signal.alarm(args.timeout)

    deadline = Deadline(args.timeout)
    started = time.monotonic()
    checkout = args.checkout.resolve()

    if args.work is not None:
        work = args.work.expanduser().resolve()
        work.mkdir(parents=True, exist_ok=True)
    else:
        work = Path(tempfile.mkdtemp(prefix="persona-net-e2e."))
    tmp_dir = work / "tmp"
    tmp_dir.mkdir(parents=True, exist_ok=True)

    bindir = args.bindir.expanduser().resolve() if args.bindir else work / "bin"
    run_id = secrets.token_hex(4)
    pg = DisposablePostgres(f"persona-net-e2e-{run_id}")
    hub = None
    nodes = {}
    services = None
    bg_procs = []
    rep = Reporter()
    verdict = "FAIL"
    detail = ""

    try:
        reserved = set()
        if args.bindir is None:
            t0 = time.monotonic()
            build_programs(checkout, bindir, tmp_dir, deadline)
            rep.record("build programs", True, f"{', '.join(PROGRAMS)} in {time.monotonic() - t0:.1f}s")
        else:
            for p in PROGRAMS:
                check((bindir / p).is_file(), f"missing binary {bindir / p}")
            rep.record("prebuilt programs", True, str(bindir))

        t0 = time.monotonic()
        db_url = pg.start(deadline)
        rep.record("disposable postgres", True, f"{pg.name} ready in {time.monotonic() - t0:.1f}s")

        http_port = pick_free_port(reserved)
        tls_port = pick_free_port(reserved)
        hub = DisposableHub(bindir, work, tmp_dir, http_port, tls_port, db_url)
        t0 = time.monotonic()
        hub.start(deadline)
        rep.record("disposable hub and manager", True,
                   f"http=127.0.0.1:{http_port} tls=127.0.0.1:{tls_port} in {time.monotonic() - t0:.1f}s")

        # Pair and start alpha, beta, gamma in separate isolated homes without systemd.
        known_after = {}
        for mid in ("alpha", "beta", "gamma"):
            node = IsolatedNode(mid, bindir, work, tmp_dir)
            nodes[mid] = node
            pair_url = hub.pair_link(mid, add=True, deadline=deadline)
            node.pair(pair_url, deadline)
            hub.confirm_machine(mid)
            known_after[mid] = hub.disable_herdr_autostart(mid, deadline)
            node.start(deadline)

        for mid in ("alpha", "beta", "gamma"):
            m = hub.wait_machine_online(mid, deadline, want_online=True, want_trust="")
            rep.record(f"node {mid} paired, confirmed and online", True,
                       f"transport={m.get('transport') or m.get('kind')}, manager knew it after "
                       f"{known_after[mid]} read(s), herdr autostart off")

        # Set gamma to trust=work at run time via manager.json + live devices.config handover.
        t0 = time.monotonic()
        hub.set_machine_trust("gamma", "work", deadline)
        hub.wait_reported_trust(pg, "gamma", "work", deadline, timeout=30)
        m_gamma = hub.wait_machine_online("gamma", deadline, want_online=True, timeout=30)
        rep.record("gamma trust=work applied at run time", True,
                   f"reconnected online in {time.monotonic() - t0:.1f}s (transport={m_gamma.get('transport') or m_gamma.get('kind')})")

        # Start target services on beta's loopback.
        ssh_port = pick_free_port(reserved)
        beta_http_port = pick_free_port(reserved)
        unexposed_port = pick_free_port(reserved)
        services = TargetServices(work, tmp_dir, ssh_port, beta_http_port, unexposed_port)
        services.start(deadline)
        services.verify_local(deadline)
        rep.record("beta loopback target services", True,
                   f"sshd=127.0.0.1:{ssh_port} http=127.0.0.1:{beta_http_port} unexposed=127.0.0.1:{unexposed_port}")

        if not args.harness_only:
            run_phase_b_checks(rep, hub, pg, nodes, services, bindir, work, tmp_dir, reserved, deadline, bg_procs)

        verdict = "PASS" if rep.failed == 0 else "FAIL"
    except TimedOut as e:
        verdict = "TIMEOUT"
        detail = str(e)
        print(f"FAIL timeout: {e}", file=sys.stderr, flush=True)
        tail_logs(work)
    except Interrupted as e:
        verdict = "FAIL"
        detail = str(e)
        print(f"FAIL interrupted: {e}", file=sys.stderr, flush=True)
    except Failed as e:
        verdict = "FAIL"
        detail = str(e)
        print(f"FAIL {e}", file=sys.stderr, flush=True)
        tail_logs(work)
    except Exception as e:
        verdict = "FAIL"
        detail = f"{type(e).__name__}: {e}"
        print(f"FAIL unexpected error: {detail}", file=sys.stderr, flush=True)
        tail_logs(work)
    finally:
        signal.alarm(0)
        for name, proc, log_f in reversed(bg_procs):
            try:
                close_live_proc_pipes(proc)
                stop_proc_group(proc, name, timeout=10)
            except Exception as e:
                print(f"cleanup warning ({name}): {e}", file=sys.stderr)
            if log_f is not None:
                try:
                    log_f.close()
                except OSError:
                    pass
        if services is not None:
            try:
                services.stop()
            except Exception as e:
                print(f"cleanup warning (services): {e}", file=sys.stderr)
        for mid in reversed(list(nodes.keys())):
            try:
                nodes[mid].stop()
            except Exception as e:
                print(f"cleanup warning (node {mid}): {e}", file=sys.stderr)
        if hub is not None:
            try:
                hub_code = hub.stop()
                if verdict == "PASS" and hub_code not in (None, 0):
                    verdict = "FAIL"
                    detail = f"hub exited {hub_code} on SIGTERM"
                    print(f"FAIL hub clean shutdown (exit {hub_code})", flush=True)
            except Exception as e:
                print(f"cleanup warning (hub): {e}", file=sys.stderr)
                if verdict == "PASS":
                    verdict = "FAIL"
                    detail = f"hub shutdown: {e}"
        pg.stop()
        if args.keep:
            print(f"kept work directory: {work}", flush=True)
        else:
            shutil.rmtree(work, ignore_errors=True)

    elapsed = time.monotonic() - started
    passed = sum(1 for r in rep.rows if r["ok"])
    extra = f": {detail}" if detail else ""
    print(f"{verdict} net-e2e: {passed}/{len(rep.rows)} checks passed ({elapsed:.1f}s){extra}", flush=True)
    return 0 if verdict == "PASS" else 1


if __name__ == "__main__":
    sys.exit(main())
