// Settings › Models › Execution Pools (docs/assistant/execution-pools.md):
// Manages 3 default pool slots (chat, background, agent), cross-machine hybrid pools (mixing local CLI sign-ins and
// shared API gateways with optional late-bound runtime), undoable rollback history and a live routing test.
// Hides silently on older hubs (404).
import { useEffect, useMemo, useRef, useState } from "react";
import { t } from "../../i18n";
import { ApiError, errorText } from "../../lib/api";
import { isRevisionConflict, runtimeLabel, type ExecutionCatalog } from "../../lib/execution";
import {
  deleteExecutionPool,
  executionPools,
  resolveExecutionPool,
  rollbackExecutionPools,
  saveExecutionPool,
  saveExecutionPoolSlots,
  type ExecutionPoolCandidate,
  type ExecutionPoolCatalogView,
  type ExecutionPoolConfig,
  type ExecutionPoolDefaultSlots,
  type ExecutionPoolKind,
  type ExecutionPoolMemberMode,
  type ExecutionPoolResolveResult,
  type ExecutionPoolView,
} from "../../lib/execution-pools";
import { ago } from "../../lib/format";
import { useStore } from "../../lib/store";
import { Button, Loading, Pill, toast } from "../../ui/atoms";
import { useExecutionCatalog } from "../execution/hooks";
import { slugify, unusedId } from "./execution-pool-ids";
import { Group, Row, SettingsHint } from "./SettingsParts";

const POOL_ID_RE = /^[a-z0-9][a-z0-9_-]{0,31}$/;
const RESERVED_POOL_IDS = new Set(["slots", "rollback", "resolve"]);
const inputCls =
  "h-9 w-full rounded-control bg-field px-3 text-meta text-ink shadow-inset-field outline-none placeholder:text-ink-3 focus:shadow-[inset_0_0_0_1px_var(--accent)] disabled:opacity-60";

type AccessMode = "local" | "gateway" | "api";

interface RouteRow {
  original?: ExecutionPoolCandidate;
  mode: AccessMode;
  runtime: string;
  channel: string;
  model: string;
  effort: string;
  launcher: string;
  speed: string;
  permissionMode: string;
}

interface PoolDraft {
  id: string;
  isNew: boolean;
  name: string;
  description: string;
  kind: ExecutionPoolKind;
  memberMode: ExecutionPoolMemberMode;
  machines: string[];
  routes: RouteRow[];
  aliases: string;
  maxConcurrent: number;
  materialized: boolean;
  legacyRef: string;
}

function routeFromCandidate(c: ExecutionPoolCandidate, kind: ExecutionPoolKind): RouteRow {
  const ch = c.spec?.channel || "";
  const isNative = ch.startsWith("native:");
  const mode: AccessMode = kind === "api" ? "api" : isNative ? "local" : "gateway";
  const runtime = c.spec?.runtime || (isNative ? ch.slice("native:".length) : "");
  return {
    original: c,
    mode,
    runtime,
    channel: isNative ? ch : ch,
    model: c.spec?.model || "",
    effort: c.spec?.effort || "",
    launcher: c.launcher || "",
    speed: c.speed || "",
    permissionMode: c.permission_mode || "",
  };
}

function candidateFromRoute(r: RouteRow, kind: ExecutionPoolKind): ExecutionPoolCandidate {
  const original = r.original;
  const speed = r.speed.trim() || undefined;
  const permission_mode = r.permissionMode.trim() || undefined;
  const launcher = r.launcher.trim() || undefined;
  if (kind === "api" || r.mode === "api") {
    return {
      ...original,
      spec: {
        ...original?.spec,
        channel: r.channel.trim() || undefined,
        model: r.model.trim() || undefined,
        effort: r.effort.trim() || undefined,
      },
      launcher,
      speed,
      permission_mode,
    };
  }
  if (r.mode === "local") {
    const rt = r.runtime.trim() || "claude";
    return {
      ...original,
      spec: {
        ...original?.spec,
        runtime: rt,
        channel: `native:${rt}`,
        model: r.model.trim() || undefined,
        effort: r.effort.trim() || undefined,
      },
      launcher,
      speed,
      permission_mode,
    };
  }
  return {
    ...original,
    spec: {
      ...original?.spec,
      runtime: r.runtime.trim() || undefined,
      channel: r.channel.trim() || undefined,
      model: r.model.trim() || undefined,
      effort: r.effort.trim() || undefined,
    },
    launcher,
    speed,
    permission_mode,
  };
}

function draftFromPool(p: ExecutionPoolView): PoolDraft {
  const kind: ExecutionPoolKind = p.kind || "node";
  const rawCands: ExecutionPoolCandidate[] =
    p.candidates && p.candidates.length > 0
      ? p.candidates
      : [{ spec: p.spec, launcher: p.launcher, speed: p.speed, permission_mode: p.permission_mode }];
  return {
    id: p.id,
    isNew: false,
    name: p.name || p.id,
    description: p.description || "",
    kind,
    memberMode: p.member_mode || "auto_matching",
    machines: p.machines ?? [],
    routes: rawCands.map((c) => routeFromCandidate(c, kind)),
    aliases: (p.aliases ?? []).join(", "),
    maxConcurrent: p.max_concurrent_tasks ?? 0,
    materialized: p.materialized,
    legacyRef: p.legacy_ref || "",
  };
}

function emptyDraft(catalog: ExecutionCatalog | null): PoolDraft {
  const firstGateway = catalog?.channels.find((c) => c.kind === "managed")?.name || "";
  return {
    id: "",
    isNew: true,
    name: "",
    description: "",
    kind: "node",
    memberMode: "auto_matching",
    machines: [],
    routes: [
      {
        mode: firstGateway ? "gateway" : "local",
        runtime: firstGateway ? "" : "claude",
        channel: firstGateway || "native:claude",
        model: "",
        effort: "",
        launcher: "",
        speed: "",
        permissionMode: "",
      },
    ],
    aliases: "",
    maxConcurrent: 0,
    materialized: false,
    legacyRef: "",
  };
}

function poolSubtitle(p: ExecutionPoolView): string {
  const first = p.candidates?.[0]?.spec ?? p.spec;
  const model = first?.model || (first?.runtime ? runtimeLabel(first.runtime) : p.launcher || "-");
  if ((p.kind || "node") === "api") return `API · ${model}`;
  const count = p.ready_machines.length;
  const hostText =
    p.member_mode === "explicit"
      ? t("execution.pool_short_machines", { ready: count, total: p.machines?.length ?? 0 })
      : count > 0
        ? t("execution.pool_short_ready", { count })
        : t("execution.pool_short_auto");
  return `${model} · ${hostText}`;
}

export function ExecutionPoolsCard({ onMissing, onConnections }: { onMissing?: () => void; onConnections?: () => void } = {}) {
  const onMissingRef = useRef(onMissing);
  useEffect(() => {
    onMissingRef.current = onMissing;
  }, [onMissing]);
  const machines = useStore((s) => s.machines);
  const { catalog } = useExecutionCatalog(undefined, true);
  const [view, setView] = useState<ExecutionPoolCatalogView | null>(null);
  const [error, setError] = useState("");
  const [missing, setMissing] = useState(false);
  const [selectedID, setSelectedID] = useState<string | null>(null);
  const [draft, setDraft] = useState<PoolDraft | null>(null);
  const [dirty, setDirty] = useState(false);
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [resolveResult, setResolveResult] = useState<ExecutionPoolResolveResult | null>(null);
  const [resolving, setResolving] = useState(false);
  const [busy, setBusy] = useState(false);
  const [round, setRound] = useState(0);

  const reload = () => setRound((n) => n + 1);

  useEffect(() => {
    let live = true;
    executionPools()
      .then((v) => {
        if (!live) return;
        const normalized: ExecutionPoolCatalogView = {
          revision: v.revision ?? 0,
          pools: v.pools ?? [],
          default_slots: v.default_slots ?? {},
          rollbacks: v.rollbacks ?? [],
        };
        setView(normalized);
        setError("");
      })
      .catch((e) => {
        if (!live) return;
        if (e instanceof ApiError && e.status === 404) {
          setMissing(true);
          onMissingRef.current?.();
        } else {
          setError(errorText(e));
        }
      });
    return () => {
      live = false;
    };
  }, [round]);

  useEffect(() => {
    if (!view || dirty) return;
    if (selectedID && view.pools.some((p) => p.id === selectedID)) {
      const found = view.pools.find((p) => p.id === selectedID);
      if (found) setDraft(draftFromPool(found));
      return;
    }
    if (view.pools.length > 0) {
      setSelectedID(view.pools[0].id);
      setDraft(draftFromPool(view.pools[0]));
    } else if (!draft?.isNew) {
      setSelectedID(null);
      setDraft(null);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view]);

  const gatewayChannels = useMemo(
    () => (catalog?.channels ?? []).filter((c) => c.kind === "managed"),
    [catalog],
  );
  const runtimes = useMemo(
    () => (catalog?.runtimes?.length ? catalog.runtimes.map((r) => r.runtime) : ["claude", "codex", "agy"]),
    [catalog],
  );

  if (missing) return null;
  if (error) {
    return (
      <Group title={t("execution.pools_title")} footer={t("execution.pools_footer")} anchor="execution-pools">
        <SettingsHint>{error}</SettingsHint>
      </Group>
    );
  }
  if (!view) {
    return (
      <Group title={t("execution.pools_title")} footer={t("execution.pools_footer")} anchor="execution-pools">
        <div className="px-4 py-4">
          <Loading />
        </div>
      </Group>
    );
  }

  const nodePools = view.pools.filter((p) => (p.kind || "node") === "node");
  const allPools = view.pools;

  const updateSlot = async (key: keyof ExecutionPoolDefaultSlots, value: string) => {
    if (!view) return;
    const next: ExecutionPoolDefaultSlots = { [key]: value };
    setBusy(true);
    try {
      await saveExecutionPoolSlots(next);
      toast(t("execution.pool_slots_saved"));
      reload();
    } catch (e) {
      toast(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  const handleSave = async () => {
    if (!draft || !view) return;
    const id = (draft.isNew
      ? draft.id.trim() || unusedId(draft.name, "pool", new Set(view.pools.map((p) => p.id)), RESERVED_POOL_IDS)
      : draft.id).toLowerCase();
    if (!POOL_ID_RE.test(id) || (draft.isNew && RESERVED_POOL_IDS.has(id))) {
      toast(t("execution.err_name"));
      return;
    }
    if (draft.isNew && view.pools.some((p) => p.id === id)) {
      toast(t("execution.pool_id_taken", { id }));
      return;
    }
    const candidates = draft.routes.map((r) => candidateFromRoute(r, draft.kind));
    const aliases = draft.aliases
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
    const cfg: ExecutionPoolConfig = {
      id,
      name: draft.name.trim() || id,
      description: draft.description.trim() || undefined,
      kind: draft.kind,
      member_mode: draft.kind === "node" ? draft.memberMode : undefined,
      machines: draft.kind === "node" && draft.memberMode === "explicit" ? draft.machines : undefined,
      candidates,
      aliases: aliases.length ? aliases : undefined,
      max_concurrent_tasks: draft.maxConcurrent > 0 ? draft.maxConcurrent : undefined,
    };
    setBusy(true);
    try {
      await saveExecutionPool(cfg, view.revision);
      setDirty(false);
      setSelectedID(id);
      toast(t("execution.pool_saved", { pool: cfg.name || id }));
      reload();
    } catch (e) {
      if (isRevisionConflict(e)) {
        toast(t("execution.pool_conflict"));
        setDirty(false);
        reload();
      } else {
        toast(errorText(e));
      }
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    if (!draft || !view || draft.isNew) return;
    setBusy(true);
    try {
      await deleteExecutionPool(draft.id, view.revision);
      setDirty(false);
      toast(
        draft.legacyRef
          ? t("execution.pool_reverted", { pool: draft.name || draft.id })
          : t("execution.pool_deleted", { pool: draft.name || draft.id }),
      );
      if (!draft.legacyRef) setSelectedID(null);
      reload();
    } catch (e) {
      toast(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  const handleTestResolve = async () => {
    if (!draft || draft.isNew) return;
    setResolving(true);
    try {
      const res = await resolveExecutionPool({ pool: draft.id });
      setResolveResult(res);
    } catch (e) {
      toast(errorText(e));
    } finally {
      setResolving(false);
    }
  };

  const handleRollback = async (rev?: number) => {
    setBusy(true);
    try {
      await rollbackExecutionPools(rev);
      setDirty(false);
      toast(t("execution.pool_rolled_back"));
      reload();
    } catch (e) {
      toast(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <Group title={t("execution.pool_defaults_title")} footer={t("execution.pool_defaults_footer")} anchor="execution-pool-defaults">
        {(
          [
            { key: "chat", label: t("execution.pool_slot_chat"), hint: t("execution.pool_slot_chat_hint"), opts: nodePools },
            { key: "background", label: t("execution.pool_slot_background"), hint: t("execution.pool_slot_background_hint"), opts: allPools },
            { key: "agent", label: t("execution.pool_slot_agent"), hint: t("execution.pool_slot_agent_hint"), opts: nodePools },
          ] as const
        ).map((slot) => (
          <Row key={slot.key} label={slot.label} hint={slot.hint} wrapHint stackOnNarrow>
            <select
              aria-label={slot.label}
              className="w-full min-w-0 max-w-full rounded-control bg-field px-3 py-2 text-meta text-ink shadow-inset-field pointer-coarse:min-h-11 sm:w-auto"
              disabled={busy}
              value={view.default_slots?.[slot.key] ?? ""}
              onChange={(e) => void updateSlot(slot.key, e.target.value)}
            >
              <option value="">{t("execution.pool_slot_unset")}</option>
              {slot.opts.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name || p.id}
                </option>
              ))}
            </select>
          </Row>
        ))}
      </Group>

      <Group title={t("execution.pools_title")} footer={t("execution.pools_footer")} anchor="execution-pools">
        <div className="flex flex-col divide-y divide-line">
          {/* Two-Column Pool List & Inline Editor */}
          <div className="flex flex-col md:flex-row">
            <div className="flex flex-col border-b border-line md:shrink-0 md:border-r md:border-b-0" style={{ minWidth: 220 }}>
              <div className="flex items-center justify-between px-3 py-2.5">
                <span className="text-submeta font-medium text-ink-3">
                  {t("execution.pools_title")} ({allPools.length})
                </span>
                <Button
                  size="sm"
                  tone="quiet"
                  onClick={() => {
                    setSelectedID(null);
                    setDraft(emptyDraft(catalog));
                    setDirty(true);
                    setResolveResult(null);
                  }}
                >
                  + {t("execution.pool_add")}
                </Button>
              </div>
              <div className="flex flex-col gap-1 overflow-y-auto px-2 pb-2" style={{ maxHeight: 340 }}>
                {allPools.map((p) => (
                  <button
                    key={p.id}
                    type="button"
                    onClick={() => {
                      setSelectedID(p.id);
                      setDraft(draftFromPool(p));
                      setDirty(false);
                      setResolveResult(null);
                    }}
                    className={`flex flex-col rounded-control px-2.5 py-2 text-left transition-colors ${
                      selectedID === p.id && !draft?.isNew
                        ? "bg-surface shadow-hairline"
                        : "hover:bg-hover"
                    }`}
                  >
                    <div className="flex items-center justify-between gap-1.5">
                      <span className="truncate text-meta font-medium text-ink">{p.name || p.id}</span>
                      <Pill tone={p.materialized ? "accent" : undefined}>
                        {p.materialized ? t("execution.pool_source_explicit") : t("execution.pool_source_legacy")}
                      </Pill>
                    </div>
                    <span className="truncate text-submeta text-ink-3">{poolSubtitle(p)}</span>
                  </button>
                ))}
                {allPools.length === 0 && (
                  <div className="px-2 py-6 text-center text-submeta text-ink-3">{t("execution.pools_empty")}</div>
                )}
              </div>
            </div>

            <div className="flex min-w-0 flex-1 flex-col gap-3 p-4">
              {draft ? (
                <>
                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                    <label className="flex flex-col gap-1">
                      <span className="text-submeta text-ink-3">{t("execution.pool_name")}</span>
                      <input
                        className={inputCls}
                        value={draft.name}
                        onChange={(e) => {
                          setDraft({ ...draft, name: e.target.value });
                          setDirty(true);
                        }}
                        placeholder="Coding Pool"
                      />
                    </label>
                    <label className="flex flex-col gap-1">
                      <span className="text-submeta text-ink-3">{t("execution.pool_id")}</span>
                      <input
                        className={`${inputCls} font-mono`}
                        disabled={!draft.isNew}
                        value={draft.id}
                        onChange={(e) => {
                          setDraft({ ...draft, id: e.target.value });
                          setDirty(true);
                        }}
                        placeholder={slugify(draft.name, "pool")}
                      />
                    </label>
                  </div>

                  {/* Pool Kind */}
                  <div className="flex items-center gap-2">
                    {(["node", "api"] as const).map((k) => (
                      <Button
                        key={k}
                        size="sm"
                        tone={draft.kind === k ? "primary" : "quiet"}
                        onClick={() => {
                          setDraft({
                            ...draft,
                            kind: k,
                            routes: draft.routes.map((r) => ({
                              ...r,
                              mode: k === "api" ? "api" : r.mode === "api" ? "gateway" : r.mode,
                            })),
                          });
                          setDirty(true);
                        }}
                      >
                        {k === "node" ? t("execution.pool_kind_node") : t("execution.pool_kind_api")}
                      </Button>
                    ))}
                  </div>

                  {/* Ordered Candidates (supports hybrid local login + gateway + runtime-optional) */}
                  <div className="flex flex-col gap-2">
                    {draft.routes.map((row, idx) => (
                      <div key={idx} className="flex flex-col gap-2 rounded-control bg-inset p-2.5 shadow-hairline">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div className="flex items-center gap-1.5">
                            <span className="font-mono text-submeta text-ink-3">#{idx + 1}</span>
                            {draft.kind === "node" && (
                              <>
                                <Button
                                  size="sm"
                                  tone={row.mode === "local" ? "primary" : "quiet"}
                                  onClick={() => {
                                    if (row.mode === "local") return; // the mode it has: nothing of the route changes
                                    const next = [...draft.routes];
                                    const rt = row.runtime || "claude";
                                    next[idx] = { ...row, mode: "local", runtime: rt, channel: `native:${rt}`, launcher: "" };
                                    setDraft({ ...draft, routes: next });
                                    setDirty(true);
                                  }}
                                >
                                  {t("execution.pool_mode_local")}
                                </Button>
                                <Button
                                  size="sm"
                                  tone={row.mode === "gateway" ? "primary" : "quiet"}
                                  onClick={() => {
                                    if (row.mode === "gateway") return; // the mode it has: its channel and launcher stay
                                    const next = [...draft.routes];
                                    next[idx] = {
                                      ...row,
                                      mode: "gateway",
                                      channel: gatewayChannels[0]?.name || "",
                                      launcher: "",
                                    };
                                    setDraft({ ...draft, routes: next });
                                    setDirty(true);
                                  }}
                                >
                                  {t("execution.pool_mode_gateway")}
                                </Button>
                              </>
                            )}
                          </div>
                          {draft.routes.length > 1 && (
                            <Button
                              size="sm"
                              tone="quiet"
                              onClick={() => {
                                setDraft({ ...draft, routes: draft.routes.filter((_, i) => i !== idx) });
                                setDirty(true);
                              }}
                            >
                              {t("execution.pool_remove")}
                            </Button>
                          )}
                        </div>

                        <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
                          {draft.kind === "node" && (
                            <select
                              className={inputCls}
                              value={row.runtime}
                              onChange={(e) => {
                                const rt = e.target.value;
                                const next = [...draft.routes];
                                next[idx] = {
                                  ...row,
                                  runtime: rt,
                                  channel: row.mode === "local" ? `native:${rt || "claude"}` : row.channel,
                                  launcher: "", // the alias of the old runtime: the hub names the new pair's on save
                                };
                                setDraft({ ...draft, routes: next });
                                setDirty(true);
                              }}
                            >
                              {row.mode === "gateway" && (
                                <option value="">{t("execution.pool_runtime_auto")}</option>
                              )}
                              {runtimes.map((rt) => (
                                <option key={rt} value={rt}>
                                  {runtimeLabel(rt)}
                                </option>
                              ))}
                            </select>
                          )}
                          {(draft.kind === "api" || row.mode === "gateway") && (
                            <select
                              className={inputCls}
                              value={row.channel}
                              onChange={(e) => {
                                const next = [...draft.routes];
                                next[idx] = { ...row, channel: e.target.value, launcher: "" };
                                setDraft({ ...draft, routes: next });
                                setDirty(true);
                              }}
                            >
                              <option value="">{t("execution.automatic")}</option>
                              {gatewayChannels.map((ch) => (
                                <option key={ch.name} value={ch.name}>
                                  {ch.display_name || ch.name}
                                </option>
                              ))}
                            </select>
                          )}
                          <input
                            className={`${inputCls} font-mono`}
                            value={row.model}
                            onChange={(e) => {
                              const next = [...draft.routes];
                              next[idx] = { ...row, model: e.target.value };
                              setDraft({ ...draft, routes: next });
                              setDirty(true);
                            }}
                            placeholder={t("execution.model_default")}
                          />
                        </div>
                      </div>
                    ))}

                    {draft.kind === "node" && (
                      <div>
                        <Button
                          size="sm"
                          tone="quiet"
                          onClick={() => {
                            setDraft({
                              ...draft,
                              routes: [
                                ...draft.routes,
                                {
                                  mode: gatewayChannels.length ? "gateway" : "local",
                                  runtime: gatewayChannels.length ? "" : "codex",
                                  channel: gatewayChannels[0]?.name || "native:codex",
                                  model: "",
                                  effort: "",
                                  launcher: "",
                                  speed: "",
                                  permissionMode: "",
                                },
                              ],
                            });
                            setDirty(true);
                          }}
                        >
                          + {t("execution.pool_fallback_add")}
                        </Button>
                      </div>
                    )}
                  </div>

                  {/* Machine scope & concurrency */}
                  {draft.kind === "node" && (
                    <div className="flex flex-wrap items-center gap-3">
                      <select
                        className={`${inputCls} max-w-[220px]`}
                        value={draft.memberMode}
                        onChange={(e) => {
                          setDraft({ ...draft, memberMode: e.target.value as ExecutionPoolMemberMode });
                          setDirty(true);
                        }}
                      >
                        <option value="auto_matching">{t("execution.pool_machines_auto")}</option>
                        <option value="explicit">{t("execution.pool_machines_explicit")}</option>
                      </select>
                      <label className="flex items-center gap-2 text-submeta text-ink-3">
                        <span>{t("execution.pool_concurrency")}</span>
                        <input
                          type="number"
                          min={0}
                          max={64}
                          className={`${inputCls} w-20`}
                          value={draft.maxConcurrent}
                          onChange={(e) => {
                            setDraft({ ...draft, maxConcurrent: Math.max(0, Number(e.target.value) || 0) });
                            setDirty(true);
                          }}
                        />
                      </label>
                    </div>
                  )}

                  {draft.kind === "node" && draft.memberMode === "explicit" && machines.length > 0 && (
                    <div className="flex flex-wrap gap-2">
                      {machines.map((m) => {
                        const checked = draft.machines.includes(m.id);
                        return (
                          <label key={m.id} className="inline-flex cursor-pointer items-center gap-1.5 rounded-control bg-inset px-2.5 py-1 text-submeta">
                            <input
                              type="checkbox"
                              checked={checked}
                              onChange={(e) => {
                                const next = e.target.checked
                                  ? [...draft.machines, m.id]
                                  : draft.machines.filter((x) => x !== m.id);
                                setDraft({ ...draft, machines: next });
                                setDirty(true);
                              }}
                            />
                            <span>{m.name || m.id}</span>
                          </label>
                        );
                      })}
                    </div>
                  )}

                  {/* Actions & Live Routing Test */}
                  <div className="flex flex-wrap items-center gap-2 pt-1">
                    <Button tone="primary" size="sm" disabled={busy || (!dirty && !draft.isNew)} onClick={() => void handleSave()}>
                      {t("execution.pool_save")}
                    </Button>
                    {!draft.isNew && (
                      <Button size="sm" tone="quiet" disabled={resolving} onClick={() => void handleTestResolve()}>
                        {t("execution.pool_test_resolve")}
                      </Button>
                    )}
                    {!draft.isNew && draft.materialized && (
                      <Button size="sm" tone="quiet" disabled={busy} onClick={() => void handleDelete()}>
                        {draft.legacyRef ? t("execution.pool_revert") : t("execution.pool_delete")}
                      </Button>
                    )}
                    {view.rollbacks.length > 0 && (
                      <Button size="sm" tone="quiet" onClick={() => setShowAdvanced((v) => !v)}>
                        {t("execution.undo_last")} ({view.rollbacks.length})
                      </Button>
                    )}
                  </div>

                  {resolveResult && (
                    <div className="rounded-control bg-inset px-3 py-2 text-submeta text-ink-2">
                      {resolveResult.verdict.level === "blocked"
                        ? t("execution.pool_resolve_blocked", {
                            reason: resolveResult.verdict.reasons?.[0]?.text || resolveResult.reason,
                          })
                        : t("execution.pool_resolve_hit", {
                            machine: resolveResult.machine || "API",
                            model: resolveResult.spec?.model || resolveResult.launcher || "-",
                          })}
                    </div>
                  )}

                  {showAdvanced && view.rollbacks.length > 0 && (
                    <div className="flex flex-col gap-1.5 rounded-control bg-inset p-2.5">
                      {view.rollbacks.slice(0, 5).map((rb) => (
                        <div key={rb.revision} className="flex items-center justify-between gap-2 text-submeta">
                          <span className="text-ink-3">
                            {t("execution.point_meta", { revision: rb.revision, when: ago(rb.at) })} · {rb.action}
                          </span>
                          <Button size="sm" tone="quiet" disabled={busy} onClick={() => void handleRollback(rb.revision)}>
                            {t("execution.rollback")}
                          </Button>
                        </div>
                      ))}
                    </div>
                  )}
                </>
              ) : (
                <div className="flex flex-col items-center gap-3 py-6 text-center text-meta text-ink-3">
                  <span>{t("execution.pools_empty")}</span>
                  {allPools.length === 0 && onConnections && (
                    <Button size="sm" tone="quiet" onClick={onConnections}>
                      {t("execution.pool_empty_connections")}
                    </Button>
                  )}
                </div>
              )}
            </div>
          </div>
        </div>
      </Group>
    </>
  );
}
