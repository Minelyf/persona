import type { SkydiveOverlayState } from "./skydive-overlay-model.js";

// Pure IPC and payload rules for the transparent Skydive overlay. No Electron here so the ownership, validation and
// cleanup boundaries run directly in tests.

export interface SkydiveOverlayIpcEvent {
  readonly sender: unknown;
  readonly senderFrame?: { readonly detached?: boolean } | null;
}

export interface SkydiveOverlayIpcMain {
  on(channel: string, listener: (event: SkydiveOverlayIpcEvent, ...args: unknown[]) => void): void;
  removeListener?(channel: string, listener: (event: SkydiveOverlayIpcEvent, ...args: unknown[]) => void): void;
  removeAllListeners?(channel: string): void;
}

export interface SkydiveOverlayWindowIdentity {
  isDestroyed(): boolean;
  readonly webContents?: {
    isDestroyed?(): boolean;
    readonly mainFrame?: unknown;
  };
}

/** The overlay owns an IPC event only when it comes from its own window's live main frame. */
export function skydiveOverlayOwnsEvent(window: SkydiveOverlayWindowIdentity | undefined, event: SkydiveOverlayIpcEvent): boolean {
  try {
    if (!window || window.isDestroyed()) return false;
    const contents = window.webContents;
    if (!contents || contents.isDestroyed?.()) return false;
    if (event.sender !== contents) return false;
    const frame = event.senderFrame;
    return !!frame && frame.detached !== true && frame === contents.mainFrame;
  } catch {
    return false;
  }
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  if (typeof value !== "object" || value === null || Array.isArray(value)) return false;
  const proto = Object.getPrototypeOf(value);
  return proto === Object.prototype || proto === null;
}

const MODES = new Set(["copilot", "autopilot", "emergency_stop"]);
const PHASES = new Set(["running", "paused", "stopped"]);

function parseOverlayState(value: unknown): SkydiveOverlayState | undefined {
  if (!isPlainObject(value)) return undefined;
  const keys = Object.keys(value);
  if (keys.length !== 3 || !keys.every((key) => key === "available" || key === "mode" || key === "phase")) return undefined;
  if (!Object.hasOwn(value, "available") || !Object.hasOwn(value, "mode") || !Object.hasOwn(value, "phase")) return undefined;
  const available = value.available;
  const mode = value.mode;
  const phase = value.phase;
  if (typeof available !== "boolean" || typeof mode !== "string" || typeof phase !== "string") return undefined;
  if (!MODES.has(mode) || !PHASES.has(phase)) return undefined;
  return { available, mode: mode as SkydiveOverlayState["mode"], phase: phase as SkydiveOverlayState["phase"] };
}

/** Parses the foreground page's state message. Plain objects only; unknown keys, bad enums and arrays fail closed. */
export function parseSkydiveOverlayStateMessage(value: unknown): { readonly state: SkydiveOverlayState | undefined } | undefined {
  if (!isPlainObject(value)) return undefined;
  const keys = Object.keys(value);
  if (keys.length !== 1 || keys[0] !== "state" || !Object.hasOwn(value, "state")) return undefined;
  if (value.state === null) return { state: undefined };
  const state = parseOverlayState(value.state);
  return state ? { state } : undefined;
}

export interface SkydiveOverlayIpcDeps {
  own(event: SkydiveOverlayIpcEvent): boolean;
  setActionRegion(inside: boolean): void;
  emergencyStop(): void;
}

/** Registers the overlay page's two fixed operations; returns an idempotent cleanup for navigation, crash and quit. */
export function installSkydiveOverlayIpc(ipc: SkydiveOverlayIpcMain, deps: SkydiveOverlayIpcDeps): () => void {
  const onActionRegion = (event: SkydiveOverlayIpcEvent, ...args: unknown[]) => {
    if (!deps.own(event)) return;
    if (args.length !== 1 || typeof args[0] !== "boolean") return;
    deps.setActionRegion(args[0]);
  };
  const onEmergencyStop = (event: SkydiveOverlayIpcEvent, ...args: unknown[]) => {
    if (!deps.own(event)) return;
    if (args.length !== 0) return;
    deps.emergencyStop();
  };
  ipc.on("skydive:action-region", onActionRegion);
  ipc.on("skydive:emergency-stop", onEmergencyStop);
  let disposed = false;
  return () => {
    if (disposed) return;
    disposed = true;
    if (ipc.removeListener) {
      ipc.removeListener("skydive:action-region", onActionRegion);
      ipc.removeListener("skydive:emergency-stop", onEmergencyStop);
    } else {
      ipc.removeAllListeners?.("skydive:action-region");
      ipc.removeAllListeners?.("skydive:emergency-stop");
    }
  };
}
