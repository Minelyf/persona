// @vitest-environment jsdom
// The four dimensions in the UI: a Persona chat's anchored popover opens in model-first view (no centered modal),
// switches in-place to Engine & Channel routes with 4D combination validation, checks the three levels of VerdictNote /
// ExecutionCheck, and restores the last working setup.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n, t } from "../../i18n";
import { anyBlocked, clearExecutionCatalogCache, modelLabel, type CombinationVerdict, type ExecutionCatalog } from "../../lib/execution";
import type { AssistantChat, AssistantSetup } from "../../lib/assistant-models";
import type { AssistantLaunchers, ModelList } from "../../lib/session-models";
import { effortTitle } from "../../lib/session-actions";
import type { ModelPick, Session } from "../../lib/types";
import { ExecutionCheck } from "./ExecutionCheck";
import { VerdictNote } from "./VerdictNote";

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = (q: string) => ({
    matches: q === "(any-pointer: fine)" || q === "(min-width: 768px)",
    media: q,
    addEventListener() {},
    removeEventListener() {},
  });
  Element.prototype.scrollIntoView ??= () => {};
});

const { AssistantModelPanel } = await import("../chat/AssistantModelPanel");

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const allowed = (spec: CombinationVerdict["spec"]): CombinationVerdict => ({ spec, level: "allowed", tier: "native", recommended: true });

const catalog: ExecutionCatalog = {
  runtimes: [
    { runtime: "claude", protocols: ["anthropic_messages"], efforts: ["low", "high"] },
    { runtime: "codex", protocols: ["openai_responses"], efforts: ["low", "high", "xhigh"] },
  ],
  channels: [
    { name: "native:claude", kind: "native", runtimes: ["claude"], models: [{ canonical: "opus", name: "Opus", efforts: ["low", "high"] }] },
    { name: "gw", display_name: "Team gateway", kind: "managed", runtimes: ["claude", "codex"], models: [{ canonical: "m1", name: "Model One", efforts: ["low", "high"] }] },
    { name: "solo", kind: "managed", runtimes: ["claude"], models: [{ canonical: "m9" }] },
  ],
  machines: [{ machine: "mac", name: "Mac", online: true, known: true, runtimes: ["claude", "codex"], channels: ["native:claude", "gw", "solo"] }],
  aliases: [
    { launcher: "claude", spec: { runtime: "claude", channel: "native:claude" } },
    { launcher: "gw-claude", spec: { runtime: "claude", channel: "gw" } },
    { launcher: "gw-codex", spec: { runtime: "codex", channel: "gw" } },
  ],
  verdicts: [
    allowed({ runtime: "claude", channel: "native:claude", model: "opus", effort: "high" }),
    allowed({ runtime: "claude", channel: "native:claude", model: "opus", effort: "low" }),
    allowed({ runtime: "codex", channel: "gw", model: "m1", effort: "high" }),
    { spec: { runtime: "claude", channel: "gw", model: "m1", effort: "high" }, level: "notice", tier: "bridged_experimental", recommended: false },
  ],
};

type Call = { url: string; method: string; body?: Record<string, unknown> };
let calls: Call[];
let validate: (body: Record<string, unknown>) => CombinationVerdict;
let lastGood: unknown;
let restore: () => Response;
const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });

let host: HTMLDivElement;
let root: Root;

let anchorBtn: HTMLButtonElement;

beforeEach(async () => {
  localStorage.clear();
  clearExecutionCatalogCache();
  await initI18n("en");
  calls = [];
  validate = (body) => ({ spec: body.spec as CombinationVerdict["spec"], level: "allowed", recommended: true });
  lastGood = null;
  restore = () => json({ error: "none" }, 404);
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const call: Call = { url, method: init?.method ?? "GET", body: init?.body ? JSON.parse(String(init.body)) : undefined };
    calls.push(call);
    if (url.includes("/execution/validate")) return json(validate(call.body ?? {}));
    if (url.includes("/execution/catalog")) return json(catalog);
    if (url.endsWith("/model/last-good")) return json({ last_good: lastGood });
    if (url.endsWith("/model/restore")) return restore();
    return json({ ok: true });
  }));
  host = document.createElement("div");
  anchorBtn = document.createElement("button");
  anchorBtn.getBoundingClientRect = () => ({ left: 520, right: 640, top: 760, bottom: 790, width: 120, height: 30, x: 520, y: 760, toJSON: () => ({}) });
  document.body.append(anchorBtn, host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  anchorBtn.remove();
  document.body.innerHTML = "";
  vi.unstubAllGlobals();
});

const flush = async () => {
  for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); });
};
/** Past the check's short wait (useVerdict), then its answer. */
const settle = async () => {
  await act(async () => { await new Promise((r) => setTimeout(r, 260)); });
  await flush();
};
const $ = <T extends Element = HTMLElement>(sel: string) => document.querySelector<T>(sel);
const testId = <T extends Element = HTMLElement>(id: string) => $<T>(`[data-testid="${id}"]`);
async function choose(id: string, value: string) {
  await act(async () => {
    const el = testId<HTMLSelectElement>(id)!;
    Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, "value")!.set!.call(el, value);
    el.dispatchEvent(new Event("change", { bubbles: true }));
  });
  await flush();
}
const click = async (el: HTMLElement | null) => {
  await act(async () => el!.click());
  await flush();
};
const session = { machine_id: "mac", session_id: "c1", agent: "claude", launcher: "claude", assistant: true } as Session;

describe("a Persona chat's model panel", () => {
  const launchersInfo: AssistantLaunchers = {
    launchers: [
      { name: "claude", agent: "claude", display_name: "Claude Code" },
      { name: "gw-codex", agent: "codex", display_name: "Codex" },
    ],
    unavailable: [
      { name: "agy", display_name: "Antigravity CLI", kind: "launcher", agent: "agy", code: "not_main_chat", reason: "Antigravity companion is disconnected." },
    ],
  };

  const lists: Record<string, ModelList> = {
    claude: {
      list: {
        agent: "claude",
        models: [
          { id: "opus", name: "Opus", efforts: ["low", "high"], default_effort: "high" },
        ],
      },
      loading: false,
      error: "",
    },
    "gw-codex": {
      list: {
        agent: "codex",
        models: [
          { id: "m1", name: "Model One", efforts: ["high"], default_effort: "high" },
          { id: "gpt-6.2-sol", name: "gpt-6.2-sol", efforts: ["low", "medium", "high", "ultra"], default_effort: "low" },
        ],
      },
      loading: false,
      error: "",
    },
  };

  async function openPanel(props: { kept?: Session; setup?: AssistantSetup; onKeepPick?: (s: Session, p: ModelPick) => Promise<boolean>; onNotice?: () => void } = {}) {
    const onKeepPick = props.onKeepPick ?? vi.fn(async () => true);
    const onClose = vi.fn();
    const s = props.kept ?? session;
    const chat: AssistantChat = { session: s, isMain: true, followsDefault: true, kept: true };
    const setup: AssistantSetup = props.setup ?? { provider: "claude", model: "opus", effort: "high", source: "default" };
    await act(async () => root.render(
      <AssistantModelPanel
        chat={chat}
        mid="mac"
        anchor={anchorBtn}
        onClose={onClose}
        launchersInfo={launchersInfo}
        getModelList={(p) => lists[p] ?? { list: undefined, loading: false, error: "" }}
        setup={setup}
        canSwitch={true}
        typed={true}
        startServiceTier={false}
        supervisionRequired={false}
        quotas={{}}
        getLatestSession={() => s}
        onKeepPick={onKeepPick}
        onDropPick={vi.fn()}
        onNotice={props.onNotice ?? vi.fn()}
        execution={catalog}
      />,
    ));
    await flush();
    return { onKeepPick, onClose };
  }

  it("opens directly in an anchored model-first popover (never a modal) with human model labels and one-click switching", async () => {
    expect(modelLabel(catalog, "gpt-6.2-sol")).toBe("GPT-6.2 Sol");
    await openPanel();
    const panel = $<HTMLElement>("[data-model-panel]")!;
    expect(panel).not.toBeNull();
    expect(panel.getAttribute("data-panel-view")).toBe("models");
    // Unavailable agy is excluded from View 1 models and no extra Use confirmation button is shown.
    expect(panel.textContent).not.toContain("Antigravity CLI");
    expect(panel.textContent).toContain("Opus");
    expect(panel.textContent).toContain("Model One");
    // Same-engine thinking effort switches immediately in one click via level column.
    const lowBtn = $<HTMLElement>('[data-panel-level="low"]')!;
    expect(lowBtn).not.toBeNull();
    await click(lowBtn);
    // Experimental bridge combinations stay out of View 1 recommendations.
    expect(document.body.textContent).not.toContain(t("execution.bridged_experimental"));
  });

  it("toggles in-place to Engine & channel routes view, shows unavailable reasons, and takes alternatives", async () => {
    validate = (body) => {
      const spec = body.spec as CombinationVerdict["spec"];
      return spec.runtime === "agy"
        ? { spec, level: "blocked", recommended: false, reasons: [{ code: "not_assistant_capable", dimension: "runtime", text: "Antigravity cannot run assistant chats." }], alternatives: [{ runtime: "claude", channel: "native:claude", model: "opus", effort: "high" }] }
        : { spec, level: "allowed", recommended: true };
    };
    const agyCatalog: ExecutionCatalog = {
      ...catalog,
      runtimes: [...catalog.runtimes, { runtime: "agy" }],
      aliases: [...catalog.aliases, { launcher: "agy", spec: { runtime: "agy", channel: "native:agy" } }],
    };
    const s = session;
    const onKeepPick = vi.fn(async () => true);
    await act(async () => root.render(
      <AssistantModelPanel
        chat={{ session: s, isMain: true, followsDefault: true, kept: true }}
        mid="mac"
        anchor={anchorBtn}
        onClose={vi.fn()}
        launchersInfo={launchersInfo}
        getModelList={(p) => lists[p] ?? { list: undefined, loading: false, error: "" }}
        setup={{ provider: "claude", model: "opus", effort: "high", source: "default" }}
        canSwitch={true}
        typed={true}
        startServiceTier={false}
        supervisionRequired={false}
        quotas={{}}
        getLatestSession={() => s}
        onKeepPick={onKeepPick}
        onDropPick={vi.fn()}
        onNotice={vi.fn()}
        execution={agyCatalog}
      />,
    ));
    await flush();

    // Switch in-place from models view to 3-column routes view.
    await click($<HTMLElement>("[data-panel-view-toggle]"));
    expect($<HTMLElement>("[data-model-panel]")?.getAttribute("data-panel-view")).toBe("routes");
    const agySide = $<HTMLElement>('[data-panel-side="agy"]')!;
    expect(agySide).not.toBeNull();
    await click(agySide);
    await settle();

    // Shows clear reason once inside VerdictNote plus inline blocked verdict alternative.
    expect($<HTMLElement>("[data-panel-side-note]")).toBeNull();
    expect($<HTMLElement>('[data-verdict="blocked"]')?.textContent).toContain("Antigravity cannot run assistant chats.");
    await click(testId("verdict-alternative-0"));
    expect(onKeepPick).toHaveBeenCalledWith(s, { launcher: "claude", model: "opus", effort: "high" });
  });

  it("brings back the last working setup of a kept chat in one click", async () => {
    lastGood = { spec: { runtime: "claude", channel: "native:claude", model: "opus", effort: "low" }, machine: "mac", at: "2026-11-27T00:00:00Z" };
    restore = () => json({ ok: true, model_pick: { launcher: "claude", model: "opus", effort: "low" }, last_good: lastGood });
    const onNotice = vi.fn();
    const { onClose } = await openPanel({ kept: session, onNotice });
    expect(testId("panel-last-good")?.textContent).toContain(t("execution.last_good", { setup: `Opus · ${effortTitle("low")}` }));
    await click(testId("panel-restore"));
    expect(calls.filter((c) => c.method === "POST" && c.url.endsWith("/assistant/conversations/c1/model/restore"))).toHaveLength(1);
    expect(onNotice).toHaveBeenCalledWith(t("execution.restored"), "ok");
    expect(onClose).toHaveBeenCalled();
  });

  it("hides last-good banner when no restore point differs from current setup", async () => {
    lastGood = { spec: { runtime: "claude", channel: "native:claude", model: "opus", effort: "high" }, machine: "mac", at: "2026-11-27T00:00:00Z" };
    await openPanel({ kept: session });
    expect(testId("panel-last-good")).toBeNull();
  });
});

describe("a combination's three levels", () => {
  it("says nothing when allowed, the hub's words with the bridge's mark on a notice", async () => {
    await act(async () => root.render(<VerdictNote verdict={{ spec: {}, level: "allowed", recommended: true }} />));
    expect(host.textContent).toBe("");
    await act(async () => root.render(
      <VerdictNote verdict={{ spec: {}, level: "notice", tier: "bridged_experimental", recommended: false, reasons: [{ code: "bridged_experimental", text: "Runs through an experimental bridge." }, { code: "effort_clamped", text: "Runs at high." }] }} />,
    ));
    expect($('[data-verdict="notice"]')?.getAttribute("role")).toBe("status");
    expect($("[data-bridged-experimental]")?.textContent).toBe(t("execution.bridged_experimental"));
    expect(host.textContent).toContain("Runs through an experimental bridge.");
    expect(host.textContent).toContain("Runs at high.");
  });

  it("blocks a form's confirm and hands back an alternative as a launcher pick", async () => {
    validate = (body) => {
      const spec = body.spec as CombinationVerdict["spec"];
      return spec.runtime === "codex"
        ? { spec, level: "blocked", recommended: false, reasons: [{ code: "model_not_offered", text: "The channel doesn't offer m9." }], alternatives: [{ runtime: "claude", channel: "gw", model: "m1", effort: "high" }] }
        : { spec, level: "allowed", recommended: true };
    };
    const onBlocked = vi.fn();
    const onPick = vi.fn();
    await act(async () => root.render(
      <ExecutionCheck machine="mac" launcher="gw-codex" model="m9" effort="high" catalog={catalog} scope="form-a" part="cand-1" onBlocked={onBlocked} onPick={onPick} />,
    ));
    await settle();
    expect(calls.filter((c) => c.url.includes("/execution/validate"))[0]?.body).toEqual({ spec: { runtime: "codex", channel: "gw", model: "m9", effort: "high" }, machine: "mac" });
    expect(onBlocked).toHaveBeenLastCalledWith(true);
    expect(anyBlocked("form-a")).toBe(true);
    expect(host.textContent).toContain("The channel doesn't offer m9.");
    await click(testId("verdict-alternative-0"));
    expect(onPick).toHaveBeenCalledWith({ launcher: "gw-claude", runtime: "claude", channel: "gw", model: "m1", effort: "high" });
    // unmounted, the form is no longer held
    act(() => root.render(<></>));
    expect(anyBlocked("form-a")).toBe(false);
  });

  it("picks another route through the engine and channel fields", async () => {
    validate = (body) => ({ spec: body.spec as CombinationVerdict["spec"], level: "allowed", recommended: true });
    const onPick = vi.fn();
    await act(async () => root.render(<ExecutionCheck machine="mac" launcher="claude" model="m1" effort="high" catalog={catalog} onPick={onPick} />));
    await settle();
    expect($('[data-verdict]')).toBeNull();
    await click(testId("execution-route-toggle"));
    expect(testId("route-model")).toBeNull(); // the form's own pickers choose the model and effort
    await choose("route-channel", "gw");
    await settle();
    await click(testId("execution-route-use"));
    expect(onPick).toHaveBeenCalledWith({ launcher: "gw-claude", runtime: "claude", channel: "gw", model: "m1", effort: "high" });
  });

  it("never falls back to the form's launcher for a route no alias runs", async () => {
    validate = (body) => ({ spec: body.spec as CombinationVerdict["spec"], level: "allowed", recommended: true });
    const onPick = vi.fn();
    await act(async () => root.render(<ExecutionCheck machine="mac" launcher="claude" model="m9" catalog={catalog} onPick={onPick} />));
    await settle();
    await click(testId("execution-route-toggle"));
    await choose("route-channel", "solo");
    await settle();
    await click(testId("execution-route-use"));
    expect(onPick).not.toHaveBeenCalled();
  });

  it("checks nothing for a launcher the hub doesn't know as an alias", async () => {
    await act(async () => root.render(<ExecutionCheck machine="mac" launcher="old-wrapper" model="x" catalog={catalog} onPick={vi.fn()} />));
    await settle();
    expect(calls.filter((c) => c.url.includes("/execution/validate"))).toEqual([]);
    expect(testId("execution-route-toggle")).not.toBeNull();
  });
});
