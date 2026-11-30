// Machine handoff selection and the separate Stop idle Agents action.
import { describe, expect, it } from "vitest";
import { defaultHandoff, offlineHandoffAgents, stopAgents, stoppableAgents } from "./machine-handoff";
import type { Session } from "./types";

const agent = (over: Partial<Session>): Session => ({ machine_id: "laptop", session_id: "s", title: "Agent", cwd: "/code", status: "idle", state: "idle", ...over });

describe("offlineHandoffAgents", () => {
  it("recovers only active links on open to-dos without live sessions", () => {
    const todo = {
      id: "todo", title: "Open work", origin: "main", created_at: "", updated_at: "",
      agents: [
        { machine_id: "laptop", session_id: "cached", title: "Cached work", linked_at: "" },
        { machine_id: "laptop", session_id: "old", linked_at: "", released_at: "yesterday" },
        { machine_id: "laptop", session_id: "dismissed", linked_at: "", dismissed_at: "yesterday" },
      ],
    };
    const done = {
      id: "done", title: "Completed work", created_at: "", updated_at: "", done_at: "2026-01-02T00:00:00Z",
      agents: [{ machine_id: "laptop", session_id: "closed", linked_at: "" }],
    };
    const cancelled = {
      ...done, id: "cancelled", title: "Cancelled work", cancelled_at: done.done_at,
      agents: [{ machine_id: "laptop", session_id: "cancelled", linked_at: "" }],
    };
    expect(offlineHandoffAgents({ id: "laptop", name: "Laptop", online: false }, [], [todo, done, cancelled])).toMatchObject([
      { session_id: "cached", title: "Cached work", state: "offline", todo: { id: "todo" } },
    ]);
  });
});

describe("defaultHandoff", () => {
  it("picks the working and idle Agents that belong to a to-do, never one that needs you", () => {
    const todo = { id: "t", title: "T" };
    const list = [
      agent({ session_id: "work", status: "working", state: "working", todo }),
      agent({ session_id: "idle", todo }),
      agent({ session_id: "done", status: "done", state: "unread", todo }),
      agent({ session_id: "offline", status: "offline", state: "offline", todo }),
      agent({ session_id: "needs", status: "blocked", state: "needs_you", todo }),
      agent({ session_id: "loose" }),
    ];
    expect(defaultHandoff(list).map((s) => s.session_id)).toEqual(["work", "idle", "done", "offline"]);
  });
});

describe("stoppableAgents", () => {
  it("only idle or finished Agents with nothing running, never working or needs-you ones", () => {
    const list = [
      agent({ session_id: "idle" }),
      agent({ session_id: "done", status: "done", state: "unread" }),
      agent({ session_id: "work", status: "working", state: "working" }),
      agent({ session_id: "needs", status: "blocked", state: "needs_you" }),
      agent({ session_id: "loop", loop: { kind: "loop", prompt: "check" } }),
      agent({ session_id: "server", ports: [{ port: 3000 }] as Session["ports"] }),
      agent({ session_id: "readonly", source_kind: "codex_history", capabilities: { read: true } as Session["capabilities"] }),
      agent({ session_id: "assistant", assistant: true }),
      agent({ session_id: "unknown", status: "idle", state: "unknown" }),
    ];
    expect(stoppableAgents(list).map((s) => s.session_id)).toEqual(["idle", "done"]);
  });
});

describe("stopAgents", () => {
  it("stops one at a time and reports each outcome", async () => {
    const order: string[] = [];
    let running = 0;
    const out = await stopAgents([agent({ session_id: "a" }), agent({ session_id: "b" }), agent({ session_id: "c" })], async (s) => {
      running++;
      expect(running).toBe(1);
      order.push(s.session_id);
      await new Promise((r) => setTimeout(r, 1));
      running--;
      if (s.session_id === "b") throw new Error("node offline");
    });
    expect(order).toEqual(["a", "b", "c"]);
    expect(out.map((o) => [o.session.session_id, o.ok, o.error])).toEqual([["a", true, undefined], ["b", false, "node offline"], ["c", true, undefined]]);
  });
});
