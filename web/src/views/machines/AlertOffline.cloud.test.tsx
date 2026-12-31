// @vitest-environment jsdom
// The offline sheet's cloud panel (docs/design/machine-cloud-ops.md "The web"): only for a computer bound to an
// instance; power and connection said apart, one primary button that starts and reconnects, three steps that keep a
// failure's reason, and a retry that asks only for what is missing. Without a binding the sheet is as it was, with no
// cloud read of the computer.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import { resetCloudStore } from "../../lib/cloud-hosts";
import { FOLLOW_LIMIT_MS, RECONNECT_WAIT_MS, START_HOLD_MS } from "../../lib/cloud-recovery";
import type { CloudActionKind, CloudBinding, CloudHost, CloudInstanceState, CloudRecovery } from "../../lib/extension-wire";
import { cloudAccountID, cloudInstanceID, cloudMachineID, cloudProviderID } from "../../lib/extension-wire";
import type { Machine } from "../../lib/types";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

const { OfflineSection } = await import("./AlertOffline");
const { RECOVERY_POLL_MS } = await import("./CloudOffline");

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

type Call = { method: string; path: string; body?: unknown };
let calls: Call[] = [];
let routes: Record<string, (body: unknown) => Response | Promise<Response>> = {};
const json = (v: unknown, status = 200) => new Response(JSON.stringify(v), { status, headers: { "Content-Type": "application/json" } });
function fetcher(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), "http://x");
  const method = init?.method ?? "GET";
  const body = init?.body ? JSON.parse(String(init.body)) : undefined;
  calls.push({ method, path: url.pathname, body });
  const route = routes[`${method} ${url.pathname}`];
  return Promise.resolve(route ? route(body) : json({ error: "not found", code: "not_found" }, 404));
}

const spot: Machine = { id: "spot", name: "Spot runner", online: false, kind: "ssh", last_seen: new Date(Date.now() - 3_600_000).toISOString(), error: "dial tcp: i/o timeout" };
const binding: CloudBinding = { machine_id: cloudMachineID("spot"), extension: "example-cloud", provider: cloudProviderID("main"), account: cloudAccountID("team"), instance: cloudInstanceID("vm-1"), bound_at: "2026-11-01T00:00:00Z", vendor: "examplecloud", state: "preempted" };
const host = (actions: CloudActionKind[], state: CloudInstanceState = "preempted"): CloudHost => ({
  extension: "example-cloud", provider: cloudProviderID("main"), provider_name: "Example Cloud", vendor: "examplecloud", machine_id: cloudMachineID("spot"),
  instance: { account: cloudAccountID("team"), id: cloudInstanceID("vm-1"), state, lifecycle: { spot: true } }, actions: actions.map((action) => ({ action, safety: "confirm" })),
});

let el: HTMLDivElement;
let root: Root;
const tick = async (ms = 0) => {
  for (let i = 0; i < 10; i++) await act(async () => { await vi.advanceTimersByTimeAsync(ms / 10); });
};
// the cloud part's chunk loads on its own: wait for it (bounded) rather than a fixed number of ticks
const until = async (ok: () => boolean) => {
  for (let i = 0; i < 200 && !ok(); i++) await tick(10);
  expect(ok()).toBe(true);
};
const $ = (sel: string) => document.body.querySelector<HTMLElement>(sel);
const doButtons = () => [...document.querySelectorAll<HTMLButtonElement>('[data-part="do"] button')].map((b) => b.dataset.testid);

function render(onReconnect = vi.fn(), machine = spot, onHandoff?: () => void) {
  act(() => root.render(<OfflineSection machine={machine} reason="timeout" onReconnect={onReconnect} onRedeploy={() => {}} onHandoff={onHandoff} />));
  return onReconnect;
}

beforeEach(() => {
  calls = [];
  routes = {};
  resetCloudStore();
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
  vi.stubGlobal("fetch", vi.fn(fetcher));
  el = document.createElement("div");
  document.body.append(el);
  root = createRoot(el);
});

afterEach(() => {
  act(() => root.unmount());
  el.remove();
  document.body.innerHTML = "";
  vi.unstubAllGlobals();
  vi.useRealTimers();
  resetCloudStore();
});

describe("the offline sheet with a cloud host", () => {
  it("stays as it was without a binding, and never reads the computer's cloud host", async () => {
    routes["GET /api/v1/extensions/-/cloud"] = () => json({ providers: [] });
    routes["GET /api/v1/extensions/-/cloud/bindings"] = () => json({ bindings: [] });
    render();
    await tick(50);
    expect(doButtons()).toEqual(["reconnect"]);
    expect($("[data-testid=reconnect]")?.className).toContain("bg-ink");
    expect(calls.some((c) => c.path === "/api/v1/machines/spot/cloud")).toBe(false);
  });

  it("waits for the first read of the bindings before Reconnect chooses its way", async () => {
    for (const bindings of [[binding], []]) {
      resetCloudStore();
      let answer = (_: Response) => {};
      routes["GET /api/v1/extensions/-/cloud"] = () => json({ providers: [] });
      routes["GET /api/v1/extensions/-/cloud/bindings"] = () => new Promise<Response>((r) => { answer = r; });
      act(() => root.render(null));
      const onReconnect = render();
      await tick(50);
      await act(async () => { $("[data-testid=reconnect]")!.click(); });
      await tick(50);
      expect(onReconnect, "nobody knows yet whether it is rented").not.toHaveBeenCalled();
      await act(async () => answer(json({ bindings })));
      if (bindings.length) await until(() => !!$("[data-testid=cloud-offline]"));
      await tick(50);
      expect(onReconnect).toHaveBeenCalledTimes(bindings.length ? 0 : 1);
    }
  });

  it("stays as it was on an older hub", async () => {
    render();
    await tick(50);
    expect(doButtons()).toEqual(["reconnect"]);
    expect($("[data-testid=cloud-offline]")).toBeNull();
  });

  const bind = () => {
    routes["GET /api/v1/extensions/-/cloud"] = () => json({ providers: [] });
    routes["GET /api/v1/extensions/-/cloud/bindings"] = () => json({ bindings: [binding] });
  };
  const button = () => $("[data-testid=cloud-recover]") as HTMLButtonElement | null;
  const press = async () => {
    await act(async () => { button()!.click(); });
    await tick(50);
  };
  const steps = () => [...document.querySelectorAll<HTMLElement>("[data-testid=cloud-steps] [data-step]")].map((e) => e.dataset.state);
  const reads = () => calls.filter((c) => c.path === "/api/v1/machines/spot/cloud").length;

  it("starts and reconnects in one press, walks the three steps, and keeps going after a failed poll", async () => {
    let recovery: CloudRecovery | undefined;
    let fail = false;
    bind();
    routes["GET /api/v1/machines/spot/cloud"] = () => fail
      ? json({ error: "The provider didn't answer in time.", code: "deadline" }, 504)
      : json({ bound: true, binding, host: host(recovery ? [] : ["start"], recovery?.phase === "starting" ? "starting" : recovery ? "running" : "preempted"), recovery });
    routes["POST /api/v1/machines/spot/cloud/actions"] = () => {
      recovery = { phase: "starting", started_at: new Date().toISOString() };
      return json({ status: "accepted", recovery }, 202);
    };
    render();
    await until(() => !!button());
    expect(doButtons()).toEqual(["cloud-recover"]);
    expect(button()?.textContent).toBe(t("machines-cloud.start_reconnect"));
    expect($("[data-testid=cloud-power]")?.textContent).toContain(t("machines-cloud.state_preempted"));
    expect($("[data-testid=cloud-connection]")?.textContent).toContain(t("machines.offline"));
    expect($("[data-testid=cloud-quota]")?.textContent).toContain(t("machines-cloud.note_spot"));
    expect(steps()).toEqual(["todo", "todo", "todo"]);
    await press();
    expect(calls.filter((c) => c.method === "POST").map((c) => c.body)).toEqual([{ action: "start", confirm: true, reconnect: true }]);
    expect(steps()).toEqual(["done", "current", "todo"]);
    expect(button()?.disabled).toBe(true);
    const before = reads();
    fail = true;
    await tick(RECOVERY_POLL_MS + 50);
    expect(reads()).toBe(before + 1);
    expect(steps(), "a failed poll keeps the steps").toEqual(["done", "current", "todo"]);
    fail = false;
    recovery = { ...recovery!, phase: "reconnecting" };
    await tick(RECOVERY_POLL_MS + 50);
    expect(steps()).toEqual(["done", "done", "current"]);
    expect($("[data-testid=cloud-power]")?.textContent).toContain(t("machines-cloud.state_running"));
    expect($("[data-testid=cloud-connection]")?.textContent, "running is not connected").toContain(t("machines.offline"));
    render(vi.fn(), { ...spot, online: true });
    await tick(50);
    expect(steps()).toEqual(["done", "done", "done"]);
    expect(button()).toBeNull();
  });

  it("says why the start was refused and starts again on the same button", async () => {
    let refused = true;
    bind();
    routes["GET /api/v1/machines/spot/cloud"] = () => json({ bound: true, binding, host: host(["start"]) });
    routes["POST /api/v1/machines/spot/cloud/actions"] = () => refused
      ? json({ error: "No capacity for this spot server now.", code: "capacity", detail: "try later" }, 503)
      : json({ status: "accepted", recovery: { phase: "starting", started_at: new Date().toISOString() } }, 202);
    render();
    await until(() => !!button());
    await press();
    expect(steps()).toEqual(["failed", "todo", "todo"]);
    expect($("[data-testid=cloud-why]")?.textContent).toBe("No capacity for this spot server now.try later");
    expect(button()?.textContent).toBe(t("machines-cloud.retry_start"));
    refused = false;
    await press();
    expect(steps()).toEqual(["done", "current", "todo"]);
  });

  it("follows a start past the hub's own 5 minutes, connects by itself once it runs, and never leaves a dead button", async () => {
    let state: CloudInstanceState = "preempted";
    let recovery: CloudRecovery | undefined;
    bind();
    routes["GET /api/v1/machines/spot/cloud"] = () => json({ bound: true, binding, host: host(state === "preempted" ? ["start"] : [], state), recovery });
    routes["POST /api/v1/machines/spot/reconnect"] = () => json({ ok: true });
    routes["POST /api/v1/machines/spot/cloud/actions"] = () => {
      state = "starting";
      recovery = { phase: "starting", started_at: new Date().toISOString() };
      return json({ status: "accepted", recovery }, 202);
    };
    render();
    await until(() => !!button());
    await press();
    await tick(5 * 60_000);
    recovery = { ...recovery!, phase: "failed", error: "The server didn't start in time." };
    await tick(RECOVERY_POLL_MS * 2);
    expect(steps(), "slow, not failed").toEqual(["done", "current", "todo"]);
    expect($("[data-testid=cloud-next-line]")?.textContent).toContain(t("machines-cloud.next_slow", { machine: spot.name }));
    await tick(FOLLOW_LIMIT_MS);
    expect(button()?.textContent, "past the limit there is something to press").toBe(t("machines-cloud.check_again"));
    expect(button()?.disabled).toBe(false);
    const before = reads();
    await tick(60_000);
    expect(reads(), "and nothing is asked meanwhile").toBe(before);
    await press();
    expect($("[data-testid=cloud-next]")?.dataset.next).toBe("wait");
    state = "running";
    await tick(RECOVERY_POLL_MS * 2);
    expect(steps()).toEqual(["done", "done", "current"]);
    expect(calls.filter((c) => c.path === "/api/v1/machines/spot/reconnect").length).toBe(1);
  });

  it("offers no hand-off for a server its provider can't find, and does not take a missing extension for that", async () => {
    const problem = { extension: "example-cloud", provider: "main", provider_name: "Example Cloud", code: "not_found", error: "Not here." };
    for (const installed of [true, false]) {
      resetCloudStore();
      bind();
      if (installed) routes["GET /api/v1/extensions/-/cloud"] = () => json({ providers: [{ extension: "example-cloud", id: "main", name: "Example Cloud", vendor: "examplecloud" }] });
      routes["GET /api/v1/machines/spot/cloud"] = () => json({ bound: true, binding, problem });
      act(() => root.render(null));
      render(vi.fn(), spot, () => {});
      await until(() => !!$("[data-testid=cloud-next-line]"));
      expect(!!$("[data-testid=handoff]"), `installed ${installed}`).toBe(!installed);
      expect($("[data-testid=cloud-next-line]")?.textContent).toContain(t(installed ? "machines-cloud.next_missing" : "machines-cloud.next_problem", { machine: spot.name }));
      expect(button()?.textContent).toBe(t("machines-cloud.check_again"));
    }
  });

  it("keeps a failed reconnect's reason only while it holds, though the state was unknown when it was tried", async () => {
    let state: CloudInstanceState = "unknown";
    bind();
    routes["GET /api/v1/machines/spot/cloud"] = () => json({ bound: true, binding, host: host([], state) });
    routes["POST /api/v1/machines/spot/reconnect"] = () => json({ error: "No way in." }, 502);
    render();
    await until(() => !!button());
    await act(async () => { $("[data-testid=cloud-connect]")!.click(); });
    await tick(50);
    expect($("[data-testid=cloud-why]")?.textContent).toContain("No way in.");
    state = "starting";
    await press();
    expect(steps(), "no failure beside the waiting button").toEqual(["done", "current", "todo"]);
    expect(button()?.disabled).toBe(true);
    await tick(FOLLOW_LIMIT_MS + 60_000);
    expect(button()?.textContent, "and the wait has its end").toBe(t("machines-cloud.check_again"));
    const before = reads();
    await tick(60_000);
    expect(reads()).toBe(before);
  });

  it("still says why a start was refused when the state can't be read afterwards", async () => {
    let asked = false;
    bind();
    routes["GET /api/v1/machines/spot/cloud"] = () => json({ bound: true, binding, host: host(asked ? [] : ["start"], asked ? "unknown" : "stopped") });
    routes["POST /api/v1/machines/spot/cloud/actions"] = () => {
      asked = true;
      return json({ error: "No capacity now.", code: "capacity", detail: "try later" }, 503);
    };
    render();
    await until(() => !!button());
    await press();
    expect($("[data-testid=cloud-next]")?.dataset.next).toBe("check");
    expect($("[data-testid=cloud-why]")?.textContent).toBe("No capacity now.try later");
  });

  it("looks a few times after a lost answer, never asks for a second start, and gives up in the end", async () => {
    for (const starts of [true, false]) {
      let state: CloudInstanceState = "stopped";
      let looks = -1;
      calls = [];
      bind();
      routes["GET /api/v1/machines/spot/cloud"] = () => {
        if (looks >= 0 && ++looks === 3 && starts) state = "starting";
        return json({ bound: true, binding, host: host(state === "stopped" ? ["start"] : [], state) });
      };
      routes["POST /api/v1/machines/spot/cloud/actions"] = () => {
        looks = 0;
        return json({ error: "Too slow.", code: "deadline" }, 504);
      };
      act(() => root.render(null));
      render();
      await until(() => !!button());
      await press();
      expect(steps(), "not failed on the first look").toEqual(["current", "todo", "todo"]);
      await tick(30_000);
      expect(steps()).toEqual(starts ? ["done", "current", "todo"] : ["failed", "todo", "todo"]);
      expect(calls.filter((c) => c.method === "POST").length).toBe(1);
      if (starts) continue;
      const before = reads();
      await tick(60_000);
      expect(reads(), "bounded").toBe(before);
    }
  });

  it("gives an accepted start a moment to show, then says that the server did not start", async () => {
    bind();
    let recovery: CloudRecovery | undefined;
    routes["GET /api/v1/machines/spot/cloud"] = () => json({ bound: true, binding, host: host(["start"]), recovery });
    routes["POST /api/v1/machines/spot/cloud/actions"] = () => {
      recovery = { phase: "starting", started_at: new Date().toISOString() };
      return json({ status: "accepted", recovery }, 202);
    };
    render();
    await until(() => !!button());
    await press();
    await tick(START_HOLD_MS - 5_000);
    expect(steps()).toEqual(["done", "current", "todo"]);
    await tick(10_000);
    expect(steps()).toEqual(["done", "failed", "todo"]);
    expect($("[data-testid=cloud-why]")?.textContent).toContain(t("machines-cloud.start_fell"));
    expect(button()?.disabled).toBe(false);
  });

  it("when the server runs but never connected, says so and retries only the connection", async () => {
    bind();
    routes["GET /api/v1/machines/spot/cloud"] = () => json({ bound: true, binding, host: host(["stop"], "running"), recovery: { phase: "failed", started_at: "2126-01-01T00:00:00Z", error: "It did not come back online." } });
    routes["POST /api/v1/machines/spot/reconnect"] = () => json({ ok: true });
    render();
    await until(() => !!button());
    expect(steps()).toEqual(["done", "done", "failed"]);
    expect($("[data-testid=cloud-why]")?.textContent).toBe("It did not come back online.");
    // reached at an address (ssh), it has no Persona Link to look at; one that connects by itself has
    expect($("[data-testid=cloud-next-line]")?.textContent).toContain(t("machines-cloud.next_connect", { machine: spot.name }));
    expect($("[data-testid=cloud-next-line]")?.textContent).not.toContain("Persona Link");
    render(undefined, { ...spot, kind: "link" });
    expect($("[data-testid=cloud-next-line]")?.textContent).toContain(t("machines-cloud.next_link", { machine: spot.name }));
    render();
    await press();
    expect(calls.filter((c) => c.method === "POST").map((c) => c.path)).toEqual(["/api/v1/machines/spot/reconnect"]);
    expect(steps()).toEqual(["done", "done", "current"]);
    await tick(RECONNECT_WAIT_MS + 100);
    expect(steps()).toEqual(["done", "done", "failed"]);
    expect(button()?.textContent).toBe(t("machines-cloud.retry_connect"));
  });

  it("writes unknown where nobody can say, and checks again instead of guessing", async () => {
    bind();
    routes["GET /api/v1/machines/spot/cloud"] = () => json({ bound: true, binding: { ...binding, state: "running" }, problem: { extension: "example-cloud", provider: "main", provider_name: "Example Cloud", code: "provider_off", error: "It is off." } });
    render();
    await until(() => !!button());
    expect($("[data-testid=cloud-power]")?.textContent, "never the binding's old state").toBe(t("machines-cloud.power") + t("machines-cloud.state_unknown"));
    expect($("[data-testid=cloud-quota]")?.textContent).toContain(t("machines-cloud.quota_unknown"));
    expect(button()?.textContent).toBe(t("machines-cloud.check_again"));
    expect($("[data-cloud-error=provider_off]")?.textContent).toContain("It is off.");
    const before = reads();
    await press();
    expect(reads()).toBe(before + 1);
    expect(calls.some((c) => c.method === "POST")).toBe(false);
    routes["POST /api/v1/machines/spot/reconnect"] = () => json({ error: "No such computer." }, 404);
    await act(async () => { $("[data-testid=cloud-connect]")!.click(); });
    await tick(50);
    expect($("[data-testid=cloud-steps]"), "no start is ticked off that nobody saw").toBeNull();
    expect($("[data-testid=cloud-why]")?.textContent).toContain("No such computer.");
  });
});
