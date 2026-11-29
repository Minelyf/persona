import { accessSync, constants } from "node:fs";
import { spawn, type ChildProcessWithoutNullStreams } from "node:child_process";
import { join } from "node:path";
import { createInterface } from "node:readline";
import type { DesktopDictationEvent } from "../../spec/desktop-bridge.js";

export class DesktopDictation {
  private child: ChildProcessWithoutNullStreams | undefined;
  private timer: ReturnType<typeof setTimeout> | undefined;
  private latest = "";
  constructor(private readonly send: (event: DesktopDictationEvent) => void, private readonly helper: string,
    private readonly launch: (path: string, args: string[]) => ChildProcessWithoutNullStreams = (path, args) => spawn(path, args, { stdio: "pipe" }),
    private readonly canRun: () => boolean = () => {
      if (process.platform !== "darwin") return false;
      try { accessSync(helper, constants.X_OK); return true; } catch { return false; }
    }) {}
  supported(): boolean { return this.canRun(); }
  start(lang?: string): boolean {
    if (this.child || !this.supported()) return false;
    this.latest = "";
    let child: ChildProcessWithoutNullStreams;
    try { child = this.launch(this.helper, lang ? ["--lang", lang.slice(0, 80)] : []); }
    catch { return false; }
    this.child = child;
    child.stderr.resume();
    createInterface({ input: child.stdout }).on("line", line => {
      if (this.child !== child || line.length > 100_000) return;
      let event: DesktopDictationEvent;
      try { event = JSON.parse(line) as DesktopDictationEvent; } catch { return; }
      if (!event || typeof event !== "object") return;
      if (event.type === "transcript" && typeof event.text === "string" && typeof event.final === "boolean") this.latest = event.text;
      else if (event.type === "done" && typeof event.text === "string") this.latest = event.text;
      else if (event.type === "level" && (typeof event.rms !== "number" || !Number.isFinite(event.rms))) return;
      else if (event.type === "error" && !["not-allowed", "speech-denied", "audio-capture", "unavailable", "failed"].includes(event.code)) return;
      else if (!["ready", "level", "transcript", "done", "error"].includes(event.type)) return;
      if (event.type === "transcript" && (typeof event.text !== "string" || typeof event.final !== "boolean")) return;
      if (event.type === "done" && typeof event.text !== "string") return;
      this.send(event);
      if (event.type === "done" || event.type === "error") { this.clear(child); child.kill(); }
    });
    child.on("error", () => { if (this.child === child) { this.send({ type: "error", code: "failed" }); this.clear(child); } });
    child.on("exit", () => { if (this.child === child) { this.send({ type: "done", text: this.latest }); this.clear(child); } });
    return true;
  }
  stop(): void {
    const child = this.child;
    if (!child || this.timer) return;
    child.stdin.write("stop\n");
    this.timer = setTimeout(() => {
      if (this.child !== child) return;
      this.send({ type: "done", text: this.latest });
      this.clear(child);
      child.kill("SIGKILL");
    }, 1800);
  }
  cancel(): void {
    const child = this.child;
    if (!child) return;
    this.clear(child);
    child.kill("SIGKILL");
  }
  private clear(child: ChildProcessWithoutNullStreams): void {
    if (this.child !== child) return;
    this.child = undefined;
    if (this.timer) clearTimeout(this.timer);
    this.timer = undefined;
  }
}
export function dictationHelperPath(appPath: string): string {
  return join(appPath.replace(/app\.asar$/, "app.asar.unpacked"), "dist", "native", "macos-dictation");
}
