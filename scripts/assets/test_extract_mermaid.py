"""Checks for the shared compressed Mermaid bundle (`spec/render/mermaid.min.js.gz`) and its three client build hooks."""
from __future__ import annotations

import gzip
import hashlib
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
import yaml


ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts/assets"))
sys.path.insert(0, str(ROOT / "scripts/release"))
import check_bundle_privacy as cbp  # noqa: E402
import extract_mermaid as em  # noqa: E402


class SharedMermaidBundleTests(unittest.TestCase):
    def test_single_compressed_source_and_no_tracked_duplicate_copies(self):
        self.assertTrue(em.SOURCE_ARCHIVE.is_file())
        self.assertEqual(em.MERMAID_SHA256, cbp.PUBLIC_JS_SHA256["mermaid.min.js"])
        tracked = subprocess.check_output(
            ["git", "-C", str(ROOT), "ls-files", "-z"], text=True, timeout=30
        ).split("\0")
        mermaid_files = sorted(p for p in tracked if p.endswith("mermaid.min.js") or p.endswith("mermaid.min.js.gz"))
        self.assertEqual(mermaid_files, ["spec/render/mermaid.min.js.gz"])

    def test_archive_decompresses_to_exact_pinned_digest_and_extracts_idempotently(self):
        with tempfile.TemporaryDirectory(prefix="persona-mermaid-extract-") as tmp:
            out = Path(tmp) / "nested/mermaid.min.js"
            self.assertTrue(em.write_mermaid(out))
            data = out.read_bytes()
            self.assertEqual(hashlib.sha256(data).hexdigest(), cbp.PUBLIC_JS_SHA256["mermaid.min.js"])
            self.assertTrue(cbp.verified_public_js(out, data))
            self.assertFalse(em.write_mermaid(out), "second write should skip when output already matches SHA-256")
            # Corrupted destination must be repaired.
            out.write_bytes(b"corrupted")
            self.assertTrue(em.write_mermaid(out))
            self.assertEqual(hashlib.sha256(out.read_bytes()).hexdigest(), em.MERMAID_SHA256)

    def test_corrupted_archive_fails_closed(self):
        with tempfile.TemporaryDirectory(prefix="persona-mermaid-bad-") as tmp:
            bad = Path(tmp) / "mermaid.min.js.gz"
            bad.write_bytes(gzip.compress(b"not mermaid", compresslevel=9, mtime=0))
            with self.assertRaisesRegex(ValueError, "expected SHA-256"):
                em.read_verified_mermaid(bad)
            out = Path(tmp) / "mermaid.min.js"
            with self.assertRaisesRegex(ValueError, "expected SHA-256"):
                em.write_mermaid(out, bad)
            self.assertFalse(out.exists())

    def test_cli_check_and_output(self):
        with tempfile.TemporaryDirectory(prefix="persona-mermaid-cli-") as tmp:
            out = Path(tmp) / "mermaid.min.js"
            subprocess.run(
                [sys.executable, "-I", str(ROOT / "scripts/assets/extract_mermaid.py"), "--check"],
                check=True, capture_output=True, text=True, timeout=60,
            )
            subprocess.run(
                [sys.executable, "-I", str(ROOT / "scripts/assets/extract_mermaid.py"), "--output", str(out)],
                check=True, capture_output=True, text=True, timeout=60,
            )
            self.assertEqual(hashlib.sha256(out.read_bytes()).hexdigest(), em.MERMAID_SHA256)

    def test_all_three_client_builds_wire_the_shared_mermaid_archive(self):
        # Apple: both Persona (iOS) and PersonaVision (visionOS) extract into their app resource bundle.
        project = yaml.safe_load((ROOT / "apple/project.yml").read_text(encoding="utf-8"))
        for target_name in ("Persona", "PersonaVision"):
            scripts = [s for s in project["targets"][target_name]["postBuildScripts"]
                       if s["name"] == "Extract shared Mermaid bundle"]
            self.assertEqual(len(scripts), 1, target_name)
            script = scripts[0]
            self.assertTrue(script["basedOnDependencyAnalysis"])
            self.assertEqual(script["inputFiles"], ["$(SRCROOT)/../spec/render/mermaid.min.js.gz"])
            self.assertEqual(script["outputFiles"], ["$(TARGET_BUILD_DIR)/$(UNLOCALIZED_RESOURCES_FOLDER_PATH)/mermaid.min.js"])
            self.assertIn("scripts/assets/extract_mermaid.py", script["script"])

        # Android: core:designsystem generates render/mermaid.min.js via AGP generated assets.
        gradle = (ROOT / "android/core/designsystem/build.gradle.kts").read_text(encoding="utf-8")
        self.assertIn("extractSharedMermaidAsset", gradle)
        self.assertIn("../spec/render/mermaid.min.js.gz", gradle)
        self.assertIn(em.MERMAID_SHA256, gradle)
        self.assertIn("variant.sources.assets?.addGeneratedSourceDirectory(extractSharedMermaidAsset)", gradle)

        # HarmonyOS: hvigorfile.ts extracts into git-ignored rawfile/render/mermaid.min.js before build.
        hvigor = (ROOT / "harmony/entry/hvigorfile.ts").read_text(encoding="utf-8")
        self.assertIn("prepareSharedRenderAssets", hvigor)
        self.assertIn("spec/render/mermaid.min.js.gz", hvigor)
        self.assertIn("scripts/assets/extract_mermaid.py", hvigor)
        ignored = subprocess.run(
            ["git", "-C", str(ROOT), "check-ignore", "-q", "harmony/entry/src/main/resources/rawfile/render/mermaid.min.js"]
        )
        self.assertEqual(ignored.returncode, 0, "Harmony extracted mermaid.min.js must be git-ignored")


if __name__ == "__main__":
    unittest.main()
