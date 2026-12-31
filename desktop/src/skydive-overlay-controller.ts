import {
  SKYDIVE_OVERLAY_WINDOW,
  skydiveOverlayView,
  skydiveOverlayVisible,
  type SkydiveOverlayState,
  type SkydiveOverlayWords,
} from "./skydive-overlay-model.js";

/** The minimal window surface the overlay controller needs; Electron's BrowserWindow satisfies it. */
export interface SkydiveOverlayWindow {
  setIgnoreMouseEvents(ignore: boolean, options?: { forward?: boolean }): void;
  show(): void;
  hide(): void;
  destroy(): void;
  isDestroyed(): boolean;
  send(channel: string, payload: unknown): void;
  load(): void;
  readonly webContents?: {
    isDestroyed?(): boolean;
    readonly mainFrame?: unknown;
  };
}

export interface SkydiveOverlayDeps {
  enabled(): boolean;
  createWindow(options: typeof SKYDIVE_OVERLAY_WINDOW): SkydiveOverlayWindow;
  words(): SkydiveOverlayWords;
  onEmergencyStop(): void;
}

/** Pure controller for the transparent click-through overlay. Defaults to click-through with pointer forwarding and
 *  hides automatically on Emergency Stop, stop, capability loss or disconnect. */
export class SkydiveOverlayController {
  private window: SkydiveOverlayWindow | undefined;
  private visible = false;
  private connected = false;
  private state: SkydiveOverlayState | undefined;

  constructor(private readonly deps: SkydiveOverlayDeps) {}

  status(): { readonly visible: boolean; readonly clickThrough: boolean } {
    return { visible: this.visible, clickThrough: true };
  }

  update(state: SkydiveOverlayState | undefined, connected: boolean): void {
    this.state = state;
    this.connected = connected;
    if (!skydiveOverlayVisible(state, connected, this.deps.enabled())) {
      this.hide();
      return;
    }
    const w = this.ensureWindow();
    this.visible = true;
    w.show();
    // Default: transparent and click-through with pointer forwarding so the page below stays interactive.
    w.setIgnoreMouseEvents(true, { forward: true });
    const view = skydiveOverlayView(state, this.deps.words());
    if (view) w.send("skydive:view", view);
  }

  /** The pointer entered or left the Emergency Stop action region: only there do clicks reach the overlay. */
  setActionRegion(inside: boolean): void {
    const w = this.window;
    if (!w || !this.visible || w.isDestroyed()) return;
    w.setIgnoreMouseEvents(!inside, { forward: true });
  }

  emergencyStop(): void {
    this.deps.onEmergencyStop();
    this.state = this.state ? { ...this.state, mode: "emergency_stop", phase: "stopped" } : undefined;
    this.hide();
  }

  disconnect(): void {
    this.connected = false;
    this.hide();
  }

  dispose(): void {
    this.visible = false;
    const w = this.window;
    this.window = undefined;
    if (w && !w.isDestroyed()) w.destroy();
  }

  private ensureWindow(): SkydiveOverlayWindow {
    if (this.window && !this.window.isDestroyed()) return this.window;
    const w = this.deps.createWindow({ ...SKYDIVE_OVERLAY_WINDOW, transparent: true, alwaysOnTop: true });
    this.window = w;
    w.setIgnoreMouseEvents(true, { forward: true });
    w.load();
    return w;
  }

  private hide(): void {
    this.visible = false;
    const w = this.window;
    if (!w || w.isDestroyed()) return;
    w.setIgnoreMouseEvents(true, { forward: true });
    w.hide();
  }
}
