"""Exercise the base resolver against isolated, local Git histories."""
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))
import paths


def git(repo, *args):
    return subprocess.run(["git", "-C", str(repo), *args], check=True, capture_output=True,
                          text=True, timeout=15).stdout.strip()


class BaseHistoryTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        root = Path(temp.name).resolve()
        self.origin = root / "origin"
        self.mirror = root / "cache.git"
        self.checkout = root / "checkout"
        self.addCleanup(os.chdir, Path.cwd())
        os.chdir(root)
        env = mock.patch.dict(os.environ, GIT_CONFIG_GLOBAL=os.devnull, GIT_ALLOW_PROTOCOL="file",
                              GIT_TEMPLATE_DIR=str(root / "empty"))
        env.start()
        self.addCleanup(env.stop)
        (root / "empty").mkdir()
        fallback = mock.patch.object(paths, "DEFAULT_MIRROR", root / "missing.git")
        fallback.start()
        self.addCleanup(fallback.stop)
        git(root, "init", "-b", "main", "origin")
        git(self.origin, "config", "user.name", "Test")
        git(self.origin, "config", "user.email", "test@example.com")
        self.common = self.commit("common")
        for i in range(5):
            self.main = self.commit(f"main {i}")
        git(root, "clone", "--bare", self.origin.as_uri(), str(self.mirror))
        git(self.origin, "switch", "-c", "feature", self.common)
        self.feature = self.commit("feature")
        git(self.origin, "switch", "--detach", "main")
        git(self.origin, "merge", "--no-ff", "-m", "merge", "feature")
        self.merge = git(self.origin, "rev-parse", "HEAD")

    def commit(self, message):
        git(self.origin, "commit", "--allow-empty", "-m", message)
        return git(self.origin, "rev-parse", "HEAD")

    def clone(self, ref, alternate=False, depth=2):
        git(Path.cwd(), "init", "-b", "test", "checkout")
        os.chdir(self.checkout)
        if alternate:
            objects = self.checkout / ".git/objects"
            relative = os.path.relpath(self.mirror / "objects", objects)
            (objects / "info/alternates").write_text(relative + "\n")
        git(".", "remote", "add", "origin", self.origin.as_uri())
        git(".", "fetch", f"--depth={depth}", "origin", ref)
        git(".", "checkout", "--detach", "FETCH_HEAD")

    def test_mirror_repairs_both_sides_without_fetching_the_pr_merge(self):
        self.clone(self.merge, alternate=True, depth=3)
        self.assertTrue(paths._range_hits_shallow(self.main))
        with mock.patch.object(paths, "_git_fetch", wraps=paths._git_fetch) as fetch:
            self.assertEqual(paths.ensure_base(self.main, full_range=True, fetch_origin_main=True), self.main)
        self.assertEqual(git(".", "rev-parse", "origin/main"), self.main)
        self.assertEqual(set(git(".", "rev-list", f"{self.main}..HEAD").split()), {self.merge, self.feature})
        self.assertFalse(paths._range_hits_shallow(self.main))
        self.assertTrue(fetch.called)
        for call in fetch.call_args_list:
            self.assertNotIn("origin", call.args)
            self.assertNotIn(self.merge, call.args)
            self.assertNotIn(self.feature, call.args)
            self.assertIsNone(call.kwargs["git_filter"])

    def test_default_mirror_fetches_missing_base_and_finds_exact_merge_base(self):
        self.clone(self.feature)
        self.assertIsNone(paths._commit_oid(self.main))
        with mock.patch.object(paths, "DEFAULT_MIRROR", self.mirror), \
             mock.patch.object(paths, "_git_fetch", wraps=paths._git_fetch) as fetch:
            self.assertEqual(paths.ensure_base("origin/main"), self.main)
        self.assertEqual(git(".", "merge-base", "HEAD", "origin/main"), self.common)
        self.assertTrue(fetch.called)
        for call in fetch.call_args_list:
            self.assertIn(str(self.mirror), call.args)

    def test_stale_alternate_cannot_replace_the_current_origin_tip(self):
        git(self.origin, "switch", "main")
        newer = self.commit("newer")
        self.clone(self.feature, alternate=True)
        self.assertEqual(paths.ensure_base("origin/main"), newer)
        self.assertEqual(git(".", "rev-parse", "origin/main"), newer)
        self.assertFalse(paths._is_promisor_repo())

    def test_unavailable_pr_history_still_deepens_from_origin(self):
        self.clone(self.merge, alternate=True)
        with mock.patch.object(paths, "_git_fetch", wraps=paths._git_fetch) as fetch:
            paths.ensure_base(self.main, full_range=True)
        self.assertNotIn("origin", fetch.call_args_list[0].args)
        self.assertIn("origin", fetch.call_args.args)
        self.assertFalse(paths._range_hits_shallow(self.main))
        self.assertEqual(set(git(".", "rev-list", f"{self.main}..HEAD").split()), {self.merge, self.feature})

    def test_explicit_oid_uses_local_cache_without_origin(self):
        self.clone(self.feature)
        git(".", "remote", "remove", "origin")
        with mock.patch.object(paths, "DEFAULT_MIRROR", self.mirror):
            self.assertEqual(paths.ensure_base(self.main), self.main)
        self.assertEqual(git(".", "merge-base", "HEAD", self.main), self.common)

    def test_failed_local_fetch_falls_back_to_origin(self):
        self.clone(self.merge, alternate=True, depth=3)
        original = paths._git_fetch

        def fail_cache_fetch(*args, **kwargs):
            if "origin" not in args:
                raise subprocess.CalledProcessError(1, "git fetch")
            return original(*args, **kwargs)

        with mock.patch.object(paths, "_git_fetch", side_effect=fail_cache_fetch) as fetch:
            paths.ensure_base(self.main, full_range=True)
        self.assertIn(str(self.mirror), fetch.call_args_list[0].args)
        self.assertIn("origin", fetch.call_args.args)
        self.assertFalse(paths._range_hits_shallow(self.main))

    def test_missing_mirror_uses_origin(self):
        self.clone(self.merge)
        with mock.patch.object(paths, "_git_fetch", wraps=paths._git_fetch) as fetch:
            paths.ensure_base(self.main, full_range=True)
        self.assertIn("origin", fetch.call_args.args)
        self.assertFalse(paths._range_hits_shallow(self.main))


if __name__ == "__main__":
    unittest.main()
