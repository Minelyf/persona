import { BrowserWindow, ipcMain, screen } from "electron";
import { join } from "node:path";
import { SKYDIVE_OVERLAY_URL } from "./skydive-overlay-page.js";
import {
  SKYDIVE_OVERLAY_WINDOW,
  SKYDIVE_OVERLAY_WORDS,
  skydiveOverlayRect,
  type SkydiveOverlayState,
  type SkydiveOverlayWords,
} from "./skydive-overlay-model.js";
import type { SkydiveOverlayWindow } from "./skydive-overlay-controller.js";
import { SkydiveOverlayHost } from "./skydive-overlay-host.js";

/** Electron adapter for the transparent click-through Skydive overlay. Off until explicitly enabled. */
export class SkydiveOverlay {
  private readonly host: SkydiveOverlayHost;

  constructor(
    onEmergencyStop: () => void,
    words: () => SkydiveOverlayWords = () => SKYDIVE_OVERLAY_WORDS,
  ) {
    this.host = new SkydiveOverlayHost({
      ipc: ipcMain,
      createWindow: options => this.createWindow(options),
      words: () => words(),
      onEmergencyStop: () => onEmergencyStop(),
    });
  }

  private createWindow(options: typeof SKYDIVE_OVERLAY_WINDOW): SkydiveOverlayWindow {
    const display = screen.getDisplayNearestPoint(screen.getCursorScreenPoint());
    const w = new BrowserWindow({
      ...options,
      ...skydiveOverlayRect(display),
      webPreferences: {
        preload: join(import.meta.dirname, "skydive-overlay-preload.cjs"),
        contextIsolation: true,
        nodeIntegration: false,
        sandbox: true,
        webSecurity: true,
        devTools: false,
        webviewTag: false,
      },
    });
    w.setAlwaysOnTop(true, "screen-saver");
    w.setVisibleOnAllWorkspaces(true, { visibleOnFullScreen: true, skipTransformProcessType: true });
    w.setIgnoreMouseEvents(true, { forward: true });
    w.webContents.setWindowOpenHandler(() => ({ action: "deny" }));
    w.webContents.on("will-navigate", event => event.preventDefault());
    return {
      webContents: {
        isDestroyed: () => w.webContents.isDestroyed(),
        get mainFrame() { return w.webContents.mainFrame; },
      },
      setIgnoreMouseEvents: (ignore, opts) => {
        if (!w.isDestroyed()) w.setIgnoreMouseEvents(ignore, opts ?? {});
      },
      show: () => {
        if (!w.isDestroyed()) w.showInactive();
      },
      hide: () => {
        if (!w.isDestroyed()) w.hide();
      },
      destroy: () => {
        if (!w.isDestroyed()) w.destroy();
      },
      isDestroyed: () => w.isDestroyed(),
      send: (channel, payload) => {
        if (!w.isDestroyed() && !w.webContents.isDestroyed()) w.webContents.send(channel, payload);
      },
      load: () => {
        void w.loadURL(SKYDIVE_OVERLAY_URL).catch(() => {});
      },
    };
  }

  applyPreference(enabled: boolean, state: SkydiveOverlayState | undefined, connected = true): void {
    this.host.applyPreference(enabled, state, connected);
  }

  setState(state: SkydiveOverlayState | undefined, connected = true): void {
    this.host.setState(state, connected);
  }

  disconnect(): void {
    this.host.disconnect();
  }

  emergencyStop(): void {
    this.host.emergencyStop();
  }

  dispose(): void {
    this.host.dispose();
  }
}
