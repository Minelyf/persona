import { contextBridge, ipcRenderer } from "electron";

// The Skydive overlay page's fixed operations: view updates come in; the action region and Emergency Stop go out.
// No hub, token, path or other IPC is exposed.
const shell = Object.freeze({
  onView(callback: (view: unknown) => void): void {
    ipcRenderer.on("skydive:view", (_event: Electron.IpcRendererEvent, view: unknown) => callback(view));
  },
  actionRegion(inside: boolean): void {
    ipcRenderer.send("skydive:action-region", inside === true);
  },
  emergencyStop(): void {
    ipcRenderer.send("skydive:emergency-stop");
  },
});

contextBridge.exposeInMainWorld("skydiveOverlayShell", shell);
