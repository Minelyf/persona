import {
  SKYDIVE_OVERLAY_WINDOW,
  type SkydiveOverlayState,
  type SkydiveOverlayWords,
} from "./skydive-overlay-model.js";
import { SkydiveOverlayController, type SkydiveOverlayWindow } from "./skydive-overlay-controller.js";
import {
  installSkydiveOverlayIpc,
  skydiveOverlayOwnsEvent,
  type SkydiveOverlayIpcEvent,
  type SkydiveOverlayIpcMain,
} from "./skydive-overlay-ipc.js";

export interface SkydiveOverlayHostDeps {
  readonly ipc: SkydiveOverlayIpcMain;
  readonly createWindow: (options: typeof SKYDIVE_OVERLAY_WINDOW) => SkydiveOverlayWindow;
  readonly words: () => SkydiveOverlayWords;
  readonly onEmergencyStop: () => void;
}

/** Electron-independent host for the transparent overlay: window lifecycle, IPC ownership and cleanup. */
export class SkydiveOverlayHost {
  private readonly controller: SkydiveOverlayController;
  private readonly uninstallIpc: () => void;
  private enabled = false;
  private current: SkydiveOverlayWindow | undefined;

  constructor(private readonly deps: SkydiveOverlayHostDeps) {
    this.controller = new SkydiveOverlayController({
      enabled: () => this.enabled,
      createWindow: options => {
        const window = this.deps.createWindow(options);
        this.current = window;
        return window;
      },
      words: () => this.deps.words(),
      onEmergencyStop: () => this.deps.onEmergencyStop(),
    });
    this.uninstallIpc = installSkydiveOverlayIpc(deps.ipc, {
      own: (event: SkydiveOverlayIpcEvent) => skydiveOverlayOwnsEvent(this.current, event),
      setActionRegion: inside => this.controller.setActionRegion(inside),
      emergencyStop: () => this.controller.emergencyStop(),
    });
  }

  applyPreference(enabled: boolean, state: SkydiveOverlayState | undefined, connected = true): void {
    this.enabled = enabled;
    this.controller.update(state, connected);
  }

  setState(state: SkydiveOverlayState | undefined, connected = true): void {
    this.controller.update(state, connected);
  }

  disconnect(): void {
    this.controller.disconnect();
  }

  emergencyStop(): void {
    this.controller.emergencyStop();
  }

  status(): { readonly visible: boolean; readonly clickThrough: boolean } {
    return this.controller.status();
  }

  dispose(): void {
    this.uninstallIpc();
    this.controller.dispose();
    this.current = undefined;
  }
}
