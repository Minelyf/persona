// @vitest-environment jsdom
import { act } from "react";
import { describe, expect, it } from "vitest";
import type { Todo } from "../../../lib/todos";
import { api, flush, host, HOUR, iso, kbProjects, patchAssistant, render, remountRoot, root, t, view } from "../testdata/render-todos-v2";

describe("TodosView detail active_blockers strip under todos_v2 (#16138)", () => {
  const blockedTodos: Todo[] = [
    {
      id: "blocked_task",
      title: "Land v2 schema migration",
      origin: "conv-main",
      created_at: iso(4 * HOUR),
      updated_at: iso(1 * HOUR),
      view: view("parked", "external_wait", "parked", 0),
      active_blockers: [
        {
          id: "blk_pr",
          kind: "external_pr",
          target_ref: "https://github.com/nwverse/persona/pull/16135",
          state: "active",
        },
        {
          id: "blk_merge",
          kind: "merge_train",
          target_ref: "nwverse/persona",
          state: "active",
          attempts: 2,
        },
        {
          id: "blk_todo",
          kind: "todo_done",
          target_ref: "todo_prereq_1",
          state: "active",
        },
      ],
    },
    {
      id: "unblocked_task",
      title: "Clean task without blockers",
      origin: "conv-main",
      created_at: iso(3 * HOUR),
      updated_at: iso(1 * HOUR),
      view: view("working", "agent_running", "working", 0),
      active_blockers: [],
    },
  ];

  it("hides active_blockers when todos_v2 is false or omitted", async () => {
    await render({ todos: blockedTodos, todosV2: undefined, selectedId: "blocked_task" });
    expect(host.querySelector("[data-testid=todo-active-blockers]")).toBeNull();

    await act(async () => root.unmount());
    remountRoot();
    await render({ todos: blockedTodos, todosV2: false, selectedId: "blocked_task" });
    expect(host.querySelector("[data-testid=todo-active-blockers]")).toBeNull();
  });

  it("hides active_blockers under todos_v2=true when the list is empty or absent", async () => {
    await render({ todos: blockedTodos, todosV2: true, selectedId: "unblocked_task" });
    expect(host.querySelector("[data-testid=todo-active-blockers]")).toBeNull();
  });

  it("renders external PR clickable link, localized kind labels, and retry count under todos_v2=true, and hides on rollback", async () => {
    await render({ todos: blockedTodos, todosV2: true, selectedId: "blocked_task" });

    const strip = host.querySelector("[data-testid=todo-active-blockers]")!;
    expect(strip).toBeTruthy();
    expect(strip.textContent).toContain(t("todos.active_blockers_title", { count: 3 }));

    const items = [...strip.querySelectorAll<HTMLElement>("[data-testid=todo-active-blocker-item]")];
    expect(items).toHaveLength(3);

    // 1. external_pr -> clickable https:// PR link with short label
    expect(items[0].querySelector("[data-testid=todo-active-blocker-kind]")?.textContent).toBe(
      t("todos.active_blocker_kind_external_pr"),
    );
    const prAnchor = items[0].querySelector<HTMLAnchorElement>("[data-testid=todo-active-blocker-link]")!;
    expect(prAnchor).toBeTruthy();
    expect(prAnchor.getAttribute("href")).toBe("https://github.com/nwverse/persona/pull/16135");
    expect(prAnchor.getAttribute("target")).toBe("_blank");
    expect(prAnchor.getAttribute("rel")).toBe("noreferrer noopener");
    expect(prAnchor.textContent).toContain("nwverse/persona#16135");
    expect(items[0].querySelector("[data-testid=todo-active-blocker-attempts]")).toBeNull();

    // 2. merge_train with attempts=2 -> plain target + retry badge
    expect(items[1].querySelector("[data-testid=todo-active-blocker-kind]")?.textContent).toBe(
      t("todos.active_blocker_kind_merge_train"),
    );
    expect(items[1].querySelector("[data-testid=todo-active-blocker-target]")?.textContent).toBe("nwverse/persona");
    expect(items[1].querySelector("[data-testid=todo-active-blocker-attempts]")?.textContent).toBe(
      t("todos.active_blocker_attempts", { count: 2 }),
    );

    // 3. todo_done with unknown ID -> clickable button with safe localized label (never exposes raw todo_... ID)
    expect(items[2].querySelector("[data-testid=todo-active-blocker-kind]")?.textContent).toBe(
      t("todos.active_blocker_kind_todo_done"),
    );
    const todoLink = items[2].querySelector<HTMLButtonElement>("[data-testid=todo-active-blocker-todo-link]")!;
    expect(todoLink).toBeTruthy();
    expect(todoLink.textContent).toBe(t("todos.active_blocker_linked_todo"));
    expect(items[2].textContent).not.toContain("todo_prereq_1");
    expect(items[2].querySelector("[data-testid=todo-active-blocker-attempts]")).toBeNull();

    // Turning todos_v2 off hides the strip immediately
    await act(async () => patchAssistant({ todos_v2: false }));
    await flush();
    expect(host.querySelector("[data-testid=todo-active-blockers]")).toBeNull();
  });

  it("renders no manual blocker add/cancel controls when todos_v2 is false or omitted", async () => {
    await render({ todos: blockedTodos, todosV2: undefined, selectedId: "unblocked_task" });
    expect(host.querySelector("[data-testid=todo-add-pr-blocker-btn]")).toBeNull();
    expect(host.querySelector("[data-testid=todo-add-pr-blocker-input]")).toBeNull();

    await act(async () => root.unmount());
    remountRoot();
    await render({ todos: blockedTodos, todosV2: false, selectedId: "blocked_task" });
    expect(host.querySelector("[data-testid=todo-add-pr-blocker-btn]")).toBeNull();
    expect(host.querySelector("[data-testid=todo-cancel-blocker-blk_pr]")).toBeNull();
  });

  it("validates https:// URL, submits POST /todos/{id}/blockers, handles failure, and hides add trigger on done to-dos under todos_v2 (#16199)", async () => {
    let currentTodos: Todo[] = [
      ...blockedTodos,
      {
        id: "closed_task",
        title: "Already finished",
        created_at: iso(5 * HOUR),
        updated_at: iso(2 * HOUR),
        done_at: iso(1 * HOUR),
        view: view("done", "closed", "done", 0),
      },
    ];
    let failNextPost = true;
    api.mockImplementation(async (path: string, init?: unknown) => {
      if (path.includes("/kb")) return { items: kbProjects };
      if (path === "/todos/unblocked_task/blockers" && (init as { method?: string })?.method === "POST") {
        if (failNextPost) {
          failNextPost = false;
          throw new Error("duplicate blocker");
        }
        const body = (init as { json?: { kind: string; target_ref: string } })?.json;
        const created = { id: "blk_added_1", kind: body!.kind, target_ref: body!.target_ref, state: "active" };
        currentTodos = currentTodos.map((td) =>
          td.id === "unblocked_task" ? { ...td, active_blockers: [...(td.active_blockers ?? []), created] } : td,
        );
        return { blocker: created };
      }
      if (path === "/todos") return { todos: currentTodos };
      return {};
    });

    const setInputValue = async (input: HTMLInputElement, next: string) => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
      await act(async () => {
        setter.call(input, next);
        input.dispatchEvent(new Event("input", { bubbles: true }));
      });
    };

    await render({ todos: currentTodos, todosV2: true, selectedId: "unblocked_task" });
    // Empty blockers still hides the strip, while open to-do exposes the compact "+ Wait on PR" button
    expect(host.querySelector("[data-testid=todo-active-blockers]")).toBeNull();
    const addBtn = host.querySelector<HTMLButtonElement>("[data-testid=todo-add-pr-blocker-btn]")!;
    expect(addBtn).toBeTruthy();

    await act(async () => addBtn.click());
    await flush();
    const input = host.querySelector<HTMLInputElement>("[data-testid=todo-add-pr-blocker-input]")!;
    expect(input).toBeTruthy();

    // Non-https URL is rejected client-side without hitting API
    await setInputValue(input, "http://github.com/nwverse/persona/pull/16199");
    await act(async () => host.querySelector<HTMLButtonElement>("[data-testid=todo-add-pr-blocker-submit]")!.click());
    await flush();
    expect(host.querySelector("[data-testid=todo-add-pr-blocker-error]")?.textContent).toBe(
      t("todos.active_blocker_pr_url_invalid"),
    );
    expect(api).not.toHaveBeenCalledWith("/todos/unblocked_task/blockers", expect.anything());

    // Valid https:// URL -> server error shows message and preserves input
    await setInputValue(input, "https://github.com/nwverse/persona/pull/16199");
    await act(async () => host.querySelector<HTMLButtonElement>("[data-testid=todo-add-pr-blocker-submit]")!.click());
    await flush();
    expect(host.querySelector("[data-testid=todo-add-pr-blocker-error]")?.textContent).toContain("duplicate blocker");
    expect(host.querySelector<HTMLInputElement>("[data-testid=todo-add-pr-blocker-input]")?.value).toBe(
      "https://github.com/nwverse/persona/pull/16199",
    );

    // Retry succeeds -> POSTs exact payload, refreshes /todos, closes form, renders new blocker
    await act(async () => host.querySelector<HTMLButtonElement>("[data-testid=todo-add-pr-blocker-submit]")!.click());
    await flush();
    expect(api).toHaveBeenCalledWith(
      "/todos/unblocked_task/blockers",
      expect.objectContaining({
        method: "POST",
        json: { kind: "external_pr", target_ref: "https://github.com/nwverse/persona/pull/16199" },
      }),
    );
    expect(api).toHaveBeenCalledWith("/todos", expect.anything());
    expect(host.querySelector("[data-testid=todo-add-pr-blocker-input]")).toBeNull();
    expect(host.querySelector("[data-testid=todo-active-blockers]")).toBeTruthy();
    expect(host.querySelector("[data-testid=todo-cancel-blocker-blk_added_1]")).toBeTruthy();

    // Closed to-do does not show "+ Wait on PR"
    await act(async () => root.unmount());
    remountRoot();
    await render({ todos: currentTodos, todosV2: true, selectedId: "closed_task" });
    expect(host.querySelector("[data-testid=todo-add-pr-blocker-btn]")).toBeNull();
  });

  it("cancels an active blocker in one click via DELETE /todos/{id}/blockers/{blockerId} and refreshes todos (#16199)", async () => {
    let currentTodos: Todo[] = blockedTodos.map((td) => ({
      ...td,
      active_blockers: td.active_blockers ? [...td.active_blockers] : undefined,
    }));
    api.mockImplementation(async (path: string, init?: unknown) => {
      if (path.includes("/kb")) return { items: kbProjects };
      if (path === "/todos/blocked_task/blockers/blk_pr" && (init as { method?: string })?.method === "DELETE") {
        currentTodos = currentTodos.map((td) =>
          td.id === "blocked_task"
            ? { ...td, active_blockers: (td.active_blockers ?? []).filter((b) => b.id !== "blk_pr") }
            : td,
        );
        return { ok: true };
      }
      if (path === "/todos") return { todos: currentTodos };
      return {};
    });

    await render({ todos: currentTodos, todosV2: true, selectedId: "blocked_task" });
    // Only one "+ Wait on PR" button (rendered inside the strip header)
    expect(host.querySelectorAll("[data-testid=todo-add-pr-blocker-btn]")).toHaveLength(1);
    const cancelBtn = host.querySelector<HTMLButtonElement>("[data-testid=todo-cancel-blocker-blk_pr]")!;
    expect(cancelBtn).toBeTruthy();

    await act(async () => cancelBtn.click());
    await flush();

    expect(api).toHaveBeenCalledWith(
      "/todos/blocked_task/blockers/blk_pr",
      expect.objectContaining({ method: "DELETE" }),
    );
    expect(api).toHaveBeenCalledWith("/todos", expect.anything());
    expect(host.querySelector("[data-testid=todo-cancel-blocker-blk_pr]")).toBeNull();
    expect(host.querySelectorAll("[data-testid=todo-active-blocker-item]")).toHaveLength(2);

    // Turning todos_v2 off hides all blocker controls immediately
    await act(async () => patchAssistant({ todos_v2: false }));
    await flush();
    expect(host.querySelector("[data-testid=todo-active-blockers]")).toBeNull();
    expect(host.querySelector("[data-testid=todo-add-pr-blocker-btn]")).toBeNull();
  });
});

describe("TodosView right-pane hierarchy reorder, compact chrome, blocker title resolution & deduplication (#17938)", () => {
  it("resolves readable clickable todo titles for todo_done/todo_stage blockers, deduplicates matching wait state, and relaxes secondary chip width", async () => {
    const prereqLocal: Todo = {
      id: "todo_prereq_local",
      title: "Govern Steam extension pipeline",
      origin: "conv-main",
      created_at: iso(6 * HOUR),
      updated_at: iso(2 * HOUR),
      view: view("working", "agent_running", "working", 0),
    };
    const prereqServerTitled: Todo = {
      id: "todo_prereq_stage",
      title: "Local fallback stage title",
      origin: "conv-main",
      created_at: iso(5 * HOUR),
      updated_at: iso(2 * HOUR),
      view: view("working", "agent_running", "working", 1),
    };
    const blockedByPrereq: Todo = {
      id: "todo_blocked_dedup",
      title: "Roll out Steam extension updates",
      origin: "conv-main",
      notes: "Tracking issue #1282: wait for prerequisite pipeline governance.",
      supervision: { supervisor: "main", state: "parked", done_when: [] },
      wait: { kind: "external_event", waiting_on: "Govern Steam extension pipeline" },
      active_blockers: [
        { id: "blk_local", kind: "todo_done", target_ref: "todo_prereq_local", state: "active" },
        {
          id: "blk_stage",
          kind: "todo_stage",
          target_ref: "todo_prereq_stage",
          target_title: "Authoritative server stage title",
          state: "active",
        },
      ],
      created_at: iso(4 * HOUR),
      updated_at: iso(1 * HOUR),
      view: view("parked", "external_wait", "parked", 0),
    };

    await render({
      todos: [blockedByPrereq, prereqLocal, prereqServerTitled],
      todosV2: true,
      selectedId: "todo_blocked_dedup",
    });

    // Duplicate prerequisite wait is merged into active blockers: single entry, no folded wait chip or toggle
    const focus = host.querySelector<HTMLElement>("[data-testid=todo-detail-focus-banner]")!;
    expect(focus).toBeTruthy();
    expect(focus.getAttribute("data-focus-count")).toBe("1");
    expect(focus.querySelector("[data-testid=todo-detail-focus-chip-wait]")).toBeNull();
    expect(focus.querySelector("[data-testid=todo-detail-focus-more]")).toBeNull();

    // Zero raw todo_... IDs exposed; server target_title preferred, local allTodosById fallback used
    expect(focus.textContent).not.toContain("todo_prereq_local");
    expect(focus.textContent).not.toContain("todo_prereq_stage");
    const links = [...focus.querySelectorAll<HTMLButtonElement>("[data-testid=todo-active-blocker-todo-link]")];
    expect(links).toHaveLength(2);
    expect(links[0].textContent).toBe("Govern Steam extension pipeline");
    expect(links[1].textContent).toBe("Authoritative server stage title");

    // Unstarted task with no linked agents omits TaskCompletionCheck and collapses empty ReviewChecklist inline
    expect(host.querySelector("[data-testid=task-completion-check]")).toBeNull();
    const review = host.querySelector<HTMLElement>("[data-testid=review-checklist]")!;
    expect(review).toBeTruthy();
    expect(review.getAttribute("data-compact-empty")).toBe("true");
    expect(review.className).not.toContain("bg-inset");

    // Notes sits directly below focus banner and before plan metadata & review checklist
    const notesEl = host.querySelector<HTMLElement>("[data-testid=todo-detail-notes]")!;
    const planEl = host.querySelector<HTMLElement>("[data-testid=todo-plan]")!;
    expect(focus.compareDocumentPosition(notesEl) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(notesEl.compareDocumentPosition(planEl) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(planEl.compareDocumentPosition(review) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    // Clicking prerequisite blocker button navigates to that prerequisite todo
    await act(async () => links[0].click());
    await flush();
    expect(host.querySelector<HTMLTextAreaElement>("[data-testid=todo-detail-title]")?.value).toBe(
      "Govern Steam extension pipeline",
    );
  });

  it("keeps distinct wait unmerged with relaxed chip width, keeps criteria-populated ReviewChecklist expanded, and renders compact TaskCompletionCheck when agents exist", async () => {
    const startedWithCriteria: Todo = {
      id: "todo_started_criteria",
      title: "Verify release checklist",
      origin: "conv-main",
      notes: "Important verification context",
      agents: [{ machine_id: "m1", session_id: "s-past", linked_at: iso(3 * HOUR), released_at: iso(1 * HOUR), title: "Past worker" }],
      supervision: { supervisor: "main", state: "", done_when: ["All integration tests green"] },
      wait: { kind: "person_reply", waiting_on: "Release owner approval on staging rollout", wake_condition: "Owner replies" },
      active_blockers: [{ id: "blk_pr", kind: "external_pr", target_ref: "https://github.com/nwverse/persona/pull/17938", state: "active" }],
      created_at: iso(4 * HOUR),
      updated_at: iso(1 * HOUR),
      view: view("parked", "external_wait", "parked", 0),
    };

    await render({ todos: [startedWithCriteria], todosV2: true, selectedId: "todo_started_criteria" });

    // Distinct person_reply wait stays as secondary chip with relaxed max-w-md (not max-w-52)
    const waitChip = host.querySelector<HTMLElement>("[data-testid=todo-detail-focus-chip-wait]")!;
    expect(waitChip).toBeTruthy();
    expect(waitChip.className).toContain("max-w-md");
    expect(waitChip.className).not.toContain("max-w-52");

    // ReviewChecklist stays expanded when acceptance criteria exist
    const review = host.querySelector<HTMLElement>("[data-testid=review-checklist]")!;
    expect(review.getAttribute("data-compact-empty")).toBeNull();
    expect(review.textContent).toContain("All integration tests green");

    // TaskCompletionCheck renders in compact single-row mode with explanation tucked behind InfoTip
    const check = host.querySelector<HTMLElement>("[data-testid=task-completion-check]")!;
    expect(check).toBeTruthy();
    expect(check.getAttribute("data-compact")).toBe("true");
    expect(check.textContent).not.toContain(t("todos.check_explanation"));
    const infoBtn = check.querySelector<HTMLButtonElement>(`button[aria-label="${t("ui-atoms.about", { name: t("todos.check_section") })}"]`)!;
    expect(infoBtn).toBeTruthy();
    await act(async () => infoBtn.click());
    for (let i = 0; i < 40 && !document.querySelector('[role="tooltip"]'); i++) {
      await act(async () => {
        await new Promise((r) => setTimeout(r, 10));
      });
    }
    expect(document.querySelector('[role="tooltip"]')?.textContent).toContain(t("todos.check_explanation"));

    // Turning todos_v2 off restores legacy expanded completion check, legacy max-w-[760px] detail width, and max-w-56 project select
    await act(async () => patchAssistant({ todos_v2: false }));
    await flush();
    expect(host.querySelector<HTMLElement>("[data-testid=task-completion-check]")?.getAttribute("data-compact")).toBeNull();
    expect(host.querySelector<HTMLElement>("[data-testid=task-completion-check]")?.textContent).toContain(t("todos.check_explanation"));
    expect(host.querySelector<HTMLElement>("[data-testid=todo-detail]")?.className).toContain("max-w-[760px]");
    expect(host.querySelector<HTMLElement>("[data-testid=todo-plan-project]")?.className).toContain("max-w-56");
  });

  it("uses wait.waiting_on as readable title fallback when a single internal todo blocker is not loaded locally", async () => {
    const blockedUnloaded: Todo = {
      id: "todo_blocked_unloaded",
      title: "Downstream task",
      wait: { kind: "external_event", waiting_on: "Archived prerequisite title" },
      active_blockers: [{ id: "blk_archived", kind: "todo_done", target_ref: "todo_archived_999", state: "active" }],
      created_at: iso(3 * HOUR),
      updated_at: iso(1 * HOUR),
      view: view("parked", "external_wait", "parked", 0),
    };

    await render({ todos: [blockedUnloaded], todosV2: true, selectedId: "todo_blocked_unloaded" });

    const focus = host.querySelector<HTMLElement>("[data-testid=todo-detail-focus-banner]")!;
    expect(focus.getAttribute("data-focus-count")).toBe("1");
    expect(focus.textContent).toContain("Archived prerequisite title");
    expect(focus.textContent).not.toContain("todo_archived_999");
  });
});
