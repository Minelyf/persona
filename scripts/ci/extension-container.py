#!/usr/bin/env python3
"""Real extension isolation checks for the hub's Docker deployment (docs/operations/docker.md "Extension sandboxes").

stage           (default) the sandbox and manager tests in the hub runtime stage, without a hub or real state.
build-program   build the sandboxed test program for the image's architecture (scripts/ci/hub-image.sh).
release         a real extension in the full release image through Compose, the entrypoint and PUID/PGID, run by
                scripts/ci/image-smoke.sh: sandbox.active=true, isolation with a reachable direct-network control,
                the protected-proc reproduction, a fail-closed start and the configuration rollback.
apparmor-load   load the narrow hub profile matching the host's AppArmor parser (and, with --protected-proc, the
                CI-only variant that refuses every mount onto /proc); needs sudo.
apparmor-unload remove what apparmor-load loaded.
"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import time

ROOT = Path(__file__).resolve().parents[2]
DOCKER = ROOT / "deploy/docker"
# Both files define the profile `persona-hub`, which compose.apparmor.yaml selects.
PROFILES = {4: DOCKER / "persona-hub.apparmor", 3: DOCKER / "persona-hub-3x.apparmor"}
# The parser images that prove each profile parses on its own userspace generation.
PARSER_IMAGES = {4: "ubuntu:24.04", 3: "debian:bookworm"}
PROFILE_NAME = "persona-hub"
PROTECTED_PROC_PROFILE = "persona-hub-protected-proc-ci"
EXTENSION_ID = "boxed"
# The sandboxed test program dials this address directly (testdata/sandboxprogram). The release check makes it
# reachable from the outer container, so a refused dial shows the sandbox's own network namespace at work.
FIXTURE_IP, FIXTURE_PORT = "192.0.2.1", 80
FIXTURE_SUBNET, FIXTURE_GATEWAY = "192.0.2.0/24", "192.0.2.254"
# Docker's default protected paths that a fresh procfs would reveal (moby oci defaults).
REQUIRED_MASKED = ("/proc/kcore", "/proc/keys", "/proc/timer_list")
REQUIRED_READONLY = ("/proc/sys", "/proc/sysrq-trigger")
# The extension's data directory under the hub's state root. Compose mounts ./data at the state root of every image
# generation, so only the part below it is fixed.
DATA_SUFFIX = "/extensions/data/" + EXTENSION_ID


def run(args, timeout, **kwargs):
    print("+", " ".join(map(str, args)), flush=True)
    result = subprocess.run(args, timeout=timeout, **kwargs)
    if kwargs.get("capture_output"):
        print(result.stdout, end="", flush=True)
        print(result.stderr, end="", flush=True)
    result.check_returncode()
    return result


def quiet(args, timeout=60, **kwargs):
    """Runs a command whose output is data, not log: it is returned, not printed."""
    return subprocess.run(args, timeout=timeout, capture_output=True, text=True, **kwargs)


# ---------------------------------------------------------------------------------------------------------------------
# AppArmor profiles


def parser_major(version_text):
    """The major version in `apparmor_parser --version` output."""
    match = re.search(r"version (\d+)\.", version_text)
    if not match:
        raise ValueError("unrecognized apparmor_parser version: " + version_text.strip()[:80])
    return int(match.group(1))


def profile_for(major):
    """The narrow hub profile for an AppArmor userspace generation; 2.x has neither abi rule nor support."""
    if major >= 4:
        return PROFILES[4]
    if major == 3:
        return PROFILES[3]
    raise ValueError("AppArmor %d.x userspace is unsupported: install 3.x or newer, or keep required extensions stopped" % major)


def protected_proc_profile(text):
    """A CI-only copy of the hub profile that refuses every mount onto a /proc directory: the fresh procfs and the
    sandbox's read-only bind of the outer one. It stands in for a host whose protected /proc refuses the sandbox."""
    renamed = text.replace("profile %s " % PROFILE_NAME, "profile %s " % PROTECTED_PROC_PROFILE, 1)
    renamed = renamed.replace("peer=%s," % PROFILE_NAME, "peer=%s," % PROTECTED_PROC_PROFILE)
    if renamed == text or not renamed.rstrip().endswith("}"):
        raise ValueError("unexpected hub profile layout")
    deny = ("\n  # CI only (scripts/ci/extension-container.py): refuse /proc mounts to prove a fail-closed start.\n"
            "  deny mount -> /proc/,\n  deny mount -> /**/proc/,\n")
    body = renamed.rstrip()
    return body[:-1].rstrip() + "\n" + deny + "}\n"


def host_parser_major():
    return parser_major(quiet(["apparmor_parser", "--version"], 15).stdout)


def apparmor_load(protected_proc):
    """Loads the matching profile (and the protected-proc variant) with sudo and reports them for later steps."""
    if shutil.which("apparmor_parser") is None:
        run(["sudo", "apt-get", "update", "-qq"], 300)
        run(["sudo", "apt-get", "install", "-y", "--no-install-recommends", "apparmor"], 300)
    major = host_parser_major()
    profile = profile_for(major)
    print("AppArmor %d.x userspace: loading %s as %s" % (major, profile.relative_to(ROOT), PROFILE_NAME), flush=True)
    run(["sudo", "apparmor_parser", "-r", str(profile)], 60)
    loaded = [PROFILE_NAME]
    if protected_proc:
        run(["sudo", "apparmor_parser", "-r"], 60, input=protected_proc_profile(profile.read_text()), text=True)
        loaded.append(PROTECTED_PROC_PROFILE)
    if os.environ.get("GITHUB_ENV"):
        with open(os.environ["GITHUB_ENV"], "a", encoding="utf-8") as env:
            env.write("PERSONA_CI_APPARMOR_PROFILES=%s\n" % ",".join(loaded))
    print("PERSONA_CI_APPARMOR_PROFILES=%s" % ",".join(loaded), flush=True)


def apparmor_unload():
    for name in (PROTECTED_PROC_PROFILE, PROFILE_NAME):
        subprocess.run(["sudo", "apparmor_parser", "-R"], input="profile %s {}\n" % name, text=True,
                       timeout=60, check=False)


def check_profiles(directory):
    """Each profile parses on its own userspace generation, without loading it."""
    for major, profile in PROFILES.items():
        target = directory / profile.name
        target.write_text(profile.read_text())
        root = os.environ.get("PERSONA_CI_APPARMOR%d_ROOT" % major)
        if root:
            # An unpacked apparmor package of that generation (for hosts that cannot pull the parser image).
            parser = Path(root) / "sbin/apparmor_parser"
            version = quiet([str(parser), "--version"], 15).stdout
            if parser_major(version) != major:
                raise RuntimeError("PERSONA_CI_APPARMOR%d_ROOT holds %s" % (major, version.splitlines()[0]))
            run([str(parser), "--config-file=/dev/null", "-Q", "-K", "--base", root + "/etc/apparmor.d",
                 "-I", root + "/etc/apparmor.d", str(target)], 30)
            print("AppArmor %d.x: %s parses (%s)" % (major, profile.name, version.splitlines()[0]), flush=True)
            continue
        if shutil.which("apparmor_parser") and host_parser_major() == major:
            # -Q -K only parses: an ordinary user can run it, and nothing is loaded.
            run(["apparmor_parser", "-Q", "-K", str(target)], 30)
            print("AppArmor %d.x: %s parses (host parser)" % (major, profile.name), flush=True)
            continue
        result = run(["docker", "run", "--rm", "--name", directory.name + "-policy%d" % major,
                      "--mount", "type=bind,src=" + str(directory) + ",dst=/probe,readonly", PARSER_IMAGES[major],
                      "/bin/sh", "-ec", "apt-get update -qq && DEBIAN_FRONTEND=noninteractive "
                      "apt-get install -y -qq --no-install-recommends apparmor >/dev/null && "
                      "apparmor_parser --version && apparmor_parser -Q -K /probe/" + profile.name], 300,
                     capture_output=True, text=True)
        if parser_major(result.stdout) != major:
            raise RuntimeError("%s did not provide AppArmor %d.x" % (PARSER_IMAGES[major], major))
        print("AppArmor %d.x: %s parses" % (major, profile.name), flush=True)


# ---------------------------------------------------------------------------------------------------------------------
# Runtime stage


def stage():
    image = ""
    with tempfile.TemporaryDirectory(prefix="persona-container-sandbox-") as tmp:
        directory = Path(tmp)
        # Non-root container users can traverse the binary's bind mount.
        directory.chmod(0o755)
        container = directory.name
        try:
            run(["docker", "build", "--target", "sandbox-runtime", "--iidfile", str(directory / "image"), "."],
                120, cwd=ROOT)
            image = (directory / "image").read_text().strip()
            security = run(["docker", "info", "--format", "{{json .SecurityOptions}}"], 15,
                           capture_output=True, text=True)
            apparmor = ["--security-opt=apparmor=" + PROFILE_NAME] if "apparmor" in security.stdout.lower() else []
            # The workflow loads the profile matching the host (apparmor-load); this checks both parse.
            check_profiles(directory)
            print("AppArmor: named host profile required" if apparmor else "AppArmor: disabled on this test host; profile syntax checked", flush=True)
            checks = {
                "sandbox": ["TestLinuxSandboxForReal"],
                "extmgr": ["TestExtensionSandbox", "TestExtensionSandboxMissing", "TestExtensionSandboxMissingOfficialExemption"],
            }
            for package in checks:
                binary = directory / (package + ".test")
                source = "./internal/extension/sandbox" if package == "sandbox" else "./internal/extmgr"
                run(["go", "test", "-c", "-o", str(binary), source],
                    180, cwd=ROOT / "server", env={**os.environ, "CGO_ENABLED": "0"})
                binary.chmod(0o755)
            # The extmgr tests install this program; the runtime stage has no Go toolchain to build it.
            run(["go", "build", "-o", str(directory / "sandboxprogram"), "./internal/extmgr/testdata/sandboxprogram"],
                180, cwd=ROOT / "server", env={**os.environ, "CGO_ENABLED": "0", "GOWORK": "off"})
            result = run(["docker", "run", "--rm", "--name", container, "--network=none", "--cap-drop=ALL", "--user=1000:1000",
                          "--security-opt=no-new-privileges:true",
                          "--security-opt=seccomp=" + str(DOCKER / "extension-seccomp.json"),
                          *apparmor,
                          "--mount", "type=bind,src=" + str(directory) + ",dst=/probe,readonly",
                          "--env=HOME=/home/persona", "--env=PERSONA_TEST_SANDBOX_PROGRAM=/probe/sandboxprogram", image, "/bin/sh", "-ec",
                          'test "$(id -u)" != 0; '
                          'test ! -u /usr/bin/bwrap; '
                          'grep -q "^CapEff:[[:space:]]*0000000000000000$" /proc/self/status; '
                          '/probe/sandbox.test -test.run=^TestLinuxSandboxForReal$ -test.v -test.timeout=45s; '
                          '/probe/extmgr.test -test.run="^TestExtensionSandbox(Missing|MissingOfficialExemption)?$" -test.v -test.timeout=60s'],
                         120, capture_output=True, text=True)
            for tests in checks.values():
                for test in tests:
                    if "--- PASS: " + test + " (" not in result.stdout:
                        raise RuntimeError("real container isolation did not pass " + test)
            if "--- SKIP:" in result.stdout:
                raise RuntimeError("real container isolation skipped a required check")
            print("Extension container isolation: PASS (runtime stage only, not the release image; "
                  "non-root, no capabilities, real filesystem/network isolation)")
        finally:
            subprocess.run(["docker", "rm", "-f", container, container + "-policy3", container + "-policy4"],
                           timeout=30, check=False, capture_output=True)
            if image:
                subprocess.run(["docker", "image", "rm", image], timeout=30, check=False)


# ---------------------------------------------------------------------------------------------------------------------
# Release image


def proc_topology(mountinfo):
    """The /proc mounts in /proc/<pid>/mountinfo: mount point, filesystem, source and options (no other data)."""
    mounts = []
    for line in mountinfo.splitlines():
        fields = line.split()
        if " - " not in line or len(fields) < 6:
            continue
        point, options = fields[4], fields[5]
        if point != "/proc" and not point.startswith("/proc/"):
            continue
        fstype, source = line.split(" - ", 1)[1].split()[:2]
        mounts.append({"mount": point, "fstype": fstype, "source": source, "options": options})
    return mounts


def protection_problems(inspect, status):
    """What is missing from the supported configuration: Docker's protected paths, the security options and the
    process's zero capabilities and no_new_privs."""
    host = inspect.get("HostConfig") or {}
    masked, readonly = host.get("MaskedPaths") or [], host.get("ReadonlyPaths") or []
    opts = host.get("SecurityOpt") or []
    problems = ["MaskedPaths lacks " + p for p in REQUIRED_MASKED if p not in masked]
    problems += ["ReadonlyPaths lacks " + p for p in REQUIRED_READONLY if p not in readonly]
    problems += ["unsupported security option " + o for o in opts if "unconfined" in o]
    if "no-new-privileges:true" not in opts and "no-new-privileges" not in opts:
        problems.append("no-new-privileges is not set")
    if not any(o.startswith("seccomp=") for o in opts):
        problems.append("the supplied seccomp profile is not set")
    if host.get("Privileged") or host.get("CapAdd"):
        problems.append("privileged mode or added capabilities")
    if not re.search(r"^CapEff:\s*0+$", status, re.M):
        problems.append("the manager process has effective capabilities")
    if not re.search(r"^NoNewPrivs:\s*1$", status, re.M):
        problems.append("the manager process lacks no_new_privs")
    return problems


def probe_problems(probe):
    """What the sandboxed program reports that full isolation forbids (TestExtensionSandbox's expectations)."""
    problems = []
    if probe.get("dial") is not False:
        problems.append("direct dial to the reachable fixture %s:%d succeeded" % (FIXTURE_IP, FIXTURE_PORT))
    if probe.get("denied") != "403":
        problems.append("a host outside permissions.network was not refused by the proxy: %r" % probe.get("denied"))
    if probe.get("proxy") != "http://127.0.0.1:3128":
        problems.append("not pointed at the egress proxy: %r" % probe.get("proxy"))
    home = str(probe.get("home") or "")
    if not home.startswith("/home/") or not home.endswith(DATA_SUFFIX):
        problems.append("HOME is not the extension's data directory: %r" % probe.get("home"))
    if probe.get("hub") in (None, "error", "502", "401", "403", "407"):
        problems.append("the hub API through the proxy failed: %r" % probe.get("hub"))
    return problems


# A refused /proc mount as bwrap reports it ("Can't mount proc on /proc", "mounting proc: Permission denied",
# "Can't bind mount /oldroot/proc on /newroot/proc"): the word proc on its own, never inside "process".
PROC_REFUSAL = re.compile(r"(?<![\w-])proc(?![\w-])")


def names_proc(text):
    """Whether an error names the proc filesystem or a /proc path, not merely a word containing "proc"."""
    return bool(PROC_REFUSAL.search(text or ""))


def fail_closed_problems(detail):
    """A required sandbox that cannot start must refuse the extension and say why, naming /proc."""
    sandbox = detail.get("sandbox") or {}
    problems = []
    if not sandbox.get("enabled"):
        problems.append("the sandbox is not required")
    if sandbox.get("active"):
        problems.append("the sandbox reports active")
    if detail.get("status") == "running":
        problems.append("the extension runs without its sandbox")
    reason = (sandbox.get("why") or "") + " " + (sandbox.get("detail") or "")
    if not sandbox.get("why") or not names_proc(reason):
        problems.append("no specific /proc reason: %r" % reason.strip())
    return problems


def client_protocols(body):
    """The client protocol and minimum hub protocol to declare after an app_too_old refusal (its
    min_client_protocol and hub_protocol), else None."""
    try:
        answer = json.loads(body)
    except ValueError:
        return None
    if not isinstance(answer, dict) or answer.get("code") != "app_too_old" or not answer.get("min_client_protocol"):
        return None
    return str(answer["min_client_protocol"]), str(answer.get("hub_protocol") or 1)


def ids(status):
    """The real uid and gid in /proc/<pid>/status."""
    uid = re.search(r"^Uid:\s*(\d+)", status, re.M)
    gid = re.search(r"^Gid:\s*(\d+)", status, re.M)
    return (uid.group(1) if uid else ""), (gid.group(1) if gid else "")


def boxed_package(directory, program):
    """The extension the sandbox tests install (extension_sandbox_test.go boxedPackage), with the built program."""
    (directory / "bin").mkdir(parents=True)
    shutil.copyfile(program, directory / "bin/self")
    (directory / "bin/self").chmod(0o755)
    (directory / "bin/boxed").write_text('#!/bin/sh\nPERSONA_TEST_PLUGIN=boxed exec "$(dirname "$0")/self" "$@"\n')
    (directory / "bin/boxed").chmod(0o755)
    manifest = {"manifest_version": 1, "id": EXTENSION_ID, "name": "Boxed", "version": "1.0.0",
                "engines": {"plugin_protocol": 1},
                "runtime": {"command": {"linux-amd64": "bin/boxed", "linux-arm64": "bin/boxed"}, "http": True,
                            "resources": {"memory_mb": 256}},
                "activation_events": ["on_startup"], "contributes": {"api": [{"id": "x", "prefix": "boxedx"}]},
                "permissions": {"hub": ["kb.read"], "network": ["allowed.example.org"]}}
    (directory / "persona-extension.json").write_text(json.dumps(manifest))
    for path in [directory, directory / "bin"]:
        path.chmod(0o755)


def sha256(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


class Release:
    def __init__(self, fixture, image, program, protected_proc):
        self.fixture, self.image, self.program, self.protected_proc = fixture, image, program, protected_proc
        self.files = os.environ.get("COMPOSE_FILE", "compose.yaml").split(os.pathsep)
        env = {}
        for line in (fixture / ".env").read_text().splitlines():
            key, _, value = line.partition("=")
            env[key.strip()] = value.strip()
        self.puid, self.pgid = env.get("PUID", ""), env.get("PGID", "")
        self.network = os.environ.get("COMPOSE_PROJECT_NAME", "persona-ci") + "-sbx-fixture"
        self.fixture_container = self.network + "-target"

    def compose(self, files, *args, timeout=120, check=True, **kwargs):
        command = ["docker", "compose"] + [a for f in files for a in ("-f", f)] + list(args)
        if check:
            return run(command, timeout, cwd=self.fixture, **kwargs)
        return subprocess.run(command, timeout=timeout, cwd=self.fixture, **kwargs)

    def exec(self, service, *command, user=None, env=None, timeout=60):
        args = ["docker", "compose", "exec", "-T"] + (["--user", user] if user else [])
        for key in env or {}:
            args += ["-e", key]
        return subprocess.run(args + [service, *command], cwd=self.fixture, timeout=timeout, capture_output=True,
                              text=True, env={**os.environ, **(env or {})})

    def manager_id(self):
        return quiet(["docker", "compose", "ps", "-q", "manager"], cwd=self.fixture).stdout.strip()

    def manager_pid(self):
        """The built-in manager's own process (exec shells run as the image user root, not as PUID), on
        persona-manager or, with PERSONA_SPLIT_PROGRAMS=0, on personad (docs/operations/docker.md "Programs")."""
        result = self.exec("manager", "pgrep", "-f",
                           "^/opt/persona/(nodes/persona-manager|personad|nodes/personad-linux-[a-z0-9]+) assistant")
        pids = result.stdout.split()
        if not pids:
            raise RuntimeError("no persona-manager process in the manager container")
        return pids[0]

    def show(self):
        result = self.exec("edge", "personad", "extension", "show", EXTENSION_ID)
        if result.returncode != 0:
            return {"error": (result.stderr or result.stdout).strip()}
        try:
            return json.loads(result.stdout)
        except ValueError:
            return {"error": result.stdout.strip()[:200]}

    def wait(self, what, predicate, timeout=120):
        deadline, detail = time.monotonic() + timeout, {}
        while time.monotonic() < deadline:
            detail = self.show()
            if predicate(detail):
                return detail
            time.sleep(2)
        raise RuntimeError("TIMEOUT %s: %s" % (what, json.dumps({k: detail.get(k) for k in ("status", "error", "sandbox")})))

    def probe(self, timeout=90):
        """GET the sandboxed program's report through the hub as the owner, from inside edge: the master token is
        local-only. The program's HTTP side may answer a moment after the extension reports running."""
        # Read in the container: under rootless Docker the host user cannot read the 0600 file.
        config = self.exec("edge", "cat", "/home/persona/.persona/hub.json", user="0")
        if config.returncode != 0:
            raise RuntimeError("cannot read hub.json in edge")
        token = {"PERSONA_CI_TOKEN": json.loads(config.stdout)["token"]}
        path = "/api/v1/extensions/%s/probe" % EXTENSION_ID
        # The client protocol the hub requires is in its immediate app_too_old refusal, whose body BusyBox wget hides.
        refusal = self.exec("edge", "sh", "-c", 'printf "GET %s HTTP/1.0\\r\\nAuthorization: Bearer %%s\\r\\n\\r\\n" '
                            '"$PERSONA_CI_TOKEN" | nc -w 10 127.0.0.1 18660' % path, env=token)
        declared = client_protocols(refusal.stdout.replace("\r\n", "\n").partition("\n\n")[2])
        headers = ""
        if declared:
            headers = '--header "X-Persona-Client-Protocol: %s" --header "X-Persona-Min-Hub-Protocol: %s" ' % declared
        deadline, last = time.monotonic() + timeout, ""
        while time.monotonic() < deadline:
            result = self.exec("edge", "sh", "-c", 'wget -qO- -T 30 %s--header "Authorization: Bearer $PERSONA_CI_TOKEN" '
                               "http://127.0.0.1:18660%s" % (headers, path), env=token)
            if result.returncode == 0:
                return json.loads(result.stdout)
            last = result.stderr.strip()
            time.sleep(3)
        raise RuntimeError("probe request failed: " + last)

    def evidence(self, label, apparmor):
        """The effective configuration of the running manager: no environment, credentials or user data."""
        cid = self.manager_id()
        inspect = json.loads(quiet(["docker", "inspect", cid]).stdout)[0]
        pid = self.manager_pid()
        status = self.exec("manager", "cat", "/proc/%s/status" % pid).stdout
        host = inspect["HostConfig"]
        version = json.loads(quiet(["docker", "version", "--format", "{{json .Server}}"]).stdout or "{}")
        seccomp = self.fixture / "extension-seccomp.json"
        record = {
            "configuration": label,
            "kernel": " ".join(os.uname()[i] for i in (0, 2, 4)),
            "docker": version.get("Version"),
            "runtimes": {c.get("Name"): c.get("Version") for c in version.get("Components") or []},
            "bwrap": self.exec("manager", "bwrap", "--version").stdout.strip(),
            "image": quiet(["docker", "image", "inspect", "--format", "{{.Id}}", self.image]).stdout.strip(),
            "seccomp_sha256": sha256(seccomp),
            "apparmor_profile": apparmor,
            "security_opt": host.get("SecurityOpt"),
            "uid_gid": ids(status),
            "masked_paths": host.get("MaskedPaths"),
            "readonly_paths": host.get("ReadonlyPaths"),
            "proc_mounts": proc_topology(self.exec("manager", "cat", "/proc/%s/mountinfo" % pid).stdout),
            "cap_eff": (re.search(r"^CapEff:\s*(\S+)", status, re.M) or [None, None])[1],
            "no_new_privs": (re.search(r"^NoNewPrivs:\s*(\S+)", status, re.M) or [None, None])[1],
        }
        print("Container sandbox evidence: " + json.dumps(record, indent=2), flush=True)
        return inspect, status

    def fresh_proc(self, systempaths_unconfined, apparmor):
        """One disposable container with the manager's identity and security options, asked to mount a fresh procfs
        the way the sandbox once did. Only systempaths differs between the two calls."""
        options = ["--security-opt=no-new-privileges:true",
                   "--security-opt=seccomp=" + str(self.fixture / "extension-seccomp.json")]
        if apparmor:
            options.append("--security-opt=apparmor=" + PROFILE_NAME)
        if systempaths_unconfined:
            options.append("--security-opt=systempaths=unconfined")
        result = subprocess.run(["docker", "run", "--rm", "--network=none", "--user", self.puid + ":" + self.pgid,
                                 *options, "--entrypoint", "bwrap", self.image, "--unshare-user", "--unshare-pid",
                                 "--ro-bind", "/", "/", "--proc", "/proc", "true"],
                                timeout=60, capture_output=True, text=True)
        return result.returncode == 0, (result.stderr or result.stdout).strip()

    def connect_fixture(self):
        cid = self.manager_id()
        subprocess.run(["docker", "network", "disconnect", self.network, cid], timeout=30, check=False, capture_output=True)
        run(["docker", "network", "connect", self.network, cid], 30)
        # Positive control: outside the sandbox, the manager reaches the fixture directly.
        control = self.exec("manager", "nc", "-z", "-w", "5", FIXTURE_IP, str(FIXTURE_PORT))
        if control.returncode != 0:
            raise RuntimeError("positive control failed: the manager cannot reach %s:%d directly" % (FIXTURE_IP, FIXTURE_PORT))
        print("Positive control: the manager container reaches %s:%d directly" % (FIXTURE_IP, FIXTURE_PORT), flush=True)

    def recreate_manager(self, files):
        self.compose(files, "up", "-d", "--no-deps", "--force-recreate", "manager", timeout=180)

    def check(self):
        apparmor = "apparmor" in quiet(["docker", "info", "--format", "{{json .SecurityOptions}}"]).stdout.lower()
        uses_profile = any(Path(f).name == "compose.apparmor.yaml" for f in self.files)
        if apparmor and not uses_profile:
            raise RuntimeError("AppArmor host: run with compose.apparmor.yaml after apparmor-load "
                               "(the base file keeps Docker's default profile, which refuses the sandbox)")
        profile_label = PROFILE_NAME if uses_profile else "none (host without AppArmor)"
        inspect, status = self.evidence("supported", profile_label)
        problems = protection_problems(inspect, status)
        uid, gid = ids(status)
        if uid == "0" or (self.puid and uid != self.puid) or (self.pgid and gid != self.pgid):
            problems.append("manager runs as %s:%s, not PUID:PGID %s:%s" % (uid, gid, self.puid, self.pgid))
        if problems:
            raise RuntimeError("supported configuration: " + "; ".join(problems))

        # Protected proc: Docker's default masked/readonly /proc paths refuse a fresh procfs (the kernel's
        # mount_too_revealing check); the one-factor systempaths=unconfined diagnostic is a compatibility
        # exception, never the supported configuration.
        denied_ok, denied = self.fresh_proc(False, uses_profile)
        exception_ok, exception = self.fresh_proc(True, uses_profile)
        print("Protected proc, supported configuration: fresh procfs %s (%s)"
              % ("ALLOWED" if denied_ok else "refused", denied or "ok"), flush=True)
        print("Compatibility exception diagnostic (+systempaths=unconfined only): fresh procfs %s (%s)"
              % ("allowed" if exception_ok else "REFUSED", exception or "ok"), flush=True)
        if denied_ok:
            print("UNVERIFIED: this host does not reproduce the protected-proc refusal", flush=True)
        elif not names_proc(denied):
            raise RuntimeError("fresh procfs refused for another reason: " + denied)

        package = self.fixture / "data/ci-extension"
        boxed_package(package, self.program)
        run(["docker", "network", "create", "--subnet", FIXTURE_SUBNET, "--gateway", FIXTURE_GATEWAY, self.network], 30)
        run(["docker", "run", "-d", "--rm", "--name", self.fixture_container, "--network", self.network, "--ip", FIXTURE_IP,
             "--user", "0", "--entrypoint", "nc", self.image, "-lk", "-p", str(FIXTURE_PORT), "-e", "true"], 60)
        self.connect_fixture()

        install = self.exec("edge", "personad", "extension", "install", "dir:/home/persona/.persona/ci-extension", "--yes",
                            timeout=120)
        print(install.stdout + install.stderr, flush=True)
        if install.returncode != 0:
            raise RuntimeError("installing the sandboxed extension failed")
        detail = self.wait("the sandboxed extension running", lambda d: d.get("status") == "running"
                           and (d.get("sandbox") or {}).get("active") is True)
        sandbox = detail["sandbox"]
        if not sandbox.get("enabled") or not sandbox.get("default"):
            raise RuntimeError("a directory's extension is not sandboxed by default: %r" % sandbox)
        print("sandbox: " + json.dumps(sandbox, sort_keys=True), flush=True)
        probe = self.probe()
        print("inside the sandbox: " + json.dumps(probe, sort_keys=True), flush=True)
        problems = probe_problems(probe)
        if problems:
            raise RuntimeError("sandbox isolation: " + "; ".join(problems))
        print("Release sandbox: PASS (sandbox.active=true, non-root %s:%s, direct dial refused with a reachable control)"
              % (uid, gid), flush=True)

        if not self.protected_proc:
            print("UNVERIFIED: protected-proc fail-closed start (needs AppArmor and apparmor-load --protected-proc)", flush=True)
            return
        # Fail closed: the same deployment whose /proc refuses the sandbox's mount.
        override = self.fixture / "compose.protected-proc.yaml"
        # Compose appends security_opt entries to the base file's no-new-privileges and seccomp.
        override.write_text("services:\n  manager:\n    security_opt:\n      - apparmor=%s\n" % PROTECTED_PROC_PROFILE)
        base = [f for f in self.files if Path(f).name != "compose.apparmor.yaml"]
        self.recreate_manager(base + [override.name])
        detail = self.wait("a refused start", lambda d: not fail_closed_problems(d))
        print("Protected proc fail-closed: status=%s why=%r detail=%r" % (detail.get("status"), detail["sandbox"].get("why"),
              detail["sandbox"].get("detail")), flush=True)
        # Rollback: the supported configuration starts it again.
        self.recreate_manager(self.files)
        self.wait("the sandboxed extension running again", lambda d: d.get("status") == "running"
                  and (d.get("sandbox") or {}).get("active") is True)
        override.unlink()
        print("Configuration rollback: PASS (sandbox.active=true again)", flush=True)

    def cleanup(self):
        cid = self.manager_id()
        if cid:
            subprocess.run(["docker", "network", "disconnect", "-f", self.network, cid], timeout=30, check=False,
                           capture_output=True)
        subprocess.run(["docker", "rm", "-f", self.fixture_container], timeout=30, check=False, capture_output=True)
        subprocess.run(["docker", "network", "rm", self.network], timeout=30, check=False, capture_output=True)


def build_program(image, out):
    """The sandboxed test program (testdata/sandboxprogram) for the image's architecture."""
    arch = quiet(["docker", "image", "inspect", "--format", "{{.Architecture}}", image]).stdout.strip()
    if arch not in ("amd64", "arm64"):
        raise RuntimeError("unexpected image architecture %r" % arch)
    run(["go", "build", "-o", str(Path(out).resolve()), "./internal/extmgr/testdata/sandboxprogram"], 900,
        cwd=ROOT / "server", env={**os.environ, "CGO_ENABLED": "0", "GOOS": "linux", "GOARCH": arch, "GOWORK": "off"})


def release(fixture, image, program):
    profiles = os.environ.get("PERSONA_CI_APPARMOR_PROFILES", "").split(",")
    check = Release(Path(fixture).resolve(), image, Path(program).resolve(), PROTECTED_PROC_PROFILE in profiles)
    try:
        check.check()
    finally:
        check.cleanup()


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = parser.add_subparsers(dest="mode")
    sub.add_parser("stage")
    rel = sub.add_parser("release")
    rel.add_argument("--fixture", required=True)
    rel.add_argument("--image", required=True)
    rel.add_argument("--program", required=True, help="the output of build-program")
    build = sub.add_parser("build-program")
    build.add_argument("--image", required=True)
    build.add_argument("--out", required=True)
    load = sub.add_parser("apparmor-load")
    load.add_argument("--protected-proc", action="store_true")
    sub.add_parser("apparmor-unload")
    args = parser.parse_args(argv)
    if args.mode == "release":
        release(args.fixture, args.image, args.program)
    elif args.mode == "build-program":
        build_program(args.image, args.out)
    elif args.mode == "apparmor-load":
        apparmor_load(args.protected_proc)
    elif args.mode == "apparmor-unload":
        apparmor_unload()
    else:
        stage()


if __name__ == "__main__":
    main()
