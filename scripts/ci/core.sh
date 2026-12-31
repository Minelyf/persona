#!/usr/bin/env bash
# The shared Rust core (native/app-core, docs/plans/plan-rust-core.md): formatting, lints, unit tests, the shared
# fixtures it implements, the generated client codecs up to date, the HarmonyOS binding's lints and notices, and the
# release library. Requires rustup; the pinned toolchain and the HarmonyOS Rust target are installed when missing.
# No private config, SDKs or devices.
# Optional --lane full|host|harmony|release partitions CI into three disjoint parallel jobs while keeping the
# no-argument local invocation identical to --lane full.
set -euo pipefail

usage() {
  printf '%s\n' \
    'Usage: scripts/ci/core.sh [--lane full|host|harmony|release]' \
    '       scripts/ci/core.sh --help'
}

LANE=full
while [[ $# -gt 0 ]]; do
  case $1 in
    --help|-h) usage; exit 0 ;;
    --lane)
      [[ $# -ge 2 ]] || { usage >&2; exit 2; }
      LANE=$2
      shift 2
      ;;
    *) usage >&2; exit 2 ;;
  esac
done
case $LANE in
  full|host|harmony|release) ;;
  *) usage >&2; exit 2 ;;
esac

source "$(dirname "$0")/common.sh"
ci_rust_toolchain
cd "$CI_ROOT/native/app-core"

if [[ $LANE == full || $LANE == host ]]; then
  ci_run 'Rust formatting' 300 cargo fmt --all --check
  ci_run 'Rust lints' 1200 cargo clippy --locked --all-targets -- -D warnings
  ci_run 'Sync driver fixtures and negative checks' 300 cargo test --locked -p persona-core --test sync_driver
  ci_run 'Rust tests and shared fixtures' 1200 cargo test --locked
  ci_run 'Generated codecs up to date' 900 cargo run --locked --quiet -p persona-core-typegen -- --check
fi

if [[ $LANE == full || $LANE == harmony ]]; then
  # The NAPI binding exists only behind the `ohos` feature, which the host build above never compiles. Checking it for
  # the device target needs the Rust target but no SDK: nothing is linked, so OHOS_NDK_HOME (read by napi-build-ohos
  # for its link directories) only has to be set.
  if ! rustup target list --installed | grep -Fx aarch64-unknown-linux-ohos >/dev/null; then
    ci_run 'HarmonyOS Rust target' 600 rustup target add aarch64-unknown-linux-ohos
  fi
  ci_run 'HarmonyOS binding lints' 1200 env OHOS_NDK_HOME="$CI_ROOT/native/app-core/target/no-ohos-sdk" cargo clippy --locked --target aarch64-unknown-linux-ohos -p persona-core-ohos --features ohos -- -D warnings
  # Host cargo check expands napi-derive but never links NAPI. The generator sorts its JSON-lines function records into
  # index.d.ts's stable order, maps Buffer to Uint8Array and rejects error-first / non-Buffer callback signatures.
  ci_run 'HarmonyOS NAPI declarations' 1200 python3 -I scripts/ohos-napi-defs.py --check
  ci_run 'HarmonyOS NAPI declaration tests' 300 python3 -I scripts/test_ohos_napi_defs.py
  # A clean CI checkout has no OHOS package output to compare against. Generate the ignored notice artifacts here; the
  # generator validates every locked public source and fails when a required notice is absent or inconsistent.
  ci_run 'HarmonyOS core licenses' 300 python3 -I scripts/android-licenses.py --workspace . --registry-src "${CARGO_HOME:-$HOME/.cargo}/registry/src" --output "$CI_ROOT/harmony/build/core-licenses" --crate persona-core-ohos --target aarch64-unknown-linux-ohos --features ohos --label HarmonyOS
  # The generated ArkTS codec is otherwise only checked against itself. This replay runs the continuity corpus through
  # the real runtime (persona-core-ohos's registry, the code under the NAPI entry points), with ArkTS encoding the
  # actions and decoding the effects and patches, plus byte-equality samples built independently in Rust. Host evidence
  # only: no NAPI library, HAP or device. The host suite uses Node.js 24 in .github/workflows/core-test.yml.
  bash "$CI_IMPLEMENTATION_ROOT/scripts/ci/harmony-host.sh"
fi

if [[ $LANE == full || $LANE == release ]]; then
  ci_run 'Release library' 1200 cargo build --locked --release -p persona-core-ffi
  ci_run 'Independent C ABI client' 300 bash scripts/test-c-abi.sh
fi
