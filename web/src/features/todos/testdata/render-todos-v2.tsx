// Shared fixtures for the Web Todos v2 route regression suites.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, vi } from "vitest";
import type { Todo, TodoBoardProjection } from "../../../lib/todos";
import type { TodoSummary } from "../../../lib/todo-view-wire";

vi.hoisted(() => {
  window.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  })) as typeof window.matchMedia;
});

const api = vi.fn(async (_path: string, _init?: unknown): Promise<unknown> => ({}));
vi.mock("../../../lib/api", async (orig) => ({
  ...(await orig<typeof import("../../../lib/api")>()),
  api: (path: string, init?: unknown) => api(path, init),
}));

const { getState, patchAssistant, reset } = await import("../../../lib/store");
const { TodosView } = await import("../../../views/Todos");
const { t } = await import("../../../i18n");
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const NOW = Date.parse("2026-11-24T12:00:00.000Z");
const HOUR = 3_600_000;
const iso = (agoMs: number) => new Date(NOW - agoMs).toISOString();

let host: HTMLDivElement;
let root: Root;
const remountRoot = () => { root = createRoot(host); };
const flush = async () => {
  for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); });
};
const seed = (patch: Record<string, unknown>) => Object.assign(getState() as unknown as Record<string, unknown>, patch);

// The view as the wire carries it: raw strings, which may be a newer hub's values the closed types do not know.
const view = (section: string, reason: string, phase: string, rank = 0): TodoSummary => ({ phase, section, reason, rank }) as TodoSummary;

const sampleTodos: Todo[] = [
  // Personal to-do without project
  {
    id: "personal_plain",
    title: "Buy coffee beans",
    created_at: iso(5 * HOUR),
    updated_at: iso(4 * HOUR),
    view: view("todo", "rest", "todo", 0),
  },
  // Personal to-do with explicit audience="human" and assigned project
  {
    id: "personal_proj",
    title: "Plan Q4 offsite",
    project: "ops",
    audience: "human",
    created_at: iso(4 * HOUR),
    updated_at: iso(3 * HOUR),
    view: view("todo", "rest", "todo", 1),
  },
  // Agent-backed task with assigned project
  {
    id: "task_agent",
    title: "Fix login timeout",
    project: "persona",
    agents: [{ machine_id: "m1", session_id: "s1", linked_at: iso(2 * HOUR) }],
    created_at: iso(3 * HOUR),
    updated_at: iso(2 * HOUR),
    view: view("working", "agent_running", "working", 0),
  },
  // Supervised task without project
  {
    id: "task_supervised",
    title: "Audit release checklist",
    origin: "conv-main",
    supervision: { supervisor: "main", state: "needs_user" },
    created_at: iso(2 * HOUR),
    updated_at: iso(1 * HOUR),
    view: view("needs_you", "owner_decides", "needs_you", 0),
  },
  // Explicit autonomous task, done
  {
    id: "task_done",
    title: "Run nightly benchmark",
    audience: "autonomous",
    created_at: iso(6 * HOUR),
    updated_at: iso(1 * HOUR),
    done_at: iso(1 * HOUR),
    view: view("done", "closed", "done", 0),
  },
];

const kbProjects = [
  { id: "persona", slug: "persona", name: "Persona Core" },
  { id: "ops", slug: "ops", name: "Operations" },
];

beforeEach(() => {
  reset();
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
  api.mockReset();
  api.mockImplementation(async (path: string) => {
    if (path.includes("/kb")) return { items: kbProjects };
    return {};
  });
  localStorage.clear();
  host = document.createElement("div");
  document.body.append(host);
  remountRoot();
});

afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  document.body.innerHTML = "";
  localStorage.clear();
  reset();
  vi.useRealTimers();
});

const render = async ({
  todos = sampleTodos,
  sharedBlockers = [],
  todoBoard = null,
  sessions = {},
  todosV2,
  assistantManager,
  leaders,
  conversations = [],
  grouping = "status",
  selectedId,
}: {
  todos?: Todo[];
  sharedBlockers?: unknown[];
  todoBoard?: TodoBoardProjection | null;
  sessions?: Record<string, unknown[]>;
  todosV2?: boolean;
  assistantManager?: string;
  leaders?: string[];
  conversations?: unknown[];
  grouping?: "status" | "folder" | "direction";
  selectedId?: string;
} = {}) => {
  localStorage.setItem("persona.todos.grouping", grouping);
  seed({
    todos,
    sharedBlockers,
    todoBoard,
    todosLoaded: true,
    sessions,
    interactions: [],
    answered: {},
    features: ["todo_view"],
    assistant:
      todosV2 === undefined && assistantManager === undefined && leaders === undefined && conversations.length === 0
        ? { machine_id: "m1", main: "main", conversations: [] }
        : {
            machine_id: "m1",
            main: "main",
            conversations,
            ...(leaders !== undefined ? { leaders } : {}),
            ...(assistantManager !== undefined ? { manager: assistantManager } : {}),
            ...(todosV2 !== undefined ? { todos_v2: todosV2 } : {}),
          },
  });
  await act(async () => root.render(<TodosView selectedId={selectedId} />));
  await flush();
};

const summary = () => host.querySelector("[data-testid=todos-summary]")?.textContent ?? "";
const kindFilterEl = () => host.querySelector<HTMLElement>("[data-testid=todos-kind-filter]");
const visibleTodoIds = () => [...host.querySelectorAll<HTMLElement>("[data-todo]")].map((el) => el.dataset.todo);
const clickKind = async (label: string) => {
  const btn = [...(kindFilterEl()?.querySelectorAll<HTMLButtonElement>("button[role=radio]") ?? [])].find((b) => b.textContent === label);
  expect(btn, `expected kind filter option "${label}"`).toBeTruthy();
  await act(async () => btn!.click());
  await flush();
};

export {
  api,
  clickKind,
  flush,
  getState,
  host,
  HOUR,
  iso,
  kbProjects,
  kindFilterEl,
  NOW,
  patchAssistant,
  render,
  remountRoot,
  root,
  sampleTodos,
  seed,
  summary,
  t,
  TodosView,
  view,
  visibleTodoIds,
};
