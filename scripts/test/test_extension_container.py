"""scripts/ci/extension-container.py: the AppArmor profile choice per userspace generation, the CI-only protected-proc
variant, and the release check's judgments of the manager's protections, the sandboxed program's report and a
fail-closed start (#13082)."""
import importlib.util
from pathlib import Path
import unittest

ROOT = Path(__file__).resolve().parents[2]
SPEC = importlib.util.spec_from_file_location("extension_container", ROOT / "scripts/ci/extension-container.py")
ec = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(ec)

MASKED = ["/proc/asound", "/proc/acpi", "/proc/interrupts", "/proc/kcore", "/proc/keys", "/proc/latency_stats",
          "/proc/timer_list", "/proc/timer_stats", "/proc/sched_debug", "/proc/scsi", "/sys/firmware",
          "/sys/devices/virtual/powercap"]
READONLY = ["/proc/bus", "/proc/fs", "/proc/irq", "/proc/sys", "/proc/sysrq-trigger"]
STATUS = "Name:\tcat\nCapEff:\t0000000000000000\nNoNewPrivs:\t1\n"


def inspect(**host):
    config = {"MaskedPaths": MASKED, "ReadonlyPaths": READONLY,
              "SecurityOpt": ["no-new-privileges:true", "seccomp={...}", "apparmor=persona-hub"]}
    config.update(host)
    return {"HostConfig": config}


class ProfileTests(unittest.TestCase):
    def test_parser_major(self):
        self.assertEqual(ec.parser_major("AppArmor parser version 3.0.8\nCopyright (C) 1999-2008 Novell Inc.\n"), 3)
        self.assertEqual(ec.parser_major("AppArmor parser version 4.0.1\n"), 4)
        with self.assertRaises(ValueError):
            ec.parser_major("apparmor_parser: command not found")

    def test_profile_for_each_generation(self):
        self.assertEqual(ec.profile_for(4).name, "persona-hub.apparmor")
        self.assertEqual(ec.profile_for(5).name, "persona-hub.apparmor")
        self.assertEqual(ec.profile_for(3).name, "persona-hub-3x.apparmor")
        with self.assertRaises(ValueError):
            ec.profile_for(2)

    def test_profiles_differ_only_in_the_4x_rules(self):
        """The 3.x variant keeps every rule of the 4.x profile except the abi and userns lines (3.0.8 rejects both)."""
        def rules(path):
            return [line for line in path.read_text().splitlines() if line.strip() and not line.lstrip().startswith("#")]
        four, three = rules(ec.PROFILES[4]), rules(ec.PROFILES[3])
        self.assertIn("abi <abi/4.0>,", four)
        self.assertIn("  userns,", four)
        self.assertIn("abi <abi/3.0>,", three)
        self.assertNotIn("userns", "\n".join(three))
        self.assertEqual([l for l in four if l not in ("abi <abi/4.0>,", "  userns,")],
                         [l for l in three if l != "abi <abi/3.0>,"])
        for text in (four, three):
            self.assertIn("profile persona-hub flags=(attach_disconnected,mediate_deleted) {", text)

    def test_protected_proc_variant(self):
        for profile in ec.PROFILES.values():
            text = ec.protected_proc_profile(profile.read_text())
            self.assertIn("profile %s flags=" % ec.PROTECTED_PROC_PROFILE, text)
            self.assertNotRegex(text, r"peer=persona-hub,")
            self.assertIn("deny mount -> /**/proc/,", text)
            self.assertTrue(text.rstrip().endswith("}"))
            self.assertEqual(text.count("{"), text.count("}"))
        with self.assertRaises(ValueError):
            ec.protected_proc_profile("profile other {}\n")

    def test_workflows_load_by_parser_version(self):
        """No workflow globs a single profile file: both generations ship, and apparmor-load picks one."""
        for workflow in ("server-test.yml", "release.yml"):
            text = (ROOT / ".github/workflows" / workflow).read_text()
            self.assertIn("extension-container.py apparmor-load", text, workflow)
            self.assertNotIn("deploy/docker/*.apparmor", text, workflow)


class ReleaseJudgmentTests(unittest.TestCase):
    def test_proc_topology(self):
        mountinfo = """\
520 480 0:52 / /proc rw,nosuid,nodev,noexec,relatime - proc proc rw
521 520 0:53 / /proc/acpi ro,relatime - tmpfs tmpfs ro,inode64
522 480 0:54 / /dev rw,nosuid - tmpfs tmpfs rw,size=65536k,mode=755,inode64
523 520 0:5 /null /proc/kcore rw,nosuid - devtmpfs udev rw,size=8g
524 520 0:52 /sys /proc/sys ro,nosuid,nodev,noexec,relatime - proc proc rw
"""
        self.assertEqual(ec.proc_topology(mountinfo), [
            {"mount": "/proc", "fstype": "proc", "source": "proc", "options": "rw,nosuid,nodev,noexec,relatime"},
            {"mount": "/proc/acpi", "fstype": "tmpfs", "source": "tmpfs", "options": "ro,relatime"},
            {"mount": "/proc/kcore", "fstype": "devtmpfs", "source": "udev", "options": "rw,nosuid"},
            {"mount": "/proc/sys", "fstype": "proc", "source": "proc", "options": "ro,nosuid,nodev,noexec,relatime"},
        ])

    def test_client_protocols(self):
        refusal = '{"code":"app_too_old","hub_protocol":1,"min_client_protocol":2}'
        self.assertEqual(ec.client_protocols(refusal), ("2", "1"))
        self.assertIsNone(ec.client_protocols('{"code":"busy"}'))
        self.assertIsNone(ec.client_protocols("not json"))

    def test_ids(self):
        self.assertEqual(ec.ids("Uid:\t1001\t1001\t1001\t1001\nGid:\t118\t118\t118\t118\n"), ("1001", "118"))
        self.assertEqual(ec.ids(""), ("", ""))

    def test_supported_configuration(self):
        self.assertEqual(ec.protection_problems(inspect(), STATUS), [])

    def test_unsupported_configurations(self):
        """Each retired or forbidden option is named: the unconfined overrides, privilege and lost protections."""
        cases = {
            "systempaths": (inspect(MaskedPaths=[], ReadonlyPaths=[],
                                    SecurityOpt=["no-new-privileges:true", "seccomp={}", "systempaths=unconfined"]),
                            STATUS, ["MaskedPaths lacks /proc/kcore", "ReadonlyPaths lacks /proc/sys",
                                     "unsupported security option systempaths=unconfined"]),
            "apparmor": (inspect(SecurityOpt=["no-new-privileges:true", "seccomp={}", "apparmor=unconfined"]),
                         STATUS, ["unsupported security option apparmor=unconfined"]),
            "privileged": (inspect(Privileged=True), STATUS, ["privileged mode or added capabilities"]),
            "cap_add": (inspect(CapAdd=["SYS_ADMIN"]), STATUS, ["privileged mode or added capabilities"]),
            "seccomp": (inspect(SecurityOpt=["no-new-privileges:true"]), STATUS, ["the supplied seccomp profile is not set"]),
            "caps": (inspect(), STATUS.replace("0000000000000000", "00000000a80425fb"),
                     ["the manager process has effective capabilities"]),
            "nnp": (inspect(SecurityOpt=["seccomp={}"]), STATUS.replace("NoNewPrivs:\t1", "NoNewPrivs:\t0"),
                    ["no-new-privileges is not set", "the manager process lacks no_new_privs"]),
        }
        for name, (data, status, expected) in cases.items():
            with self.subTest(name):
                problems = ec.protection_problems(data, status)
                for item in expected:
                    self.assertIn(item, problems)

    def test_probe(self):
        good = {"dial": False, "denied": "403", "proxy": "http://127.0.0.1:3128", "hub": "200",
                "home": "/home/persona/.persona/extensions/data/boxed"}
        self.assertEqual(ec.probe_problems(good), [])
        for change, needle in [({"dial": True}, "direct dial"), ({"denied": "200"}, "not refused"),
                               ({"proxy": ""}, "egress proxy"), ({"home": "/home/persona"}, "HOME"), ({"home": "/home/persona/.persona/extensions/data/other"}, "HOME"),
                               ({"hub": "error"}, "hub API"), ({"hub": "407"}, "hub API")]:
            with self.subTest(change):
                problems = ec.probe_problems({**good, **change})
                self.assertTrue(any(needle in p for p in problems), problems)
        # A missing report is never isolation.
        self.assertTrue(ec.probe_problems({}))

    def test_fail_closed(self):
        refused = {"status": "error", "sandbox": {"enabled": True, "active": False,
                   "why": "Extension sandbox unavailable", "detail": "bwrap: Can't bind mount /oldroot/proc on /newroot/proc: Permission denied"}}
        self.assertEqual(ec.fail_closed_problems(refused), [])
        for change, needle in [({"status": "running"}, "runs without"),
                               ({"sandbox": {**refused["sandbox"], "active": True}}, "reports active"),
                               ({"sandbox": {**refused["sandbox"], "enabled": False}}, "not required"),
                               ({"sandbox": {**refused["sandbox"], "detail": "no bwrap"}}, "/proc reason"),
                               ({"sandbox": {**refused["sandbox"], "why": ""}}, "/proc reason"),
                               # "process" is not /proc: an unrelated start failure must not pass as the refusal.
                               ({"sandbox": {**refused["sandbox"], "why": "Extension sandbox unavailable",
                                             "detail": "manager process exited"}}, "/proc reason"),
                               ({"sandbox": {**refused["sandbox"], "detail": "processing timed out"}}, "/proc reason")]:
            with self.subTest(change):
                problems = ec.fail_closed_problems({**refused, **change})
                self.assertTrue(any(needle in p for p in problems), problems)
        self.assertTrue(ec.fail_closed_problems({}))

    def test_names_proc(self):
        for text in ("bwrap: Can't mount proc on /proc: Operation not permitted",
                     "bwrap: mounting proc: Permission denied",
                     "bwrap: Can't bind mount /oldroot/proc on /newroot/proc: Permission denied"):
            self.assertTrue(ec.names_proc(text), text)
        for text in ("manager process exited", "processing timed out", "procfs-helper failed", "", None):
            self.assertFalse(ec.names_proc(text), text)

    def test_boxed_package_matches_the_go_test(self):
        """The release check installs the same package the extmgr sandbox test builds (boxedPackageWith)."""
        go = (ROOT / "server/internal/extmgr/extension_sandbox_test.go").read_text()
        self.assertIn('`"hub": ["kb.read"], "network": ["allowed.example.org"]`', go)
        self.assertIn('PERSONA_TEST_PLUGIN=boxed exec \\"$(dirname \\"$0\\")/self\\" \\"$@\\"', go)
        program = (ROOT / "server/internal/extmgr/testdata/sandboxprogram/main.go").read_text()
        self.assertIn('net.DialTimeout("tcp", "%s:%d"' % (ec.FIXTURE_IP, ec.FIXTURE_PORT), program)

    def test_smoke_runs_the_release_check(self):
        smoke = (ROOT / "scripts/ci/image-smoke.sh").read_text()
        self.assertIn("extension-container.py\" release --fixture", smoke)
        # Before the cutover, which recreates the hub slots from the base file only.
        self.assertLess(smoke.index("extension-container.py\" release"), smoke.index("./switch.sh --compose-file"))
        hub = (ROOT / "scripts/ci/hub-image.sh").read_text()
        self.assertIn('COMPOSE_FILE="compose.yaml:compose.apparmor.yaml"', hub)


if __name__ == "__main__":
    unittest.main()
