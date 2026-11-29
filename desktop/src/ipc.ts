import { app, ipcMain, Notification } from "electron";
import { DesktopDictation, dictationHelperPath } from "./dictation.js";
import { setBadge } from "./badge.js";
import type { BrowserWindow } from "electron";
import { inHub } from "./urls.js";
import { notificationRoute } from "./contract.cjs";
import { DesktopIPCOwner } from "./ipc-owner.js";
import type { HubAddress } from "./urls.js";
import type { IslandStatus } from "./island-model.js";
import type { PageRoutes } from "./page-routes.js";
import type { DesktopSurfaceStyle, DesktopThemeSource, DesktopWindowChrome } from "../../spec/desktop-bridge.js";
import { parseDesktopThemeSource } from "./theme-source.js";

function text(value: unknown, maximum: number): string {
  return typeof value === "string" ? value.trim().slice(0, maximum) : "";
}

export class DesktopNotifications {
  private readonly notifications = new Map<string, Notification>();
  constructor(private readonly open: (route: string) => void) {}

  show(value: unknown, hub: HubAddress | undefined): boolean {
    if (!value || typeof value !== "object") return false;
    const v = value as Record<string, unknown>;
    const title = text(v.title, 200), body = text(v.body, 500), tag = text(v.tag, 300);
    const route = typeof v.route === "string" ? notificationRoute(v.route) : undefined;
    if (!title || !tag || !route || !hub) return false;
    const target = new URL(route, hub.url);
    if (!inHub(hub, target)) return false;
    this.close(tag);
    const notification = new Notification({ title, body, silent: v.silent === true });
    this.notifications.set(tag, notification);
    notification.on("click", () => this.open(route));
    notification.on("close", () => {
      if (this.notifications.get(tag) === notification) this.notifications.delete(tag);
    });
    try {
      notification.show();
      return true;
    } catch {
      this.close(tag);
      return false;
    }
  }

  close(tag: string): void {
    this.notifications.get(tag)?.close();
    this.notifications.delete(tag);
  }

  closeAll(): void {
    for (const tag of [...this.notifications.keys()]) this.close(tag);
  }
}

const ipcOwner = new DesktopIPCOwner();

export function installDesktopIPC(window: BrowserWindow, deps: {
  readonly hub: () => HubAddress | undefined;
  readonly notifications: DesktopNotifications;
  readonly presence: () => { active: boolean; notifies: boolean };
  readonly openLocalSettings: () => void;
  /** This window's routes, which wait until its page listens (page-routes.ts, #10282). */
  readonly routes: PageRoutes;
  /** The island at the MacBook notch (#7669, island.ts): its status, turning it on or off (kept), the web's state. */
  readonly island: {
    readonly status: () => IslandStatus;
    readonly set: (enabled: boolean) => Promise<IslandStatus>;
    readonly state: (value: unknown) => void;
  };
  /** Unified macOS titlebar state & surface style (#16607, #16776). */
  readonly windowChrome: () => DesktopWindowChrome;
  readonly setSurfaceStyle: (style: DesktopSurfaceStyle) => void;
  readonly setThemeSource: (theme: DesktopThemeSource) => void;
}): () => void {
  const authorized = (event: Electron.IpcMainEvent | Electron.IpcMainInvokeEvent): boolean => {
    const hub = deps.hub();
    return event.sender === window.webContents && !window.isDestroyed() && event.senderFrame === event.sender.mainFrame && !!hub && inHub(hub, event.senderFrame.url);
  };
  const dictation = new DesktopDictation(event => { if (!window.isDestroyed()) window.webContents.send("desktop:dictation-event", event); }, dictationHelperPath(app.getAppPath()));
  const cleanupDictation = () => dictation.cancel();
  const onNavigation = (_event: Electron.Event, _url: string, isInPlace: boolean, isMainFrame: boolean) => { if (isMainFrame && !isInPlace) cleanupDictation(); };
  window.webContents.on("did-start-navigation", onNavigation);
  window.on("closed", cleanupDictation);
  app.on("before-quit", cleanupDictation);
  const names = ["desktop:dictation-supported", "desktop:dictation-stop", "desktop:dictation-cancel", "desktop:notification-permission", "desktop:badge", "desktop:notify", "desktop:notifications-clear", "desktop:notification-close", "desktop:presence", "desktop:open-local-settings", "desktop:island-state", "desktop:page-started", "desktop:notification-listening", "desktop:window-chrome", "desktop:surface-style", "desktop:theme-source"];
  const handlers = ["desktop:dictation-start", "desktop:login-get", "desktop:login-set", "desktop:island-get", "desktop:island-set"];
  const releaseOwnership = ipcOwner.install();
  for (const name of names) ipcMain.removeAllListeners(name);
  for (const name of handlers) ipcMain.removeHandler(name);
  const listen = (name: string, handler: Parameters<typeof ipcMain.on>[1]) => {
    ipcMain.on(name, handler);
  };
  listen("desktop:dictation-supported", event => { event.returnValue = authorized(event) && dictation.supported(); });
  listen("desktop:dictation-stop", event => { if (authorized(event)) dictation.stop(); });
  listen("desktop:dictation-cancel", event => { if (authorized(event)) dictation.cancel(); });
  ipcMain.handle("desktop:dictation-start", (event, options: unknown) => {
    if (!authorized(event)) return { ok: false, error: "unavailable" };
    const lang = options && typeof options === "object" && "lang" in options && typeof options.lang === "string" ? options.lang : undefined;
    return dictation.start(lang) ? { ok: true } : { ok: false, error: "unavailable" };
  });
  listen("desktop:notification-permission", (event: Electron.IpcMainEvent) => {
    event.returnValue = authorized(event) && Notification.isSupported() ? "granted" : "denied";
  });
  listen("desktop:badge", (event: Electron.IpcMainEvent, value: unknown) => {
    if (!authorized(event)) return;
    if (typeof value !== "number" || !Number.isSafeInteger(value) || value < 0 || value > 1_000_000) return;
    setBadge(window, value);
  });
  listen("desktop:notify", (event: Electron.IpcMainEvent, value: unknown) => {
    event.returnValue = authorized(event) ? deps.notifications.show(value, deps.hub()) : false;
  });
  listen("desktop:notifications-clear", (event: Electron.IpcMainEvent) => {
    if (authorized(event)) deps.notifications.closeAll();
  });
  listen("desktop:notification-close", (event: Electron.IpcMainEvent, value: unknown) => {
    if (!authorized(event) || typeof value !== "string") return;
    deps.notifications.close(value);
  });
  listen("desktop:presence", (event: Electron.IpcMainEvent) => {
    event.returnValue = authorized(event) ? deps.presence() : { active: false, notifies: false };
  });
  listen("desktop:open-local-settings", (event: Electron.IpcMainEvent) => {
    // A request to show the separate local window only. No Link command, hub credential or local data crosses here.
    if (authorized(event)) deps.openLocalSettings();
  });
  // The preload: a new document started (its app does not listen yet), and its app now listens for routes.
  listen("desktop:page-started", (event: Electron.IpcMainEvent) => {
    if (authorized(event)) deps.routes.started();
  });
  listen("desktop:notification-listening", (event: Electron.IpcMainEvent) => {
    if (authorized(event)) deps.routes.listen();
  });
  ipcMain.handle("desktop:login-get", function loginGet(event) {
    if (!authorized(event)) return { enabled: false };
    const settings = app.getLoginItemSettings();
    return { enabled: settings.openAtLogin, requiresApproval: process.platform === "darwin" && settings.status === "requires-approval" };
  });
  ipcMain.handle("desktop:login-set", function loginSet(event, enabled: unknown) {
    if (!authorized(event)) return { enabled: false };
    if (typeof enabled !== "boolean") throw new TypeError("Launch at login expects a boolean");
    app.setLoginItemSettings({ openAtLogin: enabled });
    const settings = app.getLoginItemSettings();
    return { enabled: settings.openAtLogin, requiresApproval: process.platform === "darwin" && settings.status === "requires-approval" };
  });
  listen("desktop:island-state", (event: Electron.IpcMainEvent, value: unknown) => {
    if (authorized(event)) deps.island.state(value);
  });
  ipcMain.handle("desktop:island-get", function islandGet(event) {
    return authorized(event) ? deps.island.status() : { supported: false, enabled: false };
  });
  ipcMain.handle("desktop:island-set", function islandSet(event, enabled: unknown) {
    if (!authorized(event)) return { supported: false, enabled: false };
    if (typeof enabled !== "boolean") throw new TypeError("The island expects a boolean");
    return deps.island.set(enabled);
  });
  listen("desktop:window-chrome", (event: Electron.IpcMainEvent) => {
    event.returnValue = authorized(event) ? deps.windowChrome() : { unifiedTitlebar: false, fullScreen: false, focused: false };
  });
  listen("desktop:surface-style", (event: Electron.IpcMainEvent, value: unknown) => {
    if (!authorized(event)) return;
    if (value === "default" || value === "liquid-glass") deps.setSurfaceStyle(value);
  });
  listen("desktop:theme-source", (event: Electron.IpcMainEvent, value: unknown) => {
    if (!authorized(event)) return;
    const theme = parseDesktopThemeSource(value);
    if (theme) deps.setThemeSource(theme);
  });
  return () => {
    cleanupDictation();
    window.webContents.removeListener("did-start-navigation", onNavigation);
    window.removeListener("closed", cleanupDictation);
    app.removeListener("before-quit", cleanupDictation);
    releaseOwnership();
    if (ipcOwner.active) return;
    for (const name of names) ipcMain.removeAllListeners(name);
    for (const name of handlers) ipcMain.removeHandler(name);
    deps.notifications.closeAll();
  };
}
