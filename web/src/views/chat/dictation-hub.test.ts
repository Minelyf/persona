// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { computeRmsLevel, downsampleToPcm16, HubDictationSession } from "./dictation-hub";
class Socket {
  readyState = 1;
  onopen: (() => void) | null = null; onclose: (() => void) | null = null; onerror: (() => void) | null = null;
  onmessage: ((event: { data: string }) => void) | null = null;
  send = vi.fn(); close = vi.fn();
  message(frame: unknown) { this.onmessage?.({ data: JSON.stringify(frame) }); }
}
const callbacks = () => ({ ready: vi.fn(), text: vi.fn(), level: vi.fn(), error: vi.fn(), done: vi.fn() });
beforeEach(() => vi.useFakeTimers());
afterEach(() => vi.useRealTimers());
function fixture() {
  const socket = new Socket(), c = callbacks(), close = vi.fn();
  let sample: (data: Float32Array, rate: number) => void = () => {};
  const audio = { stream: {} as MediaStream, close, start: async (cb: typeof sample) => { sample = cb; } };
  const session = new HubDictationSession(c, { createSocket: () => socket as unknown as WebSocket, openAudio: async () => audio });
  return { socket, c, close, session, sample: (data: Float32Array, rate: number) => sample(data, rate) };
}
describe("Hub dictation", () => {
  it("encodes downsampled PCM and maps RMS", () => {
    expect([...downsampleToPcm16(Float32Array.from([-1, 0, 1, 0]), 32000)]).toEqual([-32768, 32767]);
    expect(downsampleToPcm16(new Float32Array(44100), 44100)).toHaveLength(16000);
    expect(computeRmsLevel(new Float32Array(10))).toBe(0);
    expect(computeRmsLevel(Float32Array.from([1, -1]))).toBe(1);
  });
  it("streams audio and retains sentences and interim after stop", async () => {
    const f = fixture(); await f.session.start(); f.socket.onopen?.();
    expect(JSON.parse(f.socket.send.mock.calls[0][0])).toMatchObject({ type: "start" });
    f.socket.message({ type: "ready" }); await Promise.resolve();
    f.sample(new Float32Array(4800).fill(0.5), 48000);
    const audio = f.socket.send.mock.calls[1][0] as ArrayBuffer;
    expect(audio.byteLength).toBe(3200); expect(new DataView(audio).getInt16(0, true)).toBe(16384);
    f.socket.message({ type: "sentence", text: "hello" }); f.socket.message({ type: "interim", text: "world" });
    f.session.stop(); expect(f.close).toHaveBeenCalledOnce();
    expect(JSON.parse(f.socket.send.mock.calls[2][0])).toEqual({ type: "stop" });
    f.socket.message({ type: "done" });
    expect(f.c.text).toHaveBeenLastCalledWith("hello world"); expect(f.c.done).toHaveBeenCalledOnce(); expect(f.socket.close).toHaveBeenCalledOnce();
  });
  it("keeps interim on stop timeout and releases audio on cancellation", async () => {
    const f = fixture(); await f.session.start(); f.socket.onopen?.(); f.socket.message({ type: "ready" }); await Promise.resolve();
    f.socket.message({ type: "interim", text: "unfinished" }); f.session.stop(); vi.advanceTimersByTime(2500);
    expect(f.c.text).toHaveBeenLastCalledWith("unfinished"); expect(f.c.done).toHaveBeenCalledOnce();
    const g = fixture(); await g.session.start(); g.session.cancel(); expect(g.close).toHaveBeenCalledOnce(); expect(g.socket.close).toHaveBeenCalledOnce();
  });
  it("reports upstream and microphone errors without leaking resources", async () => {
    const f = fixture(); await f.session.start(); f.socket.message({ type: "error", code: "upstream_busy" });
    expect(f.c.error).toHaveBeenCalledWith("upstream_busy"); expect(f.close).toHaveBeenCalledOnce();
    const c = callbacks(), session = new HubDictationSession(c, { openAudio: async () => { throw new DOMException("denied", "NotAllowedError"); } });
    await session.start(); expect(c.error).toHaveBeenCalledWith("not-allowed");
  });
});
