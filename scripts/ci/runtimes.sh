#!/bin/bash
set -euo pipefail
source "$(dirname "$0")/common.sh"

# Bounded parallel execution for independent runtime and SDK checks, with optional CI sharding.
#
# Optional first argument (or CI_RUNTIMES_SHARD):
#   all                  - run everything (default, local & unsharded callers)
#   antigravity-1        - integrations/antigravity install+check:build + LPT test shard 1/2
#   antigravity-2        - integrations/antigravity install+check:build + LPT test shard 2/2
#   opencode-1           - pinned OpenCode 1.19.6 native contracts (fake model)
#   opencode-2           - pinned OpenCode 2.5.1 native contracts (fake model)
#   sdk-and-integrations - TypeScript SDK + all integrations/* except antigravity
#
# Defaults to 3 concurrent suites in `all` mode, and bounds each package's inner `node --test` worker concurrency
# (`CI_RUNTIMES_TEST_CONCURRENCY`, default 3) so concurrent suites never oversubscribe a runner and starve
# load-sensitive timers (such as rapid SIGTERM startup waits and ACP worker recycle windows).
shard="${1:-${CI_RUNTIMES_SHARD:-all}}"
case "$shard" in
  all|antigravity-1|antigravity-2|opencode-1|opencode-2|sdk-and-integrations)
    ;;
  *)
    printf 'runtimes: unknown shard %s; expected all, antigravity-1, antigravity-2, opencode-1, opencode-2, or sdk-and-integrations\n' "$shard" >&2
    exit 2
    ;;
esac

max_jobs="${CI_RUNTIMES_JOBS:-3}"
test_concurrency="${CI_RUNTIMES_TEST_CONCURRENCY:-3}"
case "$max_jobs" in
  ''|*[!0-9]*|0)
    printf 'runtimes: CI_RUNTIMES_JOBS must be a positive integer; got %s\n' "$max_jobs" >&2
    exit 2
    ;;
esac
case "$test_concurrency" in
  ''|*[!0-9]*|0)
    printf 'runtimes: CI_RUNTIMES_TEST_CONCURRENCY must be a positive integer; got %s\n' "$test_concurrency" >&2
    exit 2
    ;;
esac

# Deterministically partition integrations/antigravity/test/*.test.js into N size-balanced disjoint shards
# using Longest Processing Time first (LPT) over line counts (tie-broken by filename). Every file belongs
# to exactly one shard so the union of antigravity-1 and antigravity-2 is 100% of test/*.test.js.
select_antigravity_shard_files() {
  local shard_index="$1" shard_total="$2"
  python3 - "$shard_index" "$shard_total" <<'PY'
import glob, os, sys

index = int(sys.argv[1])
total = int(sys.argv[2])
if total < 1 or index < 1 or index > total:
    raise SystemExit(f"invalid shard {index}/{total}")

files = sorted(glob.glob("integrations/antigravity/test/*.test.js"))
weighted = []
for path in files:
    rel = os.path.relpath(path, "integrations/antigravity")
    with open(path, "rb") as fh:
        lines = sum(1 for _ in fh)
    weighted.append((lines, rel))

weighted.sort(key=lambda item: (-item[0], item[1]))
loads = [0] * total
buckets = [[] for _ in range(total)]
for lines, rel in weighted:
    target = min(range(total), key=lambda i: (loads[i], i))
    loads[target] += lines
    buckets[target].append(rel)

for rel in sorted(buckets[index - 1]):
    print(rel)
PY
}

# Dedicated single-purpose shards run directly without unneeded installs or extra orchestration.
case "$shard" in
  opencode-1)
    ci_run 'Pinned OpenCode 1.19.6 MCP isolation and policy contracts (fake model)' 600 \
      node scripts/ci/opencode-contract.mjs --version 1.19.6
    exit 0
    ;;
  opencode-2)
    ci_run 'Pinned OpenCode 2.5.1 MCP isolation and policy contracts (fake model)' 600 \
      node scripts/ci/opencode-contract.mjs --version 2.5.1
    exit 0
    ;;
  antigravity-1|antigravity-2)
    shard_num="${shard#antigravity-}"
    ci_run 'Antigravity runtime TypeScript install, typecheck and build check' 300 \
      bash -c 'cd integrations/antigravity && npm ci --no-audit --no-fund && npm run check:build'
    shard_files=()
    while IFS= read -r rel_file; do
      [ -n "$rel_file" ] && shard_files+=("$rel_file")
    done < <(select_antigravity_shard_files "$shard_num" 2)
    if [ "${#shard_files[@]}" -eq 0 ]; then
      printf 'runtimes: antigravity shard %s/2 selected 0 test files\n' "$shard_num" >&2
      exit 1
    fi
    ci_run "integrations/antigravity tests (shard ${shard_num}/2)" 300 \
      bash -c 'cd integrations/antigravity && conc="$1"; shift; node --test "--test-concurrency=$conc" "$@"' \
      bash "$test_concurrency" "${shard_files[@]}"
    exit 0
    ;;
esac

# Remaining modes (`all` and `sdk-and-integrations`) run independent prerequisites and suites concurrently
# with isolated temp logs replayed in deterministic order.
log_dir="$(mktemp -d "${TMPDIR:-/tmp}/persona-ci-runtimes.XXXXXX")"
cleanup() {
  rm -rf "${log_dir:?}"
}
trap cleanup EXIT

run_task() {
  local idx="$1" name="$2" label="$3" timeout="$4"
  shift 4
  local log_file="${log_dir}/${idx}.log"
  local rc_file="${log_dir}/${idx}.rc"
  local rc=0
  ci_run "$label" "$timeout" "$@" >"$log_file" 2>&1 || rc=$?
  printf '%s\n' "$rc" >"$rc_file"
  printf '%s\n' "$name" >"${log_dir}/${idx}.name"
}

# Wait until fewer than max_jobs background jobs are active.
wait_slot() {
  local limit="$1"
  while [ "$(jobs -rp | wc -l | tr -d ' ')" -ge "$limit" ]; do
    sleep 0.1
  done
}

# Phase 1: fast independent installs and build check.
if [ "$shard" = "all" ]; then
  run_task 0 'sdk/ts install' 'TypeScript SDK install' 600 bash -c 'cd sdk/ts && npm ci --no-audit --no-fund' &
  run_task 1 'integrations/antigravity check:build' 'Antigravity runtime TypeScript install, typecheck and build check' 300 bash -c 'cd integrations/antigravity && npm ci --no-audit --no-fund && npm run check:build' &
  wait
  prereq_indices=(0 1)
else
  run_task 0 'sdk/ts install' 'TypeScript SDK install' 600 bash -c 'cd sdk/ts && npm ci --no-audit --no-fund'
  prereq_indices=(0)
fi

prereq_rc=0
for idx in "${prereq_indices[@]}"; do
  cat "${log_dir}/${idx}.log"
  rc="$(cat "${log_dir}/${idx}.rc")"
  if [ "$rc" -ne 0 ] && [ "$prereq_rc" -eq 0 ]; then
    prereq_rc="$rc"
  fi
done
if [ "$prereq_rc" -ne 0 ]; then
  exit "$prereq_rc"
fi

# Phase 2: run every independent suite concurrently with bounded parallelism:
# - TypeScript SDK tests/typecheck/portability
# - Every selected integrations/*/package.json npm test
# - Pinned OpenCode MCP isolation and policy contracts (in `all` mode)
# Every suite runs even when another fails: one red package must not hide results of the suites that follow.
# Each suite writes to its own temp log, replayed in deterministic order; failures are aggregated and exit nonzero.
rm -f "${log_dir:?}"/*.log "${log_dir:?}"/*.rc "${log_dir:?}"/*.name

task_names=()
task_idx=0

launch_suite() {
  local name="$1" label="$2" timeout="$3"
  shift 3
  wait_slot "$max_jobs"
  local idx
  idx="$(printf '%04d' "$task_idx")"
  task_names+=("$name")
  run_task "$idx" "$name" "$label" "$timeout" "$@" &
  task_idx=$((task_idx + 1))
}

# Collect integration directories sorted deterministically.
integration_dirs=()
if [ "$shard" = "all" ] && [ -f "integrations/antigravity/package.json" ]; then
  integration_dirs+=("integrations/antigravity")
fi
for package in integrations/*/package.json; do
  [ -f "$package" ] || continue
  directory="${package%/package.json}"
  if [ "$directory" = "integrations/antigravity" ]; then
    continue
  fi
  integration_dirs+=("$directory")
done

# Schedule long-running suites first to minimize wall-clock critical path.
if [ "$shard" = "all" ]; then
  if [ "${#integration_dirs[@]}" -gt 0 ] && [ "${integration_dirs[0]}" = "integrations/antigravity" ]; then
    launch_suite "integrations/antigravity" "integrations/antigravity tests" 300 bash -c 'cd "$1" && npm test -- "--test-concurrency=$2"' bash "integrations/antigravity" "$test_concurrency"
  fi
  launch_suite "opencode-contract" 'Pinned OpenCode MCP isolation and policy contracts (fake model)' 600 node scripts/ci/opencode-contract.mjs
fi
launch_suite "sdk/ts" 'TypeScript SDK source authoring, portability, types and tests' 600 bash -c 'cd sdk/ts && npm run test:portable && npm run typecheck && bun test'

# Schedule heavier non-antigravity integrations (paseo ~60s, runtime-sdk ~34s, kiro ~24s) ahead of tiny suites.
priority_dirs=("integrations/paseo" "integrations/runtime-sdk" "integrations/kiro")
for pdir in "${priority_dirs[@]}"; do
  for directory in "${integration_dirs[@]}"; do
    if [ "$directory" = "$pdir" ]; then
      launch_suite "$directory" "$directory tests" 300 bash -c 'cd "$1" && npm test -- "--test-concurrency=$2"' bash "$directory" "$test_concurrency"
      break
    fi
  done
done

for directory in "${integration_dirs[@]}"; do
  if [ "$directory" = "integrations/antigravity" ]; then
    continue
  fi
  skip=0
  for pdir in "${priority_dirs[@]}"; do
    if [ "$directory" = "$pdir" ]; then
      skip=1
      break
    fi
  done
  if [ "$skip" -eq 1 ]; then
    continue
  fi
  launch_suite "$directory" "$directory tests" 300 bash -c 'cd "$1" && npm test -- "--test-concurrency=$2"' bash "$directory" "$test_concurrency"
done

wait

# Replay logs in a stable, readable order (sdk/ts, sorted integrations/*, opencode-contract) and aggregate failures.
replay_order=()
find_idx() {
  local target="$1" i
  for ((i = 0; i < ${#task_names[@]}; i++)); do
    if [ "${task_names[$i]}" = "$target" ]; then
      printf '%04d' "$i"
      return 0
    fi
  done
  return 1
}

replay_order+=("$(find_idx "sdk/ts")")
for package in integrations/*/package.json; do
  [ -f "$package" ] || continue
  directory="${package%/package.json}"
  if [ "$shard" != "all" ] && [ "$directory" = "integrations/antigravity" ]; then
    continue
  fi
  replay_order+=("$(find_idx "$directory")")
done
if [ "$shard" = "all" ]; then
  replay_order+=("$(find_idx "opencode-contract")")
fi

failures=()
for idx in "${replay_order[@]}"; do
  cat "${log_dir}/${idx}.log"
  rc="$(cat "${log_dir}/${idx}.rc")"
  if [ "$rc" -ne 0 ]; then
    failures+=("$(cat "${log_dir}/${idx}.name")")
  fi
done

if [ "${#failures[@]}" -gt 0 ]; then
  printf 'runtimes: %d suite(s) failed: %s\n' "${#failures[@]}" "${failures[*]}" >&2
  exit 1
fi
