// A bookmarked assistant can have a different Labs setting from the sidebar's assistant.
// Probes /assistant with bounded short-backoff retries for transient 503 / network failures,
// exposes an in-place retry() callback when unavailable, recovers automatically on hub hello,
// and keys results by (manager, credential, attempt) so switching assistants or hubs never flashes stale state.
import { useCallback, useEffect, useState, useSyncExternalStore } from "react";
import {
  api, ApiError, credentialOwner, HubTimeoutError, isAbort, isTransient, subscribeCredentialOwner,
} from "../../lib/api";
import { MANAGER_HEADER } from "../../lib/manager-choice";
import { onHubEvent } from "../../lib/store";

export type OtherIntegrationsMode = boolean | "loading" | "unavailable";

export interface OtherIntegrationsModeResult {
  mode: OtherIntegrationsMode;
  retry: () => void;
}

/** Bounded short backoff intervals (ms) before surfacing unavailable on transient 503/network probe failures. */
export const INTEGRATIONS_MODE_RETRY_DELAYS_MS: readonly number[] = [250, 600];

function isRetryableProbeError(error: unknown): boolean {
  if (isAbort(error)) return false;
  if (isTransient(error) || error instanceof HubTimeoutError) return true;
  return error instanceof ApiError && error.status === 503;
}

export function useOtherIntegrationsMode(manager: string | undefined): OtherIntegrationsModeResult {
  const credential = useSyncExternalStore(subscribeCredentialOwner, credentialOwner, credentialOwner);
  const [attempt, setAttempt] = useState(0);
  const [answer, setAnswer] = useState<{
    manager: string | undefined;
    credential: string;
    attempt: number;
    mode: OtherIntegrationsMode;
  }>({ manager, credential, attempt, mode: "loading" });

  useEffect(() => {
    if (!manager) return;
    let request: AbortController | undefined;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let disposed = false;

    const clearTimer = () => {
      if (timer !== undefined) {
        clearTimeout(timer);
        timer = undefined;
      }
    };

    const load = (retryIndex = 0) => {
      if (disposed) return;
      clearTimer();
      request?.abort();
      const controller = new AbortController();
      request = controller;
      const publish = (mode: OtherIntegrationsMode) => {
        if (!disposed && !controller.signal.aborted) {
          setAnswer({ manager, credential, attempt, mode });
        }
      };
      void api<{ manager?: string; integrations_v2?: boolean }>("/assistant", {
        headers: { [MANAGER_HEADER]: manager },
        signal: controller.signal,
      }).then(
        (profile) => publish(profile.manager === manager ? profile.integrations_v2 === true : "unavailable"),
        (error) => {
          if (disposed || controller.signal.aborted || isAbort(error)) return;
          if (isRetryableProbeError(error) && retryIndex < INTEGRATIONS_MODE_RETRY_DELAYS_MS.length) {
            timer = setTimeout(() => {
              timer = undefined;
              load(retryIndex + 1);
            }, INTEGRATIONS_MODE_RETRY_DELAYS_MS[retryIndex]);
            return;
          }
          publish("unavailable");
        },
      );
    };

    load(0);
    const stop = onHubEvent("hello", () => {
      if (disposed) return;
      setAnswer((prev) => (
        prev.manager === manager && prev.credential === credential && prev.attempt === attempt && prev.mode === "unavailable"
          ? { manager, credential, attempt, mode: "loading" }
          : prev
      ));
      load(0);
    });
    return () => {
      disposed = true;
      clearTimer();
      request?.abort();
      stop();
    };
  }, [manager, credential, attempt]);

  const retry = useCallback(() => setAttempt((n) => n + 1), []);
  const current = answer.manager === manager && answer.credential === credential && answer.attempt === attempt;
  return { mode: current ? answer.mode : "loading", retry };
}
