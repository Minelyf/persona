#!/usr/bin/env python3
"""Verify and stage a prebuilt deploy bundle for scripts/deploy/deploy.sh.

A prebuilt bundle directory contains:
  manifest.json   JSON object with:
                    schema_version: 1
                    commit: full lowercase 40- or 64-hex Git commit SHA
                    version: optional built version string (e.g. v0.31.0-beta.1-1-gabcdef0-202701010000)
                    build: optional 12-digit UTC build string or int
                    binaries: { "<filename>": "<64-hex sha256>", ... }
                    web_tree_digest: "<64-hex sha256>" (required when web is staged)
                    web_offsets_relinked: optional bool
  bin/            prebuilt Go executables (regular files, no symlinks)
  web/dist/       prebuilt static web output (regular files, no symlinks)

Verification checks before copying anything into the target worktree:
  1. Reject symlinks anywhere in the bundle directory, bin/, or web/dist/.
  2. Confirm manifest.json commit matches --commit (full lowercase SHA).
  3. Confirm every required binary exists in bin/, is a regular file, matches
     its manifest SHA-256, and reports `vcs.revision == commit` with
     `vcs.modified == false` via `go version -m`.
  4. When --require-web is set, confirm web/dist/index.html exists and
     tree_digest(web/dist) matches manifest.json web_tree_digest (using the
     exact same digest algorithm as scripts/operations/hub_action.py).
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess
import sys

COMMIT_RE = re.compile(r"^[0-9a-f]{40}$|^[0-9a-f]{64}$")
SHA256_RE = re.compile(r"^[0-9a-f]{64}$")
SAFE_BIN_NAME_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]*$")


def sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        while True:
            chunk = handle.read(1024 * 1024)
            if not chunk:
                break
            digest.update(chunk)
    return digest.hexdigest()


def tree_files(root: Path) -> dict[str, bytes]:
    if not root.is_dir() or root.is_symlink():
        raise RuntimeError("web artifact directory is unavailable")
    files: dict[str, bytes] = {}
    for path in sorted(root.rglob("*")):
        if path.is_symlink():
            raise RuntimeError(f"web artifact contains a symlink: {path.relative_to(root).as_posix()}")
        if path.is_file():
            files[path.relative_to(root).as_posix()] = hashlib.sha256(path.read_bytes()).digest()
        elif not path.is_dir():
            raise RuntimeError(f"web artifact contains non-regular entry: {path.relative_to(root).as_posix()}")
    if not files:
        raise RuntimeError("web artifact is empty")
    return files


def tree_digest(root: Path) -> str:
    digest = hashlib.sha256()
    for rel, file_digest in tree_files(root).items():
        digest.update(rel.encode("utf-8") + b"\0")
        digest.update(file_digest)
    return digest.hexdigest()


def vcs_matches(info: str, commit: str) -> bool:
    settings: dict[str, str] = {}
    for line in info.splitlines():
        kind, separator, value = line.strip().partition("\t")
        if kind == "build" and separator:
            key, _, content = value.partition("=")
            settings[key] = content
    return settings.get("vcs.revision") == commit and settings.get("vcs.modified") == "false"


def check_binary_vcs(path: Path, commit: str, go_bin: str = "go") -> None:
    try:
        info = subprocess.check_output([go_bin, "version", "-m", str(path)], text=True, stderr=subprocess.PIPE)
    except (OSError, subprocess.CalledProcessError) as err:
        raise RuntimeError(f"go version -m failed for {path.name}: {err}") from None
    if not vcs_matches(info, commit):
        raise RuntimeError(
            f"binary {path.name} failed vcs provenance check (expected vcs.revision={commit} vcs.modified=false)"
        )


def load_manifest(bundle_dir: Path) -> dict:
    if bundle_dir.is_symlink() or not bundle_dir.is_dir():
        raise RuntimeError(f"prebuilt directory is missing or is a symlink: {bundle_dir}")
    manifest_path = bundle_dir / "manifest.json"
    if manifest_path.is_symlink() or not manifest_path.is_file():
        raise RuntimeError("prebuilt manifest.json is missing or not a regular file")
    try:
        manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
    except (OSError, ValueError) as err:
        raise RuntimeError(f"prebuilt manifest.json is invalid JSON: {err}") from None
    if not isinstance(manifest, dict):
        raise RuntimeError("prebuilt manifest.json must be a JSON object")
    if manifest.get("schema_version") != 1:
        raise RuntimeError(f"unsupported prebuilt manifest schema_version: {manifest.get('schema_version')!r}")
    return manifest


def verify_bundle(
    bundle_dir: Path,
    expected_commit: str,
    required_binaries: list[str],
    require_web: bool,
    go_bin: str = "go",
) -> dict:
    if not COMMIT_RE.fullmatch(expected_commit):
        raise RuntimeError(f"expected commit must be a full lowercase hex SHA: {expected_commit!r}")
    manifest = load_manifest(bundle_dir)
    manifest_commit = manifest.get("commit")
    if manifest_commit != expected_commit:
        raise RuntimeError(
            f"prebuilt manifest commit mismatch: manifest={manifest_commit!r} expected={expected_commit!r}"
        )

    if required_binaries:
        bin_dir = bundle_dir / "bin"
        if bin_dir.is_symlink() or not bin_dir.is_dir():
            raise RuntimeError("prebuilt bin/ directory is missing or is a symlink")
        binaries_map = manifest.get("binaries")
        if not isinstance(binaries_map, dict):
            raise RuntimeError("prebuilt manifest.json binaries field must be an object")
        for name in required_binaries:
            if not SAFE_BIN_NAME_RE.fullmatch(name):
                raise RuntimeError(f"unsafe binary name requested: {name!r}")
            expected_sha = binaries_map.get(name)
            if not isinstance(expected_sha, str) or not SHA256_RE.fullmatch(expected_sha):
                raise RuntimeError(f"prebuilt manifest missing valid sha256 for required binary: {name}")
            candidate = bin_dir / name
            if candidate.is_symlink() or not candidate.is_file():
                raise RuntimeError(f"prebuilt binary missing or not a regular file: {name}")
            actual_sha = sha256_file(candidate)
            if actual_sha != expected_sha:
                raise RuntimeError(
                    f"prebuilt binary sha256 mismatch for {name}: expected={expected_sha} actual={actual_sha}"
                )
            check_binary_vcs(candidate, expected_commit, go_bin=go_bin)

    if require_web:
        web_dir = bundle_dir / "web" / "dist"
        if (bundle_dir / "web").is_symlink() or web_dir.is_symlink() or not web_dir.is_dir():
            raise RuntimeError("prebuilt web/dist directory is missing or is a symlink")
        if (web_dir / "index.html").is_symlink() or not (web_dir / "index.html").is_file():
            raise RuntimeError("prebuilt web/dist/index.html is missing or not a regular file")
        expected_web_digest = manifest.get("web_tree_digest")
        if not isinstance(expected_web_digest, str) or not SHA256_RE.fullmatch(expected_web_digest):
            raise RuntimeError("prebuilt manifest missing valid web_tree_digest")
        actual_web_digest = tree_digest(web_dir)
        if actual_web_digest != expected_web_digest:
            raise RuntimeError(
                f"prebuilt web/dist tree_digest mismatch: expected={expected_web_digest} actual={actual_web_digest}"
            )

    return manifest


def stage_bundle(
    bundle_dir: Path,
    expected_commit: str,
    required_binaries: list[str],
    require_web: bool,
    dest_bin_dir: Path | None,
    dest_web_dir: Path | None,
    go_bin: str = "go",
) -> dict:
    manifest = verify_bundle(
        bundle_dir=bundle_dir,
        expected_commit=expected_commit,
        required_binaries=required_binaries,
        require_web=require_web,
        go_bin=go_bin,
    )

    if required_binaries and dest_bin_dir is not None:
        if dest_bin_dir.is_symlink():
            raise RuntimeError(f"refusing to stage into symlink bin directory: {dest_bin_dir}")
        dest_bin_dir.mkdir(parents=True, exist_ok=True)
        src_bin = bundle_dir / "bin"
        for name in required_binaries:
            dst = dest_bin_dir / name
            if dst.is_symlink():
                raise RuntimeError(f"refusing to overwrite symlink binary: {dst}")
            tmp = dest_bin_dir / f".{name}.prebuilt.tmp.{os.getpid()}"
            try:
                shutil.copy2(src_bin / name, tmp)
                mode = stat.S_IMODE(os.stat(tmp).st_mode)
                os.chmod(tmp, mode | 0o755)
                os.replace(tmp, dst)
            finally:
                tmp.unlink(missing_ok=True)

    if require_web and dest_web_dir is not None:
        if dest_web_dir.is_symlink():
            raise RuntimeError(f"refusing to stage into symlink web directory: {dest_web_dir}")
        dest_web_dir.parent.mkdir(parents=True, exist_ok=True)
        src_web = bundle_dir / "web" / "dist"
        tmp_web = dest_web_dir.parent / f".{dest_web_dir.name}.prebuilt.tmp.{os.getpid()}"
        if tmp_web.exists() or tmp_web.is_symlink():
            shutil.rmtree(tmp_web)
        try:
            shutil.copytree(src_web, tmp_web, symlinks=False)
            if dest_web_dir.exists():
                shutil.rmtree(dest_web_dir)
            os.replace(tmp_web, dest_web_dir)
        finally:
            if tmp_web.exists():
                shutil.rmtree(tmp_web, ignore_errors=True)

    return manifest


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bundle-dir", required=True, type=Path)
    parser.add_argument("--commit", required=True)
    parser.add_argument("--binary", action="append", default=[], dest="binaries")
    parser.add_argument("--require-web", action="store_true")
    parser.add_argument("--dest-bin", type=Path)
    parser.add_argument("--dest-web", type=Path)
    parser.add_argument("--go-bin", default="go")
    args = parser.parse_args(argv)
    try:
        manifest = stage_bundle(
            bundle_dir=args.bundle_dir,
            expected_commit=args.commit,
            required_binaries=args.binaries,
            require_web=args.require_web,
            dest_bin_dir=args.dest_bin,
            dest_web_dir=args.dest_web,
            go_bin=args.go_bin,
        )
    except RuntimeError as err:
        print(f"prebuilt: {err}", file=sys.stderr)
        return 1
    version = manifest.get("version") or ""
    print(f"prebuilt: verified commit={args.commit} binaries={len(args.binaries)} web={args.require_web}"
          + (f" version={version}" if version else ""))
    return 0


if __name__ == "__main__":
    sys.exit(main())
