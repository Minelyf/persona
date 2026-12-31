import { beforeAll, describe, expect, it } from "vitest";
import { initI18n } from "../i18n";
import { formatWaitPhrase, resolveSessionWaitSummary, supervisedWaitDetail, waitClockTitle } from "./background-wait-detail";
import type { Todo } from "./todos";
import type { Session } from "./types";

const NOW = Date.parse("2026-12-02T12:00:00Z");

const baseSession = (patch: Partial<Session> = {}): Session => ({
  machine_id: "hub",
  session_id: "conv_1",
  title: "Release tracking",
  cwd: "/persona",
  status: "done",
  state: "working",
  assistant: true,
  background_working: true,
  background_waiting: true,
  state_since: "2026-12-02T09:00:00Z",
  ...patch,
});

const baseTodo = (patch: Partial<Todo> = {}): Todo => ({
  id: "todo_1",
  title: "Ship iOS beta",
  created_at: "2026-12-01T10:00:00Z",
  updated_at: "2026-12-02T10:00:00Z",
  supervision: { supervisor: "conv_1", state: "parked" },
  ...patch,
});

describe("background-wait-detail", () => {
  beforeAll(async () => {
    await initI18n("zh-Hans");
  });

  it("keeps real shell/monitor command waits intact with their session state_since", () => {
    const s = baseSession({
      background: [
        { id: "b1", kind: "monitor", description: "Wait for CI checks", command: "gh pr checks --watch" },
        { id: "b2", kind: "shell", description: "Tail deploy log", command: "tail -f deploy.log" },
      ],
    });
    const summary = resolveSessionWaitSummary(s, [baseTodo()], NOW);
    expect(summary).toEqual({
      what: "Wait for CI checks",
      more: 1,
      since: "2026-12-02T09:00:00Z",
      text: "Wait for CI checks（共 2 个）",
    });
    expect(waitClockTitle(s, [baseTodo()], NOW)).toBe("后台等待中 · Wait for CI checks（共 2 个）");
  });

  it("correlates supervised waiting to-dos when no shell/monitor command is present and uses only real wait.since", () => {
    const waiting = baseTodo({
      id: "todo_pr",
      title: "Merge upstream fix",
      phase: "waiting",
      wait: {
        kind: "pr_merge",
        waiting_on: "PR #42",
        since: "2026-12-02T11:30:00Z",
      },
    });
    const parkedNoSince = baseTodo({
      id: "todo_ext",
      title: "Wait for vendor quote",
      supervision: {
        supervisor: "conv_1",
        state: "parked",
        parked: { reason: "Waiting on vendor email", until: "", waiting_on: "someone_else", count: 1 },
      },
    });
    const otherConv = baseTodo({
      id: "todo_other",
      title: "Unrelated task",
      supervision: { supervisor: "conv_2", state: "parked" },
      wait: { kind: "external_event", waiting_on: "Other CI" },
    });
    const accepted = baseTodo({
      id: "todo_done",
      title: "Already accepted",
      supervision: { supervisor: "conv_1", state: "accepted" },
      wait: { kind: "external_event", waiting_on: "Should be ignored" },
    });

    const summary = resolveSessionWaitSummary(baseSession(), [otherConv, accepted, parkedNoSince, waiting], NOW);
    expect(summary).toEqual({
      what: "Merge upstream fix · 等 PR 合并 · PR #42",
      more: 1,
      since: "2026-12-02T11:30:00Z",
      text: "Merge upstream fix · 等 PR 合并 · PR #42（共 2 个）",
      supervised: true,
    });
    expect(waitClockTitle(baseSession(), [parkedNoSince, waiting], NOW)).toBe("后台等待中 · Merge upstream fix · 等 PR 合并 · PR #42（共 2 个）");
  });

  it("prioritizes start-failed and genuine parked/waiting tasks above legacy needs_user/user_check tasks and omits fake timers", () => {
    const parked = baseTodo({
      id: "todo_parked",
      title: "Wait for nightly build",
      wait: { kind: "external_event", waiting_on: "Nightly CI", since: "2026-12-02T10:00:00Z" },
    });
    const legacyNeedsUser = baseTodo({
      id: "todo_needs",
      title: "Old approval prompt",
      supervision: { supervisor: "conv_1", state: "needs_user" },
    });
    const legacyUserCheck = baseTodo({
      id: "todo_check",
      title: "Old verify prompt",
      supervision: { supervisor: "conv_1", state: "user_check" },
    });
    const failed = baseTodo({
      id: "todo_failed",
      title: "Run smoke suite",
      start_error: "Worktree path missing",
      supervision: { supervisor: "conv_1", state: "parked" },
    });

    // When genuine waiting/failed tasks exist alongside legacy needs_user/user_check items, real waits win and legacy items do not inflate `more`.
    const detail = supervisedWaitDetail("conv_1", [legacyNeedsUser, legacyUserCheck, parked, failed], undefined, NOW);
    expect(detail).toEqual({
      what: "Run smoke suite · 启动失败",
      more: 1,
    });
    expect(detail?.since).toBeUndefined();

    const parkedOverLegacy = supervisedWaitDetail("conv_1", [legacyNeedsUser, legacyUserCheck, parked], undefined, NOW);
    expect(parkedOverLegacy).toEqual({
      what: "Wait for nightly build · 等外部进展 · Nightly CI",
      more: 0,
      since: "2026-12-02T10:00:00Z",
    });

    // Legacy hub fallback: when ONLY needs_user/user_check items exist while background_waiting is projected, still describe them cleanly.
    const legacyOnly = supervisedWaitDetail("conv_1", [legacyUserCheck, legacyNeedsUser], undefined, NOW);
    expect(legacyOnly).toEqual({
      what: "Old approval prompt · 待你决定",
      more: 1,
    });

    // Historical start_error on a working/recovered task with a prior round does NOT count as failedToStart.
    const recoveredWithStaleErr = baseTodo({
      id: "todo_recovered",
      title: "Recovered task",
      start_error: "Transient first launch error",
      phase: "working",
      supervision: { supervisor: "conv_1", state: "" },
      agents: [{ machine_id: "hub", session_id: "a1", linked_at: "2026-12-02T10:00:00Z" }],
    });
    expect(supervisedWaitDetail("conv_1", [recoveredWithStaleErr], undefined, NOW)).toBeNull();

    // Even when a single parked task has no wait.since and no parked review timestamps, since stays omitted (never session state_since).
    const noTimestamp = baseTodo({
      id: "todo_no_ts",
      title: "Confirm venue",
      wait: { kind: "person_reply", waiting_on: "Alex" },
    });
    const single = resolveSessionWaitSummary(baseSession(), [noTimestamp], NOW);
    expect(single?.since).toBeUndefined();
    expect(single?.what).toBe("Confirm venue · 等对方回复 · Alex");
  });

  it("falls back cleanly to empty what, no since, and standard stateName('bg_waiting') when no detail exists", () => {
    const s = baseSession();
    expect(resolveSessionWaitSummary(s, [], NOW)).toEqual({
      what: "",
      more: 0,
      text: "",
    });
    expect(waitClockTitle(s, [], NOW)).toBe("后台等待中");
    expect(formatWaitPhrase("   ", 2)).toBe("");
  });

  it("respects manager scoping in both directions including default vs non-default managers", () => {
    const wrongMgr = baseTodo({
      id: "todo_other_mgr",
      title: "Other assistant task",
      manager: "mgr_b",
      wait: { kind: "external_event", waiting_on: "Deploy" },
    });
    const rightMgr = baseTodo({
      id: "todo_right_mgr",
      title: "Matching assistant task",
      manager: "mgr_a",
      wait: { kind: "external_event", waiting_on: "Build" },
    });
    const defaultMgrTodo = baseTodo({
      id: "todo_default_mgr",
      title: "Default assistant task",
      wait: { kind: "external_event", waiting_on: "Default CI" },
    });

    // Session on explicit manager matches only its own manager, never an omitted/default-manager todo.
    const sA = baseSession({ manager: "mgr_a" });
    const summaryA = resolveSessionWaitSummary(sA, [wrongMgr, defaultMgrTodo, rightMgr], NOW);
    expect(summaryA?.what).toBe("Matching assistant task · 等外部进展 · Build");
    expect(summaryA?.supervised).toBe(true);
    expect(summaryA?.more).toBe(0);

    // Session with omitted manager matches only default-manager todos, never a non-default manager todo.
    const sDefault = baseSession({ manager: undefined });
    expect(resolveSessionWaitSummary(sDefault, [wrongMgr, rightMgr], NOW)).toEqual({ what: "", more: 0, text: "" });
    expect(resolveSessionWaitSummary(sDefault, [wrongMgr, defaultMgrTodo], NOW)?.what).toBe("Default assistant task · 等外部进展 · Default CI");

    // Fallback manager argument applies when session.manager is omitted.
    expect(resolveSessionWaitSummary(sDefault, [wrongMgr, rightMgr], NOW, undefined, "mgr_a")?.what).toBe("Matching assistant task · 等外部进展 · Build");
  });

  it("keeps blocking shell/monitor command waits even when what is blank (Cron without Prompt or summary count)", () => {
    const cronNoPrompt = baseSession({
      background: [{ id: "c1", kind: "monitor", description: "Cron: */5 * * * *, Recurring: true", command: "cron" }],
    });
    const cronSummary = resolveSessionWaitSummary(cronNoPrompt, [baseTodo()], NOW);
    expect(cronSummary).toEqual({
      what: "",
      more: 0,
      since: "2026-12-02T09:00:00Z",
      text: "",
    });
    expect(cronSummary?.supervised).toBeUndefined();

    const summaryRow = baseSession({
      background: undefined,
      background_tasks_count: 2,
    });
    const countSummary = resolveSessionWaitSummary(summaryRow, [baseTodo()], NOW);
    expect(countSummary).toEqual({
      what: "",
      more: 0,
      since: "2026-12-02T09:00:00Z",
      text: "",
    });
    expect(countSummary?.supervised).toBeUndefined();
  });

  it("rejects placeholder timestamps, cross-target park times, and non-start_failed idle.since", () => {
    // 1. Placeholder timestamp (2001-01-01 / 1970-01-01) is rejected.
    const placeholderWait = baseTodo({
      id: "todo_placeholder",
      title: "Wait for review",
      wait: { kind: "pr_merge", waiting_on: "PR #9", since: "2001-01-01T00:00:00Z" },
    });
    expect(supervisedWaitDetail("conv_1", [placeholderWait], undefined, NOW)?.since).toBeUndefined();

    // 2. Parked review continuity: an older park for a different target must not leak into the current park's start time.
    const retargetedPark = baseTodo({
      id: "todo_retargeted",
      title: "Follow up on release",
      supervision: {
        supervisor: "conv_1",
        state: "parked",
        parked: {
          reason: "Waiting on Target B",
          until: "",
          waiting_on: "someone_else",
          count: 2,
          evidence: { kind: "external_event", target: "Target B", url: "https://example.com/pr/2", wake: "CI completes" },
        },
        reviews: [
          {
            at: "2026-12-02T04:00:00Z",
            verdict: "parked",
            reason: "Waiting on Target A",
            waiting_on: "someone_else",
            evidence: { kind: "external_event", target: "Target A", url: "https://example.com/pr/1", wake: "CI completes" },
          },
          {
            at: "2026-12-02T10:00:00Z",
            verdict: "parked",
            reason: "Waiting on Target B",
            waiting_on: "someone_else",
            evidence: { kind: "external_event", target: "Target B", url: "https://example.com/pr/2", wake: "CI completes" },
          },
        ],
      },
    });
    expect(supervisedWaitDetail("conv_1", [retargetedPark], undefined, NOW)?.since).toBe("2026-12-02T10:00:00.000Z");

    // 3. Historical start_error with a non-start_failed idle.since must not use idle.since as wait start.
    const nonStartFailedIdle = baseTodo({
      id: "todo_idle_other",
      title: "Retry deploy",
      start_error: "Old launcher error",
      idle: { reason: "stopped", since: "2026-12-02T11:00:00Z" },
    });
    expect(supervisedWaitDetail("conv_1", [nonStartFailedIdle], undefined, NOW)).toBeNull();

    // 4. Genuine failed start with idle.reason === "start_failed" and a meaningful past timestamp is accepted.
    const genuineStartFailed = baseTodo({
      id: "todo_idle_failed",
      title: "Retry deploy",
      start_error: "Launcher error",
      idle: { reason: "start_failed", since: "2026-12-02T11:15:00Z" },
    });
    expect(supervisedWaitDetail("conv_1", [genuineStartFailed], undefined, NOW)?.since).toBe("2026-12-02T11:15:00Z");
  });

  it("updates leadSince properly when a higher-priority task is followed by an earlier same-priority task", () => {
    const parked = baseTodo({
      id: "todo_parked",
      title: "Parked task",
      wait: { kind: "external_event", waiting_on: "CI", since: "2026-12-02T08:00:00Z" },
    });
    const failedLater = baseTodo({
      id: "todo_failed_b",
      title: "Failed later",
      start_error: "err",
      wait: { kind: "external_event", waiting_on: "B", since: "2026-12-02T11:00:00Z" },
    });
    const failedEarlier = baseTodo({
      id: "todo_failed_a",
      title: "Failed earlier",
      start_error: "err",
      wait: { kind: "external_event", waiting_on: "A", since: "2026-12-02T10:00:00Z" },
    });
    const detail = supervisedWaitDetail("conv_1", [parked, failedLater, failedEarlier], undefined, NOW);
    expect(detail?.what).toBe("Failed earlier · 启动失败");
    expect(detail?.more).toBe(2);
  });
});
