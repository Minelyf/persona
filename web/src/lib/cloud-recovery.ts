// Bringing an offline cloud computer back (docs/design/machine-cloud-ops.md "The web"): every rule of the panel that
// needs no DOM. Power (what the provider says of the server) and connection (whether Persona reaches the computer) are
// two facts and never stand in for each other; what nobody said is "unknown". From both, and from the attempt this page
// made, come the one next thing to press and where the three steps stand: ask for the start, wait for the server to
// run, connect again. Unit-tested on its own (cloud-recovery.test.ts).
import { t } from "../i18n";
import { hasAction, recoveryRunning, transitional, type CloudFailure } from "./cloud-hosts";
import type { CloudInstanceState, CloudMachine, CloudProvider } from "./extension-wire";

/** How long a Reconnect pressed here is followed before it counts as failed (the hub's own wait is as long). */
export const RECONNECT_WAIT_MS = 2 * 60_000;

/** How long a server may be on its way before the page stops looking by itself and offers to check again. The hub gives
 *  a start 5 minutes; Lightning's own client waits 10. */
export const FOLLOW_LIMIT_MS = 15 * 60_000;
/** How long an accepted start may still read as "off" before it counts as not having held. */
export const START_HOLD_MS = 30_000;

/** What this page asked for and has not seen the end of, or how it ended. */
export type Attempt =
  | { kind: "start"; state: "asking" }
  | { kind: "start"; state: "refused"; failure: CloudFailure }
  | { kind: "reconnect"; state: "waiting" }
  | { kind: "reconnect"; state: "failed"; failure?: CloudFailure };

/** The server's power as the provider last said it; undefined when nobody can say (not read, or a provider problem). */
export function powerOf(cm: CloudMachine | null | undefined): CloudInstanceState | undefined {
  return cm?.bound && !cm.problem ? cm.host?.instance.state : undefined;
}

/** `cm` without a recovery that ended before the computer was last online: it says nothing about this time. */
export function currentCloud(cm: CloudMachine | null, lastSeen: string | undefined): CloudMachine | null {
  if (!cm?.recovery || recoveryRunning(cm.recovery) || !lastSeen) return cm;
  return Date.parse(lastSeen) > Date.parse(cm.recovery.started_at) ? { ...cm, recovery: undefined } : cm;
}

/** What only watching over time can tell. */
export interface Watched {
  /** The start was accepted, yet the server is off again (or still). */
  fell?: boolean;
  /** It has been on its way for longer than this page follows. */
  overdue?: boolean;
  /** The provider answers that it has no such server (serverMissing). */
  missing?: boolean;
}

/** Whether the provider itself can't find the server: deleted, or no longer the account's. The hub uses the same code
 *  when no installed extension offers the provider, so only a provider that is installed and on (`providers`) counts. */
export function serverMissing(cm: CloudMachine | null | undefined, providers: readonly CloudProvider[] | null): boolean {
  const p = cm?.problem;
  return p?.code === "not_found" && !!providers?.some((x) => x.id === p.provider && x.extension === p.extension);
}

/** `fell` only means something while the server is off: one that moved again since is on its way. */
const fellBack = (cm: CloudMachine | null | undefined, watched: Watched) => !!watched.fell && (powerOf(cm) === "stopped" || powerOf(cm) === "preempted");

/** `attempt` while it still says something. A failed reconnect is over once the server is known not to run, or the hub
 *  follows it again. A refused start, or one whose answer was lost, is over once the server is on
 *  its way or runs all the same: another window started it, or the lost request did. */
export function liveAttempt(cm: CloudMachine | null | undefined, attempt: Attempt | null | undefined, watched: Watched = {}): Attempt | null {
  if (!attempt) return null;
  if (attempt.state !== "refused" && attempt.state !== "failed") return attempt;
  const power = powerOf(cm);
  const followed = recoveryRunning(cm?.recovery) && !fellBack(cm, watched);
  const moved = followed || (attempt.state === "failed"
    ? power !== undefined && power !== "running" && power !== "unknown"
    : transitional(power) || power === "running" || power === "terminated");
  return moved ? null : attempt;
}

const isStarting = (power: CloudInstanceState | undefined) => power === "starting" || power === "rebooting";

/** start: power it on and reconnect. reconnect: it runs, only the connection is missing. wait: it is on its way.
 *  check: its state is not known, so read it again. none: online, or nothing here can bring it back. */
export type NextAction = "start" | "reconnect" | "wait" | "check" | "none";

export function nextAction(cm: CloudMachine | null | undefined, online: boolean, made?: Attempt | null, watched: Watched = {}): NextAction {
  if (online) return "none";
  const attempt = liveAttempt(cm, made, watched);
  if (attempt?.state === "asking" || attempt?.state === "waiting") return "wait";
  if (watched.missing) return "check";
  const power = powerOf(cm);
  const following = recoveryRunning(cm?.recovery) && !fellBack(cm, watched);
  if (watched.overdue && (following || transitional(power))) return "check";
  if (following) return "wait";
  if (power === "terminated") return "none";
  if (transitional(power)) return "wait";
  if (power === "running") return "reconnect";
  return !!power && hasAction(cm?.host, "start") ? "start" : "check";
}

export const RECOVERY_STEPS = ["request", "boot", "connect"] as const;

export interface RecoveryProgress {
  /** Index in RECOVERY_STEPS of the step under way or reached; -1 before anything was asked. */
  step: number;
  outcome: "running" | "done" | "failed";
  /** Why it stopped, in the hub's words. */
  reason?: string;
  detail?: string;
}

const IDLE: RecoveryProgress = { step: -1, outcome: "running" };

export function recoveryProgress(cm: CloudMachine | null | undefined, online: boolean, made?: Attempt | null, watched: Watched = {}): RecoveryProgress {
  const rec = cm?.recovery;
  const attempt = liveAttempt(cm, made, watched);
  if (online) return { step: 2, outcome: "done" };
  if (attempt?.kind === "reconnect") {
    return attempt.state === "waiting"
      ? { step: 2, outcome: "running" }
      : { step: 2, outcome: "failed", reason: attempt.failure?.error, detail: attempt.failure?.detail };
  }
  if (attempt?.state === "refused") return { step: 0, outcome: "failed", reason: attempt.failure.error, detail: attempt.failure.detail };
  if (attempt?.state === "asking") return { step: 0, outcome: "running" };
  if (fellBack(cm, watched) && recoveryRunning(rec)) {
    // no field says why: the provider's notes are shown as they are, and none of them is taken for the reason
    return { step: 1, outcome: "failed", reason: t("machines-cloud.start_fell") };
  }
  switch (rec?.phase) {
    case "starting":
      return { step: 1, outcome: "running" };
    case "reconnecting":
      return { step: 2, outcome: "running" };
    case "failed":
      // the hub stopped waiting, the server did not stop starting: that is slow, not failed
      if (isStarting(powerOf(cm))) return { step: 1, outcome: "running" };
      // the hub says that it stopped, not where: a server that runs now got past its start
      return { step: powerOf(cm) === "running" ? 2 : 1, outcome: "failed", reason: rec.error?.trim() || undefined };
    default:
      // started elsewhere (the provider's console, another client): it is on its way without a recovery.
      return isStarting(powerOf(cm)) ? { step: 1, outcome: "running" } : IDLE;
  }
}

/** The key of the sentence that says what to do next (machines-cloud.next_*). */
export type NextKey = "online" | "start" | "reconnect" | "link" | "connect" | "wait" | "slow" | "overdue" | "stopping" | "check" | "problem" | "missing" | "gone";

/** `kind`: how Persona reaches the computer (`Machine.kind`). Only a "link" one connects by its own Persona Link. */
export function nextKey(cm: CloudMachine | null | undefined, online: boolean, attempt?: Attempt | null, watched: Watched = {}, kind?: string): NextKey {
  if (online) return "online";
  const next = nextAction(cm, online, attempt, watched);
  if (next === "wait") return powerOf(cm) === "stopping" ? "stopping" : cm?.recovery?.phase === "failed" && isStarting(powerOf(cm)) ? "slow" : "wait";
  if (next === "none") return "gone";
  if (next === "check") return watched.missing ? "missing" : cm?.problem ? "problem" : watched.overdue ? "overdue" : "check";
  // it runs and a try to connect already failed: pressing again alone may not help, so say what to look at
  if (next === "reconnect" && recoveryProgress(cm, online, attempt, watched).outcome === "failed") return kind === "link" ? "link" : "connect";
  return next;
}
