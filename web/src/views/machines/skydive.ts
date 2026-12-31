import { ApiError, api } from "../../lib/api";

// Skydive web co-pilot model: opt-in and capability-gated (default hidden). The hub exposes the control plane at
// /api/v1/skydive/*; the web client reads state, requests mode changes, Emergency Stop and the owner Reset. Every
// request surfaces its failure as a typed error instead of hiding it, so the UI can show the reason and let the
// person retry.

export type SkydiveMode = "copilot" | "autopilot" | "emergency_stop";
export type SkydivePhase = "running" | "paused" | "stopped";

export interface SkydiveState {
  readonly mode: SkydiveMode;
  readonly phase: SkydivePhase;
  readonly lease_epoch: number;
  readonly approval_revision: number;
  readonly human_epoch?: number;
  readonly generation?: number;
  readonly queued?: number;
  readonly revoked_lease?: boolean;
  readonly human_preempted?: boolean;
  readonly available?: boolean;
}

export class SkydiveRequestError extends Error {
  readonly code: string | undefined;
  readonly status: number | undefined;

  constructor(message: string, options: { code?: string; status?: number } = {}) {
    super(message);
    this.name = "SkydiveRequestError";
    this.code = options.code;
    this.status = options.status;
  }
}

export function skydiveErrorMessage(error: unknown): string {
  if (error instanceof SkydiveRequestError) return error.message;
  if (error instanceof Error) return error.message;
  return String(error);
}

function requestError(error: unknown): SkydiveRequestError {
  if (error instanceof ApiError) {
    const body = error.body as Record<string, unknown>;
    const detail = typeof body.error === "string" && body.error ? body.error : error.message;
    const code = error.code;
    return new SkydiveRequestError(code ? `${detail} (${code})` : detail, { code, status: error.status });
  }
  if (error instanceof Error) return new SkydiveRequestError(error.message);
  return new SkydiveRequestError(String(error));
}

export const SKYDIVE_OPT_IN_KEY = "persona.skydive.optin";

export function skydiveOptedIn(storage: Pick<Storage, "getItem"> | undefined = typeof localStorage !== "undefined" ? localStorage : undefined): boolean {
  try {
    return storage?.getItem(SKYDIVE_OPT_IN_KEY) === "1";
  } catch {
    return false;
  }
}

export function skydiveVisible(optedIn: boolean, state: SkydiveState | undefined): boolean {
  return optedIn && state !== undefined && state.available === true;
}

/** Whether the snapshot carries a live lease that may enter autopilot without asking for a new one. */
export function skydiveHasActiveLease(state: SkydiveState): boolean {
  return state.lease_epoch > 0
    && state.approval_revision > 0
    && state.phase === "running"
    && state.revoked_lease !== true
    && state.human_preempted !== true;
}

/** Whether the state is latched after a human preemption or Emergency Stop and needs an explicit owner reset. */
export function skydiveNeedsReset(state: SkydiveState): boolean {
  return state.mode === "emergency_stop"
    || state.phase === "stopped"
    || state.phase === "paused"
    || state.human_preempted === true;
}

export function skydiveModeLabelKey(mode: SkydiveMode): string {
  switch (mode) {
    case "autopilot": return "voice.skydive_mode_autopilot";
    case "emergency_stop": return "voice.skydive_mode_stopped";
    default: return "voice.skydive_mode_copilot";
  }
}

export function skydivePhaseLabelKey(phase: SkydivePhase): string | undefined {
  switch (phase) {
    case "paused": return "voice.skydive_phase_paused";
    case "stopped": return "voice.skydive_phase_stopped";
    default: return undefined;
  }
}

export interface SkydiveFetcher {
  <T>(path: string, init?: { method?: string; json?: unknown }): Promise<T>;
}

async function call<T>(fetcher: SkydiveFetcher, path: string, init?: { method?: string; json?: unknown }): Promise<T> {
  try {
    return await fetcher<T>(path, init);
  } catch (error) {
    throw requestError(error);
  }
}

export async function readSkydiveState(machineId: string, fetcher: SkydiveFetcher = api): Promise<SkydiveState | undefined> {
  if (!machineId) return undefined;
  const out = await call<{ state: SkydiveState; available: boolean }>(fetcher, `/skydive/state?machine=${encodeURIComponent(machineId)}`);
  if (!out.state) throw new SkydiveRequestError("the hub returned no Skydive state");
  return { ...out.state, available: out.available };
}

export async function setSkydiveMode(
  machineId: string,
  mode: SkydiveMode,
  options: { leaseEpoch?: number; approvalRevision?: number; reason?: string } = {},
  fetcher: SkydiveFetcher = api,
): Promise<SkydiveState | undefined> {
  if (!machineId) return undefined;
  const leaseEpoch = options.leaseEpoch ?? 0;
  const approvalRevision = options.approvalRevision ?? 0;
  if (mode === "autopilot" && (leaseEpoch <= 0 || approvalRevision <= 0)) {
    throw new SkydiveRequestError("autopilot requires an active control lease and approval revision", { code: "lease_required" });
  }
  const body: Record<string, unknown> = { machine: machineId, mode };
  if (leaseEpoch > 0) body.lease_epoch = leaseEpoch;
  if (approvalRevision > 0) body.approval_revision = approvalRevision;
  if (options.reason) body.reason = options.reason;
  const out = await call<{ report: { state: SkydiveState }; available: boolean }>(fetcher, "/skydive/mode", { method: "POST", json: body });
  if (!out.report?.state) throw new SkydiveRequestError("the hub returned no Skydive state");
  return { ...out.report.state, available: out.available };
}

export async function emergencyStopSkydive(
  machineId: string,
  reason = "owner emergency stop",
  fetcher: SkydiveFetcher = api,
): Promise<SkydiveState | undefined> {
  if (!machineId) return undefined;
  const out = await call<{ report: { state: SkydiveState }; available: boolean }>(fetcher, "/skydive/emergency-stop", { method: "POST", json: { machine: machineId, reason } });
  if (!out.report?.state) throw new SkydiveRequestError("the hub returned no Skydive state");
  return { ...out.report.state, available: out.available };
}

/** Owner-only reset: clears the human preemption and Emergency Stop latches back to running co-pilot. */
export async function resetSkydive(
  machineId: string,
  reason = "owner reset",
  fetcher: SkydiveFetcher = api,
): Promise<SkydiveState | undefined> {
  if (!machineId) return undefined;
  const out = await call<{ state: SkydiveState; available: boolean }>(fetcher, "/skydive/reset", { method: "POST", json: { machine: machineId, reason } });
  if (!out.state) throw new SkydiveRequestError("the hub returned no Skydive state");
  return { ...out.state, available: out.available };
}
