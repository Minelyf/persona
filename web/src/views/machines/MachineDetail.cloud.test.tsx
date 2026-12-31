// @vitest-environment jsdom
// Reconnect on an offline computer's page (docs/design/machine-cloud-ops.md "The web"): it waits until the bindings are
// read before it chooses between the cloud panel and the plain reconnect, and each press leads to the panel once.
import { act, Fragment, StrictMode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import { resetCloudStore } from "../../lib/cloud-hosts";
import { cloudAccountID, cloudInstanceID, cloudMachineID, cloudProviderID, type CloudBinding } from "../../lib/extension-wire";
import type { MachineSubview } from "../../lib/machine-route";
import type { Machine } from "../../lib/types";

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  const kept = new Map<string, string>();
  g.localStorage = { getItem: (k: string) => kept.get(k) ?? null, setItem: (k: string, v: string) => void kept.set(k, v), removeItem: (k: string) => void kept.delete(k) };
});

const fake = vi.hoisted(() => ({ machines: [] as Machine[] }));
vi.mock("../../lib/store", async (importOriginal) => {
  const real = await importOriginal<typeof import("../../lib/store")>();
  return { ...real, useStore: <T,>(select: (s: ReturnType<typeof real.getState>) => T) => select({ ...real.getState(), loaded: true, machines: fake.machines }) };
});

const { MachineDetail } = await import("./MachineDetail");

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const binding: CloudBinding = { machine_id: cloudMachineID("spot"), extension: "example-cloud", provider: cloudProviderID("main"), account: cloudAccountID("team"), instance: cloudInstanceID("vm-1"), bound_at: "2026-11-01T00:00:00Z", vendor: "examplecloud", state: "stopped" };
const json = (v: unknown, status = 200) => new Response(JSON.stringify(v), { status, headers: { "Content-Type": "application/json" } });
let calls: string[] = [];
let bindings: () => Response | Promise<Response>;
let host: HTMLDivElement;
let root: Root;
const shown = vi.fn();
const flush = async () => {
  for (let i = 0; i < 10; i++) await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
};
const show = async (subview: MachineSubview, Mode: typeof StrictMode | typeof Fragment = Fragment) => {
  act(() => root.render(<Mode><MachineDetail mid="spot" subview={subview} onToggleSidebar={() => {}} /></Mode>));
  await flush();
};
// the section's chunk loads on its own: wait for it (bounded) rather than a fixed number of ticks
const until = async (ok: () => boolean) => {
  for (let i = 0; i < 200 && !ok(); i++) await act(async () => { await new Promise((r) => setTimeout(r, 5)); });
  expect(ok()).toBe(true);
};
const section = () => host.querySelector("[data-testid=cloud-section]");
const press = async () => {
  const button = [...host.querySelectorAll("button")].find((b) => b.textContent === t("machines.reconnect"));
  expect(button).toBeTruthy();
  act(() => button!.click());
  await flush();
};
const reconnects = () => calls.filter((c) => c === "POST /api/v1/machines/spot/reconnect").length;

beforeEach(() => {
  calls = [];
  resetCloudStore();
  bindings = () => json({ bindings: [binding] });
  fake.machines = [{ id: "spot", name: "Spot runner", online: false, kind: "ssh" } as Machine];
  shown.mockClear();
  HTMLElement.prototype.scrollIntoView = function (this: HTMLElement) { if (this.dataset.testid === "cloud-section") shown(); };
  HTMLElement.prototype.scrollTo ??= () => {};
  history.replaceState(null, "", "/machines/spot");
  vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    const { pathname } = new URL(String(input), "http://x");
    calls.push(`${init?.method ?? "GET"} ${pathname}`);
    if (pathname.endsWith("/-/cloud")) return Promise.resolve(json({ providers: [] }));
    if (pathname.endsWith("/-/cloud/bindings")) return Promise.resolve(bindings());
    if (pathname.endsWith("/machines/spot/cloud")) return Promise.resolve(json({ bound: true, binding }));
    return Promise.resolve(json({ error: "not found" }, 404));
  }));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
  resetCloudStore();
});

describe("Reconnect on a computer's page", () => {
  it.each([["linked", [binding]], ["not linked", []]])("waits for the first read of the bindings: %s", async (_, list) => {
    let answer = (_: Response) => {};
    bindings = () => new Promise<Response>((r) => { answer = r; });
    await show("work", StrictMode); // as the app is drawn
    await press();
    expect(reconnects(), "nobody knows yet whether it is rented").toBe(0);
    await act(async () => answer(json({ bindings: list })));
    await flush();
    expect(reconnects()).toBe(list.length ? 0 : 1);
    expect(location.pathname.endsWith("/management")).toBe(list.length > 0);
  });

  it("does not lead anywhere once the page was left", async () => {
    let answer = (_: Response) => {};
    bindings = () => new Promise<Response>((r) => { answer = r; });
    await show("work");
    await press();
    act(() => root.render(null));
    history.replaceState(null, "", "/machines");
    await act(async () => answer(json({ bindings: [binding] })));
    await flush();
    expect(location.pathname).toBe("/machines");
  });

  it("shows the panel once for each press, not again when Management is opened later", async () => {
    await show("work");
    await press();
    await show("management");
    await until(() => !!section());
    await flush();
    expect(shown).toHaveBeenCalledTimes(1);

    await show("work");
    expect(section()).toBeNull();
    await show("management");
    await until(() => !!section());
    await flush();
    expect(shown, "back on the page, nothing was pressed").toHaveBeenCalledTimes(1);

    await press();
    expect(shown, "a new press").toHaveBeenCalledTimes(2);
    await press();
    expect(shown, "and another").toHaveBeenCalledTimes(3);
    expect(reconnects()).toBe(0);
  });
});
