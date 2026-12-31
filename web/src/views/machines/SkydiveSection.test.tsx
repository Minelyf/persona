// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import enVoice from "../../i18n/locales/en/voice.json";
import zhVoice from "../../i18n/locales/zh-Hans/voice.json";
import jaVoice from "../../i18n/locales/ja/voice.json";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { t } from "../../i18n";
import { SkydiveSection } from "./SkydiveSection";
import {
  SKYDIVE_OPT_IN_KEY,
  SkydiveRequestError,
  emergencyStopSkydive,
  readSkydiveState,
  resetSkydive,
  setSkydiveMode,
  skydiveHasActiveLease,
  skydiveModeLabelKey,
  skydiveNeedsReset,
  skydiveOptedIn,
  skydivePhaseLabelKey,
  skydiveVisible,
  type SkydiveFetcher,
  type SkydiveState,
} from "./skydive";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const state = (patch: Partial<SkydiveState> = {}): SkydiveState => ({
  mode: "copilot", phase: "running", lease_epoch: 5, approval_revision: 2, available: true, ...patch,
});

type Call = { path: string; init?: { method?: string; json?: unknown } };

function recorder(handlers: Record<string, (init?: { method?: string; json?: unknown }) => unknown>): { fetcher: SkydiveFetcher; calls: Call[] } {
  const calls: Call[] = [];
  const fetcher = (async <T,>(path: string, init?: { method?: string; json?: unknown }): Promise<T> => {
    calls.push({ path, init });
    const key = Object.keys(handlers).find((prefix) => path === prefix || path.startsWith(prefix));
    if (!key) throw new Error("unexpected path " + path);
    return handlers[key]!(init) as T;
  }) as SkydiveFetcher;
  return { fetcher, calls };
}

describe("the Skydive web model is opt-in and capability-gated", () => {
  it("is hidden by default and only visible after opt-in and capability negotiation", () => {
    expect(skydiveOptedIn({ getItem: () => null })).toBe(false);
    expect(skydiveOptedIn({ getItem: (key) => (key === SKYDIVE_OPT_IN_KEY ? "1" : null) })).toBe(true);
    expect(skydiveVisible(false, state())).toBe(false);
    expect(skydiveVisible(true, undefined)).toBe(false);
    expect(skydiveVisible(true, state({ available: false }))).toBe(false);
    expect(skydiveVisible(true, state())).toBe(true);
  });

  it("maps closed mode and phase values to localized labels and lease/reset predicates", () => {
    expect(skydiveModeLabelKey("copilot")).toBe("voice.skydive_mode_copilot");
    expect(skydiveModeLabelKey("autopilot")).toBe("voice.skydive_mode_autopilot");
    expect(skydiveModeLabelKey("emergency_stop")).toBe("voice.skydive_mode_stopped");
    expect(skydivePhaseLabelKey("running")).toBeUndefined();
    expect(skydivePhaseLabelKey("paused")).toBe("voice.skydive_phase_paused");
    expect(skydivePhaseLabelKey("stopped")).toBe("voice.skydive_phase_stopped");
    expect(skydiveHasActiveLease(state())).toBe(true);
    expect(skydiveHasActiveLease(state({ lease_epoch: 0 }))).toBe(false);
    expect(skydiveHasActiveLease(state({ approval_revision: 0 }))).toBe(false);
    expect(skydiveHasActiveLease(state({ revoked_lease: true }))).toBe(false);
    expect(skydiveHasActiveLease(state({ human_preempted: true }))).toBe(false);
    expect(skydiveHasActiveLease(state({ phase: "paused" }))).toBe(false);
    expect(skydiveNeedsReset(state({ phase: "paused" }))).toBe(true);
    expect(skydiveNeedsReset(state({ mode: "emergency_stop", phase: "stopped" }))).toBe(true);
    expect(skydiveNeedsReset(state())).toBe(false);
  });

  it("reads state, posts mode/emergency-stop/reset and surfaces request errors", async () => {
    const { fetcher, calls } = recorder({
      "/skydive/state": () => ({ state: state(), available: true }),
      "/skydive/mode": () => ({ report: { state: state({ mode: "autopilot" }) }, available: true }),
      "/skydive/emergency-stop": () => ({ report: { state: state({ mode: "emergency_stop", phase: "stopped" }) }, available: true }),
      "/skydive/reset": () => ({ state: state({ mode: "copilot", phase: "running", generation: 1 }), available: true }),
    });
    const read = await readSkydiveState("mac-1", fetcher);
    expect(read?.mode).toBe("copilot");
    expect(calls[0]?.path).toBe("/skydive/state?machine=mac-1");
    const mode = await setSkydiveMode("mac-1", "autopilot", { leaseEpoch: 5, approvalRevision: 2, reason: "test" }, fetcher);
    expect(mode?.mode).toBe("autopilot");
    expect(calls[1]).toMatchObject({ path: "/skydive/mode", init: { method: "POST", json: { machine: "mac-1", mode: "autopilot", lease_epoch: 5, approval_revision: 2, reason: "test" } } });
    const stopped = await emergencyStopSkydive("mac-1", "owner", fetcher);
    expect(stopped?.mode).toBe("emergency_stop");
    expect(calls[2]).toMatchObject({ path: "/skydive/emergency-stop", init: { method: "POST", json: { machine: "mac-1", reason: "owner" } } });
    const reset = await resetSkydive("mac-1", "owner reset", fetcher);
    expect(reset?.mode).toBe("copilot");
    expect(reset?.generation).toBe(1);
    expect(calls[3]).toMatchObject({ path: "/skydive/reset", init: { method: "POST", json: { machine: "mac-1", reason: "owner reset" } } });

    const failing = (async () => { throw new Error("offline"); }) as SkydiveFetcher;
    await expect(readSkydiveState("mac-1", failing)).rejects.toThrow("offline");
    await expect(emergencyStopSkydive("mac-1", "owner", failing)).rejects.toThrow("offline");
    await expect(resetSkydive("mac-1", "owner", failing)).rejects.toThrow("offline");
    expect(await readSkydiveState("", fetcher)).toBeUndefined();
  });

  it("refuses autopilot without a valid lease or approval revision before sending a doomed request", async () => {
    const { fetcher, calls } = recorder({ "/skydive/mode": () => ({ report: { state: state({ mode: "autopilot" }) }, available: true }) });
    await expect(setSkydiveMode("mac-1", "autopilot", {}, fetcher)).rejects.toBeInstanceOf(SkydiveRequestError);
    await expect(setSkydiveMode("mac-1", "autopilot", { leaseEpoch: 5 }, fetcher)).rejects.toThrow("lease");
    expect(calls).toHaveLength(0);
  });
});

describe("the Skydive co-pilot component stays hidden unless opted in", () => {
  let host: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    host = document.createElement("div");
    document.body.appendChild(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    localStorage.clear();
  });

  const render = async (props: Parameters<typeof SkydiveSection>[0]) => {
    await act(async () => { root.render(<SkydiveSection {...props} />); });
  };

  const click = async (selector: string) => {
    const el = host.querySelector(selector) as HTMLButtonElement;
    expect(el).not.toBeNull();
    await act(async () => { el.click(); });
  };

  it("renders nothing without opt-in or capability", async () => {
    await render({ machineId: "mac-1", optedIn: false, state: state(), pollIntervalMs: 0 });
    expect(host.querySelector('[data-testid="skydive-copilot"]')).toBeNull();
    await render({ machineId: "mac-1", optedIn: true, state: state({ available: false }), pollIntervalMs: 0 });
    expect(host.querySelector('[data-testid="skydive-copilot"]')).toBeNull();
  });

  it("sends the active lease when enabling autopilot and shows the server state after stop", async () => {
    const { fetcher, calls } = recorder({
      "/skydive/state": () => ({ state: state(), available: true }),
      "/skydive/mode": () => ({ report: { state: state({ mode: "autopilot" }) }, available: true }),
      "/skydive/emergency-stop": () => ({ report: { state: state({ mode: "emergency_stop", phase: "stopped" }) }, available: true }),
    });
    await render({ machineId: "mac-1", optedIn: true, state: state(), fetcher, pollIntervalMs: 0 });
    expect(host.querySelector('[data-testid="skydive-copilot"]')).not.toBeNull();
    expect(host.querySelector('[data-testid="skydive-emergency-stop"]')?.textContent?.trim()).toBeTruthy();

    await click('[data-testid="skydive-mode-toggle"]');
    const modeCall = calls.find((call) => call.path === "/skydive/mode");
    expect(modeCall).toMatchObject({ path: "/skydive/mode", init: { method: "POST", json: { machine: "mac-1", mode: "autopilot", lease_epoch: 5, approval_revision: 2, reason: "web copilot mode" } } });
    expect(host.querySelector('[data-testid="skydive-copilot"]')?.textContent).toContain(t("voice.skydive_mode_autopilot"));

    await click('[data-testid="skydive-emergency-stop"]');
    expect(calls.at(-1)).toMatchObject({ path: "/skydive/emergency-stop", init: { method: "POST", json: { machine: "mac-1", reason: "owner emergency stop" } } });
    expect(host.querySelector('[data-testid="skydive-emergency-stop"]')).toBeNull();
    expect(host.querySelector('[data-testid="skydive-reset"]')).not.toBeNull();
  });

  it("disables autopilot when no active lease exists and never sends an empty lease request", async () => {
    const { fetcher, calls } = recorder({
      "/skydive/state": () => ({ state: state({ lease_epoch: 0, approval_revision: 0 }), available: true }),
    });
    await render({ machineId: "mac-1", optedIn: true, state: state({ lease_epoch: 0, approval_revision: 0 }), fetcher, pollIntervalMs: 0 });
    const toggle = host.querySelector('[data-testid="skydive-mode-toggle"]') as HTMLButtonElement;
    expect(toggle.disabled).toBe(true);
    expect(host.querySelector('[data-testid="skydive-lease-required"]')).not.toBeNull();
    await act(async () => { toggle.click(); });
    expect(calls.filter((call) => call.path === "/skydive/mode")).toHaveLength(0);
    // Emergency Stop stays available even without a lease.
    expect(host.querySelector('[data-testid="skydive-emergency-stop"]')).not.toBeNull();
  });

  it("shows mode errors instead of swallowing them", async () => {
    const { fetcher } = recorder({
      "/skydive/state": () => ({ state: state(), available: true }),
      "/skydive/mode": () => { throw new Error("mode refused by hub"); },
    });
    await render({ machineId: "mac-1", optedIn: true, state: state(), fetcher, pollIntervalMs: 0 });
    await click('[data-testid="skydive-mode-toggle"]');
    const alert = host.querySelector('[data-testid="skydive-error"]');
    expect(alert?.textContent).toContain("mode refused by hub");
    expect(host.querySelector('[data-testid="skydive-copilot"]')?.textContent).toContain(t("voice.skydive_mode_copilot"));
  });

  it("never shows Stopped optimistically on a failed Emergency Stop and keeps a retry entry", async () => {
    let failStop = true;
    const { fetcher, calls } = recorder({
      "/skydive/state": () => ({ state: state(), available: true }),
      "/skydive/emergency-stop": () => {
        if (failStop) throw new Error("hub unreachable");
        return { report: { state: state({ mode: "emergency_stop", phase: "stopped" }) }, available: true };
      },
    });
    await render({ machineId: "mac-1", optedIn: true, state: state(), fetcher, pollIntervalMs: 0 });
    await click('[data-testid="skydive-emergency-stop"]');
    expect(host.querySelector('[data-testid="skydive-error"]')?.textContent).toContain("hub unreachable");
    expect(host.querySelector('[data-testid="skydive-copilot"]')?.textContent).toContain(t("voice.skydive_mode_copilot"));
    expect(host.querySelector('[data-testid="skydive-reset"]')).toBeNull();
    expect(host.querySelector('[data-testid="skydive-emergency-stop"]')).not.toBeNull();
    // The failed stop refreshes the hub's real state.
    expect(calls.some((call) => call.path.startsWith("/skydive/state"))).toBe(true);

    failStop = false;
    await click('[data-testid="skydive-emergency-stop"]');
    expect(host.querySelector('[data-testid="skydive-reset"]')).not.toBeNull();
    expect(host.querySelector('[data-testid="skydive-error"]')).toBeNull();
  });

  it("offers Owner Reset while paused or stopped and returns to running co-pilot", async () => {
    const { fetcher, calls } = recorder({
      "/skydive/state": () => ({ state: state({ phase: "paused", human_preempted: true, revoked_lease: true }), available: true }),
      "/skydive/reset": () => ({ state: state({ mode: "copilot", phase: "running", lease_epoch: 0, approval_revision: 0, generation: 1 }), available: true }),
    });
    await render({ machineId: "mac-1", optedIn: true, state: state({ phase: "paused", human_preempted: true, revoked_lease: true }), fetcher, pollIntervalMs: 0 });
    expect(host.querySelector('[data-testid="skydive-mode-toggle"]')).toBeNull();
    expect(host.querySelector('[data-testid="skydive-reset"]')).not.toBeNull();
    await click('[data-testid="skydive-reset"]');
    expect(calls.find((call) => call.path === "/skydive/reset")).toMatchObject({ path: "/skydive/reset", init: { method: "POST", json: { machine: "mac-1", reason: "owner reset" } } });
    expect(host.querySelector('[data-testid="skydive-mode-toggle"]')).not.toBeNull();
    expect(host.querySelector('[data-testid="skydive-lease-required"]')).not.toBeNull();
  });

  it("polls the hub state on the configured interval", async () => {
    const { fetcher, calls } = recorder({
      "/skydive/state": () => ({ state: state(), available: true }),
    });
    await render({ machineId: "mac-1", optedIn: true, state: state(), fetcher, pollIntervalMs: 15 });
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 60)); });
    expect(calls.filter((call) => call.path.startsWith("/skydive/state")).length).toBeGreaterThanOrEqual(2);
  });

  it("mirrors state to the desktop overlay and forwards its Emergency Stop action", async () => {
    const sent: unknown[] = [];
    let emergency: (() => void) | undefined;
    const bridge = {
      setSkydiveState(value: unknown) { sent.push(value); },
      onSkydiveEmergencyStop(callback: () => void) { emergency = callback; return () => { emergency = undefined; }; },
    };
    Object.defineProperty(window, "personaDesktop", { value: bridge, configurable: true });
    const { fetcher, calls } = recorder({
      "/skydive/state": () => ({ state: state(), available: true }),
      "/skydive/emergency-stop": () => ({ report: { state: state({ mode: "emergency_stop", phase: "stopped" }) }, available: true }),
    });
    try {
      await render({ machineId: "mac-1", optedIn: true, state: state(), fetcher, pollIntervalMs: 0 });
      expect(sent.at(-1)).toEqual({ available: true, mode: "copilot", phase: "running" });
      await act(async () => { emergency?.(); await new Promise((resolve) => setTimeout(resolve, 0)); });
      expect(calls.find((call) => call.path === "/skydive/emergency-stop")).toMatchObject({ path: "/skydive/emergency-stop" });
      expect(sent.at(-1)).toEqual({ available: true, mode: "emergency_stop", phase: "stopped" });
      act(() => root.unmount());
      expect(sent.at(-1)).toBeNull();
      root = createRoot(host);
    } finally {
      delete (window as { personaDesktop?: unknown }).personaDesktop;
    }
  });

  it("ships every visible string in en, zh-Hans and ja", () => {
    const keys = [
      "skydive_title", "skydive_mode_copilot", "skydive_mode_autopilot", "skydive_mode_stopped",
      "skydive_phase_paused", "skydive_phase_stopped", "skydive_enable_autopilot",
      "skydive_switch_copilot", "skydive_emergency_stop", "skydive_lease_required",
      "skydive_reset", "skydive_action_failed",
    ];
    for (const [lang, catalog] of [["en", enVoice], ["zh-Hans", zhVoice], ["ja", jaVoice]] as const) {
      for (const key of keys) expect((catalog as Record<string, string>)[key], `${lang}:${key}`).toBeTruthy();
    }
  });
});
