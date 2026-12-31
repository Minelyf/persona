// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { toast } from "../../ui/atoms";
import { ComposerDictation } from "./ComposerDictation";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const mic = vi.hoisted(() => ({ available: false, started: vi.fn(), fetched: vi.fn() }));
vi.mock("./DictationBar", () => ({
  get DictationBar() {
    mic.fetched();
    if (!mic.available) throw new TypeError("Importing a module script failed.");
    return () => { mic.started(); return <div>Listening</div>; };
  },
}));
vi.mock("../../lib/dictation-config", () => ({
  hubDictationAvailable: () => true, useDictationConfig: vi.fn(), warmDictationConfig: vi.fn(),
}));
vi.mock("../../lib/manager-choice", () => ({ useChosenManager: vi.fn(), useKnownDefault: vi.fn() }));
vi.mock("../../lib/ui-placement-activation", () => ({ countUse: vi.fn() }));
vi.mock("../../lib/error-hook", () => ({ reportBoundary: vi.fn() }));
vi.mock("../../ui/atoms", () => ({ toast: vi.fn() }));
afterEach(() => vi.restoreAllMocks());

it("ignores failed warmups and lets the person try again without opening the microphone on reconnect", async () => {
  const host = document.createElement("div");
  const root = createRoot(host, { onCaughtError: () => {} });
  const onActive = vi.fn();
  const apply = vi.fn();
  const draft = { key: "chat", keyNow: { current: "chat" }, docNow: { current: ["unfinished"] },
    input: { current: null }, canWrite: () => true, apply };
  try {
    await act(async () => root.render(<ComposerDictation draft={draft} onActive={onActive} className="" />));
    const button = () => host.querySelector("button")!;
    for (const event of ["mouseover", "pointerdown"]) {
      const before = mic.fetched.mock.calls.length;
      await act(async () => { button().dispatchEvent(new MouseEvent(event, { bubbles: true })); });
      await vi.waitFor(() => expect(mic.fetched.mock.calls.length).toBeGreaterThan(before));
    }
    expect(toast).not.toHaveBeenCalled();
    await act(async () => { button().click(); });
    await vi.waitFor(() => expect(toast).toHaveBeenCalledTimes(1));
    expect(onActive).toHaveBeenLastCalledWith(false);
    expect(button()).not.toBeNull();
    mic.available = true;
    await act(async () => { window.dispatchEvent(new Event("online")); });
    expect(mic.started).not.toHaveBeenCalled();
    expect(apply).not.toHaveBeenCalled();
    expect(draft.docNow.current).toEqual(["unfinished"]);
    await act(async () => { button().click(); });
    await vi.waitFor(() => expect(mic.started).toHaveBeenCalled());
    expect(toast).toHaveBeenCalledTimes(1);
  } finally {
    act(() => root.unmount());
  }
});
