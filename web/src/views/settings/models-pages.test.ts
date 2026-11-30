// Settings › Models' pages: which one an address asks for, and which a hub has (#18378).
import { describe, expect, it } from "vitest";
import { takeImportLink } from "../../lib/import-link";
import { MODEL_CONFIG_PATH, PROVIDERS_PATH, providersPath } from "../../lib/readiness";
import { MODELS_VIEW_PARAM, availableModelsPages, modelsPageOfAnchor, requestedModelsPage, shownModelsPage } from "./models-pages";
import { settingsAt } from "./nav";
import { SEARCH_INDEX } from "./search";

const at = (address: string) => {
  const u = new URL(address, "https://hub.example");
  return requestedModelsPage(u.search, u.hash, settingsAt(u.search, u.hash).sub);
};

describe("the page an address asks for", () => {
  it("names none on the plain tab, so the hub's first page is shown", () => {
    expect(at("/settings?tab=models")).toBeNull();
    expect(at("/settings?tab=models&view=nothing")).toBeNull();
  });

  it("opens the page it names", () => {
    for (const page of ["pools", "connections", "computers", "uses"] as const) {
      expect(at(`/settings?tab=models&${MODELS_VIEW_PARAM}=${page}`)).toBe(page);
    }
  });

  it("opens the page that holds a section linked from before the pages", () => {
    expect(at("/settings?tab=models#settings-providers")).toBe("connections");
    expect(at("/settings?tab=models#settings-execution-channels")).toBe("connections");
    expect(at("/settings?tab=models#settings-runtimes")).toBe("computers");
    expect(at("/settings?tab=models#settings-model-config")).toBe("uses");
    expect(at("/settings?tab=model-config")).toBeNull(); // the legacy tab: its section comes from nav.ts
    expect(settingsAt("?tab=model-config").section).toBe("model-config");
    expect(modelsPageOfAnchor(`settings-${settingsAt("?tab=model-config").section}`)).toBe("uses");
  });

  it("opens the new sections' pages and scrolls to them", () => {
    expect(at("/settings?tab=models#settings-execution-pools")).toBe("pools");
    expect(at("/settings?tab=models#settings-execution-zones")).toBe("computers");
    expect(settingsAt("?tab=models", "#settings-execution-pools").section).toBe("execution-pools");
    expect(settingsAt("?tab=models", "#settings-execution-zones").section).toBe("execution-zones");
  });

  it("opens the model configuration for the links that mean the main chat's model", () => {
    // lib/readiness.ts main_chat_model and pick_model, and the launcher note's action (lib/assistant-start.ts)
    expect(at(MODEL_CONFIG_PATH)).toBe("uses");
    expect(MODEL_CONFIG_PATH).toBe("/settings?tab=models#settings-model-config");
  });

  it("keeps an open use on its page whatever else the address says", () => {
    expect(at("/settings?tab=models&purpose=kb")).toBe("uses");
    expect(at("/settings?tab=models&purpose=kb&view=connections#settings-providers")).toBe("uses");
  });

  it("lets the place a fragment names win over a page named beside it", () => {
    expect(at("/settings?tab=models&view=uses#settings-providers")).toBe("connections");
  });

  it("opens the providers for the links that add or open one", () => {
    expect(at(providersPath())).toBe("connections");
    expect(at(providersPath("work-claude"))).toBe("connections");
    expect(at(PROVIDERS_PATH)).toBe("connections");
    // a provider import link, as main.tsx and App.tsx leave the address (lib/import-link.ts)
    expect(at(takeImportLink("https://hub.example/settings?tab=models#import=eyJr")!.rest)).toBe("connections");
    expect(at(takeImportLink("https://hub.example/overview#import=eyJr")!.rest)).toBe("connections");
    expect(at(takeImportLink("https://hub.example/settings?tab=general#import=eyJr")!.rest)).toBe("connections");
  });
});

describe("the pages a hub has", () => {
  it("has all four with pools and the execution catalog", () => {
    expect(availableModelsPages({ pools: true, catalog: true })).toEqual(["pools", "connections", "computers", "uses"]);
  });

  it("opens on the providers without pools, and has no Computers page before the catalog", () => {
    expect(availableModelsPages({ pools: false, catalog: true })).toEqual(["connections", "computers", "uses"]);
    expect(availableModelsPages({ pools: false, catalog: false })).toEqual(["connections", "uses"]);
  });

  it("shows the page asked for when the hub has it, else its first", () => {
    const old = availableModelsPages({ pools: false, catalog: false });
    expect(shownModelsPage(null, old)).toBe("connections");
    expect(shownModelsPage("pools", old)).toBe("connections");
    expect(shownModelsPage("computers", old)).toBe("connections");
    expect(shownModelsPage("uses", old)).toBe("uses");
    const all = availableModelsPages({ pools: true, catalog: true });
    expect(shownModelsPage(null, all)).toBe("pools");
    expect(shownModelsPage("computers", all)).toBe("computers");
  });
});

describe("Settings search inside the tab", () => {
  it("knows the page of every place it lists under Models", () => {
    const anchors = SEARCH_INDEX.filter((g) => g.tab === "models" && g.anchor).map((g) => g.anchor!);
    expect(anchors.length).toBeGreaterThan(0);
    for (const anchor of anchors) expect(modelsPageOfAnchor(anchor), anchor).not.toBeNull();
  });
});
