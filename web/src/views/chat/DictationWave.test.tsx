// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { DictationWave } from "./DictationWave";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals(); });

it("scrolls between samples without reading theme styles each frame", async () => {
  const rect = vi.fn();
  const context = { setTransform: vi.fn(), clearRect: vi.fn(), beginPath: vi.fn(), roundRect: rect, fill: vi.fn(), fillStyle: "", globalAlpha: 1 };
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue(context as unknown as CanvasRenderingContext2D);
  vi.spyOn(HTMLCanvasElement.prototype, "clientWidth", "get").mockReturnValue(18);
  const style = vi.spyOn(window, "getComputedStyle");
  const reduced = { matches: false };
  vi.stubGlobal("matchMedia", () => reduced);
  let frame!: FrameRequestCallback;
  vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => { frame = callback; return 1; });
  vi.stubGlobal("cancelAnimationFrame", vi.fn());
  const host = document.createElement("div"), root = createRoot(host), level = { current: 0.8 };
  await act(async () => root.render(<DictationWave level={level} paused={false} />));
  const start = performance.now();
  frame(start + 91); const firstX = rect.mock.calls.at(-1)?.[0] as number;
  frame(start + 136); const secondX = rect.mock.calls.at(-1)?.[0] as number;
  expect(secondX).toBeLessThan(firstX);
  expect(style).toHaveBeenCalledTimes(1);
  await act(async () => { document.documentElement.classList.toggle("dictation-test-theme"); await Promise.resolve(); });
  expect(style).toHaveBeenCalledTimes(2);
  await act(async () => root.unmount());
  document.documentElement.classList.remove("dictation-test-theme");
});
