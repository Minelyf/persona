import { useEffect, useState, type ReactNode } from "react";
import { t } from "../../../i18n";
import { errorText } from "../../../lib/api";
import { refreshTodos, useStore } from "../../../lib/store";
import { boundThread, threadLine, threadName, todoThreadsOn, unbindTodoThread } from "../../../lib/todo-thread";
import { isLegacySpacesRouteError, responsibleOf, updateTodo, type Todo } from "../../../lib/todos";
import type { Machine } from "../../../lib/types";
import { Button, cx, Dialog, toast } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";

/** Uniform compact disclosure row for secondary audit/traceback sections under todos_v2 (#17696). */
export function DetailAuditDisclosure({
  testId,
  toggleTestId,
  title,
  summary,
  count,
  expanded,
  onToggle,
  right,
  children,
}: {
  testId: string;
  toggleTestId: string;
  title: string;
  summary?: string;
  count?: number;
  expanded: boolean;
  onToggle: () => void;
  right?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section
      data-testid={testId}
      aria-label={title}
      className="rounded-control border border-line bg-canvas"
    >
      <div className="flex items-center justify-between gap-2 px-3 py-2">
        <button
          type="button"
          data-testid={toggleTestId}
          aria-expanded={expanded}
          onClick={onToggle}
          className="flex min-w-0 flex-1 items-center gap-1.5 text-left text-label font-medium whitespace-nowrap text-ink-2 transition-colors hover:text-ink focus-visible:outline-2 focus-visible:outline-accent"
        >
          <Icon
            name="chevron"
            size={11}
            stroke={2.2}
            className={cx("shrink-0 text-ink-3 transition-transform", expanded ? "" : "-rotate-90")}
          />
          <span className="shrink-0 whitespace-nowrap">{title}</span>
          {count !== undefined && (
            <span className="shrink-0 rounded-chip bg-field px-1.5 py-0.5 text-submeta text-ink-3 tabular-nums">
              {count}
            </span>
          )}
          {summary && (
            <span className="min-w-0 truncate text-submeta font-normal text-ink-3">
              · {summary}
            </span>
          )}
        </button>
        {right && <div className="flex shrink-0 items-center gap-1">{right}</div>}
      </div>
      {expanded && <div className="border-t border-line px-3 py-2.5">{children}</div>}
    </section>
  );
}

/**
 * The external responsible party (long-running session or person) when one is recorded on the to-do (#12712).
 * Renders nothing when unset so to-dos without a responsible party stay unchanged.
 */
export function ResponsibleSection({
  todo,
  machines,
  defaultCollapsed = false,
}: {
  todo: Todo;
  machines: Machine[];
  defaultCollapsed?: boolean;
}) {
  const responsible = responsibleOf(todo);
  const [busy, setBusy] = useState(false);
  const [expanded, setExpanded] = useState(!defaultCollapsed);

  useEffect(() => {
    setBusy(false);
    setExpanded(!defaultCollapsed);
  }, [todo.id, defaultCollapsed]);

  if (!responsible) return null;

  const machineName = responsible.machine_id
    ? machines.find((m) => m.id === responsible.machine_id)?.name || responsible.machine_id
    : undefined;
  const hint = [machineName, responsible.session_id].filter(Boolean).join(" · ");

  const clear = async () => {
    if (busy) return;
    setBusy(true);
    try {
      await updateTodo(todo.id, { responsible: null });
      await refreshTodos();
      toast(t("todos.responsible_cleared"), "ok");
    } catch (e) {
      toast(t("todos.responsible_clear_failed", { error: errorText(e) }), "error");
    } finally {
      setBusy(false);
    }
  };

  const body = (
    <div className="flex items-center justify-between gap-3">
      <div className="min-w-0 flex-1">
        <div className="flex min-w-0 items-center gap-2 text-sm font-semibold text-ink">
          <span className="shrink-0 text-ink-3">
            <Icon name={responsible.kind === "person" ? "person" : "terminal"} size={14} />
          </span>
          <span data-testid="todo-responsible-name" className="truncate">
            {responsible.name}
          </span>
          <span
            data-testid="todo-responsible-kind"
            className="shrink-0 whitespace-nowrap rounded bg-hover px-1.5 py-0.5 text-xs font-normal text-ink-3"
          >
            {t(`todos.responsible_kind_${responsible.kind}`)}
          </span>
        </div>
        {hint && (
          <div data-testid="todo-responsible-hint" className="mt-0.5 truncate pl-5.5 text-xs text-ink-3">
            {hint}
          </div>
        )}
      </div>
      <Button
        tone="quiet"
        busy={busy}
        disabled={busy}
        title={t("todos.responsible_clear_label", { name: responsible.name })}
        className="shrink-0 whitespace-nowrap px-2 py-1 text-xs text-ink-3 hover:bg-red-tint/50 hover:text-red"
        onClick={() => void clear()}
      >
        {t("todos.responsible_clear")}
      </Button>
    </div>
  );

  if (defaultCollapsed) {
    return (
      <DetailAuditDisclosure
        testId="todo-responsible-section"
        toggleTestId="todo-responsible-toggle"
        title={t("todos.responsible_section")}
        count={1}
        summary={responsible.name}
        expanded={expanded}
        onToggle={() => setExpanded((v) => !v)}
      >
        {body}
      </DetailAuditDisclosure>
    );
  }

  return (
    <div className="mt-6" data-testid="todo-responsible-section">
      <div className="mb-2 text-xs font-medium tracking-[0.04em] text-ink-3 uppercase">
        {t("todos.responsible_section")}
      </div>
      <div className="rounded-control border border-line bg-canvas p-3">
        {body}
      </div>
    </div>
  );
}

/**
 * The chat thread the todo is bound to, with Unbind. Binding is not done here: it needs the bot's recent topics, which the
 * hub has no route for, so an unbound todo says how a binding comes about. A hub from before threads answers the unbind
 * with a route-level 404: the section then goes away without a word, as the decisions do. It shows only when the hub says it
 * has to-do threads (feature `todo_threads`): an older hub never sends a thread, so an "unbound" note there would be false.
 */
export function ThreadSection({
  todo,
  defaultCollapsed = false,
  hideWhenEmpty = false,
}: {
  todo: Todo;
  defaultCollapsed?: boolean;
  hideWhenEmpty?: boolean;
}) {
  const thread = boundThread(todo);
  const threadsOn = useStore((s) => todoThreadsOn(s.features));
  const [confirm, setConfirm] = useState(false);
  const [busy, setBusy] = useState(false);
  const [unsupported, setUnsupported] = useState(false);
  const [expanded, setExpanded] = useState(!defaultCollapsed);

  useEffect(() => {
    setConfirm(false);
    setBusy(false);
    setExpanded(!defaultCollapsed);
  }, [todo.id, defaultCollapsed]);

  const unbind = async () => {
    if (busy) return;
    setBusy(true);
    try {
      await unbindTodoThread(todo.id);
      setConfirm(false);
      await refreshTodos();
      toast(t("todos.thread_unbound"), "ok");
    } catch (e) {
      if (isLegacySpacesRouteError(e)) {
        setConfirm(false);
        setUnsupported(true);
      } else {
        toast(t("todos.thread_unbind_failed", { error: errorText(e) }), "error");
      }
    } finally {
      setBusy(false);
    }
  };

  if (!threadsOn || unsupported || (hideWhenEmpty && !thread)) return null;

  const dialog = thread && (
    <Dialog open={confirm} onClose={() => !busy && setConfirm(false)} title={t("todos.thread_unbind_title")}>
      <div className="py-2 text-[13.5px] text-ink-2">{t("todos.thread_unbind_confirm", { name: threadName(thread) })}</div>
      <div className="mt-4 flex justify-end gap-2">
        <Button tone="secondary" disabled={busy} onClick={() => setConfirm(false)}>
          {t("common.cancel")}
        </Button>
        <Button tone="danger" busy={busy} onClick={() => void unbind()}>
          {t("todos.thread_unbind")}
        </Button>
      </div>
    </Dialog>
  );

  if (defaultCollapsed) {
    return (
      <>
        <DetailAuditDisclosure
          testId="todo-thread"
          toggleTestId="todo-thread-toggle"
          title={t("todos.thread_section")}
          count={thread ? 1 : 0}
          summary={thread ? threadName(thread) : undefined}
          expanded={expanded}
          onToggle={() => setExpanded((v) => !v)}
        >
          {thread ? (
            <div className="flex items-center justify-between gap-3">
              <div className="flex min-w-0 items-center gap-2 text-meta font-semibold text-ink">
                <span className="shrink-0 text-ink-3">
                  <Icon name="chat" size={14} />
                </span>
                <span data-testid="todo-thread-line" title={threadLine(thread)} className="truncate">
                  {threadLine(thread)}
                </span>
              </div>
              <Button
                tone="quiet"
                title={t("todos.thread_unbind_label", { name: threadName(thread) })}
                className="shrink-0 whitespace-nowrap px-2 py-1 text-label text-ink-3 hover:bg-red-tint/50 hover:text-red"
                onClick={() => setConfirm(true)}
              >
                {t("todos.thread_unbind")}
              </Button>
            </div>
          ) : (
            <p className="text-submeta leading-relaxed text-ink-3">{t("todos.thread_empty")}</p>
          )}
        </DetailAuditDisclosure>
        {dialog}
      </>
    );
  }

  return (
    <div className="mt-6" data-testid="todo-thread">
      <div className="mb-2 text-[11.5px] font-medium tracking-[0.04em] text-ink-3 uppercase">{t("todos.thread_section")}</div>
      {thread ? (
        <div className="flex items-center justify-between gap-3 rounded-control border border-line bg-canvas p-3">
          <div className="flex min-w-0 items-center gap-2 text-[13px] font-semibold text-ink">
            <span className="shrink-0 text-ink-3">
              <Icon name="chat" size={14} />
            </span>
            <span data-testid="todo-thread-line" title={threadLine(thread)} className="truncate">
              {threadLine(thread)}
            </span>
          </div>
          <Button
            tone="quiet"
            title={t("todos.thread_unbind_label", { name: threadName(thread) })}
            className="shrink-0 whitespace-nowrap px-2 py-1 text-[12px] text-ink-3 hover:bg-red-tint/50 hover:text-red"
            onClick={() => setConfirm(true)}
          >
            {t("todos.thread_unbind")}
          </Button>
        </div>
      ) : (
        <div className="rounded-control border border-dashed border-line p-4 text-[12.5px] leading-[1.6] text-ink-3">
          {t("todos.thread_empty")}
        </div>
      )}
      {dialog}
    </div>
  );
}
