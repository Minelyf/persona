// Every path the Models pages call is one Settings pins to the assistant it shows (#18442): a page that edits the
// chosen assistant's pools never edits the default one's.
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import { ASSISTANT_PREFIXES } from "./assistant-prefixes";

const source = (file: string) => readFileSync(fileURLToPath(new URL(file, import.meta.url)), "utf8");

describe("the assistant-pinned request paths", () => {
  it("cover every route the execution clients call", () => {
    const paths = new Set<string>();
    for (const file of ["../../lib/execution.ts", "../../modules/execution-pools/api.ts"]) {
      for (const m of source(file).matchAll(/api<[^>]*>\(\s*[`"](\/[a-z-]+\/[^`"$?]*)/g)) paths.add(m[1]);
    }
    expect(paths.size).toBeGreaterThan(10);
    for (const path of paths) {
      expect(ASSISTANT_PREFIXES.some((prefix) => path.startsWith(prefix)), path).toBe(true);
    }
  });
});
