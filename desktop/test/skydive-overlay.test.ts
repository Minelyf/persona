import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import test from "node:test";
import {
  SKYDIVE_OVERLAY_DEFAULT_ENABLED,
  SKYDIVE_OVERLAY_HEIGHT,
  SKYDIVE_OVERLAY_WIDTH,
  SKYDIVE_OVERLAY_WINDOW,
  SKYDIVE_OVERLAY_WORDS,
  skydiveOverlayActionRegionContains,
  skydiveOverlayEnabled,
  skydiveOverlayRect,
  skydiveOverlayView,
  skydiveOverlayVisible,
  type SkydiveOverlayState,
} from "../src/skydive-overlay-model.js";
import { SkydiveOverlayController, type SkydiveOverlayWindow } from "../src/skydive-overlay-controller.js";
import { SKYDIVE_OVERLAY_HTML, SKYDIVE_OVERLAY_URL } from "../src/skydive-overlay-page.js";
import { SkydiveOverlayHost } from "../src/skydive-overlay-host.js";
import {
  installSkydiveOverlayIpc,
  parseSkydiveOverlayStateMessage,
  skydiveOverlayOwnsEvent,
  type SkydiveOverlayIpcEvent,
  type SkydiveOverlayIpcMain,
} from "../src/skydive-overlay-ipc.js";
import { skydiveOverlayWordsFromStrings } from "../src/skydive-overlay-model.js";

interface RecordedWindow extends SkydiveOverlayWindow {
  readonly calls: string[];
  readonly ignore: Array<{ ignore: boolean; forward: boolean | undefined }>;
  readonly sent: Array<{ channel: string; payload: unknown }>;
  destroyed: boolean;
  visible: boolean;
}

function fakeWindow(): RecordedWindow {
  const calls: string[] = [];
  const ignore: Array<{ ignore: boolean; forward: boolean | undefined }> = [];
  const sent: Array<{ channel: string; payload: unknown }> = [];
  const w: RecordedWindow = {
    calls, ignore, sent, destroyed: false, visible: false,
    setIgnoreMouseEvents(value, options) { ignore.push({ ignore: value, forward: options?.forward }); calls.push(`ignore:${value}:${options?.forward}`); },
    show() { w.visible = true; calls.push("show"); },
    hide() { w.visible = false; calls.push("hide"); },
    destroy() { w.destroyed = true; calls.push("destroy"); },
    isDestroyed() { return w.destroyed; },
    send(channel, payload) { sent.push({ channel, payload }); },
    load() { calls.push("load"); },
  };
  return w;
}

const state = (patch: Partial<SkydiveOverlayState> = {}): SkydiveOverlayState => ({ available: true, mode: "copilot", phase: "running", ...patch });

test("the overlay is opt-in, capability-gated and hidden by default", () => {
  assert.equal(SKYDIVE_OVERLAY_DEFAULT_ENABLED, false);
  assert.equal(skydiveOverlayEnabled(undefined, true), false);
  assert.equal(skydiveOverlayEnabled(false, true), false);
  assert.equal(skydiveOverlayEnabled(true, false), false);
  assert.equal(skydiveOverlayEnabled(true, true), true);
  assert.equal(skydiveOverlayVisible(state(), true, undefined), false);
  assert.equal(skydiveOverlayVisible(state({ available: false }), true, true), false);
  assert.equal(skydiveOverlayVisible(state(), false, true), false);
  assert.equal(skydiveOverlayVisible(state(), true, true), true);
  assert.equal(skydiveOverlayVisible(state({ mode: "emergency_stop", phase: "stopped" }), true, true), false);
  assert.equal(skydiveOverlayVisible(state({ phase: "stopped" }), true, true), false);
  assert.equal(skydiveOverlayVisible(state({ phase: "paused" }), true, true), true);
});

test("the overlay window is transparent, always on top and click-through with pointer forwarding", () => {
  assert.equal(SKYDIVE_OVERLAY_WINDOW.transparent, true);
  assert.equal(SKYDIVE_OVERLAY_WINDOW.alwaysOnTop, true);
  assert.equal(SKYDIVE_OVERLAY_WINDOW.frame, false);
  assert.equal(SKYDIVE_OVERLAY_WINDOW.backgroundColor, "#00000000");
  assert.equal(SKYDIVE_OVERLAY_WINDOW.skipTaskbar, true);
  const rect = skydiveOverlayRect({ workArea: { x: 0, y: 0, width: 1440, height: 900 } });
  assert.deepEqual(rect, { x: 1440 - SKYDIVE_OVERLAY_WIDTH - 16, y: 16, width: SKYDIVE_OVERLAY_WIDTH, height: SKYDIVE_OVERLAY_HEIGHT });
  const point = { x: rect.x + rect.width - 20, y: rect.y + rect.height / 2 };
  assert.equal(skydiveOverlayActionRegionContains(rect, point), true);
  assert.equal(skydiveOverlayActionRegionContains(rect, { x: rect.x + 4, y: rect.y + 4 }), false);
  const view = skydiveOverlayView(state({ mode: "autopilot", phase: "paused" }));
  assert.ok(view);
  assert.equal(view.modeLabel, SKYDIVE_OVERLAY_WORDS.autopilot);
  assert.equal(view.phaseLabel, SKYDIVE_OVERLAY_WORDS.paused);
  assert.equal(view.emergencyStop, SKYDIVE_OVERLAY_WORDS.emergencyStop);
  assert.equal(view.clickThrough, true);
});

test("the controller defaults to click-through, opens only on the action region and auto hides on stop/disconnect", () => {
  let enabled = false;
  const windows: RecordedWindow[] = [];
  const createdOptions: unknown[] = [];
  let stops = 0;
  const controller = new SkydiveOverlayController({
    enabled: () => enabled,
    createWindow: options => {
      createdOptions.push(options);
      const w = fakeWindow();
      windows.push(w);
      return w;
    },
    words: () => SKYDIVE_OVERLAY_WORDS,
    onEmergencyStop: () => { stops++; },
  });
  controller.update(state(), true);
  assert.equal(windows.length, 0);
  assert.equal(controller.status().visible, false);

  enabled = true;
  controller.update(state(), true);
  assert.equal(windows.length, 1);
  const w = windows[0]!;
  assert.equal((createdOptions[0] as { transparent: boolean }).transparent, true);
  assert.equal((createdOptions[0] as { alwaysOnTop: boolean }).alwaysOnTop, true);
  assert.equal(w.visible, true);
  assert.deepEqual(w.ignore.at(-1), { ignore: true, forward: true });
  assert.equal(w.sent.length, 1);
  assert.equal(w.sent[0]!.channel, "skydive:view");

  controller.setActionRegion(true);
  assert.deepEqual(w.ignore.at(-1), { ignore: false, forward: true });
  controller.setActionRegion(false);
  assert.deepEqual(w.ignore.at(-1), { ignore: true, forward: true });

  controller.emergencyStop();
  assert.equal(stops, 1);
  assert.equal(w.visible, false);
  assert.equal(controller.status().visible, false);
  assert.deepEqual(w.ignore.at(-1), { ignore: true, forward: true });

  // Re-show after an explicit mode update, then disconnect hides it automatically.
  controller.update(state({ mode: "autopilot" }), true);
  assert.equal(w.visible, true);
  controller.disconnect();
  assert.equal(w.visible, false);
  controller.update(state(), false);
  assert.equal(w.visible, false);
  controller.dispose();
  assert.equal(w.destroyed, true);
});

test("the overlay page contains the mode status and Emergency Stop action region with no external resources", () => {
  assert.ok(SKYDIVE_OVERLAY_HTML.includes(`data-action="emergency-stop"`));
  assert.ok(SKYDIVE_OVERLAY_HTML.includes(`aria-label="Emergency Stop"`));
  assert.ok(SKYDIVE_OVERLAY_HTML.includes(`id="mode"`));
  assert.ok(SKYDIVE_OVERLAY_HTML.includes("skydiveOverlayShell.emergencyStop"));
  assert.ok(SKYDIVE_OVERLAY_HTML.includes("skydiveOverlayShell.actionRegion"));
  assert.ok(SKYDIVE_OVERLAY_URL.startsWith("data:text/html;charset=utf-8,"));
  assert.ok(!/https?:\/\//.test(SKYDIVE_OVERLAY_HTML), "overlay page must not load external resources");
  const preload = readFileSync(join(import.meta.dirname, "../../src/skydive-overlay-preload.cts"), "utf8");
  assert.ok(preload.includes("contextBridge.exposeInMainWorld"));
  assert.ok(preload.includes("skydive:emergency-stop"));
  assert.ok(preload.includes("skydive:action-region"));
  assert.ok(preload.includes("skydive:view"));
});

// The overlay host wiring: IPC ownership, payload validation, localized words and lifecycle cleanup.

interface FakeIpc extends SkydiveOverlayIpcMain {
  readonly listeners: Map<string, Array<(event: SkydiveOverlayIpcEvent, ...args: unknown[]) => void>>;
  emit(channel: string, event: SkydiveOverlayIpcEvent, ...args: unknown[]): void;
}

function fakeIpc(): FakeIpc {
  const listeners = new Map<string, Array<(event: SkydiveOverlayIpcEvent, ...args: unknown[]) => void>>();
  return {
    listeners,
    on(channel, listener) {
      const list = listeners.get(channel) ?? [];
      list.push(listener);
      listeners.set(channel, list);
    },
    removeListener(channel, listener) {
      const remaining = (listeners.get(channel) ?? []).filter((item) => item !== listener);
      if (remaining.length) listeners.set(channel, remaining);
      else listeners.delete(channel);
    },
    removeAllListeners(channel) { listeners.delete(channel); },
    emit(channel, event, ...args) {
      for (const listener of [...(listeners.get(channel) ?? [])]) listener(event, ...args);
    },
  };
}

test("the overlay words ship in en, zh-Hans and ja", () => {
  const keys = ["skydive_overlay_title", "skydive_overlay_copilot", "skydive_overlay_autopilot", "skydive_overlay_emergency_stop", "skydive_overlay_paused", "skydive_overlay_stopped"];
  const catalogs: Record<string, Record<string, string>> = {};
  for (const lang of ["en", "zh-Hans", "ja"]) {
    const catalog = JSON.parse(readFileSync(join(import.meta.dirname, `../../src/locales/${lang}.json`), "utf8")) as Record<string, string>;
    catalogs[lang] = catalog;
    for (const key of keys) assert.ok(catalog[key], `${lang}:${key}`);
  }
  const en = skydiveOverlayWordsFromStrings(catalogs.en!);
  const zh = skydiveOverlayWordsFromStrings(catalogs["zh-Hans"]!);
  const ja = skydiveOverlayWordsFromStrings(catalogs.ja!);
  assert.equal(en.emergencyStop, "Emergency Stop");
  assert.notEqual(zh.emergencyStop, en.emergencyStop);
  assert.notEqual(ja.emergencyStop, en.emergencyStop);
  assert.equal(zh.emergencyStop, catalogs["zh-Hans"]!.skydive_overlay_emergency_stop);
  assert.equal(ja.copilot, catalogs.ja!.skydive_overlay_copilot);
});

test("overlay state messages accept only plain objects with closed values and fail closed otherwise", () => {
  assert.deepEqual(parseSkydiveOverlayStateMessage({ state: { available: true, mode: "autopilot", phase: "running" } }), {
    state: { available: true, mode: "autopilot", phase: "running" },
  });
  assert.deepEqual(parseSkydiveOverlayStateMessage({ state: null }), { state: undefined });
  class StatePayload { available = true; mode = "copilot"; phase = "running"; }
  for (const invalid of [
    undefined,
    null,
    "state",
    [],
    new Date(),
    new StatePayload(),
    { state: { available: true, mode: "copilot", phase: "running" }, extra: true },
    { state: { available: true, mode: "bogus", phase: "running" } },
    { state: { available: true, mode: "copilot", phase: "sleeping" } },
    { state: { available: "yes", mode: "copilot", phase: "running" } },
    { state: { available: true, mode: "copilot" } },
    { state: { available: true, mode: "copilot", phase: "running", extra: 1 } },
    { state: Object.assign(Object.create({ inherited: true }), { available: true, mode: "copilot", phase: "running" }) },
  ]) {
    assert.equal(parseSkydiveOverlayStateMessage(invalid), undefined, `expected rejection: ${String(invalid)}`);
  }
});

test("overlay IPC accepts only its own window main frame and valid payloads", () => {
  const ipc = fakeIpc();
  const mainFrame = { detached: false };
  const webContents = { isDestroyed: () => false, mainFrame };
  const window = { isDestroyed: () => false, webContents };
  const otherContents = { isDestroyed: () => false, mainFrame };
  const foreignEvent: SkydiveOverlayIpcEvent = { sender: otherContents, senderFrame: mainFrame };
  const subFrameEvent: SkydiveOverlayIpcEvent = { sender: webContents, senderFrame: { detached: false } };
  const detachedEvent: SkydiveOverlayIpcEvent = { sender: webContents, senderFrame: { detached: true } };
  const ownEvent: SkydiveOverlayIpcEvent = { sender: webContents, senderFrame: mainFrame };
  assert.equal(skydiveOverlayOwnsEvent(window, ownEvent), true);
  assert.equal(skydiveOverlayOwnsEvent(window, foreignEvent), false);
  assert.equal(skydiveOverlayOwnsEvent(window, subFrameEvent), false);
  assert.equal(skydiveOverlayOwnsEvent(window, detachedEvent), false);
  assert.equal(skydiveOverlayOwnsEvent(undefined, ownEvent), false);
  assert.equal(skydiveOverlayOwnsEvent({ isDestroyed: () => true, webContents }, ownEvent), false);
  assert.equal(skydiveOverlayOwnsEvent({ isDestroyed: () => false, webContents: { isDestroyed: () => true, mainFrame } }, ownEvent), false);

  const regions: boolean[] = [];
  let stops = 0;
  const cleanup = installSkydiveOverlayIpc(ipc, {
    own: (event) => skydiveOverlayOwnsEvent(window, event),
    setActionRegion: (inside) => regions.push(inside),
    emergencyStop: () => { stops++; },
  });
  ipc.emit("skydive:action-region", foreignEvent, true);
  ipc.emit("skydive:action-region", subFrameEvent, true);
  ipc.emit("skydive:action-region", ownEvent, "true");
  ipc.emit("skydive:action-region", ownEvent);
  ipc.emit("skydive:action-region", ownEvent, true, "extra");
  ipc.emit("skydive:action-region", ownEvent, true);
  assert.deepEqual(regions, [true]);
  ipc.emit("skydive:emergency-stop", foreignEvent);
  ipc.emit("skydive:emergency-stop", ownEvent, { forged: true });
  assert.equal(stops, 0);
  ipc.emit("skydive:emergency-stop", ownEvent);
  assert.equal(stops, 1);
  cleanup();
  cleanup();
  assert.equal(ipc.listeners.has("skydive:action-region"), false);
  assert.equal(ipc.listeners.has("skydive:emergency-stop"), false);
  ipc.emit("skydive:emergency-stop", ownEvent);
  assert.equal(stops, 1, "events after cleanup must be ignored");
});

test("the overlay host shows only when enabled and cleans up on stop, disconnect and dispose", () => {
  const ipc = fakeIpc();
  const windows: RecordedWindow[] = [];
  const mainFrame = { detached: false };
  const createdOptions: unknown[] = [];
  let stops = 0;
  const host = new SkydiveOverlayHost({
    ipc,
    createWindow: (options) => {
      createdOptions.push(options);
      const calls: string[] = [];
      const ignore: Array<{ ignore: boolean; forward: boolean | undefined }> = [];
      const sent: Array<{ channel: string; payload: unknown }> = [];
      const w: RecordedWindow = {
        calls, ignore, sent, destroyed: false, visible: false,
        webContents: { isDestroyed: () => w.destroyed, mainFrame },
        setIgnoreMouseEvents(value, opts) { ignore.push({ ignore: value, forward: opts?.forward }); calls.push(`ignore:${value}:${opts?.forward}`); },
        show() { w.visible = true; calls.push("show"); },
        hide() { w.visible = false; calls.push("hide"); },
        destroy() { w.destroyed = true; calls.push("destroy"); },
        isDestroyed() { return w.destroyed; },
        send(channel, payload) { sent.push({ channel, payload }); },
        load() { calls.push("load"); },
      };
      windows.push(w);
      return w;
    },
    words: () => SKYDIVE_OVERLAY_WORDS,
    onEmergencyStop: () => { stops++; },
  });
  host.applyPreference(false, state(), true);
  assert.equal(windows.length, 0);
  assert.equal(host.status().visible, false);

  host.applyPreference(true, state(), true);
  assert.equal(windows.length, 1);
  const w = windows[0]!;
  assert.equal((createdOptions[0] as { transparent: boolean }).transparent, true);
  assert.equal(host.status().visible, true);
  assert.equal(w.sent.at(-1)?.channel, "skydive:view");

  // The overlay's own main frame may open the action region and press Emergency Stop.
  const ownEvent: SkydiveOverlayIpcEvent = { sender: w.webContents, senderFrame: mainFrame };
  ipc.emit("skydive:action-region", ownEvent, true);
  assert.deepEqual(w.ignore.at(-1), { ignore: false, forward: true });
  ipc.emit("skydive:action-region", ownEvent, false);
  assert.deepEqual(w.ignore.at(-1), { ignore: true, forward: true });
  // A forged sender cannot open the action region or stop.
  ipc.emit("skydive:action-region", { sender: {}, senderFrame: mainFrame }, true);
  assert.deepEqual(w.ignore.at(-1), { ignore: true, forward: true });
  ipc.emit("skydive:emergency-stop", ownEvent);
  assert.equal(stops, 1);
  assert.equal(host.status().visible, false);
  assert.equal(w.visible, false);

  host.applyPreference(true, state(), true);
  assert.equal(host.status().visible, true);
  host.disconnect();
  assert.equal(host.status().visible, false);
  host.applyPreference(true, state({ available: false }), true);
  assert.equal(host.status().visible, false);
  host.dispose();
  assert.equal(w.destroyed, true);
  assert.equal(ipc.listeners.has("skydive:emergency-stop"), false);
});

test("the desktop main process instantiates the overlay and the preload exposes its fixed bridge", () => {
  const main = readFileSync(join(import.meta.dirname, "../../src/main.ts"), "utf8");
  assert.ok(main.includes("new SkydiveOverlay("));
  assert.ok(main.includes("skydiveOverlay?.dispose()"));
  assert.ok(main.includes("desktop:skydive-emergency-stop"));
  const preload = readFileSync(join(import.meta.dirname, "../../src/skydive-overlay-preload.cts"), "utf8");
  assert.ok(preload.includes("contextBridge.exposeInMainWorld"));
  assert.ok(preload.includes("skydive:action-region"));
  assert.ok(preload.includes("skydive:emergency-stop"));
  const bridge = readFileSync(join(import.meta.dirname, "../../src/preload.cts"), "utf8");
  assert.ok(bridge.includes("desktop:skydive-state"));
  assert.ok(bridge.includes("desktop:skydive-get"));
  assert.ok(bridge.includes("desktop:skydive-set"));
  const ipc = readFileSync(join(import.meta.dirname, "../../src/ipc.ts"), "utf8");
  assert.ok(ipc.includes("foregroundAuthorized(event)"));
  assert.ok(ipc.includes("parseSkydiveOverlayStateMessage"));
});
