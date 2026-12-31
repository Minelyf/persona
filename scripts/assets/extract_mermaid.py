#!/usr/bin/env python3
"""Decompress the shared pinned Mermaid bundle (`spec/render/mermaid.min.js.gz`) for client builds.

The repository tracks one gzipped copy of Mermaid 12.3.0 (`spec/render/mermaid.min.js.gz`, ~1.51 MiB)
instead of three 5.28 MiB copies across Apple, Android, and HarmonyOS. Each client build invokes this
script (or an equivalent native task) to materialize the exact SHA-256-verified `mermaid.min.js` into
its build output without network access.

    python3 scripts/assets/extract_mermaid.py --output <path/to/mermaid.min.js>
    python3 scripts/assets/extract_mermaid.py --check
"""
from __future__ import annotations

import argparse
import gzip
import hashlib
import os
from pathlib import Path
import sys
import tempfile


ROOT = Path(__file__).resolve().parents[2]
SOURCE_ARCHIVE = ROOT / "spec/render/mermaid.min.js.gz"
# Keep in sync with scripts/release/check_bundle_privacy.py PUBLIC_JS_SHA256["mermaid.min.js"].
MERMAID_SHA256 = "336df803d87a38b70a01e736e666c8f7601d2ce42f5e47c8fafe5d721074b9a3"


def read_verified_mermaid(archive: Path = SOURCE_ARCHIVE) -> bytes:
    """Decompress archive and verify its exact SHA-256 against the pinned Mermaid 12.3.0 digest."""
    data = gzip.decompress(archive.read_bytes())
    digest = hashlib.sha256(data).hexdigest()
    if digest != MERMAID_SHA256:
        raise ValueError(f"{archive}: expected SHA-256 {MERMAID_SHA256}, got {digest}")
    return data


def write_mermaid(output: Path, archive: Path = SOURCE_ARCHIVE) -> bool:
    """Write verified mermaid.min.js to output atomically; return False if output already matches."""
    if output.is_file() and hashlib.sha256(output.read_bytes()).hexdigest() == MERMAID_SHA256:
        return False
    data = read_verified_mermaid(archive)
    output.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=".mermaid-", suffix=".tmp", dir=str(output.parent))
    try:
        with os.fdopen(fd, "wb") as handle:
            handle.write(data)
        os.replace(tmp_name, output)
    except Exception:
        try:
            os.unlink(tmp_name)
        except OSError:
            pass
        raise
    return True


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", type=Path, default=SOURCE_ARCHIVE, help="path to mermaid.min.js.gz")
    parser.add_argument("--output", type=Path, help="destination path for uncompressed mermaid.min.js")
    parser.add_argument("--check", action="store_true", help="verify the shared archive without writing")
    args = parser.parse_args(argv)
    if args.check:
        read_verified_mermaid(args.source)
        return 0
    if not args.output:
        parser.error("either --output or --check is required")
    write_mermaid(args.output, args.source)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
