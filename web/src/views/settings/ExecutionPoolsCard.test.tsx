// @vitest-environment jsdom
// Settings › Models › Execution Pools: separate defaults and pools groups, lazy inherited legacy pools,
// default-slot and custom-pool saves with revision checking, routing tests, and clean 404 handling.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n, t } from "../../i18n";
import type { ExecutionPoolCatalogView } from "../../lib/execution-pools";
import { ExecutionPoolsCard } from "./ExecutionPoolsCard";

const toast = vi.hoisted(() => vi.fn());
vi.mock("../../ui/atoms", async (orig) => ({ ...(await orig<typeof import("../../ui/atoms")>()), toast }));
vi.mock("../execution/hooks", () => ({
  useExecutionCatalog: () => ({
    catalog: {
      runtimes: [{ runtime: "claude" }, { runtime: "codex" }],
      channels: [{ name: "gw", display_name: "Team Gateway", kind: "managed", runtimes: ["claude", "codex"] }],
      machines: [{ machine: "m1", online: true, known: true, runtimes: ["claude", "codex"], channels: ["gw", "native:claude"] }],
      aliases: [],
    },
    loading: false,
    error: "",
  }),
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

type Call = { url: string; method: string; body?: Record<string, unknown> };
let calls: Call[];
let poolsStatus: number;
let view: ExecutionPoolCatalogView;
let host: HTMLDivElement;
let root: Root;

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });

const flush = async () => {
  for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); });
};

beforeEach(async () => {
  await initI18n("en");
  toast.mockClear();
  calls = [];
  poolsStatus = 200;
  view = {
    revision: 3,
    default_slots: { chat: "claude-local", agent: "core" },
    pools: [
      {
        id: "claude-local",
        name: "Claude Local",
        kind: "node",
        member_mode: "auto_matching",
        spec: { runtime: "claude", channel: "native:claude", model: "claude-sonnet-4-6" },
        source: "explicit",
        materialized: true,
        ready_machines: ["m1"],
        active_tasks: 0,
        available_slots: -1,
      },
      {
        id: "core",
        name: "Core Tier",
        kind: "node",
        member_mode: "auto_matching",
        spec: { runtime: "claude", channel: "gw", model: "claude-sonnet-4-6" },
        source: "legacy_tier",
        legacy_ref: "tier:core",
        materialized: false,
        ready_machines: ["m1"],
        active_tasks: 0,
        available_slots: -1,
      },
    ],
    rollbacks: [{ revision: 2, at: "2026-11-28T00:00:00Z", action: "save", pool: "claude-local", ids: ["claude-local"] }],
  };
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const call: Call = { url, method: init?.method ?? "GET", body: init?.body ? JSON.parse(String(init.body)) : undefined };
    calls.push(call);
    if (call.method === "GET" && url.endsWith("/execution/pools")) {
      return poolsStatus === 200 ? json(view) : json({ error: "not found" }, poolsStatus);
    }
    if (call.method === "POST" && url.endsWith("/execution/pools/resolve")) {
      return json({
        pool_id: "claude-local",
        kind: "node",
        machine: "m1",
        candidate: 0,
        of: 1,
        spec: { runtime: "claude", channel: "native:claude", model: "claude-sonnet-4-6" },
        reason: "first",
        verdict: { spec: { runtime: "claude", model: "claude-sonnet-4-6" }, level: "allowed", recommended: true },
        active_tasks: 0,
      });
    }
    return json({ ok: true, revision: 4, default_slots: call.body });
  }));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  document.body.innerHTML = "";
  vi.unstubAllGlobals();
});

describe("ExecutionPoolsCard", () => {
  it("hides cleanly and reports older hubs returning 404", async () => {
    poolsStatus = 404;
    const onMissing = vi.fn();
    await act(async () => { root.render(<ExecutionPoolsCard onMissing={onMissing} />); });
    await flush();
    expect(host.textContent).toBe("");
    expect(onMissing).toHaveBeenCalledTimes(1);
  });

  it("renders separate defaults and pools groups without loading topology", async () => {
    await act(async () => { root.render(<ExecutionPoolsCard />); });
    await flush();

    expect(host.querySelector('[data-settings-group="execution-pool-defaults"]')).not.toBeNull();
    expect(host.querySelector('[data-settings-group="execution-pools"]')).not.toBeNull();
    expect(host.querySelector('[data-settings-group="execution-zones"]')).toBeNull();
    expect(host.textContent).not.toContain(t("execution.zones_title"));
    expect(calls.some((c) => c.url.endsWith("/execution/topology"))).toBe(false);
  });

  it("opens model-provider setup from the empty state", async () => {
    view.pools = [];
    const onConnections = vi.fn();
    await act(async () => { root.render(<ExecutionPoolsCard onConnections={onConnections} />); });
    await flush();

    const connectBtn = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.trim() === t("execution.pool_empty_connections"));
    expect(connectBtn).toBeTruthy();
    await act(async () => { connectBtn!.click(); });
    expect(onConnections).toHaveBeenCalledTimes(1);
  });

  it("renders pools, updates default slots, and tests routing", async () => {
    await act(async () => { root.render(<ExecutionPoolsCard />); });
    await flush();
    expect(host.textContent).toContain("Claude Local");
    expect(host.textContent).toContain("Core Tier");
    expect(host.textContent).toContain(t("execution.pool_source_legacy"));

    const chatSelect = host.querySelector(`select[aria-label="${t("execution.pool_slot_chat")}"]`) as HTMLSelectElement;
    expect(chatSelect).toBeTruthy();
    await act(async () => {
      chatSelect.value = "core";
      chatSelect.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await flush();
    const slotCall = calls.find((c) => c.method === "PUT" && c.url.endsWith("/execution/pools/slots"));
    expect(slotCall?.body).toEqual({ chat: "core" });

    const testBtn = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.includes(t("execution.pool_test_resolve")));
    expect(testBtn).toBeTruthy();
    await act(async () => { testBtn!.click(); });
    await flush();
    expect(host.textContent).toContain("m1");
  });

  it("clears a default slot with an empty string without sending the other slots", async () => {
    await act(async () => { root.render(<ExecutionPoolsCard />); });
    await flush();

    const agentSelect = host.querySelector(`select[aria-label="${t("execution.pool_slot_agent")}"]`) as HTMLSelectElement;
    await act(async () => {
      agentSelect.value = "";
      agentSelect.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await flush();

    const slotCall = calls.find((c) => c.method === "PUT" && c.url.endsWith("/execution/pools/slots"));
    expect(slotCall?.body).toEqual({ agent: "" });
  });

  it("preserves candidate speed and permission_mode when editing and saving a pool", async () => {
    view.pools = [
      {
        id: "core",
        name: "Core Tier",
        kind: "node",
        member_mode: "auto_matching",
        spec: { runtime: "claude", channel: "gw", model: "claude-sonnet-4-6" },
        speed: "fast",
        permission_mode: "acceptEdits",
        candidates: [
          {
            spec: { runtime: "claude", channel: "native:claude", model: "claude-sonnet-4-6", effort: "high" },
            launcher: "custom-claude",
            speed: "fast",
            permission_mode: "acceptEdits",
          },
          {
            spec: { runtime: "claude", channel: "gw", model: "claude-sonnet-4-6" },
            launcher: "gw-claude",
            speed: "standard",
            permission_mode: "plan",
          },
        ],
        source: "legacy_tier",
        legacy_ref: "tier:core",
        materialized: false,
        ready_machines: ["m1"],
        active_tasks: 0,
        available_slots: -1,
      },
    ];

    await act(async () => { root.render(<ExecutionPoolsCard />); });
    await flush();

    const nameInput = host.querySelector('input[placeholder="Coding Pool"]') as HTMLInputElement;
    expect(nameInput).toBeTruthy();
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
      setter.call(nameInput, "Core Tier Custom");
      nameInput.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await flush();

    const saveBtn = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.trim() === t("execution.pool_save"));
    expect(saveBtn).toBeTruthy();
    expect((saveBtn as HTMLButtonElement).disabled).toBe(false);
    await act(async () => { saveBtn!.click(); });
    await flush();

    const putCall = calls.find((c) => c.method === "PUT" && c.url.endsWith("/execution/pools/core"));
    expect(putCall).toBeTruthy();
    expect(putCall?.body?.candidates).toEqual([
      {
        spec: { runtime: "claude", channel: "native:claude", model: "claude-sonnet-4-6", effort: "high" },
        launcher: "custom-claude",
        speed: "fast",
        permission_mode: "acceptEdits",
      },
      {
        spec: { runtime: "claude", channel: "gw", model: "claude-sonnet-4-6" },
        launcher: "gw-claude",
        speed: "standard",
        permission_mode: "plan",
      },
    ]);
  });

  it("keeps a route's channel and launcher when the mode it already has is clicked again", async () => {
    view.pools = [
      {
        id: "gw-pool",
        name: "Gateway Pool",
        kind: "node",
        member_mode: "auto_matching",
        candidates: [{ spec: { runtime: "codex", channel: "gw", model: "model-1" }, launcher: "gw-codex" }],
        source: "explicit",
        materialized: true,
        ready_machines: [],
        active_tasks: 0,
        available_slots: -1,
      },
    ];

    await act(async () => { root.render(<ExecutionPoolsCard />); });
    await flush();

    const gatewayBtn = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.trim() === t("execution.pool_mode_gateway"));
    await act(async () => { gatewayBtn!.click(); });
    await flush();
    const nameInput = host.querySelector('input[placeholder="Coding Pool"]') as HTMLInputElement;
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
      setter.call(nameInput, "Renamed Gateway Pool");
      nameInput.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await flush();
    const saveBtn = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.trim() === t("execution.pool_save"));
    await act(async () => { saveBtn!.click(); });
    await flush();

    const putCall = calls.find((c) => c.method === "PUT" && c.url.endsWith("/execution/pools/gw-pool"));
    expect(putCall?.body?.candidates).toEqual([
      { spec: { runtime: "codex", channel: "gw", model: "model-1" }, launcher: "gw-codex" },
    ]);
  });

  it("preserves an API candidate runtime and effort when only the pool name changes", async () => {
    view.pools = [
      {
        id: "api-pool",
        name: "API Pool",
        kind: "api",
        candidates: [
          {
            spec: { runtime: "remote-runtime", channel: "gw", model: "model-1", effort: "high" },
            launcher: "custom-api",
            speed: "fast",
            permission_mode: "plan",
          },
        ],
        source: "explicit",
        materialized: true,
        ready_machines: [],
        active_tasks: 0,
        available_slots: -1,
      },
    ];

    await act(async () => { root.render(<ExecutionPoolsCard />); });
    await flush();

    const nameInput = host.querySelector('input[placeholder="Coding Pool"]') as HTMLInputElement;
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
      setter.call(nameInput, "Renamed API Pool");
      nameInput.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await flush();

    const saveBtn = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.trim() === t("execution.pool_save"));
    await act(async () => { saveBtn!.click(); });
    await flush();

    const putCall = calls.find((c) => c.method === "PUT" && c.url.endsWith("/execution/pools/api-pool"));
    expect(putCall?.body?.candidates).toEqual([
      {
        spec: { runtime: "remote-runtime", channel: "gw", model: "model-1", effort: "high" },
        launcher: "custom-api",
        speed: "fast",
        permission_mode: "plan",
      },
    ]);
  });

  it("gives a new pool with a non-ASCII name an unused id and sends the loaded revision", async () => {
    view.pools = [{ ...view.pools[0], id: "pool", name: "Existing Pool" }];
    await act(async () => { root.render(<ExecutionPoolsCard />); });
    await flush();

    const addBtn = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.includes(t("execution.pool_add")));
    await act(async () => { addBtn!.click(); });
    const nameInput = host.querySelector('input[placeholder="Coding Pool"]') as HTMLInputElement;
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
      setter.call(nameInput, "代码池");
      nameInput.dispatchEvent(new Event("input", { bubbles: true }));
    });
    const saveBtn = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.trim() === t("execution.pool_save"));
    await act(async () => { saveBtn!.click(); });
    await flush();

    const putCall = calls.find((c) => c.method === "PUT" && c.url.includes("/execution/pools/") && !c.url.endsWith("/slots"));
    expect(putCall?.url).toBe("/api/v1/execution/pools/pool-2");
    expect(putCall?.body).toMatchObject({ id: "pool-2", revision: 3 });
  });

  it.each(["slots", "rollback", "resolve"])("never creates a pool with the reserved id %s", async (reserved) => {
    view.pools = [];
    await act(async () => { root.render(<ExecutionPoolsCard />); });
    await flush();

    const addBtn = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.includes(t("execution.pool_add")));
    await act(async () => { addBtn!.click(); });
    const nameInput = host.querySelector('input[placeholder="Coding Pool"]') as HTMLInputElement;
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
      setter.call(nameInput, reserved);
      nameInput.dispatchEvent(new Event("input", { bubbles: true }));
    });
    const saveBtn = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.trim() === t("execution.pool_save"));
    await act(async () => { saveBtn!.click(); });
    await flush();

    const putCall = calls.find((c) => c.method === "PUT" && c.url.includes("/execution/pools/") && !c.url.endsWith("/slots"));
    expect(putCall?.url).toBe(`/api/v1/execution/pools/${reserved}-2`);
  });

  it("refuses to save a new draft whose explicit id already exists", async () => {
    await act(async () => { root.render(<ExecutionPoolsCard />); });
    await flush();

    const addBtn = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.includes(t("execution.pool_add")));
    await act(async () => { addBtn!.click(); });
    const idInput = host.querySelector('input[placeholder="pool"]') as HTMLInputElement;
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
      setter.call(idInput, "core");
      idInput.dispatchEvent(new Event("input", { bubbles: true }));
    });
    const saveBtn = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.trim() === t("execution.pool_save"));
    await act(async () => { saveBtn!.click(); });
    await flush();

    expect(calls.filter((c) => c.method === "PUT" && c.url.includes("/execution/pools/") && !c.url.endsWith("/slots"))).toHaveLength(0);
  });

});
