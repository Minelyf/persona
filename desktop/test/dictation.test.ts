import { test } from "node:test";
import assert from "node:assert/strict";
import { PassThrough } from "node:stream";
import { EventEmitter } from "node:events";
import type { ChildProcessWithoutNullStreams } from "node:child_process";
import { DesktopDictation, dictationHelperPath } from "../src/dictation.js";

class FakeChild extends EventEmitter {
  stdin = new PassThrough(); stdout = new PassThrough(); stderr = new PassThrough(); killed = false;
  kill() { this.killed = true; return true; }
  emitEvent(event: object) { this.stdout.write(JSON.stringify(event) + "\n"); }
}
test("helper events, exclusivity, stop and cleanup", () => {
  const child = new FakeChild(), events: object[] = [];
  const controller = new DesktopDictation(e => events.push(e), "helper", () => child as unknown as ChildProcessWithoutNullStreams, () => true);
  assert.equal(controller.start("en-US"), true);
  assert.equal(controller.start(), false);
  child.emitEvent({ type: "ready" }); child.emitEvent({ type: "level", rms: 0.4 });
  child.emitEvent({ type: "transcript", text: "hello", final: false });
  controller.stop(); assert.equal(child.stdin.read()?.toString(), "stop\n");
  child.emitEvent({ type: "done", text: "hello" });
  assert.deepEqual(events.map(e => (e as { type: string }).type), ["ready", "level", "transcript", "done"]);
  assert.equal(child.killed, true);
});
test("cancellation silences later events and unavailable helpers stay hidden", () => {
  const child = new FakeChild(), events: object[] = [];
  const controller = new DesktopDictation(e => events.push(e), "helper", () => child as unknown as ChildProcessWithoutNullStreams, () => true);
  controller.start(); controller.cancel(); child.emitEvent({ type: "done", text: "late" });
  assert.equal(child.killed, true); assert.deepEqual(events, []);
  assert.equal(new DesktopDictation(() => {}, "missing", undefined, () => false).start(), false);
});
test("packaged helpers live outside asar", () => {
  assert.match(dictationHelperPath("/app/app.asar"), /app\.asar\.unpacked\/dist\/native\/macos-dictation$/);
});
test("timeout retains the latest interim text and kills the helper", async () => {
  const child = new FakeChild(), events: object[] = [];
  const controller = new DesktopDictation(e => events.push(e), "helper", () => child as unknown as ChildProcessWithoutNullStreams, () => true);
  controller.start(); child.emitEvent({ type: "transcript", text: "unfinished", final: false }); controller.stop();
  await new Promise(resolve => setTimeout(resolve, 1900));
  assert.deepEqual(events.at(-1), { type: "done", text: "unfinished" }); assert.equal(child.killed, true);
});
test("helper errors are forwarded once", () => {
  const child = new FakeChild(), events: object[] = [];
  const controller = new DesktopDictation(e => events.push(e), "helper", () => child as unknown as ChildProcessWithoutNullStreams, () => true);
  controller.start(); child.emitEvent({ type: "error", code: "speech-denied" }); child.emit("exit");
  assert.deepEqual(events, [{ type: "error", code: "speech-denied" }]);
});
