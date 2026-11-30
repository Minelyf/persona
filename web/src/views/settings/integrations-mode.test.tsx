// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, setPairedToken } from "../../lib/api";

const hubEvents = vi.hoisted(() => ({
  listeners: new Map<string, Set<() => void>>(),
}));

const apiMock = vi.hoisted(() => vi.fn());

vi.mock("../../lib/api", async (original) => ({
  ...(await original<typeof import("../../lib/api")>()),
  api: (...args: unknown[]) => apiMock(...args),
}));

vi.mock("../../lib/store", async (original) => ({
  ...(await original<typeof import("../../lib/store")>()),
  onHubEvent: (event: string, listener: () => void) => {
    const set = hubEvents.listeners.get(event) ?? new Set<() => void>();
    set.add(listener);
    hubEvents.listeners.set(event, set);
    return () => {
      set.delete(listener);
    };
  },
}));

import {
  INTEGRATIONS_MODE_RETRY_DELAYS_MS,
  useOtherIntegrationsMode,
  type OtherIntegrationsMode,
  type OtherIntegrationsModeResult,
} from "./integrations-mode";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;
let latest: OtherIntegrationsModeResult;
let observed: OtherIntegrationsMode[];

function Harness({ manager }: { manager: string | undefined }) {
  latest = useOtherIntegrationsMode(manager);
  observed.push(latest.mode);
  return null;
}

const flush = async () => {
  for (let i = 0; i < 6; i += 1) {
    await act(async () => {
      await Promise.resolve();
    });
  }
};

beforeEach(() => {
  vi.useFakeTimers();
  apiMock.mockReset();
  hubEvents.listeners.clear();
  setPairedToken("");
  observed = [];
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.useRealTimers();
});

describe("useOtherIntegrationsMode", () => {
  it("automatically retries transient 503/network errors up to twice before resolving without flickering unavailable", async () => {
    apiMock
      .mockRejectedValueOnce(new ApiError(503, "Unavailable", { code: "assistant_offline" }, true))
      .mockRejectedValueOnce(new TypeError("Failed to fetch"))
      .mockResolvedValueOnce({ manager: "work", integrations_v2: true });

    await act(async () => root.render(<Harness manager="work" />));
    await flush();
    expect(apiMock).toHaveBeenCalledTimes(1);
    expect(latest.mode).toBe("loading");

    await act(async () => {
      await vi.advanceTimersByTimeAsync(INTEGRATIONS_MODE_RETRY_DELAYS_MS[0]!);
    });
    await flush();
    expect(apiMock).toHaveBeenCalledTimes(2);
    expect(latest.mode).toBe("loading");

    await act(async () => {
      await vi.advanceTimersByTimeAsync(INTEGRATIONS_MODE_RETRY_DELAYS_MS[1]!);
    });
    await flush();
    expect(apiMock).toHaveBeenCalledTimes(3);
    expect(latest.mode).toBe(true);
    expect(observed).not.toContain("unavailable");
  });

  it("enters unavailable after exhausting retries and recovers on manual retry() or hub hello", async () => {
    apiMock.mockRejectedValue(new ApiError(503, "Unavailable", { code: "unavailable" }, true));

    await act(async () => root.render(<Harness manager="work" />));
    await flush();
    for (const delay of INTEGRATIONS_MODE_RETRY_DELAYS_MS) {
      await act(async () => {
        await vi.advanceTimersByTimeAsync(delay);
      });
      await flush();
    }
    expect(apiMock).toHaveBeenCalledTimes(1 + INTEGRATIONS_MODE_RETRY_DELAYS_MS.length);
    expect(latest.mode).toBe("unavailable");

    // Manual retry() immediately switches to loading and recovers once the assistant answers.
    apiMock.mockResolvedValueOnce({ manager: "work", integrations_v2: true });
    await act(async () => latest.retry());
    expect(latest.mode).toBe(true);

    // If a subsequent hello finds the assistant unavailable again, a later hello recovers it.
    apiMock.mockRejectedValueOnce(new ApiError(404, "Missing", { code: "no_manager" }, true));
    await act(async () => {
      hubEvents.listeners.get("hello")?.forEach((fn) => fn());
    });
    await flush();
    expect(latest.mode).toBe("unavailable");

    apiMock.mockResolvedValueOnce({ manager: "work", integrations_v2: false });
    await act(async () => {
      hubEvents.listeners.get("hello")?.forEach((fn) => fn());
    });
    await flush();
    expect(latest.mode).toBe(false);
  });

  it("does not flash the previous assistant or hub snapshot when switching managers or credentials, and fails closed on older hubs", async () => {
    let resolveOps!: (value: { manager?: string; integrations_v2?: boolean }) => void;
    apiMock
      .mockResolvedValueOnce({ manager: "work", integrations_v2: true })
      .mockImplementationOnce(() => new Promise((resolve) => { resolveOps = resolve; }));

    await act(async () => root.render(<Harness manager="work" />));
    await flush();
    expect(latest.mode).toBe(true);

    // Switch to another assistant: very first render for "ops" must be "loading", never "work"'s true.
    observed = [];
    await act(async () => root.render(<Harness manager="ops" />));
    expect(observed[0]).toBe("loading");
    expect(observed).not.toContain(true);

    // Older hub omitting integrations_v2 resolves to false (fail closed).
    await act(async () => resolveOps({ manager: "ops" }));
    await flush();
    expect(latest.mode).toBe(false);

    // Credential change invalidates the cached snapshot immediately without flashing false.
    let resolveReauth!: (value: { manager?: string; integrations_v2?: boolean }) => void;
    apiMock.mockImplementationOnce(() => new Promise((resolve) => { resolveReauth = resolve; }));
    observed = [];
    await act(async () => setPairedToken("next-hub-token"));
    expect(observed[0]).toBe("loading");
    expect(observed).not.toContain(false);
    await act(async () => resolveReauth({ manager: "ops", integrations_v2: true }));
    await flush();
    expect(latest.mode).toBe(true);
  });
});
