// Skydive desktop overlay model: a default-hidden, opt-in, capability-gated transparent click-through overlay that
// shows the current co-pilot mode and an Emergency Stop action region. No Electron here so tests run it directly.

export type SkydiveMode = "copilot" | "autopilot" | "emergency_stop";
export type SkydivePhase = "running" | "paused" | "stopped";

export interface SkydiveOverlayState {
  readonly available: boolean;
  readonly mode: SkydiveMode;
  readonly phase: SkydivePhase;
}

export interface SkydiveOverlayWords {
  readonly title: string;
  readonly copilot: string;
  readonly autopilot: string;
  readonly emergencyStop: string;
  readonly paused: string;
  readonly stopped: string;
}

export const SKYDIVE_OVERLAY_WORDS: SkydiveOverlayWords = {
  title: "Skydive",
  copilot: "Co-pilot",
  autopilot: "Autopilot",
  emergencyStop: "Emergency Stop",
  paused: "Paused",
  stopped: "Stopped",
};

/** Localized overlay words from the desktop locale catalogs, falling back to English for a missing key. */
export function skydiveOverlayWordsFromStrings(strings: Readonly<Record<string, string>>, fallback: SkydiveOverlayWords = SKYDIVE_OVERLAY_WORDS): SkydiveOverlayWords {
  return {
    title: strings.skydive_overlay_title ?? fallback.title,
    copilot: strings.skydive_overlay_copilot ?? fallback.copilot,
    autopilot: strings.skydive_overlay_autopilot ?? fallback.autopilot,
    emergencyStop: strings.skydive_overlay_emergency_stop ?? fallback.emergencyStop,
    paused: strings.skydive_overlay_paused ?? fallback.paused,
    stopped: strings.skydive_overlay_stopped ?? fallback.stopped,
  };
}

/** The overlay's BrowserWindow options: transparent, always on top, click-through by default. */
export const SKYDIVE_OVERLAY_WINDOW = {
  show: false,
  frame: false,
  transparent: true,
  alwaysOnTop: true,
  backgroundColor: "#00000000",
  resizable: false,
  movable: false,
  minimizable: false,
  maximizable: false,
  fullscreenable: false,
  focusable: false,
  skipTaskbar: true,
  hasShadow: false,
  type: "panel",
  title: "Skydive",
} as const;

/** The overlay is opt-in and hidden by default; capability negotiation alone never exposes it. */
export const SKYDIVE_OVERLAY_DEFAULT_ENABLED = false;

export interface SkydiveOverlayView {
  readonly title: string;
  readonly modeLabel: string;
  readonly phaseLabel: string;
  readonly emergencyStop: string;
  readonly clickThrough: boolean;
}

export interface SkydiveOverlayDisplay {
  readonly workArea: { readonly x: number; readonly y: number; readonly width: number; readonly height: number };
}

export interface SkydiveOverlayRect {
  readonly x: number;
  readonly y: number;
  readonly width: number;
  readonly height: number;
}

export const SKYDIVE_OVERLAY_WIDTH = 320;
export const SKYDIVE_OVERLAY_HEIGHT = 72;

export function skydiveOverlayEnabled(optIn: boolean | undefined, available: boolean): boolean {
  return optIn === true && available;
}

/** Visible only while explicitly enabled, connected, capability-gated and not stopped or disconnected. */
export function skydiveOverlayVisible(
  state: SkydiveOverlayState | undefined,
  connected: boolean,
  optIn: boolean | undefined,
): boolean {
  return connected && optIn === true && state !== undefined && state.available
    && state.mode !== "emergency_stop" && state.phase !== "stopped";
}

export function skydiveOverlayRect(display: SkydiveOverlayDisplay): SkydiveOverlayRect {
  const area = display.workArea;
  const x = Math.round(area.x + area.width - SKYDIVE_OVERLAY_WIDTH - 16);
  const y = Math.round(area.y + 16);
  return { x, y, width: SKYDIVE_OVERLAY_WIDTH, height: SKYDIVE_OVERLAY_HEIGHT };
}

export function skydiveOverlayView(
  state: SkydiveOverlayState | undefined,
  words: SkydiveOverlayWords = SKYDIVE_OVERLAY_WORDS,
): SkydiveOverlayView | undefined {
  if (!state || !state.available) return undefined;
  const modeLabel = state.mode === "autopilot" ? words.autopilot
    : state.mode === "emergency_stop" ? words.stopped : words.copilot;
  const phaseLabel = state.phase === "paused" ? words.paused : state.phase === "stopped" ? words.stopped : "";
  return {
    title: words.title,
    modeLabel,
    phaseLabel,
    emergencyStop: words.emergencyStop,
    clickThrough: true,
  };
}

/** Whether a pointer is inside the Emergency Stop action region (so clicks can reach the button). */
export function skydiveOverlayActionRegionContains(
  rect: SkydiveOverlayRect,
  point: { readonly x: number; readonly y: number },
): boolean {
  const actionWidth = 132;
  const actionHeight = 44;
  const actionX = rect.x + rect.width - actionWidth - 12;
  const actionY = rect.y + Math.round((rect.height - actionHeight) / 2);
  return point.x >= actionX && point.x <= actionX + actionWidth && point.y >= actionY && point.y <= actionY + actionHeight;
}
