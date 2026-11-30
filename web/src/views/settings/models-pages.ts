// Settings › Models is four pages, one per layer of execution (docs/assistant/execution-pools.md): what runs by
// default (pools), where models come from (connections), what each computer can run (computers), and one use's own
// model (uses). This file is the tab's URL grammar: which page an address asks for. Which pages a hub has, and so
// which one is shown, is ModelsSettings' to say. No words here, so a link builder can use it off the first screen.

export const MODELS_PAGES = ["pools", "connections", "computers", "uses"] as const;
export type ModelsPage = (typeof MODELS_PAGES)[number];

/** The query parameter that names the page: /settings?tab=models&view=connections. */
export const MODELS_VIEW_PARAM = "view";

export function isModelsPage(v: string | null | undefined): v is ModelsPage {
  return (MODELS_PAGES as readonly string[]).includes(v ?? "");
}

// Every place inside the tab a link or a search result can name: a section's element id, or a group's
// data-settings-group. A link from before the pages (#settings-providers, …) opens the page that holds its section.
const PAGE_OF_ANCHOR: Record<string, ModelsPage> = {
  "settings-execution-pools": "pools",
  "execution-pools": "pools",
  "execution-pool-defaults": "pools",
  "settings-providers": "connections",
  "settings-execution-channels": "connections",
  "execution-channels": "connections",
  "settings-runtimes": "computers",
  "settings-execution-zones": "computers",
  "execution-zones": "computers",
  "settings-model-config": "uses",
  "model-profiles": "uses",
};

/** The page that holds `anchor`; null for a place this file does not know (the shown page stays). */
export function modelsPageOfAnchor(anchor: string): ModelsPage | null {
  return PAGE_OF_ANCHOR[anchor] ?? null;
}

/** The page an address asks for, null when it names none (the hub's first page is shown). An open use (`purpose`)
 *  is on its page whatever else the address says; then the place its fragment names; then a provider to open or to
 *  add (`launcher=`, `add=1`: lib/readiness.ts), which the providers list takes; then the page it names. */
export function requestedModelsPage(search: string, hash: string, purpose: string | null): ModelsPage | null {
  if (purpose) return "uses";
  const anchored = hash.startsWith("#") ? modelsPageOfAnchor(hash.slice(1)) : null;
  if (anchored) return anchored;
  const q = new URLSearchParams(search);
  if (q.get("launcher") || q.get("add") === "1") return "connections";
  const view = q.get(MODELS_VIEW_PARAM);
  return isModelsPage(view) ? view : null;
}

/** The pages a hub has, in order: no Pools before execution pools, no Computers before the execution catalog. */
export function availableModelsPages(has: { pools: boolean; catalog: boolean }): ModelsPage[] {
  return MODELS_PAGES.filter((p) => (p === "pools" ? has.pools : p === "computers" ? has.catalog : true));
}

/** The page to show: the one asked for when the hub has it, else its first. */
export function shownModelsPage(requested: ModelsPage | null, pages: readonly ModelsPage[]): ModelsPage {
  return requested && pages.includes(requested) ? requested : pages[0];
}
