// The web Skydive co-pilot entry, mode status and Emergency Stop control. Hidden by default: rendered only when the
// owner opted in (localStorage persona.skydive.optin = "1") and the hub reports the capability available for the
// machine. Mounted from the computer section on the machine page; no other surface mounts it.
import { useCallback, useEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { Button } from "../../ui/atoms";
import {
  emergencyStopSkydive,
  readSkydiveState,
  resetSkydive,
  setSkydiveMode,
  skydiveErrorMessage,
  skydiveHasActiveLease,
  skydiveModeLabelKey,
  skydiveOptedIn,
  skydivePhaseLabelKey,
  skydiveVisible,
  type SkydiveFetcher,
  type SkydiveState,
} from "./skydive";

const DEFAULT_POLL_MS = 3000;

export interface SkydiveSectionProps {
  readonly machineId: string;
  readonly optedIn?: boolean;
  readonly state?: SkydiveState;
  readonly fetcher?: SkydiveFetcher;
  readonly onState?: (state: SkydiveState | undefined) => void;
  readonly pollIntervalMs?: number;
}

export function SkydiveSection({ machineId, optedIn, state: controlled, fetcher, onState, pollIntervalMs = DEFAULT_POLL_MS }: SkydiveSectionProps) {
  const opted = optedIn ?? skydiveOptedIn();
  const [state, setState] = useState<SkydiveState | undefined>(controlled);
  const [error, setError] = useState<string | undefined>(undefined);
  const [busy, setBusy] = useState(false);
  const onStateRef = useRef(onState);
  onStateRef.current = onState;

  useEffect(() => {
    if (controlled !== undefined) setState(controlled);
  }, [controlled]);

  const apply = useCallback((next: SkydiveState | undefined) => {
    if (!next) return;
    setState(next);
    onStateRef.current?.(next);
  }, []);

  const refresh = useCallback(async () => {
    try {
      const next = await readSkydiveState(machineId, fetcher);
      apply(next);
    } catch (err) {
      setError(skydiveErrorMessage(err));
    }
  }, [machineId, fetcher, apply]);

  useEffect(() => {
    if (!opted || !machineId) return;
    void refresh();
    if (pollIntervalMs <= 0) return;
    const timer = setInterval(() => { void refresh(); }, pollIntervalMs);
    return () => clearInterval(timer);
  }, [opted, machineId, pollIntervalMs, refresh]);

  // The desktop shell mirrors the foreground page's Skydive state into its transparent overlay; null hides it.
  useEffect(() => {
    const desktop = typeof window !== "undefined" ? window.personaDesktop : undefined;
    if (!desktop?.setSkydiveState) return;
    if (!opted || !state || state.available !== true) desktop.setSkydiveState(null);
    else desktop.setSkydiveState({ available: true, mode: state.mode, phase: state.phase });
  }, [opted, state]);

  const phaseKey = state ? skydivePhaseLabelKey(state.phase) : undefined;
  const stopped = state !== undefined && (state.mode === "emergency_stop" || state.phase === "stopped");
  const paused = state !== undefined && !stopped && (state.phase === "paused" || state.human_preempted === true);
  const nextMode = state?.mode === "autopilot" ? "copilot" : "autopilot";
  const activeLease = state !== undefined && skydiveHasActiveLease(state);
  const autopilotBlocked = nextMode === "autopilot" && !activeLease;

  const changeMode = useCallback(async () => {
    if (!state || autopilotBlocked) return;
    setBusy(true);
    setError(undefined);
    try {
      const options = nextMode === "autopilot"
        ? { leaseEpoch: state.lease_epoch, approvalRevision: state.approval_revision, reason: "web copilot mode" }
        : { reason: "web copilot mode" };
      apply(await setSkydiveMode(machineId, nextMode, options, fetcher));
    } catch (err) {
      setError(skydiveErrorMessage(err));
    } finally {
      setBusy(false);
    }
  }, [state, autopilotBlocked, nextMode, machineId, fetcher, apply]);

  const stop = useCallback(async () => {
    setBusy(true);
    setError(undefined);
    try {
      const next = await emergencyStopSkydive(machineId, "owner emergency stop", fetcher);
      if (next) apply(next);
      else await refresh();
    } catch (err) {
      // Never show Stopped optimistically: keep the real state and the retry entry, and poll the hub's truth.
      setError(skydiveErrorMessage(err));
      await refresh();
    } finally {
      setBusy(false);
    }
  }, [machineId, fetcher, apply, refresh]);

  const reset = useCallback(async () => {
    setBusy(true);
    setError(undefined);
    try {
      const next = await resetSkydive(machineId, "owner reset", fetcher);
      if (next) apply(next);
      else await refresh();
    } catch (err) {
      setError(skydiveErrorMessage(err));
      await refresh();
    } finally {
      setBusy(false);
    }
  }, [machineId, fetcher, apply, refresh]);

  // The desktop overlay's Emergency Stop button invokes the same authenticated request through this page.
  const stopRef = useRef(stop);
  stopRef.current = stop;
  useEffect(() => {
    const desktop = typeof window !== "undefined" ? window.personaDesktop : undefined;
    const off = desktop?.onSkydiveEmergencyStop?.(() => { void stopRef.current(); });
    return () => {
      off?.();
      desktop?.setSkydiveState?.(null);
    };
  }, []);

  if (!skydiveVisible(opted, state) || !state) return null;

  return (
    <div data-testid="skydive-copilot" className="mx-2.5 mb-2 flex shrink-0 flex-wrap items-center gap-2 rounded-card border border-line bg-surface px-2.5 py-2 text-tree-row text-ink-2 shadow-card">
      <div className="min-w-0 flex-1">
        <div className="truncate text-meta font-medium text-ink-3">{t("voice.skydive_title")}</div>
        <div className="truncate font-medium text-ink">
          {t(skydiveModeLabelKey(state.mode))}
          {phaseKey ? <span className="ml-1 text-ink-3">{t(phaseKey)}</span> : null}
        </div>
        {autopilotBlocked && (
          <div data-testid="skydive-lease-required" className="truncate text-meta text-ink-3">{t("voice.skydive_lease_required")}</div>
        )}
      </div>
      {!stopped && !paused && (
        <>
          <Button size="sm" disabled={busy || autopilotBlocked} onClick={() => { void changeMode(); }} testId="skydive-mode-toggle" data-testid="skydive-mode-toggle">
            {t(nextMode === "autopilot" ? "voice.skydive_enable_autopilot" : "voice.skydive_switch_copilot")}
          </Button>
          <Button size="sm" tone="danger" disabled={busy} onClick={() => { void stop(); }} testId="skydive-emergency-stop" data-testid="skydive-emergency-stop">
            {t("voice.skydive_emergency_stop")}
          </Button>
        </>
      )}
      {paused && (
        <>
          <Button size="sm" disabled={busy} onClick={() => { void reset(); }} testId="skydive-reset" data-testid="skydive-reset">
            {t("voice.skydive_reset")}
          </Button>
          <Button size="sm" tone="danger" disabled={busy} onClick={() => { void stop(); }} testId="skydive-emergency-stop" data-testid="skydive-emergency-stop">
            {t("voice.skydive_emergency_stop")}
          </Button>
        </>
      )}
      {stopped && (
        <Button size="sm" disabled={busy} onClick={() => { void reset(); }} testId="skydive-reset" data-testid="skydive-reset">
          {t("voice.skydive_reset")}
        </Button>
      )}
      {error && (
        <p role="alert" data-testid="skydive-error" className="w-full text-meta text-orange">
          {t("voice.skydive_action_failed")} {error}
        </p>
      )}
    </div>
  );
}
