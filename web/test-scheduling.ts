import { statSync } from "node:fs";
import { availableParallelism } from "node:os";
import { relative, sep } from "node:path";
import { fileURLToPath } from "node:url";
import type { Plugin } from "vite";

/**
 * The test workers' environment for Node's compile cache (src/test-compile-cache.ts): a directory under
 * node_modules/.cache, or the one the caller already chose. NODE_DISABLE_COMPILE_CACHE=1 still turns it off.
 */
export function testCompileCacheEnv(env: Record<string, string | undefined> = process.env): Record<string, string> {
  return { NODE_COMPILE_CACHE: env.NODE_COMPILE_CACHE || fileURLToPath(new URL("./node_modules/.cache/node-compile-cache", import.meta.url)) };
}

// Every isolated file loads the shared catalog and its own module graph. Spawning one
// process per host CPU makes small runners spend their CPU on initialization and
// scheduling instead of the suite (vitest run --maxWorkers=8 measured in #12458).
export function testWorkers(parallelism = availableParallelism(), configured?: number | string): number | string {
  if (configured !== undefined) return configured;
  return Math.min(8, Math.max(parallelism - 1, 1));
}

// Measured wall-clock duration hints (ms) for the slowest Web Vitest files (#51593).
// Vitest's default BaseSequencer.shard() slices files by SHA-1 hash of path, which placed both
// InterfaceLayoutPage.test.tsx (~86s) and ChatView.send-outcome.test.tsx (~63s) into shard 7/12
// (>2.3x slower than shard 2/12). Deterministic LPT sharding spreads known heavy files across
// separate shards and balances the remaining ~3,600 files by size and TSX/jsdom factor, while
// guaranteeing that the union of shards 1..N is an exact disjoint partition of every discovered file.
const SLOW_TEST_WEIGHT_MS: Record<string, number> = {
  "src/views/settings-v2/InterfaceLayoutPage.test.tsx": 85_700,
  "src/views/chat/ChatView.send-outcome.test.tsx": 63_000,
  "src/views/settings-v2/AutomationPermissionsPages.test.tsx": 38_800,
  "src/views/SidebarTagGroups.test.tsx": 28_400,
  "src/views/Sidebar.waiting-counts.test.tsx": 25_700,
  "src/views/chat/useTranscript.saved-holes.test.tsx": 22_500,
  "src/views/settings-v2/layout-workbench/server-plan-and-timeline-takeover.test.tsx": 20_800,
  "src/views/settings-v2/SkillsAndRepositoriesPages.test.tsx": 18_200,
  "src/views/SidebarCompleteSessions.test.tsx": 17_700,
  "src/views/chat/ChatView.awaiting.test.tsx": 17_600,
  "src/views/settings-v2/layout-workbench/layout-templates.test.tsx": 17_200,
  "src/views/settings-v2/layout-workbench/stable-notices.test.tsx": 16_800,
  "src/views/settings-v2/MemoryPage.test.tsx": 16_300,
  "src/lib/chat-timeline-u7.integration.test.ts": 15_200,
  "src/views/settings-v2/SettingsV2Shell.test.tsx": 14_700,
  "src/views/SidebarOverviewBadge.test.tsx": 14_300,
  "src/views/chat/ChatView.background-group.test.tsx": 13_700,
  "src/ui/extension-content-theme.test.ts": 12_800,
  "src/views/settings-v2/IntelligencePages.test.tsx": 12_700,
  "src/views/chat/sync/sync-scenarios.test.tsx": 12_400,
  "src/views/assistant/DecisionRow.test.tsx": 11_700,
  "src/views/settings-v2/PermissionsPage.test.tsx": 10_800,
  "src/views/chat/ChatView.chrome-renders.test.tsx": 10_800,
  "src/views/chat/Composer.test.tsx": 10_700,
  "src/views/chat/ChatView.background-interrupt.test.tsx": 10_400,
};

function slashPath(p: string): string {
  return p.split(sep).join("/");
}

/** Deterministic positive scheduling weight for a test file (relative POSIX path under web/). */
export function testFileWeight(relPath: string, sizeBytes?: number): number {
  const known = SLOW_TEST_WEIGHT_MS[relPath];
  if (known !== undefined) return known;
  const bytes = sizeBytes ?? 1024;
  // Approximate ms cost from file size: TSX/React suites render DOM trees and transform larger graphs.
  const factor = relPath.endsWith(".tsx") ? 0.14 : 0.055;
  return Math.max(200, Math.round(bytes * factor + 200));
}

export interface ShardableItem {
  key: string;
  weight: number;
}

/**
 * Deterministic LPT (Longest Processing Time first) disjoint partition into `count` shards.
 * Every input item appears in exactly one shard index in 1..count; ties break lexicographically by key.
 */
export function selectWeightedShard<T extends ShardableItem>(items: readonly T[], index: number, count: number): T[] {
  if (!Number.isSafeInteger(index) || !Number.isSafeInteger(count) || index < 1 || count < 1 || index > count) {
    throw new Error(`invalid shard ${index}/${count}`);
  }
  const ordered = [...items].sort((a, b) => (b.weight - a.weight) || (a.key < b.key ? -1 : a.key > b.key ? 1 : 0));
  const loads = new Array<number>(count).fill(0);
  const counts = new Array<number>(count).fill(0);
  const picked: T[] = [];
  const target = index - 1;
  for (const item of ordered) {
    let best = 0;
    for (let i = 1; i < count; i++) {
      if (loads[i]! < loads[best]! || (loads[i] === loads[best] && counts[i]! < counts[best]!)) {
        best = i;
      }
    }
    loads[best] = loads[best]! + item.weight;
    counts[best] = counts[best]! + 1;
    if (best === target) picked.push(item);
  }
  return picked;
}

interface SequencerSpecLike {
  moduleId: string;
  project?: { name?: string; config?: { isolate?: boolean; sequence?: { groupOrder?: number } } };
}

interface SequencerCtxLike {
  config: { root: string; shard?: { index: number; count: number } };
}

/**
 * Vitest TestSequencer that uses deterministic LPT weighted sharding (`shard`) and longest-first execution (`sort`)
 * so the heaviest files start immediately on worker 0 instead of creating a long single-file tail at the end of a shard.
 */
export class WeightedShardSequencer {
  private readonly ctx: SequencerCtxLike;

  constructor(ctx: SequencerCtxLike) {
    this.ctx = ctx;
  }

  private annotate<T extends SequencerSpecLike>(files: readonly T[]): Array<{ spec: T; key: string; weight: number }> {
    const root = this.ctx.config.root;
    return files.map((spec) => {
      const rel = slashPath(relative(root, spec.moduleId));
      let sizeBytes = 1024;
      try {
        sizeBytes = statSync(spec.moduleId).size;
      } catch {
        // Virtual or synthetic test specification; fall back to default size.
      }
      return { spec, key: rel, weight: testFileWeight(rel, sizeBytes) };
    });
  }

  async shard<T extends SequencerSpecLike>(files: T[]): Promise<T[]> {
    const shard = this.ctx.config.shard;
    if (!shard) return [...files];
    return selectWeightedShard(this.annotate(files), shard.index, shard.count).map((entry) => entry.spec);
  }

  async sort<T extends SequencerSpecLike>(files: T[]): Promise<T[]> {
    return this.annotate(files)
      .sort((a, b) => {
        const groupDiff = (a.spec.project?.config?.sequence?.groupOrder ?? 0) - (b.spec.project?.config?.sequence?.groupOrder ?? 0);
        if (groupDiff !== 0) return groupDiff;
        const projA = a.spec.project?.name ?? "";
        const projB = b.spec.project?.name ?? "";
        if (projA !== projB) return projA < projB ? -1 : 1;
        const isoA = Boolean(a.spec.project?.config?.isolate);
        const isoB = Boolean(b.spec.project?.config?.isolate);
        if (isoA !== isoB) return isoA ? -1 : 1;
        return (b.weight - a.weight) || (a.key < b.key ? -1 : a.key > b.key ? 1 : 0);
      })
      .map((entry) => entry.spec);
  }
}

export const testWorkerLimit = (
  parallelism?: number,
  env: Record<string, string | undefined> = process.env,
): Plugin => ({
  name: "persona-test-worker-limit",
  config(config) {
    const patch: { maxWorkers?: number | string; sequence?: { sequencer: typeof WeightedShardSequencer } } = {};
    if (config.test?.maxWorkers === undefined) patch.maxWorkers = testWorkers(parallelism);
    if (config.test?.sequence?.sequencer === undefined && env.PERSONA_WEB_TEST_SHARD) {
      patch.sequence = { sequencer: WeightedShardSequencer };
    }
    if (patch.maxWorkers === undefined && patch.sequence === undefined) return;
    return { test: patch };
  },
});
