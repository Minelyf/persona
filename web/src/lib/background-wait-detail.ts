// Shared detail resolver for background_waiting sessions: correlates real shell/monitor commands (`backgroundWaitLine`)
// and supervised conversation to-dos (`store.todos`) so the chat footer, sidebar waiting clock tooltips, and sidebar
// hover cards name what the conversation actually waits on instead of showing an unexplained label or fake timer.
//
// Keeps strictly to startup/early i18n keys (`lib-state-labels`, `task-wait.kind_*`, `assistant-tasks.review_*`,
// `todos.status_*`, `lib-workflows.line_more`) and avoids importing `state-label-more.ts` or `task-wait.ts` so both
// `FIRST_SCREEN_BUDGET` and `EARLY_CATALOG_BUDGET` stay within their tight `ja` headroom.
import { t } from "../i18n";
import { backgroundWaiting } from "./format";
import { defaultManager } from "./manager-choice";
import { serverWaitReason, stateName, waitName } from "./state-labels";
import { reviewState, type ParkEvidence, type TaskReview } from "./supervision";
import { isMeaningfulTime, timeMs } from "./times";
import { failedToStart, isCancelled, isClosedForHistory, type Todo } from "./todos";
import type { Session } from "./types";
import { backgroundWaitLine, hasBlockingBackgroundCommand, type WaitLine } from "./workflow-reads";

export interface SupervisedWaitDetail {
  /** Single-line summary: "<task title> · <reason>" or "<task title>". */
  what: string;
  /** Number of additional waiting supervised tasks beyond the lead one. */
  more: number;
  /** Reliable wait start timestamp (ISO 8601), omitted when unknown so the UI never shows a fake ticking clock. */
  since?: string;
}

export interface SessionWaitSummary {
  /** Concrete what-it-waits-on line (command summary or supervised task summary); empty when no detail is known. */
  what: string;
  /** Additional waiting items beyond the first. */
  more: number;
  /** Reliable start time for elapsed display (command wait or todo wait.since / parked review); omitted when unknown. */
  since?: string;
  /** Full readable text combining `what` and `more` when `what` is non-empty, else `""`. */
  text: string;
  /** True when the wait comes from supervised conversation to-dos rather than a shell/monitor command. */
  supervised?: boolean;
}

function meaningfulPastMs(raw: string | undefined, now: number): number | undefined {
  if (!isMeaningfulTime(raw, now)) return undefined;
  const ms = timeMs(raw);
  return ms > 0 && ms <= now ? ms : undefined;
}

function parkSource(raw?: string): string | undefined {
  if (!raw) return undefined;
  try {
    const url = new URL(raw);
    if (!/^https?:$/.test(url.protocol) || url.username || url.password || url.pathname === "/") return undefined;
    return url.href;
  } catch {
    return undefined;
  }
}

function sentContactMs(evidence: ParkEvidence | undefined, now: number): number | undefined {
  if (evidence?.kind !== "person_reply" && evidence?.kind !== "merge_review") return undefined;
  if (evidence.kind === "merge_review") {
    const object = parkSource(evidence.url);
    if (evidence.ready !== true || !object || !/(?:\/pull\/|\/-\/merge_requests\/)[1-9]\d*\/?$/.test(new URL(object).pathname)) return undefined;
  }
  const c = evidence.contact;
  if (c?.status !== "sent" || !c.channel?.trim() || !c.sender?.trim() || !c.request?.trim() || !parkSource(c.url)) return undefined;
  return meaningfulPastMs(c.sent_at, now);
}

function parkIdentity(evidence: ParkEvidence | undefined, waitingOn?: string, reason?: string): string {
  const source = parkSource(evidence?.url);
  const object = evidence?.kind === "merge_review" ? source?.split(/[?#]/)[0].replace(/\/$/, "") : source;
  return JSON.stringify(
    evidence
      ? [evidence.kind, evidence.target?.trim(), evidence.kind === "person_reply" ? evidence.contact?.channel : object]
      : ["legacy", waitingOn, reason],
  );
}

function isRealSupervisedWait(todo: Todo): boolean {
  if (failedToStart(todo)) return true;
  if (isClosedForHistory(todo)) return false;
  return todo.wait != null || todo.phase === "waiting" || reviewState(todo) === "parked";
}

function isLegacyPromptWait(todo: Todo): boolean {
  if (isClosedForHistory(todo)) return false;
  const review = reviewState(todo);
  return review === "needs_user" || review === "user_check";
}

function isSupervisedWaitingTodo(todo: Todo): boolean {
  if (!todo.supervision?.supervisor || isCancelled(todo)) return false;
  const rawState = todo.supervision.state;
  const review = reviewState(todo);
  if (rawState === "cancelled" || rawState === "accepted" || review === "cancelled" || review === "accepted") return false;
  return isRealSupervisedWait(todo) || isLegacyPromptWait(todo);
}

/** Real external waits / parked tasks and failed-start tasks always outrank legacy `needs_user` / `user_check` items
 *  so stale user-check tasks never crowd out a genuine background wait. */
function waitingTodoPriority(todo: Todo): number {
  if (failedToStart(todo)) return 0;
  if (todo.wait != null || todo.phase === "waiting" || reviewState(todo) === "parked") return 1;
  const review = reviewState(todo);
  if (review === "needs_user") return 2;
  if (review === "user_check") return 3;
  return 4;
}

/** Matches `lib/task-wait.ts` `waitStart` continuity rules while enforcing `isMeaningfulTime` so placeholder dates
 *  (0001-01-01, 1970-01-01, 2001-01-01) and earlier waits for different targets never leak into the elapsed timer. */
function parkedSinceMs(todo: Todo, now: number): number | undefined {
  if (todo.wait != null) return meaningfulPastMs(todo.wait.since, now);
  const sup = todo.supervision;
  const p = sup?.parked;
  if (todo.done_at || sup?.state !== "parked" || !p) return undefined;
  let at = sentContactMs(p.evidence, now);
  const reviews = sup.reviews ?? [];
  const key = parkIdentity(p.evidence, p.waiting_on, p.reason);
  const count = Math.max(1, p.count || 1);
  for (let i = reviews.length - 1, n = 0; i >= 0 && n < count; i--, n++) {
    const r: TaskReview = reviews[i]!;
    if (r.verdict !== "parked") break;
    if (parkIdentity(r.evidence, r.waiting_on ?? p.waiting_on, r.reason ?? p.reason) !== key) {
      if (n === 0 && at === undefined && r.evidence === undefined && r.waiting_on === undefined && r.parks === undefined) {
        at = meaningfulPastMs(r.at, now);
      }
      break;
    }
    if (n && r.parks !== undefined && r.parks !== count - n) break;
    const start = sentContactMs(r.evidence, now) ?? meaningfulPastMs(r.at, now);
    if (start !== undefined && (at === undefined || start < at)) at = start;
    if (r.parks === 1) break;
  }
  return at;
}

function reliableWaitSince(todo: Todo, now: number): string | undefined {
  if (todo.wait != null) {
    return meaningfulPastMs(todo.wait.since, now) !== undefined ? todo.wait.since : undefined;
  }
  const parkedMs = parkedSinceMs(todo, now);
  if (parkedMs !== undefined) return new Date(parkedMs).toISOString();
  if (failedToStart(todo) && todo.idle?.reason === "start_failed" && meaningfulPastMs(todo.idle.since, now) !== undefined) {
    return todo.idle.since;
  }
  return undefined;
}

function waitingTodoReason(todo: Todo): string {
  if (failedToStart(todo)) return stateName("failed");
  if (todo.wait != null) {
    const kind = serverWaitReason(todo.wait);
    const label = waitName(kind);
    const target = todo.wait.waiting_on?.trim();
    const reason = todo.wait.reason?.trim();
    if (target) return target.includes(label) ? target : `${label} · ${target}`;
    return reason || label;
  }
  const review = reviewState(todo);
  const parked = todo.supervision?.parked;
  if (review === "parked" && parked) {
    const target = parked.evidence?.target?.trim();
    const reason = parked.reason?.trim();
    return target || reason || t("todos.status_parked");
  }
  if (review === "needs_user") return t("assistant-tasks.review_needs_user");
  if (review === "user_check") return t("assistant-tasks.review_user_check");
  return "";
}

type WaitingIndex = { defaultMgr: string; byKey: Map<string, Todo[]> };
const waitingIndexCache = new WeakMap<readonly Todo[], WaitingIndex>();

function indexKey(manager: string | undefined, sid: string, defaultMgr: string): string {
  return `${manager || defaultMgr}\0${sid}`;
}

function waitingTodosFor(sid: string, todos: readonly Todo[], manager: string | undefined): readonly Todo[] | undefined {
  const defaultMgr = defaultManager();
  let cached = waitingIndexCache.get(todos);
  if (!cached || cached.defaultMgr !== defaultMgr) {
    const byKey = new Map<string, Todo[]>();
    for (const todo of todos) {
      if (!isSupervisedWaitingTodo(todo)) continue;
      const key = indexKey(todo.manager, todo.supervision!.supervisor, defaultMgr);
      let bucket = byKey.get(key);
      if (!bucket) {
        bucket = [];
        byKey.set(key, bucket);
      }
      bucket.push(todo);
    }
    cached = { defaultMgr, byKey };
    waitingIndexCache.set(todos, cached);
  }
  return cached.byKey.get(indexKey(manager, sid, defaultMgr));
}

/** Resolves the waiting supervised to-dos owned by `sid` (scoped to `manager`, defaulting via `defaultManager()`). */
export function supervisedWaitDetail(
  sid: string,
  todos: readonly Todo[],
  manager?: string,
  now = Date.now(),
): SupervisedWaitDetail | null {
  if (!sid || !todos.length) return null;
  const bucket = waitingTodosFor(sid, todos, manager);
  if (!bucket?.length) return null;
  let realCount = 0;
  for (const todo of bucket) {
    if (isRealSupervisedWait(todo)) realCount++;
  }
  // When genuine external waits / parked / failed-start tasks exist, count only those so stale legacy
  // `needs_user` / `user_check` tasks neither steal the lead line nor inflate the waiting count.
  const onlyReal = realCount > 0;
  let lead: Todo | undefined;
  let leadPri = Infinity;
  let leadSince = Infinity;
  for (const cand of bucket) {
    if (onlyReal && !isRealSupervisedWait(cand)) continue;
    const pri = waitingTodoPriority(cand);
    const candSince = pri <= leadPri ? (parkedSinceMs(cand, now) ?? Infinity) : Infinity;
    if (!lead || pri < leadPri || (pri === leadPri && (candSince < leadSince || (candSince === leadSince && cand.id.localeCompare(lead.id) < 0)))) {
      lead = cand;
      leadPri = pri;
      leadSince = candSince;
    }
  }
  if (!lead) return null;
  const title = lead.title?.trim() || t("assistant-tasks.task_fallback");
  const reason = waitingTodoReason(lead);
  const what = reason && reason !== title ? `${title} · ${reason}` : title;
  const since = reliableWaitSince(lead, now);
  return {
    what,
    more: (onlyReal ? realCount : bucket.length) - 1,
    ...(since ? { since } : {}),
  };
}

/** Formats a wait line's `what` + `more` into one readable phrase using startup-safe keys (empty when `what` is blank). */
export function formatWaitPhrase(what: string, more: number): string {
  const clean = what.trim();
  if (!clean) return "";
  return more > 0 ? t("lib-workflows.line_more", { line: clean, count: more + 1 }) : clean;
}

/**
 * Resolves a concrete waiting summary for a `background_waiting` session:
 * 1. If the session holds real blocking shell/monitor commands (`hasBlockingBackgroundCommand` or a non-empty `baseWait`),
 *    keep the command wait intact (never substituting supervised tasks or dropping its timer).
 * 2. Otherwise, check supervised waiting to-dos belonging to this conversation (`todos`) scoped by manager.
 * 3. When neither carries concrete detail, return an empty `what` and no `since` so callers fall back cleanly to
 *    `stateName("bg_waiting")` without a fake timer.
 */
export function resolveSessionWaitSummary(
  session: Session | undefined,
  todos: readonly Todo[],
  now = Date.now(),
  baseWait?: WaitLine | null,
  manager?: string,
): SessionWaitSummary | null {
  const wait = baseWait !== undefined ? baseWait : backgroundWaitLine(session);
  if (!wait && (!session || !backgroundWaiting(session))) return null;
  const commandWhat = wait?.what?.trim() ?? "";
  const commandBacked = Boolean(commandWhat) || hasBlockingBackgroundCommand(session);
  if (commandBacked) {
    const more = wait?.more ?? 0;
    return {
      what: commandWhat,
      more,
      ...(wait?.since ? { since: wait.since } : {}),
      text: formatWaitPhrase(commandWhat, more),
    };
  }
  if (session) {
    const supervised = supervisedWaitDetail(session.session_id, todos, session.manager ?? manager, now);
    if (supervised) {
      return {
        what: supervised.what,
        more: supervised.more,
        ...(supervised.since ? { since: supervised.since } : {}),
        text: formatWaitPhrase(supervised.what, supervised.more),
        supervised: true,
      };
    }
  }
  return {
    what: "",
    more: wait?.more ?? 0,
    text: "",
  };
}

/** Tooltip text for a sidebar waiting clock: `"<Waiting in the background> · <detail>"`, falling back to `stateName("bg_waiting")`. */
export function waitClockTitle(session: Session | undefined, todos: readonly Todo[], now = Date.now()): string {
  const base = stateName("bg_waiting");
  const summary = resolveSessionWaitSummary(session, todos, now);
  return summary?.text ? `${base} · ${summary.text}` : base;
}
