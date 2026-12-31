import { describe, expect, it } from "vitest";
import { t } from "../i18n";
import { cloudFailure } from "./cloud-hosts";
import { currentCloud, liveAttempt, nextAction, nextKey, powerOf, recoveryProgress, type Attempt } from "./cloud-recovery";
import { CLOUD_INSTANCE_STATES, cloudAccountID, cloudInstanceID, cloudProviderID, type CloudInstanceState, type CloudMachine, type CloudRecovery } from "./extension-wire";

const AT = "2026-12-01T10:00:00Z";
const cm = (state: CloudInstanceState, recovery?: Partial<CloudRecovery>, start = state === "stopped" || state === "preempted"): CloudMachine => ({
  bound: true,
  host: {
    extension: "example-cloud", provider: cloudProviderID("main"), provider_name: "Example Cloud", vendor: "examplecloud",
    instance: { account: cloudAccountID("a"), id: cloudInstanceID("i"), state }, actions: start ? [{ action: "start", safety: "confirm" }] : [],
  },
  recovery: recovery && { phase: "starting", started_at: AT, ...recovery },
});
const problem: CloudMachine = { ...cm("running"), problem: { extension: "x", provider: cloudProviderID("main"), provider_name: "X", code: "provider_off", error: "off" } };

describe("the next step of an offline cloud computer", () => {
  it("is one action for every power state", () => {
    const want: Record<string, string> = { running: "reconnect", stopped: "start", preempted: "start", starting: "wait", stopping: "wait", rebooting: "wait", terminated: "none", unknown: "check" };
    for (const s of CLOUD_INSTANCE_STATES) expect(nextAction(cm(s), false), s).toBe(want[s]);
    for (const s of CLOUD_INSTANCE_STATES) expect(nextAction(cm(s), true), `${s}, online`).toBe("none");
  });

  it("never takes a state nobody can confirm for the server's power", () => {
    expect(powerOf(null)).toBeUndefined();
    expect(powerOf(problem)).toBeUndefined();
    expect(nextAction(null, false)).toBe("check");
    expect(nextAction(problem, false)).toBe("check");
    expect(nextKey(problem, false)).toBe("problem");
    expect(nextAction(cm("stopped", undefined, false), false), "stopped but start is not offered").toBe("check");
  });

  it("waits while something is under way, so a second press starts nothing", () => {
    expect(nextAction(cm("stopped", { phase: "starting" }), false)).toBe("wait");
    expect(nextAction(cm("running"), false, { kind: "reconnect", state: "waiting" })).toBe("wait");
    expect(nextAction(cm("stopped"), false, { kind: "start", state: "asking" })).toBe("wait");
    expect(nextKey(cm("stopping"), false)).toBe("stopping");
    expect(nextKey(cm("terminated"), false)).toBe("gone");
  });
});

describe("a start that went another way than this page's press", () => {
  const refused: Attempt = { kind: "start", state: "refused", failure: { ...cloudFailure(new Error("x")), error: "Not now." } };

  const unconnected: Attempt = { kind: "reconnect", state: "failed" };
  const connecting: Attempt = { kind: "reconnect", state: "waiting" };

  it("drops a failed reconnect once the server is anything but running, or the hub follows it again", () => {
    for (const s of ["starting", "rebooting", "stopping", "stopped", "preempted", "terminated"] as const) expect(liveAttempt(cm(s), unconnected), s).toBeNull();
    expect(liveAttempt(cm("running", { phase: "reconnecting" }), unconnected)).toBeNull();
    expect(liveAttempt(cm("running"), unconnected)).toBe(unconnected);
    expect(liveAttempt(problem, unconnected), "nobody can say").toBe(unconnected);
    expect(nextAction(cm("starting"), false, unconnected, { overdue: true })).toBe("check");
  });

  it("drops the refusal once the server moves all the same: another window, or an answer that was lost", () => {
    for (const s of ["starting", "rebooting", "stopping", "running", "terminated"] as const) expect(liveAttempt(cm(s), refused), s).toBeNull();
    expect(liveAttempt(cm("stopped", { phase: "starting" }), refused)).toBeNull();
    expect(liveAttempt(cm("stopped"), refused)).toBe(refused);
    expect(liveAttempt(problem, refused), "nobody can say whether it moved").toBe(refused);
    expect(liveAttempt(cm("stopped", { phase: "starting" }), refused, { fell: true }), "refused after it fell back").toBe(refused);
    expect(recoveryProgress(cm("starting"), false, refused)).toEqual({ step: 1, outcome: "running" });
    expect(nextAction(cm("running"), false, refused)).toBe("reconnect");
  });

  it("is never told to wait beside a failed step, whatever the state", () => {
    const recs: (Partial<CloudRecovery> | undefined)[] = [undefined, { phase: "starting" }, { phase: "reconnecting" }, { phase: "failed", error: "x" }, { phase: "done" }];
    for (const s of CLOUD_INSTANCE_STATES) for (const rec of recs) for (const a of [null, refused, unconnected, connecting]) for (const fell of [false, true]) for (const overdue of [false, true]) {
      const c = cm(s, rec), w = { fell, overdue };
      if (nextAction(c, false, a, w) !== "wait" || nextKey(c, false, a, w) === "stopping") continue;
      expect(recoveryProgress(c, false, a, w).outcome, JSON.stringify({ s, rec, a, w })).toBe("running");
    }
  });

  it("calls a server that still starts after the hub stopped waiting slow, not failed", () => {
    const slow = cm("starting", { phase: "failed", error: "Too slow." });
    expect(nextKey(slow, false)).toBe("slow");
    expect(recoveryProgress(slow, false)).toEqual({ step: 1, outcome: "running" });
    expect(nextAction(slow, false, null, { overdue: true })).toBe("check");
    expect(nextKey(slow, false, null, { overdue: true })).toBe("overdue");
  });

  it("fails an accepted start whose server is off again, without taking a note for its reason, and offers the start", () => {
    const off = cm("stopped", { phase: "starting" });
    off.host!.instance.state_detail = "Add the start script first · Balance 1";
    expect(nextAction(off, false)).toBe("wait");
    expect(nextAction(off, false, null, { fell: true })).toBe("start");
    expect(recoveryProgress(off, false, null, { fell: true })).toEqual({ step: 1, outcome: "failed", reason: t("machines-cloud.start_fell") });
  });
});

describe("the steps", () => {
  it("follow the hub's recovery", () => {
    expect(recoveryProgress(cm("stopped"), false).step).toBe(-1);
    expect(recoveryProgress(cm("starting", { phase: "starting" }), false)).toEqual({ step: 1, outcome: "running" });
    expect(recoveryProgress(cm("running", { phase: "reconnecting" }), false)).toEqual({ step: 2, outcome: "running" });
    expect(recoveryProgress(cm("running", { phase: "done" }), true)).toEqual({ step: 2, outcome: "done" });
    expect(recoveryProgress(cm("starting"), false), "started elsewhere").toEqual({ step: 1, outcome: "running" });
  });

  it("put a failure on the step that failed, with its reason", () => {
    expect(recoveryProgress(cm("stopped", { phase: "failed", error: " Too slow. " }), false)).toEqual({ step: 1, outcome: "failed", reason: "Too slow." });
    expect(recoveryProgress(cm("running", { phase: "failed", error: "Offline." }), false)).toEqual({ step: 2, outcome: "failed", reason: "Offline." });
    expect(nextKey(cm("running", { phase: "failed" }), false), "however Persona reaches it").toBe("connect");
    expect(nextKey(cm("running", { phase: "failed" }), false, null, {}, "ssh")).toBe("connect");
    expect(nextKey(cm("running", { phase: "failed" }), false, null, {}, "link")).toBe("link");
    const refused: Attempt = { kind: "start", state: "refused", failure: { ...cloudFailure(new Error("x")), error: "No capacity.", detail: "later" } };
    expect(recoveryProgress(cm("stopped"), false, refused)).toEqual({ step: 0, outcome: "failed", reason: "No capacity.", detail: "later" });
  });

  it("drop a recovery that ended before the computer was last online", () => {
    const old = cm("stopped", { phase: "failed", error: "Offline." });
    expect(currentCloud(old, "2026-12-02T10:00:00Z")?.recovery).toBeUndefined();
    expect(currentCloud(old, "2026-12-01T09:00:00Z")?.recovery?.phase).toBe("failed");
    expect(currentCloud(cm("starting", { phase: "starting" }), "2026-12-02T10:00:00Z")?.recovery?.phase, "one that runs is kept").toBe("starting");
  });
});
