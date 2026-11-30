import { useEffect, useRef, useState, type InputHTMLAttributes } from "react";
import { t } from "../../../i18n";
import { credentialOwner, errorText } from "../../../lib/api";
import { sameManager } from "../../../lib/manager-choice";
import { getState, putTodo, refreshTodos } from "../../../lib/store";
import { timeMs } from "../../../lib/times";
import { dayKey } from "../../../lib/todo-calendar";
import { projectChoices, useTodoProjects } from "../../../lib/todo-projects";
import { todoDueDay, updateTodo, type Todo, type TodoPatch } from "../../../lib/todos";
import { cx, toast } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { dueChoices, duePatch, MORNING_HOUR, remindChoices } from "../../../views/todo-row-menu";

import { localParts, safeISO, validDay } from "../date-fields";

const PLAN_FIELD = "rounded-control border border-line bg-canvas px-2 py-1 text-[12.5px] text-ink outline-none focus:border-accent";

/**
 * A date or time field of the detail's plan (audit item 2): it saves when the editing is done, not on each typed
 * digit. A day typed segment by segment is a valid date after its first digit, so saving then stored a day the user
 * was still typing and, with the field disabled while it saved, took the focus away before the next digit. Typed
 * changes save when the field is left or on Enter; a change made without typing (a pick in the browser's picker) saves
 * at once. What was typed shows until the save is through.
 */

function PlanField({ value, onCommit, ...field }: { value: string; onCommit: (value: string) => Promise<void> } & Omit<InputHTMLAttributes<HTMLInputElement>, "value" | "onChange">) {
  const [draft, setDraft] = useState<string>();
  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);
  // the change comes from the keyboard: it waits to be committed
  const typed = useRef(false);
  // the value on its way to the hub: Enter, then the field left before the save is through, sends it once
  const saving = useRef<string | undefined>(undefined);
  // a part left half-typed (badInput: the browser says "" for it) goes back to what is saved, it does not clear it
  const commit = async (el: HTMLInputElement, next = draft) => {
    typed.current = false;
    if (next !== undefined && next === saving.current) return;
    if (next === undefined || next === value || el.validity.badInput) return setDraft(undefined);
    setDraft(next);
    saving.current = next;
    try {
      await onCommit(next);
    } finally {
      if (saving.current === next) saving.current = undefined;
      if (mountedRef.current) setDraft((d) => (d === next ? undefined : d));
    }
  };
  return (
    <input
      {...field}
      value={draft ?? value}
      onPointerDown={() => (typed.current = false)}
      onKeyDown={(e) => {
        if (e.key === "Enter") void commit(e.currentTarget);
        else if (e.key !== "Tab") typed.current = true;
      }}
      onChange={(e) => (typed.current ? setDraft(e.target.value) : void commit(e.target, e.target.value))}
      onBlur={(e) => void commit(e.currentTarget)}
      className={PLAN_FIELD}
    />
  );
}

type PlanPatch = Pick<TodoPatch, "due_at" | "due_date" | "remind_at" | "priority" | "project">;
const planWrites = new Map<string, Promise<void>>();

/** A pick saves immediately. A date or time saves when entered (PlanField), keeping focus while it saves. */
export function TodoPlanEditor({ todo: confirmed, todosV2, owner }: { todo: Todo; todosV2?: boolean; owner: string }) {
  const [pending, setPending] = useState<{ revision: number; fields: PlanPatch }[]>([]);
  const revision = useRef(0);
  const todo: Todo = Object.assign({}, confirmed, ...pending.map(({ fields }) => fields));
  const projects = projectChoices(useTodoProjects(), todo.project);
  const save = (patch: PlanPatch) => {
    const generation = ++revision.current;
    const fields = "due_at" in patch ? { ...patch, due_date: null }
      : "due_date" in patch ? { ...patch, due_at: null } : patch;
    setPending((less) => [...less, { revision: generation, fields }]);
    const key = JSON.stringify([owner, confirmed.manager, confirmed.id]);
    // The endpoint accepts sparse writes. Send them in edit order, including across a remount of this detail.
    const write = (planWrites.get(key) ?? Promise.resolve()).then(async () => {
      let saved: Todo | undefined;
      try {
        if (owner === credentialOwner()) saved = await updateTodo(todo.id, patch, todo.manager);
      } catch (error) {
        if (owner === credentialOwner()) toast(t("todos.save_plan_failed", { error: errorText(error) }), "error");
      }
      if (saved && owner === credentialOwner()) {
        const current = getState().todos.find((td) => td.id === todo.id && sameManager(td.manager, todo.manager));
        if (current) {
          const applied = Object.fromEntries((Object.keys(fields) as (keyof PlanPatch)[]).map((field) => [field, saved[field]]));
          putTodo({ ...current, ...applied, updated_at: timeMs(current.updated_at) > timeMs(saved.updated_at) ? current.updated_at : saved.updated_at });
        }
        void refreshTodos().catch(() => {});
      }
      setPending((remaining) => remaining.filter(({ revision }) => revision !== generation));
    });
    planWrites.set(key, write);
    return write.finally(() => {
      if (planWrites.get(key) === write) planWrites.delete(key);
    });
  };
  const at = todo.due_at ? Date.parse(todo.due_at) : NaN;
  const due = !Number.isFinite(at) ? { day: todoDueDay(todo) === undefined ? "" : (todo.due_date ?? ""), time: "" } : localParts(at);
  const remindAt = todo.remind_at ? Date.parse(todo.remind_at) : NaN;
  const remindParts = Number.isFinite(remindAt) ? localParts(remindAt) : undefined;
  const remind = remindParts?.day ? `${remindParts.day}T${remindParts.time}` : "";
  const moment = (day: string, time: string) => safeISO(`${day}T${time}`);
  const now = Date.now();
  const duePreset = todosV2 ? dueChoices(now) : undefined;
  const remindPreset = todosV2 ? remindChoices(now) : undefined;
  const remindNextWeekMs = duePreset
    ? (() => {
        const d = new Date(duePreset.nextWeek);
        d.setHours(MORNING_HOUR, 0, 0, 0);
        return d.getTime();
      })()
    : 0;
  const presetBtnClass = (active: boolean) =>
    cx(
      "touch-hit inline-flex h-6 items-center rounded-chip px-1.5 text-submeta whitespace-nowrap transition-colors focus-visible:outline-2 focus-visible:outline-accent",
      active
        ? "bg-field font-medium text-ink shadow-hairline"
        : "text-ink-3 hover:bg-hover hover:text-ink-2",
    );
  return (
    <div
      className={cx(
        "flex flex-wrap items-center text-ink-2",
        todosV2 ? "mt-3 gap-x-4 gap-y-2 text-meta" : "mt-4 gap-x-5 gap-y-2.5 text-[12.5px]",
      )}
      data-testid="todo-plan"
      aria-busy={pending.length > 0}
    >
      <span className={cx("inline-flex flex-wrap items-center gap-1.5", todosV2 && !due.day && "text-ink-3")}>
        <Icon name="calendar" size={13} stroke={2} />
        <span className="whitespace-nowrap">{t("todos.due_label")}</span>
        <PlanField
          type="date"
          aria-label={t("todos.due_label")}
          value={due.day}
          onCommit={async (day) => {
            if (!day) return save({ due_at: null });
            if (!validDay(day)) return;
            if (!due.time) return save({ due_date: day });
            const iso = moment(day, due.time);
            if (!iso) return;
            return save({ due_at: iso });
          }}
          data-testid="todo-plan-due"
        />
        {due.day && (
          <PlanField
            type="time"
            aria-label={t("todos.due_time")}
            value={due.time}
            onCommit={async (time) => {
              if (!time) return save({ due_date: due.day });
              const iso = moment(due.day, time);
              if (!iso) return;
              return save({ due_at: iso });
            }}
            data-testid="todo-plan-due-time"
          />
        )}
        {todosV2 && duePreset && (
          <span className="inline-flex items-center gap-0.5" data-testid="todo-plan-due-presets">
            <button
              type="button"
              data-testid="todo-plan-due-today"
              onClick={() => void save(duePatch(todo, duePreset.today))}
              className={presetBtnClass(due.day === dayKey(duePreset.today))}
            >
              {t("todos-menu.due_today")}
            </button>
            <button
              type="button"
              data-testid="todo-plan-due-tomorrow"
              onClick={() => void save(duePatch(todo, duePreset.tomorrow))}
              className={presetBtnClass(due.day === dayKey(duePreset.tomorrow))}
            >
              {t("todos-menu.due_tomorrow")}
            </button>
            <button
              type="button"
              data-testid="todo-plan-due-next-week"
              onClick={() => void save(duePatch(todo, duePreset.nextWeek))}
              className={presetBtnClass(due.day === dayKey(duePreset.nextWeek))}
            >
              {t("todos-menu.due_next_week")}
            </button>
            {due.day && (
              <button
                type="button"
                data-testid="todo-plan-due-clear"
                aria-label={t("todos.due_clear")}
                title={t("todos.due_clear")}
                onClick={() => void save({ due_at: null })}
                className="touch-hit inline-flex h-6 w-6 items-center justify-center rounded-chip text-ink-3 transition-colors hover:bg-hover hover:text-ink focus-visible:outline-2 focus-visible:outline-accent"
              >
                <Icon name="x" size={11} stroke={2} />
              </button>
            )}
          </span>
        )}
      </span>
      <span className={cx("inline-flex flex-wrap items-center gap-1.5", todosV2 && !remind && "text-ink-3")}>
        <Icon name="bell" size={13} stroke={2} />
        <span className="whitespace-nowrap">{t("todos.remind_label")}</span>
        <PlanField
          type="datetime-local"
          aria-label={t("todos.remind_label")}
          value={remind}
          onCommit={async (v) => {
            if (!v) return save({ remind_at: null });
            const iso = safeISO(v);
            if (!iso) return;
            return save({ remind_at: iso });
          }}
          data-testid="todo-plan-remind"
        />
        {todosV2 && remindPreset && (
          <span className="inline-flex items-center gap-0.5" data-testid="todo-plan-remind-presets">
            <button
              type="button"
              data-testid="todo-plan-remind-today"
              onClick={() => void save({ remind_at: new Date(remindPreset.inHour).toISOString() })}
              className={presetBtnClass(Boolean(remindParts?.day && duePreset && remindParts.day === dayKey(duePreset.today)))}
            >
              {t("todos-menu.due_today")}
            </button>
            <button
              type="button"
              data-testid="todo-plan-remind-tomorrow"
              onClick={() => void save({ remind_at: new Date(remindPreset.tomorrow).toISOString() })}
              className={presetBtnClass(Boolean(remindParts?.day && duePreset && remindParts.day === dayKey(duePreset.tomorrow)))}
            >
              {t("todos-menu.due_tomorrow")}
            </button>
            <button
              type="button"
              data-testid="todo-plan-remind-next-week"
              onClick={() => void save({ remind_at: new Date(remindNextWeekMs).toISOString() })}
              className={presetBtnClass(Boolean(remindParts?.day && duePreset && remindParts.day === dayKey(duePreset.nextWeek)))}
            >
              {t("todos-menu.due_next_week")}
            </button>
            {remind && (
              <button
                type="button"
                data-testid="todo-plan-remind-clear"
                aria-label={t("todos.remind_clear")}
                title={t("todos.remind_clear")}
                onClick={() => void save({ remind_at: null })}
                className="touch-hit inline-flex h-6 w-6 items-center justify-center rounded-chip text-ink-3 transition-colors hover:bg-hover hover:text-ink focus-visible:outline-2 focus-visible:outline-accent"
              >
                <Icon name="x" size={11} stroke={2} />
              </button>
            )}
          </span>
        )}
      </span>
      <span className={cx("inline-flex items-center gap-1.5", todosV2 && "text-ink-3")}>
        <Icon name="flag" size={13} stroke={2} />
        <span className="whitespace-nowrap">{t("todos.priority_label")}</span>
        <select
          aria-label={t("todos.priority_label")}
          value={todo.priority ?? ""}
          onChange={(e) => void save({ priority: e.target.value })}
          className={cx(PLAN_FIELD, todosV2 && "text-ink-3")}
          data-testid="todo-plan-priority"
        >
          <option value="high">{t("todos.priority_option_high")}</option>
          <option value="">{t("todos.priority_normal")}</option>
          <option value="low">{t("todos.priority_low")}</option>
        </select>
      </span>
      <span className={cx("inline-flex min-w-0 items-center gap-1.5", todosV2 && "max-w-full", todosV2 && !todo.project && "text-ink-3")}>
        <Icon name="folder" size={13} stroke={2} className="shrink-0" />
        <span className="whitespace-nowrap">{t("todos.project_label")}</span>
        <select
          aria-label={t("todos.project_label")}
          value={todo.project ?? ""}
          onChange={(e) => void save({ project: e.target.value })}
          className={cx(PLAN_FIELD, todosV2 ? "min-w-0 max-w-md truncate" : "max-w-56 truncate", todosV2 && !todo.project && "text-ink-3")}
          data-testid="todo-plan-project"
        >
          <option value="">{t("todos.project_none")}</option>
          {projects.map((p, index) => (
            <option key={p.slug || `project-${index}`} value={p.slug ?? ""}>
              {p.name}
            </option>
          ))}
        </select>
      </span>
    </div>
  );
}
