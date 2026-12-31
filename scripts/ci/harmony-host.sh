#!/usr/bin/env bash
# Run the HarmonyOS host suites against the same Rust helper used by the NAPI replay tests.
set -euo pipefail
source "$(dirname "$0")/common.sh"
ci_rust_toolchain
cd "$CI_ROOT/native/app-core"
ci_run 'ArkTS host replay helper' 600 cargo build --locked -p persona-core-ohos --example host_replay
target_dir="$(cd "${CARGO_TARGET_DIR:-target}" && pwd)"
concurrency_args=()
if [ -n "${PERSONA_HARMONY_HOST_CONCURRENCY:-}" ]; then
  [[ $PERSONA_HARMONY_HOST_CONCURRENCY =~ ^[1-9][0-9]*$ ]] || {
    printf 'harmony-host: FAIL PERSONA_HARMONY_HOST_CONCURRENCY must be a positive integer\n' >&2
    exit 2
  }
  concurrency_args=("--test-concurrency=${PERSONA_HARMONY_HOST_CONCURRENCY}")
fi
ci_run 'ArkTS core host tests' 900 env PERSONA_CORE_HOST_REPLAY="$target_dir/debug/examples/host_replay" \
  node --test "${concurrency_args[@]}" --test-timeout=60000 \
  "$CI_ROOT"/harmony/tests/*.test.mjs "$CI_ROOT"/harmony/tests/core-host/*.test.mjs \
  "$CI_ROOT"/harmony/tests/domain/*.test.mjs
