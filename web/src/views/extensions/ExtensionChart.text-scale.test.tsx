// @vitest-environment jsdom
// Chart labels measured at the page's text size (#51348 follow-up): the axis room and the label thinning follow Small /
// Standard / Large, and change at once when the text size changes, with no remount.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { UIItem } from "../../lib/extension-ui";
import { loadPages } from "../../lib/lazy-page";
import { setTextSize, type TextSize } from "../../ui/look";
import { ExtensionChart } from "./ExtensionChart";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
const WIDTH = 326;
let host: HTMLDivElement;
let root: Root;

beforeAll(() => loadPages());
beforeEach(() => {
  localStorage.clear();
  vi.stubGlobal("ResizeObserver", class {
    constructor(private cb: ResizeObserverCallback) {}
    observe() { this.cb([{ contentRect: { width: WIDTH } } as ResizeObserverEntry], this as unknown as ResizeObserver); }
    unobserve() {}
    disconnect() {}
  });
  vi.spyOn(Element.prototype, "getBoundingClientRect").mockReturnValue({ left: 0, top: 0, right: WIDTH, bottom: 166, width: WIDTH, height: 166, x: 0, y: 0, toJSON() {} } as DOMRect);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  act(() => setTextSize("standard"));
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const labels = ["D1", "D2", "D3", "D4", "D5", "D6", "D7"];
const points = (values: number[]) => values.map((value, i) => ({ label: labels[i], value }));
// A plain line chart (the first engine) and one with a reference line (the v17 engine); values in millions, so the axis
// labels are wider than the axis's 28 px minimum at every text size.
const plain: UIItem = { type: "chart", kind: "line", title: "Steps", series: [{ name: "Steps", points: points([1250000, 980000, 1520000, 1130000, 1360000, 1040000, 1470000]) }] };
const v17: UIItem = { ...plain, title: "Weight", reference_lines: [{ value: 1250000, label: "Goal", tone: "caution" }] };
/** The room the axes keep, measured from their widest labels: the chart's width less the plot's. */
const plotRoom = () => WIDTH - Number(host.querySelector("rect[data-chart-hit]")!.getAttribute("width"));

describe.each([["the first engine", plain], ["the v17 engine", v17]] as const)("%s", (_name, item) => {
  it("keeps more axis room at Large and less at Small than at Standard", () => {
    const at = (size: TextSize) => {
      act(() => setTextSize(size));
      act(() => root.render(<ExtensionChart item={item} />));
      const r = plotRoom();
      act(() => root.render(<></>));
      return r;
    };
    const [small, standard, large] = [at("small"), at("standard"), at("large")];
    expect(small).toBeLessThan(standard);
    expect(large).toBeGreaterThan(standard);
  });

  it("measures again when the text size changes, without a remount", () => {
    act(() => root.render(<ExtensionChart item={item} />));
    const before = plotRoom();
    const chart = host.querySelector("rect[data-chart-hit]");
    act(() => setTextSize("large"));
    expect(host.querySelector("rect[data-chart-hit]")).toBe(chart);
    expect(plotRoom()).toBeGreaterThan(before);
    act(() => setTextSize("standard"));
    expect(plotRoom()).toBe(before);
  });
});
