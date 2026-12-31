"""Unit tests for scripts/deploy/prebuilt_artifacts.py and deploy.sh --prebuilt-dir."""
from __future__ import annotations

import hashlib
import importlib.util
import json
from pathlib import Path
import shutil
import stat
import subprocess
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import host_bash  # noqa: E402
sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "test"))
import fake_exe  # noqa: E402

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = Path(__file__).with_name("prebuilt_artifacts.py")
DEPLOY = Path(__file__).with_name("deploy.sh")
BASH = host_bash.bash_path() or "/bin/bash"

spec = importlib.util.spec_from_file_location("prebuilt_artifacts", SCRIPT)
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)

COMMIT = "a" * 40


def make_fake_go(directory: Path, revision: str = COMMIT, modified: str = "false") -> Path:
    return fake_exe.write(
        directory / "go",
        "#!/bin/sh\n"
        'if [ "$1" = version ] && [ "$2" = -m ]; then\n'
        '  printf "binary: go1.27.1\\n"\n'
        f'  printf "\\tbuild\\tvcs.revision={revision}\\n"\n'
        f'  printf "\\tbuild\\tvcs.modified={modified}\\n"\n'
        "  exit 0\n"
        "fi\n"
        'echo "unexpected go invocation: $*" >&2\n'
        "exit 99\n",
    )


def build_fixture_bundle(
    root: Path,
    commit: str = COMMIT,
    binaries: dict[str, bytes] | None = None,
    web_files: dict[str, str] | None = None,
) -> Path:
    bundle = root / "bundle"
    (bundle / "bin").mkdir(parents=True)
    bin_shas: dict[str, str] = {}
    for name, content in (binaries or {"personad-linux-amd64": b"ELF-fixture-binary\n"}).items():
        target = bundle / "bin" / name
        target.write_bytes(content)
        bin_shas[name] = hashlib.sha256(content).hexdigest()
    manifest = {
        "schema_version": 1,
        "commit": commit,
        "version": f"v0.31.0-beta.1-1-g{commit[:9]}-202701010000",
        "binaries": bin_shas,
    }
    if web_files is not None:
        web_dir = bundle / "web" / "dist"
        web_dir.mkdir(parents=True)
        for rel, text in web_files.items():
            path = web_dir / rel
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(text, encoding="utf-8")
        manifest["web_tree_digest"] = mod.tree_digest(web_dir)
    (bundle / "manifest.json").write_text(json.dumps(manifest, indent=2), encoding="utf-8")
    return bundle


class PrebuiltArtifactsTests(unittest.TestCase):
    def test_valid_bundle_stages_binaries_and_web_without_running_go_build(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            fake_go = make_fake_go(root)
            bundle = build_fixture_bundle(
                root,
                binaries={
                    "personad-linux-amd64": b"ELF-personad-ok\n",
                    "persona-manager-linux-amd64": b"ELF-manager-ok\n",
                },
                web_files={"index.html": "<html>ok</html>", "assets/main-12345678.js": "console.log(1);"},
            )
            dest_bin = root / "worktree/server/bin"
            dest_web = root / "worktree/web/dist"
            manifest = mod.stage_bundle(
                bundle_dir=bundle,
                expected_commit=COMMIT,
                required_binaries=["personad-linux-amd64", "persona-manager-linux-amd64"],
                require_web=True,
                dest_bin_dir=dest_bin,
                dest_web_dir=dest_web,
                go_bin=str(fake_go),
            )
            self.assertEqual(manifest["commit"], COMMIT)
            self.assertEqual((dest_bin / "personad-linux-amd64").read_bytes(), b"ELF-personad-ok\n")
            self.assertTrue(bool(stat.S_IMODE((dest_bin / "personad-linux-amd64").stat().st_mode) & 0o111))
            self.assertEqual((dest_web / "index.html").read_text(encoding="utf-8"), "<html>ok</html>")
            self.assertEqual(mod.tree_digest(dest_web), manifest["web_tree_digest"])

    def test_rejects_commit_mismatch(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            fake_go = make_fake_go(root)
            bundle = build_fixture_bundle(root, commit="b" * 40)
            with self.assertRaisesRegex(RuntimeError, "commit mismatch"):
                mod.verify_bundle(bundle, COMMIT, ["personad-linux-amd64"], False, go_bin=str(fake_go))

    def test_rejects_binary_sha256_mismatch(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            fake_go = make_fake_go(root)
            bundle = build_fixture_bundle(root)
            (bundle / "bin/personad-linux-amd64").write_bytes(b"tampered")
            with self.assertRaisesRegex(RuntimeError, "sha256 mismatch"):
                mod.verify_bundle(bundle, COMMIT, ["personad-linux-amd64"], False, go_bin=str(fake_go))

    def test_rejects_vcs_revision_and_dirty_modified(self):
        for rev, mod_flag in (("b" * 40, "false"), (COMMIT, "true")):
            with tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                fake_go = make_fake_go(root, revision=rev, modified=mod_flag)
                bundle = build_fixture_bundle(root)
                with self.assertRaisesRegex(RuntimeError, "vcs provenance"):
                    mod.verify_bundle(bundle, COMMIT, ["personad-linux-amd64"], False, go_bin=str(fake_go))

    def test_rejects_web_digest_mismatch_and_symlinks(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            fake_go = make_fake_go(root)
            bundle = build_fixture_bundle(root, web_files={"index.html": "<html>v1</html>"})
            (bundle / "web/dist/index.html").write_text("<html>tampered</html>", encoding="utf-8")
            with self.assertRaisesRegex(RuntimeError, "tree_digest mismatch"):
                mod.verify_bundle(bundle, COMMIT, [], True, go_bin=str(fake_go))

            (bundle / "web/dist/index.html").write_text("<html>v1</html>", encoding="utf-8")
            (bundle / "web/dist/link").symlink_to(bundle / "web/dist/index.html")
            with self.assertRaisesRegex(RuntimeError, "symlink"):
                mod.verify_bundle(bundle, COMMIT, [], True, go_bin=str(fake_go))

    def test_rejects_symlink_binary_and_missing_required_binary(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            fake_go = make_fake_go(root)
            bundle = build_fixture_bundle(root)
            with self.assertRaisesRegex(RuntimeError, "missing valid sha256"):
                mod.verify_bundle(bundle, COMMIT, ["persona-manager-linux-amd64"], False, go_bin=str(fake_go))

            target = bundle / "bin/personad-linux-amd64"
            real = root / "outside"
            real.write_bytes(target.read_bytes())
            target.unlink()
            target.symlink_to(real)
            with self.assertRaisesRegex(RuntimeError, "missing or not a regular file"):
                mod.verify_bundle(bundle, COMMIT, ["personad-linux-amd64"], False, go_bin=str(fake_go))

    def test_deploy_sh_web_with_prebuilt_dir_skips_npm_build(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            repo = root / "repo"
            (repo / "scripts/deploy").mkdir(parents=True)
            (repo / "web").mkdir(parents=True)
            (repo / "server").mkdir(parents=True)
            for rel in (
                "scripts/deploy/deploy.sh",
                "scripts/deploy/default-branch.sh",
                "scripts/deploy/install.sh",
                "scripts/deploy/prebuilt_artifacts.py",
                "scripts/deploy/web-swap.sh",
                "scripts/persona_identity.py",
                "scripts/persona_config.py",
            ):
                dst = repo / rel
                dst.parent.mkdir(parents=True, exist_ok=True)
                shutil.copy2(ROOT / rel, dst)
            (repo / "web/package.json").write_text('{"name":"web"}\n', encoding="utf-8")
            env_git = {
                "PATH": "/usr/bin:/bin",
                "GIT_AUTHOR_NAME": "Test",
                "GIT_AUTHOR_EMAIL": "test@example.com",
                "GIT_COMMITTER_NAME": "Test",
                "GIT_COMMITTER_EMAIL": "test@example.com",
                "GIT_CONFIG_GLOBAL": "/dev/null",
                "GIT_CONFIG_NOSYSTEM": "1",
            }
            subprocess.check_call(["git", "init", "-q"], cwd=repo, env=env_git)
            subprocess.check_call(["git", "add", "."], cwd=repo, env=env_git)
            subprocess.check_call(["git", "commit", "-q", "-m", "init"], cwd=repo, env=env_git)
            head = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=repo, env=env_git, text=True).strip()

            bundle = build_fixture_bundle(
                root,
                commit=head,
                web_files={"index.html": "<html>prebuilt</html>", "assets/main-abcdef12.js": "ok"},
            )
            state_dir = root / "state"
            state_dir.mkdir()
            hostname = subprocess.check_output(["hostname", "-s"], text=True).strip()
            cfg = root / "config.json"
            cfg.write_text(
                json.dumps(
                    {
                        "hub": {"machine": "local", "url": "http://127.0.0.1:18660"},
                        "machines": [{"id": "local", "ssh": "local", "os": "linux", "arch": "amd64", "hostnames": [hostname]}],
                    }
                ),
                encoding="utf-8",
            )
            # Shadow npm with a trap that fails if deploy.sh attempts a local web build.
            tools = root / "tools"
            tools.mkdir()
            fake_exe.write(
                tools / "npm",
                "#!/bin/sh\necho 'npm should not run with --prebuilt-dir' >&2\nexit 99\n",
            )

            run_env = {
                "PATH": f"{tools}:/usr/local/bin:/usr/bin:/bin",
                "HOME": str(root / "home"),
                "PERSONA_HOME": str(state_dir),
                "PERSONA_CONFIG": str(cfg),
                "PERSONA_OPERATION_DEPLOY_LOCKED": "1",
                "PERSONA_DEPLOY_ANY_COMMIT": "1",
            }
            (root / "home").mkdir()
            proc = subprocess.run(
                [BASH, "scripts/deploy/deploy.sh", "--prebuilt-dir", str(bundle), "web"],
                cwd=repo,
                env=run_env,
                capture_output=True,
                text=True,
                timeout=60,
            )
            self.assertEqual(proc.returncode, 0, msg=proc.stdout + proc.stderr)
            self.assertEqual((state_dir / "web/index.html").read_text(encoding="utf-8"), "<html>prebuilt</html>")
            self.assertEqual(mod.tree_digest(repo / "web/dist"), json.loads((bundle / "manifest.json").read_text())["web_tree_digest"])


if __name__ == "__main__":
    unittest.main()
