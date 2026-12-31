"""Check runtime selection without installing packages or running any suites."""
import json
from pathlib import Path
import re
import subprocess
import sys
import unittest

import yaml

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts/operations"))
import select_green_commit

SHARDS = ["antigravity-1", "antigravity-2", "opencode-1", "opencode-2", "sdk-and-integrations"]


def select(expression, inputs):
    program = f"""
        import {{ antigravityFiles, integrationDirs, selectEngines }} from './scripts/ci/runtime-shards.mjs'
        import {{ readFileSync }} from 'node:fs'
        const inputs = JSON.parse(readFileSync(0, 'utf8'))
        console.log(JSON.stringify({expression}))
    """
    return json.loads(subprocess.check_output(
        ["node", "--input-type=module", "-e", program], input=json.dumps(inputs), cwd=ROOT, text=True, timeout=10,
    ))


class RuntimeShardTests(unittest.TestCase):
    def test_workflow_and_green_selector_require_the_same_five_shards(self):
        workflow = yaml.safe_load((ROOT / ".github/workflows/runtimes-test.yml").read_text())
        job = workflow["jobs"]["runtimes"]
        strategy = job["strategy"]
        self.assertFalse(strategy["fail-fast"])
        self.assertEqual(strategy["max-parallel"], len(SHARDS))
        self.assertEqual(strategy["matrix"]["shard"], SHARDS)
        self.assertEqual(job["env"]["CI_RUNTIME_SHARD"], "${{ matrix.shard }}")
        self.assertEqual(job["steps"][-1]["run"], 'scripts/ci/runtimes.sh "$CI_RUNTIME_SHARD"')
        names = ["runtimes / " + job["name"].replace("${{ matrix.shard }}", shard) for shard in SHARDS]
        self.assertCountEqual(names, [job for job in select_green_commit.REQUIRED_JOBS if job.startswith("runtimes / ")])

    def test_longest_first_with_stable_ties(self):
        files = [{"path": name, "size": size} for name, size in zip("dcba", [1, 4, 4, 7])]
        expression = "['antigravity-1', 'antigravity-2'].map(shard => antigravityFiles(inputs, shard))"
        self.assertEqual(select(expression, files), [["a", "d"], ["b", "c"]])
        self.assertEqual(select(expression, files[::-1]), [["a", "d"], ["b", "c"]])

    def test_all_antigravity_files_run_once(self):
        package = ROOT / "integrations/antigravity"
        self.assertEqual(json.loads((package / "package.json").read_text())["scripts"]["test"],
                         "node --test test/*.test.js")
        files = [{"path": p.name, "size": p.stat().st_size} for p in package.glob("test/*.test.js")]
        groups = select("['antigravity-1', 'antigravity-2'].map(shard => antigravityFiles(inputs, shard))", files)
        self.assertTrue(all(groups))
        self.assertCountEqual(groups[0] + groups[1], [f["path"] for f in files])

    def test_each_pin_has_one_shard_and_default_keeps_both(self):
        contract = (ROOT / "scripts/ci/opencode-contract.mjs").read_text()
        engines = [{"version": version} for version in re.findall(r"\{ version: '([^']+)'", contract)]
        self.assertTrue(engines)
        self.assertEqual(select("selectEngines(inputs)", engines), engines)
        groups = select("['opencode-1', 'opencode-2'].map(shard => selectEngines(inputs, shard))", engines)
        self.assertCountEqual(groups[0] + groups[1], engines)
        for major, group in enumerate(groups, 1):
            self.assertTrue(all(engine["version"].startswith(f"{major}.") for engine in group))

    def test_sdk_shard_includes_new_packages_and_portable_opencode_tests(self):
        packages = sorted(p.relative_to(ROOT).as_posix() for p in ROOT.glob("integrations/*/package.json"))
        packages.append("integrations/future/package.json")
        expected = [p.removesuffix("/package.json") for p in packages]
        self.assertEqual(select("integrationDirs(inputs, 'all')", packages), expected)
        remaining = select("integrationDirs(inputs, 'sdk-and-integrations')", packages)
        self.assertIn("integrations/opencode", remaining)
        self.assertCountEqual(remaining + ["integrations/antigravity"], expected)

    def test_unknown_or_empty_selections_fail(self):
        self.assertTrue(select("""[
            () => selectEngines([{version: '3.0.0'}], 'opencode-1'),
            () => selectEngines([{version: '1.0.0'}], 'opencode-2'),
            () => antigravityFiles([], 'antigravity-1'),
            () => integrationDirs([], 'unknown')
        ].every(fn => { try { fn(); return false } catch { return true } })""", []))


if __name__ == "__main__":
    unittest.main()
