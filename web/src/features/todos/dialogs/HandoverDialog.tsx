import { useEffect, useId, useMemo, useRef, useState } from "react";
import { t } from "../../../i18n";
import { api, credentialOwner, enc, errorText } from "../../../lib/api";
import { currentHosts } from "../../../lib/engines";
import { activityOf, sessionCan, uuid } from "../../../lib/format";
import { openFromPage } from "../../../lib/handoff";
import { initialLauncher, launcherBlock, usableFirst } from "../../../lib/launcher-health";
import { defaultLabel, inlineTextStart, machineLaunchers, type LauncherDefault } from "../../../lib/launcher-models";
import { launchAgent } from "../../../lib/new-agent";
import { providerLabel } from "../../../lib/provider-names";
import { navigate } from "../../../lib/router";
import { composing } from "../../../lib/send-history";
import { useFullAgentSessions } from "../../../lib/sessions";
import { refresh, refreshTodos } from "../../../lib/store";
import { byTime } from "../../../lib/times";
import { formatTodoContext } from "../../../lib/todo-details";
import { updateTodo, type Todo } from "../../../lib/todos";
import type { Launcher, Machine } from "../../../lib/types";
import { useMedia } from "../../../lib/viewport";
import { Button, cx, Dialog, toast } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { SHEET_QUERY } from "../../../ui/overlay";
import { StatusMark } from "../../../ui/StatusMark";
import { settingsHref } from "../../../views/settings/nav";

export type HandoverDialogProps = {
  open: boolean;
  todo: Todo;
  machines: Machine[];
  onClose: () => void;
};

export function HandoverDialog({
  open,
  todo,
  machines,
  onClose,
  initialMachine,
}: HandoverDialogProps & { initialMachine: string }) {
  const [tab, setTab] = useState<"new" | "existing">("new");
  const [prompt, setPrompt] = useState("");
  const [busy, setBusy] = useState(false);
  const mountedRef = useRef(true);
  const sessionGenRef = useRef(0);
  const inFlightGenRef = useRef(-1);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      sessionGenRef.current += 1;
      inFlightGenRef.current = -1;
    };
  }, []);
  useEffect(() => {
    sessionGenRef.current += 1;
    inFlightGenRef.current = -1;
    setBusy(false);
  }, [open, todo.id]);
  const phone = useMedia(SHEET_QUERY);
  const pickLabel = useId();

  // For "new":
  const onlineMachines = useMemo(() => machines.filter((m) => m.online), [machines]);
  const [mid, setMid] = useState(initialMachine);
  const machine = onlineMachines.find((m) => m.id === mid);
  const [cwd, setCwd] = useState("");
  const [launchers, setLaunchers] = useState<Launcher[]>([]);
  const [launchersOf, setLaunchersOf] = useState("");
  // What Model settings › Agents runs on this computer, as the hub says (null: no launcher default); undefined until the list
  // is in, and from an older hub, which has no default to follow.
  const [hubDefault, setHubDefault] = useState<LauncherDefault | null | undefined>(undefined);
  // "": the default (the hub resolves it at the start, as New Agent's "Default: …")
  const [launcher, setLauncher] = useState("");

  // For "existing":
  const { sessions: allSessions } = useFullAgentSessions(open);
  const eligibleSessions = useMemo(() => {
    const online = new Set(onlineMachines.map((m) => m.id));
    const linked = new Set((todo.agents ?? []).filter((a) => !a.released_at).map((a) => `${a.machine_id}/${a.session_id}`));
    return allSessions.filter((s) => !s.assistant && online.has(s.machine_id) && sessionCan(s, "send")).sort((a, b) =>
      Number(linked.has(`${b.machine_id}/${b.session_id}`)) - Number(linked.has(`${a.machine_id}/${a.session_id}`))
      || byTime(b.updated_at, a.updated_at)
      || a.machine_id.localeCompare(b.machine_id) || a.session_id.localeCompare(b.session_id));
  }, [allSessions, onlineMachines, todo.agents]);
  const [selectedKey, setSelectedKey] = useState("");

  // The form starts over when the dialog opens. While it is open the lists change with every push of a session or a
  // machine: what is typed stays, and the picked agent / computer changes only once it is gone from its list.
  const wasOpen = useRef(false);
  useEffect(() => {
    const opening = open && !wasOpen.current;
    wasOpen.current = open;
    if (!open) return;
    if (opening) setPrompt("");
    if (!mid || !onlineMachines.some((m) => m.id === mid)) {
      setMid(onlineMachines[0]?.id ?? "");
    }
    const first = eligibleSessions[0];
    setSelectedKey((key) => opening || !eligibleSessions.some((s) => `${s.machine_id}/${s.session_id}` === key)
      ? first ? `${first.machine_id}/${first.session_id}` : ""
      : key);
  }, [open, onlineMachines, eligibleSessions]);

  useEffect(() => {
    if (!open) return;
    // another computer's list is not this one's; an empty computer selection clears it
    setLaunchers([]);
    setLaunchersOf("");
    setHubDefault(undefined);
    setLauncher("");
    if (!mid) return;
    const controller = new AbortController();
    const owner = credentialOwner();
    machineLaunchers(mid, { signal: controller.signal })
      .then((r) => {
        if (controller.signal.aborted || owner !== credentialOwner()) return;
        setLaunchersOf(JSON.stringify([mid, owner]));
        const ls = r.launchers ?? [];
        setLaunchers(ls);
        setHubDefault(r.default);
        // the default the user configured, as New Agent starts from it (#4384); an older hub has none: the first this computer
        // can start now, not one its terminal can't run (#1643)
        setLauncher(r.default !== undefined ? "" : initialLauncher(null, ls));
      })
      .catch((e) => { if (!controller.signal.aborted) toast(errorText(e), "error"); });
    return () => controller.abort();
  }, [open, mid]);

  const previewCard = useMemo(() => {
    return formatTodoContext(todo.title, todo.notes);
  }, [todo]);
  // the default is held to what it runs here
  const pickedBlock = launcherBlock(launchers.find((l) => l.name === (launcher || hubDefault?.provider)));
  const defaultChoice = hubDefault ? defaultLabel(hubDefault, "", launchers) : t("newagent.follow_model_settings");

  // A failed start (#3713) is closed on the hub, which refuses a hand-over to a done to-do (#1856): handing it over reopens
  // it first, only then, so a dialog closed without a choice leaves it as it was.
  const reopenFailed = async () => {
    if (todo.done_at && todo.start_error) await updateTodo(todo.id, { done: false });
  };

  const submitNew = async () => {
    const gen = sessionGenRef.current;
    if (!machine || inFlightGenRef.current === gen) return;
    inFlightGenRef.current = gen;
    setBusy(true);
    let succeeded = false;
    try {
      await reopenFailed();
      if (!mountedRef.current || sessionGenRef.current !== gen) return;
      const fullText = [previewCard, prompt.trim()].filter(Boolean).join("\n\n");
      // It only queues the start and opens the new agent's page, which says how it went: no success toast before the hub
      // has answered (#1856).
      const inline = launchersOf === JSON.stringify([mid, credentialOwner()])
        ? inlineTextStart(launchers.find((l) => l.name === (launcher || hubDefault?.provider)), currentHosts(machine).default, fullText, 0)
        : undefined;
      launchAgent({
        machineId: mid,
        cwd: cwd.trim(),
        launcher,
        text: fullText,
        attachments: [],
        todoId: todo.id,
        ...inline,
      });
      succeeded = true;
      onClose();
    } catch (e) {
      if (mountedRef.current && sessionGenRef.current === gen) toast(t("todos.launch_failed", { error: errorText(e) }), "error");
    } finally {
      if (!succeeded) {
        if (inFlightGenRef.current === gen) inFlightGenRef.current = -1;
        if (mountedRef.current && sessionGenRef.current === gen) setBusy(false);
      }
    }
  };

  const submitExisting = async () => {
    const gen = sessionGenRef.current;
    const s = eligibleSessions.find((x) => `${x.machine_id}/${x.session_id}` === selectedKey);
    if (!s || inFlightGenRef.current === gen) return;
    inFlightGenRef.current = gen;
    setBusy(true);
    let succeeded = false;
    try {
      await reopenFailed();
      if (!mountedRef.current || sessionGenRef.current !== gen) return;
      const fullText = [previewCard, prompt.trim()].filter(Boolean).join("\n\n");
      const clientMsgId = uuid();
      await api(`/sessions/${enc(s.machine_id)}/${enc(s.session_id)}/messages`, {
        method: "POST",
        json: {
          text: fullText,
          client_msg_id: clientMsgId,
          todo_id: todo.id,
        },
      });
      await refreshTodos();
      await refresh();
      if (!mountedRef.current || sessionGenRef.current !== gen) return;
      succeeded = true;
      toast(t("todos.sent"), "ok");
      onClose();
      openFromPage({ name: "session", mid: s.machine_id, sid: s.session_id });
    } catch (e) {
      if (mountedRef.current && sessionGenRef.current === gen) toast(t("todos.send_failed", { error: errorText(e) }), "error");
    } finally {
      if (!succeeded) {
        if (inFlightGenRef.current === gen) inFlightGenRef.current = -1;
        if (mountedRef.current && sessionGenRef.current === gen) setBusy(false);
      }
    }
  };

  const actions = (
    <>
      <Button tone="secondary" onClick={onClose}>
        {t("common.cancel")}
      </Button>
      {tab === "new" ? (
        <Button tone="accent" onClick={submitNew} disabled={!machine || busy} busy={busy}>
          {t("todos.launch_and_hand")}
        </Button>
      ) : (
        <Button
          tone="accent"
          onClick={submitExisting}
          disabled={!selectedKey || busy || eligibleSessions.length === 0}
          busy={busy}
        >
          {t("todos.send_and_hand")}
        </Button>
      )}
    </>
  );

  // The arrows move the pick through the Existing agent rows, and the focus with it, round from the last to the first.
  const pickByArrow = (e: React.KeyboardEvent<HTMLDivElement>) => {
    const step = e.key === "ArrowDown" || e.key === "ArrowRight" ? 1 : e.key === "ArrowUp" || e.key === "ArrowLeft" ? -1 : 0;
    if (!step) return;
    e.preventDefault();
    const n = eligibleSessions.length;
    const at = eligibleSessions.findIndex((s) => `${s.machine_id}/${s.session_id}` === selectedKey);
    const i = at < 0 ? (step > 0 ? 0 : n - 1) : (at + step + n) % n;
    setSelectedKey(`${eligibleSessions[i].machine_id}/${eligibleSessions[i].session_id}`);
    e.currentTarget.querySelector<HTMLElement>(`[data-choice="${i}"]`)?.focus();
  };

  // On a phone the buttons are the sheet's footer, above the keyboard as in the other sheets; wide, they end the form.
  return (
    <Dialog open={open} onClose={onClose} title={t("todos.hand_over")} width={520} footer={phone ? actions : undefined}>
      <div className="flex flex-col gap-4">
        {/* Tab Switcher: a finger's height on a touch screen, not touch-hit, whose reach would cover the title's ✕ */}
        <div className="flex rounded-control bg-field p-0.5">
          <button
            type="button"
            onClick={() => setTab("new")}
            className={cx(
              "flex-1 rounded-[6px] py-1 text-[13px] font-medium transition-colors pointer-coarse:min-h-11",
              tab === "new" ? "bg-surface text-ink shadow-hairline" : "text-ink-3 hover:text-ink-2",
            )}
          >
            {t("todos.tab_new")}
          </button>
          <button
            type="button"
            onClick={() => setTab("existing")}
            className={cx(
              "flex-1 rounded-[6px] py-1 text-[13px] font-medium transition-colors pointer-coarse:min-h-11",
              tab === "existing" ? "bg-surface text-ink shadow-hairline" : "text-ink-3 hover:text-ink-2",
            )}
          >
            {t("todos.tab_existing")}
          </button>
        </div>

        {/* Tab 1: New Agent */}
        {tab === "new" && (
          <div className="flex flex-col gap-3">
            <div>
              <label className="mb-1 block text-[12px] font-medium text-ink-2">{t("todos.computer")}</label>
              <select
                value={mid}
                onChange={(e) => setMid(e.target.value)}
                className="w-full rounded-control border border-line bg-canvas px-2.5 py-1.5 text-[13px] text-ink outline-none"
              >
                {onlineMachines.map((m) => (
                  <option key={m.id} value={m.id}>
                    {m.name}
                  </option>
                ))}
              </select>
            </div>

            <div>
              <label className="mb-1 block text-[12px] font-medium text-ink-2">{t("todos.cwd_optional")}</label>
              <input
                type="text"
                placeholder={t("todos.cwd_placeholder")}
                value={cwd}
                onChange={(e) => setCwd(e.target.value)}
                className="w-full rounded-control border border-line bg-canvas px-2.5 py-1.5 text-[13px] text-ink outline-none focus:border-accent"
              />
            </div>

            {(launchers.length > 0 || hubDefault !== undefined) && (
              <div>
                <label className="mb-1 block text-[12px] font-medium text-ink-2">{t("todos.launcher")}</label>
                <select
                  data-testid="todo-handoff-launcher"
                  value={launcher}
                  onChange={(e) => setLauncher(e.target.value)}
                  className="w-full rounded-control border border-line bg-canvas px-2.5 py-1.5 text-[13px] text-ink outline-none"
                >
                  {hubDefault !== undefined && <option value="">{defaultChoice}</option>}
                  {usableFirst(launchers).map((l) => {
                    const block = launcherBlock(l);
                    // still a choice (a start that works clears it), with why, after the ones that can start (#1643)
                    return (
                      <option key={l.name} value={l.name}>
                        {block ? `${providerLabel(l)} · ${block.reason}` : providerLabel(l)}
                      </option>
                    );
                  })}
                </select>
                {pickedBlock && (
                  <p data-testid="todo-handoff-blocked" className="mt-1.5 flex min-w-0 items-start gap-1.5 text-[11.5px] leading-snug text-ink-3">
                    <Icon name="warning" size={12} className="mt-px shrink-0 text-orange" />
                    <span className="min-w-0">{pickedBlock.reason}</span>
                  </p>
                )}
                {/* add, hide or restore launchers (#4384): Settings › Model providers, as New Agent's entry */}
                <button
                  type="button"
                  data-testid="todo-handoff-manage-launchers"
                  onClick={() => {
                    onClose();
                    navigate(settingsHref("models", null, false, null, "providers"));
                  }}
                  className="mt-1.5 inline-flex items-center gap-1 text-[11.5px] font-medium whitespace-nowrap text-accent-ink hover:underline"
                >
                  <Icon name="gear" size={11} />
                  {t("newagent.manage_launchers")}
                </button>
              </div>
            )}
          </div>
        )}

        {/* Tab 2: Existing Agent */}
        {tab === "existing" && (
          <div>
            <label id={pickLabel} className="mb-1 block text-[12px] font-medium text-ink-2">{t("todos.pick_agent")}</label>
            {eligibleSessions.length === 0 ? (
              <div className="py-6 text-center text-[12.5px] text-ink-3">{t("todos.no_live_agents")}</div>
            ) : (
              // one radio group: Tab reaches the picked agent, the arrows move the pick
              <div role="radiogroup" aria-labelledby={pickLabel} onKeyDown={pickByArrow} className="max-h-44 overflow-y-auto rounded-control border border-line p-1">
                {eligibleSessions.map((s, i) => {
                  const key = `${s.machine_id}/${s.session_id}`;
                  const isSel = key === selectedKey;
                  const st = activityOf(s);
                  return (
                    <button
                      type="button"
                      role="radio"
                      aria-checked={isSel}
                      tabIndex={isSel || (!selectedKey && i === 0) ? 0 : -1}
                      data-choice={i}
                      key={key}
                      onClick={() => setSelectedKey(key)}
                      className={cx(
                        "flex w-full cursor-pointer items-center justify-between gap-2 rounded px-2.5 py-1.5 text-left text-[12.5px] transition-colors pointer-coarse:min-h-11",
                        isSel ? "bg-accent-ink text-surface" : "hover:bg-hover text-ink",
                      )}
                      // the page's text rendering, which a browser resets on a button: the rows look as they did as divs
                      // (inline, so the first screen's stylesheet gets no rule for one dialog)
                      style={{ textRendering: "inherit" }}
                    >
                      <span className="block min-w-0">
                        <span className="flex min-w-0 items-center gap-2">
                          <StatusMark state={st} size="sm" />
                          <span className="truncate font-medium">{s.title || s.cwd || t("todos.unnamed")}</span>
                          <span className={cx("text-[11px]", isSel ? "text-surface" : "text-ink-3")}>
                            {s.space_name || s.machine_id}
                          </span>
                        </span>
                        {st === "offline" && (
                          <span className={cx("block text-[11px]", isSel ? "text-surface" : "text-ink-3")}>
                            {t("todos.closed_resume")}
                          </span>
                        )}
                      </span>
                      {isSel && <Icon name="check" size={13} stroke={2.5} />}
                    </button>
                  );
                })}
              </div>
            )}
          </div>
        )}

        {/* Prompt Input */}
        <div>
          <label className="mb-1 block text-[12px] font-medium text-ink-2">{t("todos.prompt_label")}</label>
          <textarea
            rows={2}
            value={prompt}
            onChange={(e) => setPrompt(e.target.value)}
            // ⌘↩ / Ctrl+↩ hands it over, as the dialog's button (submitOnModEnter)
            onKeyDown={(e) => {
              if (e.key !== "Enter" || !(e.metaKey || e.ctrlKey) || composing(e.nativeEvent)) return;
              e.preventDefault();
              if (busy) return;
              if (tab === "new") void (machine && submitNew());
              else void submitExisting();
            }}
            placeholder={t("todos.prompt_placeholder")}
            className="w-full resize-none rounded-control border border-line bg-canvas px-3 py-1.5 text-[13px] text-ink outline-none focus:border-accent"
          />
        </div>

        {/* Context Preview Card */}
        <div>
          <label className="mb-1 block text-[11px] font-medium text-ink-3">{t("todos.preview")}</label>
          <div className="flex flex-col gap-1 rounded-control bg-field p-2.5 shadow-hairline">
            <div className="rounded border-l-2 border-accent bg-surface px-2.5 py-1.5 text-left shadow-hairline">
              <div className="text-[11.5px] font-medium text-ink-2">{t("todos.preview_todo", { title: todo.title })}</div>
              {todo.notes && <div className="mt-0.5 line-clamp-2 text-[12px] text-ink-3">{todo.notes}</div>}
            </div>
            {prompt.trim() && (
              <div className="mt-1 px-1 text-[13px] whitespace-pre-wrap text-ink">{prompt.trim()}</div>
            )}
          </div>
        </div>

        {!phone && <div className="mt-2 flex justify-end gap-2">{actions}</div>}
      </div>
    </Dialog>
  );
}
