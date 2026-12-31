// @vitest-environment jsdom
import { act, Component, Suspense, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { reloadIfStaleBuild } from "../lib/chunk-recovery";
import { toast } from "../ui/atoms";
import { lazy, lazyPart, RETRY_MS } from "./LazyPart";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

vi.mock("../ui/atoms", () => ({ toast: vi.fn() }));
vi.mock("../lib/error-hook", () => ({ reportBoundary: vi.fn() }));
vi.mock("../lib/chunk-recovery", async (original) => ({
  ...await original<typeof import("../lib/chunk-recovery")>(), reloadIfStaleBuild: vi.fn(),
}));

class Chat extends Component<{ children: ReactNode }, { failed: boolean }> {
  state = { failed: false };
  static getDerivedStateFromError() { return { failed: true }; }
  render() {
    return this.state.failed ? "Chat failed" : (
      <><textarea defaultValue="draft" /><Suspense fallback={null}>{this.props.children}</Suspense></>
    );
  }
}

const offline = new TypeError("Failed to fetch dynamically imported module: https://persona.example/assets/ComposerPanel.js");
const reconnect = () => act(async () => { window.dispatchEvent(new Event("online")); });
let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  vi.useFakeTimers();
  vi.clearAllMocks();
  host = document.createElement("div");
  root = createRoot(host, { onCaughtError: () => {} });
});
afterEach(() => {
  act(() => root.unmount());
  vi.useRealTimers();
});

it("keeps a draft mounted, notifies once and still checks for a new build after several missed retries", async () => {
  let connected = false;
  const load = vi.fn(async () => {
    if (!connected) throw offline;
    return () => <div>Choices</div>;
  });
  const Panel = lazyPart(load, true);
  await act(async () => root.render(<Chat><Panel /></Chat>));
  const field = host.querySelector("textarea")!;
  field.value = "draft @";
  expect(toast).toHaveBeenCalledTimes(1);
  await act(async () => { await vi.advanceTimersByTimeAsync(RETRY_MS * 2); });
  await reconnect();
  await reconnect();
  expect(vi.mocked(reloadIfStaleBuild).mock.calls.length).toBeGreaterThanOrEqual(4);
  expect(reloadIfStaleBuild).toHaveBeenLastCalledWith(offline);
  expect(toast).toHaveBeenCalledTimes(1);
  connected = true;
  await reconnect();
  expect(host.textContent).toContain("Choices");
  expect(host.querySelector("textarea")).toBe(field);
  expect(field.value).toBe("draft @");
  expect(Panel.ready()).toBe(true);
  expect(toast).toHaveBeenCalledTimes(1);
});

it("retries a default export without an online event, keeping passive failures quiet", async () => {
  const load = vi.fn(async () => ({ default: () => <div>Response</div> })).mockRejectedValueOnce(offline);
  const Answer = lazy(load);
  await act(async () => root.render(<Chat><Answer /></Chat>));
  expect(host.textContent).toBe("draft");
  await act(async () => { await vi.advanceTimersByTimeAsync(RETRY_MS); });
  expect(host.textContent).toContain("Response");
  expect(toast).not.toHaveBeenCalled();
});

it("discards a rejected React lazy import before the next opening and shares a successful one", async () => {
  const load = vi.fn(async () => () => <div>Ready</div>).mockRejectedValueOnce(offline);
  const Details = lazy(load, true);
  const open = () => act(async () => root.render(<Chat><Details /></Chat>));
  const close = () => act(async () => root.render(<Chat>{null}</Chat>));
  await open();
  expect(toast).toHaveBeenCalledTimes(1);
  await close();
  await open();
  expect(host.textContent).toContain("Ready");
  await close();
  await open();
  expect(host.textContent).toContain("Ready");
  expect(load).toHaveBeenCalledTimes(2);
  expect(toast).toHaveBeenCalledTimes(1);
});

it("does not bring a dismissed part back when the hub returns", async () => {
  const load = vi.fn(async () => { throw offline; });
  const Panel = lazyPart(load);
  await act(async () => root.render(<Chat><Panel /></Chat>));
  await act(async () => root.render(<Chat>{null}</Chat>));
  const attempts = load.mock.calls.length;
  expect(attempts).toBeGreaterThan(0);
  await reconnect();
  await act(async () => { await vi.advanceTimersByTimeAsync(RETRY_MS); });
  expect(load).toHaveBeenCalledTimes(attempts);
});

it.each(["render", "module"])("lets an ordinary %s error reach the existing page boundary", async (where) => {
  const crash = () => { throw new Error("Invalid data"); };
  const Panel = lazyPart(async () => where === "module" ? crash() : crash, true);
  await act(async () => root.render(<Chat><Panel /></Chat>));
  expect(host.textContent).toBe("Chat failed");
  expect(toast).not.toHaveBeenCalled();
  expect(reloadIfStaleBuild).not.toHaveBeenCalled();
});
