"""Pinned-baseline deployment contracts; every process uses synthetic homes and stub services."""
import gzip
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import plistlib
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

from compose_cli import skip_without_compose
from test_persona_install import PersonaInstallTests
from test_persona_script_identity import identity, executable, environment

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))  # scripts/, for host_bash
import host_bash  # noqa: E402

ROOT = Path(__file__).resolve().parents[2]
BASELINE_DIR = Path(__file__).parent / "fixtures" / "deployment"
# Original Git blob IDs and SHA-256 digests pin the transparent historical inputs.
BASELINE_FIXTURES = {
    "scripts/deploy/install.sh": (
        "install.sh.fixture", "2cb5313ca523baae86a7cc3edace37831afce285",
        "17662c97d0de9ca9b8b065d1555ee6e890fa457ba436125ed0d805f5a0e0be5e"),
    "scripts/persona_config.py": (
        "persona_config.py.fixture", "13539dc74cb2785642f67c9e46bf5fb9ed9d0493",
        "0b6390096988a44d87e66f146198669cda9299dc0966a25b873e8cd2cb6495ab"),
}
FORMER = "jar" + "vis"
PREFIX = FORMER.upper() + "_"


def baseline(path):
    name, blob, digest = BASELINE_FIXTURES[path]
    content = (BASELINE_DIR / name).read_bytes()
    header = b"blob " + str(len(content)).encode("ascii") + b"\0"
    if hashlib.sha1(header + content).hexdigest() != blob or hashlib.sha256(content).hexdigest() != digest:
        raise ValueError("historical deployment fixture digest mismatch: " + name)
    return content.decode("utf-8")


class DeploymentRollingCompatibilityTests(unittest.TestCase):
    def test_baselines_do_not_require_git_history(self):
        with patch.object(subprocess, "run", side_effect=AssertionError("Git history must not be needed")):
            for source in BASELINE_FIXTURES:
                self.assertTrue(baseline(source))

    def test_modified_baseline_is_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            name = BASELINE_FIXTURES["scripts/deploy/install.sh"][0]
            (Path(directory) / name).write_text("changed historical input\n")
            with patch(__name__ + ".BASELINE_DIR", Path(directory)):
                with self.assertRaisesRegex(ValueError, "fixture digest mismatch"):
                    baseline("scripts/deploy/install.sh")

    def test_baseline_and_current_installers_can_alternate_without_new_state(self):
        runner = PersonaInstallTests()
        for order in (("old", "new", "old"), ("new", "old", "new")):
            with self.subTest(order=order), tempfile.TemporaryDirectory() as directory:
                home = Path(directory)
                previous = home / "baseline-install.sh"
                previous.write_text(baseline("scripts/deploy/install.sh"))
                state = home / ("." + FORMER if order[0] == "old" else ".persona")
                state.mkdir()
                payload = '{"token":"fixture-token","database_url":"postgres://fixture@localhost/existing"}\n'
                (state / "hub.json").write_text(payload)
                for version in order:
                    result = runner.run_install(home, legacy_artifacts=version == "old",
                                                script=previous if version == "old" else ROOT / "scripts/deploy/install.sh")
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertEqual((state / "hub.json").read_text(), payload)
                    self.assertTrue(os.path.samefile(state, home / ".persona"))
                    self.assertTrue(os.path.samefile(state, home / ("." + FORMER)))
                    for name in ("personad", FORMER + "d"):
                        self.assertTrue((state / "bin" / name).is_file())
                        check = subprocess.run([str(state / "bin" / name), "version"], env=environment(home),
                                               capture_output=True, text=True, timeout=5)
                        self.assertEqual(check.returncode, 0, check.stderr)

    def test_new_installer_consumes_former_artifacts_and_old_environment(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            old = home / "selected old profile"
            link = '#!/bin/sh\nprintf "link-fixture\\n"\n'
            result = PersonaInstallTests().run_install(home, legacy_artifacts=True, link=link,
                        extra={PREFIX + "HOME": str(old), "PERSONA_ROLE": "node", "PERSONA_LISTEN": ":18663"})
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertTrue((old / "bin/personad").is_file())
            self.assertTrue((old / "bin/persona-link").is_file())
            self.assertEqual(os.readlink(old / "bin" / (FORMER + "-link")), "persona-link")
            self.assertFalse((home / ".persona").exists())

    def test_baseline_config_consumer_reads_new_environment_and_config(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            old_script = home / "baseline-config.py"
            old_script.write_text(baseline("scripts/persona_config.py"))
            new_config = home / ".config/persona/config.json"
            new_config.parent.mkdir(parents=True)
            new_config.write_text('{"hub":{"url":"https://hub.example.test"}}')
            result = subprocess.run([sys.executable, str(old_script), "env"], env=environment(home),
                                    capture_output=True, text=True, timeout=10)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertIn("export PERSONA_HUB_URL=https://hub.example.test", result.stdout)
            self.assertIn("export " + PREFIX + "HUB_URL=https://hub.example.test", result.stdout)

    def test_environment_aliases_preserve_precedence_empty_values_and_do_not_print_secrets(self):
        values = {PREFIX + "HOME": "old", "PERSONA_HOME": "", PREFIX + "DB_PASSWORD": "private-fixture-value"}
        output = identity.environment_aliases(environment=values)
        self.assertNotIn("private-fixture-value", output)
        env = dict(values, PATH=os.environ["PATH"])
        result = subprocess.run(["sh", "-c", output + '\nprintf "%s|%s|%s" "$PERSONA_HOME" "$' + PREFIX + 'HOME" "$PERSONA_DB_PASSWORD"'],
                                env=env, capture_output=True, text=True, timeout=5)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stdout, "||private-fixture-value")

    def test_installed_former_node_identity_and_envfile_migrate_cleanly_across_install_restart_and_uninstall(self):
        for system in ("Linux", "Darwin"):
            for legacy_base in ((FORMER + "d-node", "personad-node") if system == "Linux" else ("com." + FORMER + ".node",)):
                with self.subTest(system=system, legacy_base=legacy_base), tempfile.TemporaryDirectory() as directory:
                    home = Path(directory)
                    state = home / "custom profile"
                    (state / "bin").mkdir(parents=True)
                    executable(state / "bin/personad", "#!/bin/sh\nexit 0\n")
                    os.symlink("personad", state / "bin" / (FORMER + "d"))
                    (state / "hub.json").write_text('{"token":"unchanged-fixture"}')
                    commands = home / "commands"
                    commands.mkdir()
                    executable(commands / "uname", '#!/bin/sh\nprintf "%s\\n" "' + system + '"\n')
                    for command in ("systemctl", "launchctl", "loginctl"):
                        executable(commands / command, '#!/bin/sh\nprintf "%s %s\\n" "' + command + '" "$*" >> "$HOME/calls"\nprintf "Linger=yes\\n"\n')
                    if system == "Linux":
                        legacy_file = home / ".config/systemd/user" / (legacy_base + ".service")
                        canonical = home / ".config/systemd/user/persona-node.service"
                        legacy_file.parent.mkdir(parents=True)
                        sibling = legacy_file.with_name("persona-agy8-runtime.service")
                        sibling.write_text("[Unit]\nAfter=" + legacy_base + ".service custom-" + legacy_base + ".service\n[Service]\nExecStart=/usr/bin/true\n")
                        sibling.chmod(0o600)
                        envfile = home / "service.env"
                        envfile.write_text(PREFIX + 'HOME="' + str(state) + '"\nAPI_KEY=private-fixture-value\n')
                        original = ('[Service]\n'
                                    'ExecStart="' + str(state / 'bin' / (FORMER + 'd')) + '" node --attach\n'
                                    'Environment="' + PREFIX + 'HOME=' + str(state) + '"\n'
                                    'EnvironmentFile=' + str(envfile) + '\n')
                        legacy_file.write_text(original)
                        legacy_file.chmod(0o600)
                        dropins = legacy_file.with_name(legacy_file.name + ".d")
                        dropins.mkdir()
                        (dropins / "90-persona-protect.conf").write_text("[Service]\nOOMScoreAdjust=100\n")
                    else:
                        legacy_file = home / "Library/LaunchAgents" / (legacy_base + ".plist")
                        canonical = home / "Library/LaunchAgents/com.persona.node.plist"
                        legacy_file.parent.mkdir(parents=True)
                        legacy_file.write_bytes(plistlib.dumps({"Label": legacy_base,
                            "EnvironmentVariables": {PREFIX + "HOME": str(state), "API_KEY": "private-fixture-value"}}))
                    env = environment(home, PATH=str(commands) + ":" + os.environ["PATH"])
                    for action in ("install", "install", "restart-idle", "uninstall"):
                        result = subprocess.run([host_bash.bash(), str(ROOT / "scripts/deploy/node-launchd.sh"), action],
                                                env=env, capture_output=True, text=True, timeout=10)
                        self.assertEqual(result.returncode, 0, result.stderr)
                        self.assertNotIn("private-fixture-value", result.stdout + result.stderr)
                        if action == "install":
                            if system == "Linux":
                                canonical_text = canonical.read_text()
                                self.assertIn('EnvironmentFile=' + str(envfile), canonical_text)
                                self.assertIn('PERSONA_HOME=' + str(state), canonical_text)
                                self.assertIn('/bin/personad', canonical_text)
                                self.assertNotIn(PREFIX + 'HOME', canonical_text)
                                self.assertNotIn('/bin/' + FORMER + 'd', canonical_text)
                                self.assertEqual(canonical.stat().st_mode & 0o777, 0o600)
                                self.assertFalse(os.path.lexists(legacy_file))
                                self.assertFalse(os.path.lexists(legacy_file.with_name(legacy_file.name + ".d")))
                                self.assertIn("After=persona-node.service custom-" + legacy_base + ".service", sibling.read_text())
                                self.assertEqual(sibling.stat().st_mode & 0o777, 0o600)
                                compat_dropin = (canonical.with_name(canonical.name + '.d') / '90-persona-compat.conf').read_text()
                                self.assertIn('ExecStart=', compat_dropin)
                                self.assertIn(str(state / 'bin/personad'), compat_dropin)
                                self.assertIn('MemoryLow=512M', compat_dropin)
                                self.assertNotIn(PREFIX + 'HOME', compat_dropin)
                                self.assertNotIn('[Unit]', compat_dropin)
                                self.assertNotIn('[Install]', compat_dropin)
                                self.assertIn('OOMScoreAdjust=100', (canonical.with_name(canonical.name + '.d') / '90-persona-protect.conf').read_text())
                                self.assertIn("private-fixture-value", envfile.read_text())
                            else:
                                self.assertFalse(legacy_file.exists())
                                job = plistlib.loads(canonical.read_bytes())
                                self.assertEqual(job["Label"], "com.persona.node")
                                self.assertEqual(job["EnvironmentVariables"]["API_KEY"], "private-fixture-value")
                                self.assertEqual(job["EnvironmentVariables"]["PERSONA_HOME"], str(state))
                                self.assertNotIn(PREFIX + "HOME", job["EnvironmentVariables"])
                    self.assertFalse(canonical.exists())
                    self.assertFalse(os.path.lexists(legacy_file))
                    self.assertEqual((state / "hub.json").read_text(), '{"token":"unchanged-fixture"}')
                    calls = (home / "calls").read_text()
                    if system == "Linux":
                        self.assertIn("disable --now " + legacy_base + ".service", calls)
                        self.assertIn("enable --now persona-node.service", calls)
                        self.assertIn("kill -s HUP --kill-who=main persona-node.service", calls)
                    else:
                        self.assertIn("bootout gui/", calls)
                        self.assertIn("com.persona.node.plist", calls)

    def test_former_hub_socket_dropins_and_envfile_migrate_to_canonical_personad(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            state = home / "hub profile"
            (state / "bin").mkdir(parents=True)
            executable(state / "bin/personad", "#!/bin/sh\nexit 3\n")
            os.symlink("personad", state / "bin" / (FORMER + "d"))
            (state / "hub.json").write_text('{"listen":":18660"}')
            unit = home / ".config/systemd/user" / (FORMER + "d.service")
            unit.parent.mkdir(parents=True)
            sibling = unit.with_name("persona-companion.service")
            sibling.write_text("[Unit]\nAfter=" + FORMER + "d.service\nWants=" + FORMER + "d.socket\n[Service]\nExecStart=/usr/bin/true\n")
            file = home / "root.env"
            file.write_text(PREFIX + 'HOME="' + str(state) + '"\nSECRET=private-fixture-value\n')
            original = ('[Unit]\nAfter=' + FORMER + 'd.socket\n'
                        '[Service]\n'
                        'ExecStart="' + str(state / 'bin' / (FORMER + 'd')) + '" hub\n'
                        'EnvironmentFile=' + str(file) + '\n'
                        'Environment="' + PREFIX + 'HOME=' + str(state) + '"\n'
                        'Environment="' + PREFIX + 'HUB_EDGE=0"\n')
            unit.write_text(original)
            unit.chmod(0o600)
            unit.with_suffix('.socket').write_text('[Socket]\nListenStream=18660\nService=' + FORMER + 'd.service\n')
            dropin_dir = unit.with_name(unit.name + '.d')
            dropin_dir.mkdir()
            (dropin_dir / '80-egress-proxy.conf').write_text('[Unit]\nAfter=' + FORMER + 'd.socket\n[Service]\nEnvironment=HTTP_PROXY=http://127.0.0.1:8080\n')
            commands = home / "commands"
            commands.mkdir()
            executable(commands / "systemctl", '#!/bin/sh\nprintf "%s\\n" "$*" >> "$HOME/calls"\nexit 0\n')
            env = environment(home, PATH=str(commands) + ":" + os.environ["PATH"])
            result = subprocess.run([host_bash.bash(), str(ROOT / "scripts/deploy/hub-systemd.sh")],
                                    env=env, capture_output=True, text=True, timeout=10)
            self.assertEqual(result.returncode, 0, result.stderr)
            canonical_svc = unit.with_name('personad.service')
            canonical_sock = unit.with_name('personad.socket')
            self.assertTrue(canonical_svc.is_file())
            self.assertTrue(canonical_sock.is_file())
            # No legacy symlinks remain so older lexists-based tools (e.g. un-updated persona_identity.py) never report a conflict.
            self.assertFalse(os.path.lexists(unit))
            self.assertFalse(os.path.lexists(unit.with_suffix('.socket')))
            self.assertFalse(os.path.lexists(dropin_dir))
            self.assertIn('After=personad.service', sibling.read_text())
            self.assertIn('Wants=personad.socket', sibling.read_text())
            canonical_svc_text = canonical_svc.read_text()
            self.assertIn('After=personad.socket', canonical_svc_text)
            self.assertIn('EnvironmentFile=' + str(file), canonical_svc_text)
            self.assertIn('PERSONA_HOME=' + str(state), canonical_svc_text)
            self.assertIn('PERSONA_HUB_EDGE=0', canonical_svc_text)
            self.assertIn('/bin/personad', canonical_svc_text)
            self.assertNotIn(PREFIX + 'HOME', canonical_svc_text)
            self.assertNotIn(PREFIX + 'HUB_EDGE', canonical_svc_text)
            self.assertNotIn('/bin/' + FORMER + 'd', canonical_svc_text)
            self.assertEqual(canonical_svc.stat().st_mode & 0o777, 0o600)
            proxy_dropin = (canonical_svc.with_name(canonical_svc.name + '.d') / '80-egress-proxy.conf').read_text()
            self.assertIn('HTTP_PROXY=http://127.0.0.1:8080', proxy_dropin)
            self.assertIn('After=personad.socket', proxy_dropin)
            compat_dropin = (canonical_svc.with_name(canonical_svc.name + '.d') / '90-persona-compat.conf').read_text()
            self.assertIn('PERSONA_HUB_EDGE=0', compat_dropin)
            self.assertIn(str(state / 'bin/personad'), compat_dropin)
            self.assertNotIn(PREFIX + 'HOME', compat_dropin)
            self.assertIn('Service=personad.service', canonical_sock.read_text())
            self.assertNotIn('private-fixture-value', result.stdout + result.stderr)
            calls = (home / 'calls').read_text()
            self.assertIn('disable --now ' + FORMER + 'd.socket ' + FORMER + 'd.service', calls)
            self.assertIn('start personad.socket', calls)
            self.assertIn('start personad.service', calls)
            # Re-running hub-systemd.sh is idempotent (no conflict with compatibility alias symlinks).
            second = subprocess.run([host_bash.bash(), str(ROOT / "scripts/deploy/hub-systemd.sh")],
                                    env=env, capture_output=True, text=True, timeout=10)
            self.assertEqual(second.returncode, 0, second.stderr)

    def test_hub_migration_rolls_back_when_canonical_start_fails(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            state = home / "hub profile"
            (state / "bin").mkdir(parents=True)
            executable(state / "bin/personad", "#!/bin/sh\nexit 3\n")
            (state / "hub.json").write_text('{"listen":":18660"}')
            unit = home / ".config/systemd/user" / (FORMER + "d.service")
            unit.parent.mkdir(parents=True)
            original = '[Service]\nEnvironment="' + PREFIX + 'HOME=' + str(state) + '"\nExecStart="' + str(state / 'bin/personad') + '" hub\n'
            unit.write_text(original)
            unit.with_suffix('.socket').write_text('[Socket]\nListenStream=18660\nService=' + FORMER + 'd.service\n')
            commands = home / "commands"
            commands.mkdir()
            executable(commands / "systemctl",
                       '#!/bin/sh\nprintf "%s\\n" "$*" >> "$HOME/calls"\n'
                       'case "$*" in *"start personad.service"*) exit 1;; esac\nexit 0\n')
            env = environment(home, PATH=str(commands) + ":" + os.environ["PATH"])
            result = subprocess.run([host_bash.bash(), str(ROOT / "scripts/deploy/hub-systemd.sh")],
                                    env=env, capture_output=True, text=True, timeout=10)
            self.assertNotEqual(result.returncode, 0)
            self.assertFalse(unit.with_name('personad.service').exists())
            self.assertEqual(unit.read_text(), original)
            self.assertIn('start ' + FORMER + 'd.service', (home / 'calls').read_text())

    def test_node_migration_rolls_back_when_canonical_enable_fails(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            state = home / "node profile"
            (state / "bin").mkdir(parents=True)
            executable(state / "bin/personad", "#!/bin/sh\nexit 0\n")
            unit = home / ".config/systemd/user" / (FORMER + "d-node.service")
            unit.parent.mkdir(parents=True)
            original = '[Service]\nEnvironment="' + PREFIX + 'HOME=' + str(state) + '"\n'
            unit.write_text(original)
            commands = home / "commands"
            commands.mkdir()
            executable(commands / "uname", '#!/bin/sh\necho Linux\n')
            executable(commands / "systemctl",
                       '#!/bin/sh\nprintf "%s\\n" "$*" >> "$HOME/calls"\n'
                       'case "$*" in *"enable --now persona-node.service"*) exit 1;; esac\nexit 0\n')
            env = environment(home, PATH=str(commands) + ":" + os.environ["PATH"])
            result = subprocess.run([host_bash.bash(), str(ROOT / "scripts/deploy/node-launchd.sh"), "install"],
                                    env=env, capture_output=True, text=True, timeout=10)
            self.assertNotEqual(result.returncode, 0)
            self.assertFalse(unit.with_name('persona-node.service').exists())
            self.assertEqual(unit.read_text(), original)
            self.assertIn('enable --now ' + FORMER + 'd-node.service', (home / 'calls').read_text())

    def test_hub_migration_preserves_split_hub_dropin(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            state = home / "split hub profile"
            (state / "bin").mkdir(parents=True)
            executable(state / "bin/personad", "#!/bin/sh\nexit 3\n")
            executable(state / "bin/persona-hub", "#!/bin/sh\nexit 3\n")
            (state / "hub.json").write_text('{"listen":":18660"}')
            unit = home / ".config/systemd/user" / (FORMER + "d.service")
            unit.parent.mkdir(parents=True)
            unit.write_text('[Unit]\nAfter=' + FORMER + 'd.socket\n[Service]\nEnvironment="' + PREFIX + 'HOME=' + str(state) + '"\nExecStart="' + str(state / 'bin' / (FORMER + 'd')) + '" hub\n')
            unit.with_suffix('.socket').write_text('[Socket]\nListenStream=18660\nService=' + FORMER + 'd.service\n')
            dropin_dir = unit.with_name(unit.name + '.d')
            dropin_dir.mkdir()
            (dropin_dir / '90-hub-only-binary.conf').write_text('[Service]\nExecStart=\nExecStart="' + str(state / 'bin/persona-hub') + '" run\n')
            commands = home / "commands"
            commands.mkdir()
            executable(commands / "systemctl", '#!/bin/sh\nprintf "%s\\n" "$*" >> "$HOME/calls"\nexit 0\n')
            env = environment(home, PATH=str(commands) + ":" + os.environ["PATH"])
            result = subprocess.run([host_bash.bash(), str(ROOT / "scripts/deploy/hub-systemd.sh")],
                                    env=env, capture_output=True, text=True, timeout=10)
            self.assertEqual(result.returncode, 0, result.stderr)
            canonical_svc = unit.with_name('personad.service')
            split_dropin = (canonical_svc.with_name(canonical_svc.name + '.d') / '90-hub-only-binary.conf').read_text()
            self.assertIn(str(state / 'bin/persona-hub'), split_dropin)
            compat_dropin = (canonical_svc.with_name(canonical_svc.name + '.d') / '90-persona-compat.conf').read_text()
            self.assertIn('"' + str(state / 'bin/persona-hub') + '" run', compat_dropin)
            # unit_program agrees the migrated unit runs persona-hub.
            prog = subprocess.run([host_bash.bash(), str(ROOT / "scripts/deploy/hub-systemd.sh"), "--unit-program", str(canonical_svc)],
                                  env=env, capture_output=True, text=True, timeout=10)
            self.assertEqual(prog.returncode, 0, prog.stderr)
            self.assertEqual(prog.stdout.strip(), os.path.realpath(str(state / 'bin/persona-hub')))

    def test_node_restart_and_restart_idle_migrate_legacy_service_safely(self):
        for system in ("Linux", "Darwin"):
            for mode in ("restart", "restart-idle-inactive", "restart-idle-active"):
                with self.subTest(system=system, mode=mode), tempfile.TemporaryDirectory() as directory:
                    home = Path(directory)
                    state = home / ".persona"
                    (state / "bin").mkdir(parents=True)
                    executable(state / "bin/personad", "#!/bin/sh\nexit 0\n")
                    commands = home / "commands"
                    commands.mkdir()
                    executable(commands / "uname", '#!/bin/sh\nprintf "%s\\n" "' + system + '"\n')
                    executable(commands / "loginctl", '#!/bin/sh\nprintf "Linger=yes\\n"\n')
                    active = mode == "restart-idle-active"
                    if system == "Linux":
                        legacy_file = home / ".config/systemd/user" / (FORMER + "d-node.service")
                        canonical = home / ".config/systemd/user/persona-node.service"
                        legacy_file.parent.mkdir(parents=True)
                        legacy_file.write_text('[Service]\nEnvironment="' + PREFIX + 'HOME=' + str(state) + '"\n')
                        executable(commands / "systemctl",
                                   '#!/bin/sh\nprintf "%s\\n" "$*" >> "$HOME/calls"\n'
                                   'case "$*" in *"is-active"*) exit ' + ('0' if active else '3') + ';; esac\nexit 0\n')
                    else:
                        legacy_file = home / "Library/LaunchAgents" / ("com." + FORMER + ".node.plist")
                        canonical = home / "Library/LaunchAgents/com.persona.node.plist"
                        legacy_file.parent.mkdir(parents=True)
                        legacy_file.write_bytes(plistlib.dumps({"Label": "com." + FORMER + ".node",
                            "EnvironmentVariables": {PREFIX + "HOME": str(state)}}))
                        executable(commands / "launchctl",
                                   '#!/bin/sh\nprintf "%s\\n" "$*" >> "$HOME/calls"\n'
                                   'case "$*" in *"print "*) exit ' + ('0' if active else '1') + ';; esac\nexit 0\n')
                    action = "restart" if mode == "restart" else "restart-idle"
                    env = environment(home, PATH=str(commands) + ":" + os.environ["PATH"])
                    result = subprocess.run([host_bash.bash(), str(ROOT / "scripts/deploy/node-launchd.sh"), action],
                                            env=env, capture_output=True, text=True, timeout=10)
                    self.assertEqual(result.returncode, 0, result.stderr)
                    calls = (home / "calls").read_text()
                    if active:
                        # Active legacy service stays on SIGHUP hot-reload and warns about migration.
                        self.assertTrue(legacy_file.exists())
                        self.assertFalse(canonical.exists())
                        self.assertIn("restarts once no conversation is busy", result.stdout)
                        self.assertIn("node-launchd.sh restart", result.stderr)
                        if system == "Linux":
                            self.assertIn("kill -s HUP --kill-who=main " + FORMER + "d-node.service", calls)
                        else:
                            self.assertIn("kill SIGHUP gui/", calls)
                    else:
                        # restart or inactive restart-idle automatically migrates to the canonical service name.
                        self.assertTrue(canonical.exists())
                        self.assertFalse(os.path.lexists(legacy_file))
                        self.assertIn("migrated", result.stdout)

    def test_install_sh_hub_upgraded_hints_setup_for_legacy_hub_service(self):
        for legacy_present in (True, False):
            with self.subTest(legacy_present=legacy_present), tempfile.TemporaryDirectory() as directory:
                home = Path(directory)
                state = home / ".persona"
                state.mkdir(parents=True)
                (state / "hub.json").write_text('{"token":"fixture-token","database_url":"postgres://fixture@localhost/db"}\n')
                if legacy_present:
                    unit = home / ".config/systemd/user" / (FORMER + "d.service")
                    unit.parent.mkdir(parents=True)
                    unit.write_text('[Service]\nEnvironment="' + PREFIX + 'HOME=' + str(state) + '"\n')
                result = PersonaInstallTests().run_install(home, system='Linux', extra={'PERSONA_ROLE': ''})
                self.assertEqual(result.returncode, 0, result.stderr)
                if legacy_present:
                    self.assertIn('hub setup', result.stdout)
                    self.assertNotIn('systemctl --user restart personad', result.stdout)
                else:
                    self.assertIn('systemctl --user restart personad', result.stdout)

    def test_already_migrated_hub_and_node_self_heal_residual_alias_symlinks_and_legacy_body(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            state = home / "selfheal profile"
            (state / "bin").mkdir(parents=True)
            executable(state / "bin/personad", "#!/bin/sh\nexit 3\n")
            (state / "hub.json").write_text('{"listen":":18660"}')
            unit_dir = home / ".config/systemd/user"
            unit_dir.mkdir(parents=True)

            # Simulate a host already migrated by an earlier migrator: canonical personad.service + personad.socket
            # exist, but legacy alias symlinks remain and the unit body still holds duplicate former HOME env + binary path.
            hub_svc = unit_dir / "personad.service"
            hub_sock = unit_dir / "personad.socket"
            old_hub_svc = unit_dir / (FORMER + "d.service")
            old_hub_sock = unit_dir / (FORMER + "d.socket")
            hub_envfile = home / "hub.env"
            hub_envfile.write_text('SECRET=keep-me\n')
            hub_svc.write_text(
                '[Unit]\nAfter=' + FORMER + 'd.socket\n'
                '[Service]\n'
                'ExecStart="' + str(state / 'bin' / (FORMER + 'd')) + '" hub\n'
                'Environment="PERSONA_HOME=' + str(state) + '"\n'
                'Environment="' + PREFIX + 'HOME=' + str(state) + '"\n'
                'Environment="' + PREFIX + 'HUB_EDGE=0"\n'
                'EnvironmentFile=' + str(hub_envfile) + '\n'
                'Environment=CUSTOM_HUB_VAR=keep\n'
            )
            hub_svc.chmod(0o600)
            hub_sock.write_text('[Socket]\nListenStream=18660\nService=personad.service\n')
            old_hub_svc.symlink_to('personad.service')
            old_hub_sock.symlink_to('personad.socket')
            hub_sibling = unit_dir / "persona-companion.service"
            hub_sibling.write_text('[Unit]\nAfter=' + FORMER + 'd.service\nWants=' + FORMER + 'd.socket\n[Service]\nExecStart=/usr/bin/true\n')
            hub_sibling.chmod(0o600)

            # Likewise for persona-node.service with residual legacy alias symlink and dirty body.
            node_svc = unit_dir / "persona-node.service"
            old_node_svc = unit_dir / (FORMER + "d-node.service")
            node_svc.write_text(
                '[Service]\n'
                'ExecStart="' + str(state / 'bin' / (FORMER + 'd')) + '" node --attach\n'
                'Environment="PERSONA_HOME=' + str(state) + '"\n'
                'Environment="' + PREFIX + 'HOME=' + str(state) + '"\n'
                'Environment=CUSTOM_NODE_VAR=keep\n'
            )
            node_svc.chmod(0o600)
            old_node_svc.symlink_to('persona-node.service')
            node_sibling = unit_dir / "persona-agy8-runtime.service"
            node_sibling.write_text('[Unit]\nAfter=' + FORMER + 'd-node.service\n[Service]\nExecStart=/usr/bin/true\n')
            node_sibling.chmod(0o600)

            commands = home / "commands"
            commands.mkdir()
            executable(commands / "uname", '#!/bin/sh\necho Linux\n')
            executable(commands / "systemctl", '#!/bin/sh\nprintf "%s\\n" "$*" >> "$HOME/calls"\nexit 0\n')
            executable(commands / "loginctl", '#!/bin/sh\nprintf "Linger=yes\\n"\n')
            env = environment(home, PATH=str(commands) + ":" + os.environ["PATH"])

            # Regular hub-systemd.sh deploy run self-heals hub symlinks, sibling deps, and residual unit body.
            hub_res = subprocess.run([host_bash.bash(), str(ROOT / "scripts/deploy/hub-systemd.sh")],
                                     env=env, capture_output=True, text=True, timeout=10)
            self.assertEqual(hub_res.returncode, 0, hub_res.stderr)
            self.assertFalse(os.path.lexists(old_hub_svc))
            self.assertFalse(os.path.lexists(old_hub_sock))
            self.assertIn('After=personad.service', hub_sibling.read_text())
            self.assertIn('Wants=personad.socket', hub_sibling.read_text())
            self.assertEqual(hub_sibling.stat().st_mode & 0o777, 0o600)
            hub_text = hub_svc.read_text()
            self.assertNotIn(PREFIX + 'HOME', hub_text)
            self.assertNotIn(PREFIX + 'HUB_EDGE', hub_text)
            self.assertNotIn('/bin/' + FORMER + 'd', hub_text)
            self.assertEqual(hub_text.count('PERSONA_HOME='), 1)
            self.assertIn('PERSONA_HUB_EDGE=0', hub_text)
            self.assertIn('/bin/personad', hub_text)
            self.assertIn('EnvironmentFile=' + str(hub_envfile), hub_text)
            self.assertIn('CUSTOM_HUB_VAR=keep', hub_text)
            self.assertEqual(hub_svc.stat().st_mode & 0o777, 0o600)

            # Regular node-launchd.sh restart-idle (used by deploy.sh) self-heals node symlink, sibling deps, and residual body.
            node_res = subprocess.run([host_bash.bash(), str(ROOT / "scripts/deploy/node-launchd.sh"), "restart-idle"],
                                      env=env, capture_output=True, text=True, timeout=10)
            self.assertEqual(node_res.returncode, 0, node_res.stderr)
            self.assertFalse(os.path.lexists(old_node_svc))
            self.assertIn('After=persona-node.service', node_sibling.read_text())
            self.assertEqual(node_sibling.stat().st_mode & 0o777, 0o600)
            node_text = node_svc.read_text()
            self.assertNotIn(PREFIX + 'HOME', node_text)
            self.assertNotIn('/bin/' + FORMER + 'd', node_text)
            self.assertEqual(node_text.count('PERSONA_HOME='), 1)
            self.assertIn('/bin/personad', node_text)
            self.assertIn('CUSTOM_NODE_VAR=keep', node_text)
            self.assertEqual(node_svc.stat().st_mode & 0o777, 0o600)

    def test_rendered_installer_carries_credential_free_service_resolver(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            rendered = home / "install.sh"
            identity.render_installer(ROOT / "scripts/deploy/install.sh", rendered, "https://download.example.test/dl")
            text = rendered.read_text()
            self.assertNotIn("@PERSONA_DL@", text)
            self.assertNotIn("IDENTITY_CODE='@PERSONA_IDENTITY@'", text)
            self.assertNotIn(str(ROOT), text)
            subprocess.run(["sh", "-n", str(rendered)], check=True, timeout=5)
            profile = home / "remote service profile"
            unit = home / ".config/systemd/user" / (FORMER + "d.service")
            unit.parent.mkdir(parents=True)
            unit.write_text('[Service]\nEnvironment="' + PREFIX + 'HOME=' + str(profile) + '"\n')
            result = PersonaInstallTests().run_install(home, script=rendered)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertTrue((profile / "bin/personad").is_file())
            self.assertFalse((home / '.persona').exists())

    def test_command_aliases_do_not_loop(self):
        with tempfile.TemporaryDirectory() as directory:
            directory = Path(directory)
            executable(directory / "personad", "#!/bin/sh\nexit 0\n")
            identity.command_aliases(directory)
            identity.command_aliases(directory)
            self.assertEqual(os.readlink(directory / (FORMER + "d")), "personad")
            self.assertTrue(os.path.samefile(directory / "personad", directory / (FORMER + "d")))
    def test_legacy_command_layout_upgrades_without_alias_loops(self):
        for name in ("personad", "persona-link", "personad-wechat", "personad-telegram"):
            with self.subTest(name=name), tempfile.TemporaryDirectory() as temporary:
                directory = Path(temporary)
                legacy = name.replace("personad", FORMER + "d").replace("persona-link", FORMER + "-link")
                old, current = directory / legacy, directory / name
                executable(old, "#!/bin/sh\nexit 0\n")
                current.symlink_to(legacy)
                identity.command_aliases(directory)
                self.assertFalse(old.is_symlink())
                self.assertTrue(current.samefile(old))
                new = directory / (name + ".new")
                executable(new, "#!/bin/sh\nprintf new\n")
                current.unlink()
                new.replace(current)
                identity.command_aliases(directory)
                self.assertFalse(current.is_symlink())
                self.assertEqual(os.readlink(old), name)
                self.assertTrue(old.samefile(current))
                inode = old.lstat().st_ino
                identity.command_aliases(directory)
                self.assertEqual(old.lstat().st_ino, inode)

    def test_install_program_replaces_old_dangling_and_looped_symlinks(self):
        source = (ROOT / "scripts/deploy/deploy.sh").read_text()
        function = source.split("install_program() {", 1)[1].split("\n}\n", 1)[0]
        function = "install_program() {" + function + "\n}\n"
        for mode in ("local", "remote"):
            for layout in ("old", "dangling", "loop"):
                with self.subTest(mode=mode, layout=layout), tempfile.TemporaryDirectory() as temporary:
                    home = Path(temporary)
                    work = home / "server"
                    work.mkdir()
                    (work / "bin").mkdir()
                    scripts = home / "scripts"
                    scripts.mkdir()
                    (scripts / "persona_identity.py").write_bytes((ROOT / "scripts/persona_identity.py").read_bytes())
                    state = home / "state with spaces"
                    binaries = state / "bin"
                    binaries.mkdir(parents=True)
                    current = binaries / "personad-examplechat"
                    old = binaries / (FORMER + "d-examplechat")
                    if layout == "old":
                        executable(old, "#!/bin/sh\nprintf old\n")
                    elif layout == "loop":
                        old.symlink_to(current.name)
                    current.symlink_to(old.name)
                    script = r'''set -eu
LDFLAGS=fixture
TAGS=fixture
PERSONA_HUB_SSH=unused
is_here() { [ "$MODE" = local ]; }
state_root() { printf '%s' "$PERSONA_HOME"; }
go() { printf '#!/bin/sh\nprintf new\n' > bin/personad-examplechat-linux-amd64; chmod 755 bin/personad-examplechat-linux-amd64; }
persona_alias_binaries() { python3 ../scripts/persona_identity.py --alias-binaries "$1"; }
remote_state() { eval "$2"; }
''' + function + 'install_program fixture linux-amd64 personad-examplechat\n'
                    env = environment(home)
                    env.update(MODE=mode, PERSONA_HOME=str(state))
                    result = subprocess.run([host_bash.bash(), "--noprofile", "--norc"], input=script,
                                            cwd=work, env=env, text=True, capture_output=True, timeout=10)
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertFalse(current.is_symlink())
                    self.assertIn("printf new", current.read_text())
                    self.assertEqual(os.readlink(old), current.name)
                    self.assertTrue(old.samefile(current))

    def test_compose_config_offline_uses_one_project_database_and_both_environment_names(self):
        for canonical in (False, True):
            with self.subTest(canonical=canonical), tempfile.TemporaryDirectory() as directory:
                env = {'PATH': os.environ['PATH'], 'HOME': directory,
                       PREFIX + 'IMAGE': 'example.invalid/fixture-old:1', PREFIX + 'DB_PASSWORD': 'old123',
                       PREFIX + 'PUBLIC_URL': 'https://old.example.test', PREFIX + 'PORT': '19060'}
                if os.environ.get('PERSONA_TEST_DOCKER_CONFIG'):
                    env['DOCKER_CONFIG'] = os.environ['PERSONA_TEST_DOCKER_CONFIG']
                skip_without_compose(self, env)
                if canonical:
                    env.update(PERSONA_IMAGE='example.invalid/fixture-new:2', PERSONA_DB_PASSWORD='new456',
                               PERSONA_PUBLIC_URL='https://new.example.test', PERSONA_PORT='19061')
                result = subprocess.run(['docker', 'compose', '-f', str(ROOT / 'deploy/docker/compose.yaml'),
                                         'config', '--format', 'json'], env=env, capture_output=True, text=True, timeout=15)
                self.assertEqual(result.returncode, 0, result.stderr)
                config = json.loads(result.stdout)
                self.assertEqual(config['name'], FORMER)
                edge = config['services']['edge']
                hub = config['services']['hub-blue']
                selected = hub['environment']
                self.assertEqual(selected['PERSONA_DATABASE_URL'], selected[PREFIX + 'DATABASE_URL'])
                self.assertEqual(selected['PERSONA_PUBLIC_URL'], selected[PREFIX + 'PUBLIC_URL'])
                self.assertIn('postgres://' + FORMER + ':' + ('new456' if canonical else 'old123'), selected['PERSONA_DATABASE_URL'])
                self.assertEqual(config['services']['postgres']['environment']['POSTGRES_USER'], FORMER)
                self.assertEqual(config['services']['postgres']['environment']['POSTGRES_DB'], FORMER)
                want_img = 'example.invalid/fixture-new:2' if canonical else 'example.invalid/fixture-old:1'
                self.assertEqual(edge['image'], want_img)
                self.assertEqual(hub['image'], want_img)

    def test_compose_config_needs_one_image_spelling(self):
        for image in ('example.invalid/fixture-new:2', None):
            with self.subTest(image=image), tempfile.TemporaryDirectory() as directory:
                env = {'PATH': os.environ['PATH'], 'HOME': directory,
                       'COMPOSE_PROJECT_NAME': 'persona-test-' + os.urandom(4).hex()}
                if os.environ.get('PERSONA_TEST_DOCKER_CONFIG'):
                    env['DOCKER_CONFIG'] = os.environ['PERSONA_TEST_DOCKER_CONFIG']
                if image:
                    env['PERSONA_IMAGE'] = image
                skip_without_compose(self, env)
                result = subprocess.run(['docker', 'compose', '-f', str(ROOT / 'deploy/docker/compose.yaml'),
                                         'config', '--format', 'json'], env=env, capture_output=True, text=True, timeout=15)
                if image:
                    # The former spelling unset: Compose before 5.0.2 still evaluated a required check inside the default.
                    self.assertEqual(result.returncode, 0, result.stderr)
                    services = json.loads(result.stdout)['services']
                    for name in ('edge', 'hub-blue', 'manager'):
                        self.assertEqual(services[name]['image'], image, name)
                    self.assertEqual(services['hub-blue']['environment']['PERSONA_IMAGE'], image)
                else:
                    self.assertNotEqual(result.returncode, 0, result.stdout)
                    # Compose can report any of the three active consumers first.
                    self.assertRegex(result.stderr, r'"(edge|hub-blue|manager)"')
                    self.assertIn('image', result.stderr)


if __name__ == "__main__":
    unittest.main()
