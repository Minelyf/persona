#!/usr/bin/env bash
# Host only. No timing thresholds, changes to the normal test run or extra dependency resolution.
set -euo pipefail
cd "$(dirname "$0")/.."
cargo test --locked --offline --release -p persona-core-runtime -p persona-core-ffi \
    --lib --test hotpaths -- hotpaths --ignored --nocapture --test-threads=1
