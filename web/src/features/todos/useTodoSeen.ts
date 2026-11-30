import { useCallback, useEffect, useRef } from "react";
import { t } from "../../i18n";
import { credentialOwner, errorText } from "../../lib/api";
import { useStore } from "../../lib/store";
import { timeMs } from "../../lib/times";
import { setTodoSeen, todoSeenOn } from "../../lib/todo-seen";
import { triage } from "../../lib/todo-triage";
import type { SessionLookup, Todo } from "../../lib/todos";
import { toast } from "../../ui/atoms";

import type { useTodoProjection } from "./useTodoProjection";

export function useTodoSeen({
  owner, todos, lookup, selectedId, boardOn, projection,
}: {
  owner: string;
  todos: Todo[];
  lookup: SessionLookup;
  selectedId?: string;
  boardOn: boolean;
  projection: ReturnType<typeof useTodoProjection>;
}) {
  const { restored, superseded, sectionOf, todosById } = projection;
  // Got it on a Just finished row (#5707, docs/assistant/todo-status-sop.md "Seen"): filed under Done at once, the hub
  // keeps the mark for every device, and the toast's Undo takes it off. Only while the hub keeps seen marks.
  const seenOn = useStore((s) => todoSeenOn(s.features));
  // Opening a Just finished to-do is seeing it too: it is filed under Done once the page leaves it (another to-do, the
  // list, another page), so its row does not move while it is read. Nothing is said: the user did not ask for it.
  const seenOnLeave = useRef<string | undefined>(undefined);
  // to-dos the user pressed Got it on here: their own choice (and its Undo) stands, leaving one marks nothing
  const decided = useRef(new Set<string>());
  // what the rows' callback reads when it runs, so it stays the same function and a push re-renders no row
  const seenInputs = useRef({ todos, lookup, restored, superseded });
  seenInputs.current = { todos, lookup, restored, superseded };
  const onSeen = useCallback(async (id: string) => {
    const failed = (error: unknown) => {
      if (owner === credentialOwner()) toast(t("todos.action_failed", { error: errorText(error) }), "error");
    };
    const { todos: list, lookup: look, restored: back, superseded: sup } = seenInputs.current;
    const td = list.find((x) => x.id === id);
    const after = td ? timeMs(td.view?.since) || triage(td, look, Date.now(), back.get(id) ?? 0, sup.has(id)).last : 0;
    decided.current.add(id);
    if (seenOnLeave.current === id) seenOnLeave.current = undefined;
    try {
      if (await setTodoSeen(id, true, after, td?.manager)) {
        toast(t(td?.view ? "todos.seen_acknowledged" : "todos.seen_moved"), "ok", {
          label: t("lib-agents.undo"), run: () => {
            if (owner === credentialOwner()) void setTodoSeen(id, false, 0, td?.manager).catch(failed);
          },
        });
      }
    } catch (error) {
      failed(error);
    }
  }, [owner]);
  const markDecidedUnseen = useCallback((id: string) => {
    decided.current.add(id);
    if (seenOnLeave.current === id) seenOnLeave.current = undefined;
  }, []);
  // Board is read-only: track a to-do opened while on Board so closing it (even via a URL change that drops
  // view=board before selectedId clears) never arms or fires the automatic seen-on-leave write.
  const boardOpenedId = useRef<string | undefined>(undefined);
  if (boardOn && selectedId !== undefined) {
    boardOpenedId.current = selectedId;
    if (seenOnLeave.current === selectedId) seenOnLeave.current = undefined;
  } else if (!boardOn && selectedId !== boardOpenedId.current) {
    boardOpenedId.current = undefined;
  }
  const openedFromBoard = boardOn || (selectedId !== undefined && boardOpenedId.current === selectedId);
  const openedJustDone = seenOn && !openedFromBoard && selectedId !== undefined &&
    sectionOf.get(selectedId) === "just_done" && !todosById.get(selectedId)?.view?.seen;
  useEffect(() => {
    if (openedJustDone && !decided.current.has(selectedId!)) seenOnLeave.current = selectedId;
  }, [openedJustDone, selectedId]);
  useEffect(() => {
    const id = selectedId;
    return () => {
      if (id === undefined || seenOnLeave.current !== id || boardOpenedId.current === id) return;
      seenOnLeave.current = undefined;
      void setTodoSeen(id, true).catch(() => {}); // it stays in Just finished, as if never opened
    };
  }, [selectedId]);

  return { seenOn, onSeen, markDecidedUnseen };
}
