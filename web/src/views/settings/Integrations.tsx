// Lazy-loaded unified Settings › Integrations & Extensions view (integrations_v2, #14874 / Refs #14802).
// Aggregates built-in services, channels, connectors, standalone push sources, and installed extensions
// into one deduplicated list with capability filter chips, subscription health alerts, Extension Market access,
// inline IntegrationDetail (#14868) mounting, and a lazy-loaded Data Flow view (#15423).
import { Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { hubServes, moduleFeature } from "../../core/module-host";
import { useMailboxEnabled } from "../../lib/mail";
import { t } from "../../i18n";
import type { MailAccount } from "../../lib/agent-settings";
import { credentialOwner, errorText, subscribeCredentialOwner } from "../../lib/api";
import { listChannels, type Channel } from "../../lib/channels";
import { connectorBrand, listConnectors, type HubConnector } from "../../lib/connectors";
import { scoped, useScope } from "../../lib/current-assistant";
import { hubHasExt } from "../../lib/extension-api";
import { onAuthChange, withAuth } from "../../lib/extension-auth";
import { watchOperations } from "../../lib/extension-operations";
import { EXTENSIONS_CHANGED } from "../../lib/extension-prompts";
import { extensionDetail, listExtensionsInfo, type HubExtension, type HubExtensionDetail, type JsonObject } from "../../lib/extensions";
import { ExtensionOwnerScope } from "../../lib/extension-owner";
import { botStatus, type FeishuBotStatus } from "../../lib/feishu-bot";
import { lazyPage } from "../../lib/lazy-page";
import { chooseManager, defaultManager, otherManager, sameManager, useShownManager } from "../../lib/manager-choice";
import { managerOf, useRoster } from "../../lib/managers";
import { isResumed } from "../../lib/reconnect";
import { onHubEvent, useLarkOn, useStore } from "../../lib/store";
import {
  listSubscriptions,
  useInboxSourcesShown,
  useSubscriptionsShown,
  type HubSubscription,
} from "../../lib/subscriptions";
import { Button, cx, IconButton, Loading } from "../../ui/atoms";
import { BrandMark } from "../../ui/BrandMark";
import { ChannelMark } from "../../ui/ChannelMark";
import { ExtensionLogo } from "../../ui/ExtensionLogo";
import { Icon } from "../../ui/icons";
import { Segmented } from "../assistant/parts";
import { OfflineState, useShownOffline } from "../ManagerParts";
import { SentSettings } from "./SentSettings";
import { Group, Row, SettingsHint } from "./SettingsParts";
import {
  integrationManager,
  integrationScope,
  isIntegrationDetailRoute,
  type DataFlowTab,
  type IntegrationFilter,
  type IntegrationsRoute,
  type IntegrationView,
} from "./integrations-route";
import {
  buildIntegrationCatalog,
  classifyIntegrationAttention,
  countIntegrationItems,
  effectiveAlertTone,
  filterIntegrationItems,
  groupIntegrationItemsByCapability,
  isIntegrationRowSelected,
  isIntegrationUnconfigured,
  orderFlatIntegrationItems,
  resolveIntegrationTarget,
  resolveSourceItem,
  type IntegrationCapability,
  type IntegrationItem,
  type IntegrationListFilter,
  type IntegrationListLayout,
  type IntegrationTone,
  type LarkGatewaySummary,
  type SubscriptionAlertSummary,
} from "./integrations/catalog";
import { ownedAssistant } from "../../lib/scoped-assistant-api";
import { useScopedAssistant } from "./integrations/useScopedAssistant";
import { useExtensionBinding } from "./integrations/extensionDrafts";
import { projectedCatalogItem, projectedResource, projectionSourceErrors } from "./integrations/projectedCatalog";
import { editableSection, IntegrationReadProblem, projectedIntegrationTarget, projectedSections, type ProjectedDetail } from "./integrations/projectedDetail";
import { IntegrationDetailCloseProvider, IntegrationDetailShell, originBadgeLabel } from "./integrations/DetailShell";
import { integrationResourceKey } from "./integrations/model";
import { useIntegrationCatalogProjection, useIntegrationDetailProjection, useIntegrationProjectionMode, useProjectedMarkets } from "./integrations/useIntegrationProjection";

const IntegrationDetail = lazyPage(() => import("./IntegrationDetail").then((m) => m.IntegrationDetail));
const MarketCatalog = lazyPage(() => import("./ExtensionMarket").then((m) => m.MarketCatalog));
const MarketItem = lazyPage(() => import("./ExtensionMarket").then((m) => m.MarketItem));
const Markets = lazyPage(() => import("./ExtensionMarket").then((m) => m.Markets));
const ExtensionUI = lazyPage(() => import("./ExtensionView").then((m) => m.ExtensionUI));

// Lazily load SourcesUI (for single push-source details) and IntegrationsFlow (dedicated v2 Data Flow view).
const LazySourcesUI = lazyPage(() => import("../subscriptions/SourcesUI").then((m) => m.SourcesUI));
const LazyIntegrationsFlow = lazyPage(() => import("./integrations/IntegrationsFlow").then((m) => m.IntegrationsFlow));

export interface IntegrationsProps {
  route: IntegrationsRoute;
  prefill?: JsonObject;
  onOpen: (route: IntegrationsRoute, action?: "push" | "replace" | "root") => void;
  onBack: () => void;
  /** Desktop split-pane layout (when the Settings host has room): list stays beside the open integration detail. */
  twoCol?: boolean;
  /** The page's top bar already provides Back (phone), so subviews omit their own Back button. */
  headerBack?: boolean;
  parentView?: IntegrationView;
  /** Navigate to a Settings URL linked from a channel override notice. */
  onSettings?: (url: string, manager?: string) => void;
  /** Report whether an open extension plugin_page needs the wide page container. */
  onPageWide?: (wide: boolean) => void;
}

const DOT_CLASS: Record<IntegrationTone, string> = {
  green: "bg-green",
  orange: "bg-orange",
  red: "bg-red",
  idle: "bg-line-strong",
};

const EXT_TILE: Record<IntegrationTone, string> = {
  red: "bg-red-tint text-red",
  orange: "bg-orange-tint text-orange",
  green: "bg-accent-tint text-accent-ink",
  idle: "bg-inset text-ink-3 shadow-hairline",
};

const HIDE_UNCONFIGURED_KEY = "persona.integrations.hideUnconfigured";
const LIST_LAYOUT_KEY = "persona.integrations.layout";

function readHideUnconfigured(): boolean {
  try {
    return typeof localStorage !== "undefined" && localStorage.getItem(HIDE_UNCONFIGURED_KEY) === "1";
  } catch {
    return false;
  }
}

function writeHideUnconfigured(hide: boolean) {
  try {
    if (typeof localStorage === "undefined") return;
    if (hide) localStorage.setItem(HIDE_UNCONFIGURED_KEY, "1");
    else localStorage.removeItem(HIDE_UNCONFIGURED_KEY);
  } catch {
    // Ignore storage errors (e.g. private browsing).
  }
}

function readListLayout(): IntegrationListLayout {
  try {
    return typeof localStorage !== "undefined" && localStorage.getItem(LIST_LAYOUT_KEY) === "grouped" ? "grouped" : "flat";
  } catch {
    return "flat";
  }
}

function writeListLayout(layout: IntegrationListLayout) {
  try {
    if (typeof localStorage === "undefined") return;
    if (layout === "grouped") localStorage.setItem(LIST_LAYOUT_KEY, "grouped");
    else localStorage.removeItem(LIST_LAYOUT_KEY);
  } catch {
    // Ignore storage errors (e.g. private browsing).
  }
}

const CAPABILITY_LABEL_KEY: Record<IntegrationCapability, string> = {
  channels: "settings-integrations.filter_channels",
  data: "settings-integrations.filter_data",
  tools: "settings-integrations.filter_tools",
};

const FILTER_CHIPS: readonly { id: IntegrationFilter; labelKey: string }[] = [
  { id: "all", labelKey: "settings-integrations.filter_all" },
  { id: "channels", labelKey: "settings-integrations.filter_channels" },
  { id: "data", labelKey: "settings-integrations.filter_data" },
  { id: "tools", labelKey: "settings-integrations.filter_tools" },
];

function ItemMark({ item }: { item: IntegrationItem }) {
  if (item.kind === "extension") {
    return (
      <ExtensionLogo
        url={item.extension?.icon_url}
        manager={item.extension?.manager ?? item.manager ?? ""}
        iconSize={15}
        className={cx("flex size-8 shrink-0 items-center justify-center rounded-control", EXT_TILE[item.tone])}
      />
    );
  }
  if (item.kind === "source") {
    const toneClass =
      item.alertTone === "red"
        ? "bg-red-tint text-red"
        : item.alertTone === "orange"
          ? "bg-orange-tint text-orange"
          : "bg-accent-tint text-accent-ink";
    return (
      <span className={cx("flex size-8 shrink-0 items-center justify-center rounded-control", toneClass)}>
        <Icon name="bell" size={15} />
      </span>
    );
  }
  if (item.channel) {
    return <ChannelMark c={item.channel} size={32} />;
  }
  const brand = connectorBrand(item.id === "feishu-bot" ? "lark" : item.id);
  if (brand) {
    return (
      <span className="flex size-8 shrink-0 items-center justify-center rounded-control bg-surface shadow-hairline">
        <BrandMark brand={brand} size={32} fit="tile" />
      </span>
    );
  }
  const icon = item.id === "mail" ? "mail" : item.id === "imessage" || item.id === "lark" ? "chat" : item.id === "feishu-bot" ? "send" : "link";
  return (
    <span className="flex size-8 shrink-0 items-center justify-center rounded-control bg-accent-tint text-accent-ink">
      <Icon name={icon} size={15} />
    </span>
  );
}

function SubscriptionAlertBadge({ alert, compact = false }: { alert: SubscriptionAlertSummary; compact?: boolean }) {
  return (
    <span
      data-subscription-alert-badge={alert.state}
      className={cx(
        "inline-flex max-w-full shrink-0 items-center gap-1 rounded-full py-0.5 text-submeta font-medium whitespace-nowrap",
        compact ? "px-1.5" : "px-2",
        alert.tone === "red" ? "bg-red-tint text-red" : "bg-orange-tint text-orange",
      )}
    >
      <span aria-hidden className={cx("size-1.5 shrink-0 rounded-full", DOT_CLASS[alert.tone])} />
      <span className="truncate">{alert.badgeText}</span>
    </span>
  );
}

/** Detail pane for a standalone push source (or single source deep link), composed through IntegrationDetailShell. */
function PushSourceDetailPane({
  state,
  item,
  manager,
  onBack,
  backLabel,
  onClose,
  onSwitchAssistant,
  onOpenDataFlow,
  reloadKey,
  onReload,
  projection,
  resourceId,
}: {
  state: string;
  item: IntegrationItem | null;
  manager: string;
  onBack?: () => void;
  backLabel?: string;
  onClose?: () => void;
  onSwitchAssistant?: () => void;
  onOpenDataFlow?: () => void;
  reloadKey: number;
  onReload: () => void;
  projection?: ProjectedDetail;
  resourceId?: string;
}) {
  const title = item?.name ?? t("subscriptions.title_sources");
  const source = projectedSections(projection, "inbox_and_sync").find(({ ref }) =>
    (ref.kind === "push_source" || ref.kind === "subscription") && ref.id === resourceId);
  const readOnly = source && !editableSection(source);
  const resourceKind = projection?.detail.item.ref.kind === "subscription" || item?.ref?.kind === "subscription"
    ? "subscription"
    : "push_source";
  const resolvedId = projection?.detail.item.ref.id ?? item?.id ?? resourceId ?? state;
  const resourceKey = integrationResourceKey(manager, resourceKind, resolvedId);

  const sourceContent = (
    <>
      {readOnly && <Group><SettingsHint>{t("settings-integrations.projection_read_only")}</SettingsHint></Group>}
      {(!projection || (source && editableSection(source))) && (
        <Suspense fallback={<Loading />}>
          <LazySourcesUI key={`${manager ?? ""}:${state}:${reloadKey}`} title={title} state={state} manager={manager} />
        </Suspense>
      )}
      {onOpenDataFlow && (
        <Group anchor="source-data-flow">
          <Row
            anchor="source-data-flow-entry"
            icon="loop"
            label={t("settings-integrations.view_sources")}
            hint={t("settings-integrations.source_data_flow_hint")}
            wrapHint
            onClick={onOpenDataFlow}
          />
        </Group>
      )}
    </>
  );

  return (
    <IntegrationDetailShell
      id={item?.id ?? "source"}
      kind="source"
      resourceKey={resourceKey}
      manager={manager}
      onBack={onBack}
      backLabel={backLabel}
      onClose={onClose}
      onSwitchAssistant={onSwitchAssistant}
      onRefresh={onReload}
      hideHeaderCard={!item}
      mark={item ? <ItemMark item={item} /> : undefined}
      title={item?.name}
      badge={item ? originBadgeLabel(item.origin, "source", { subscription: item.ref?.kind === "subscription" }) : undefined}
      status={item ? (
        <>
          <span aria-hidden className={cx("size-1.5 shrink-0 rounded-full", DOT_CLASS[item.tone])} />
          <span className="truncate">{item.statusText}</span>
        </>
      ) : undefined}
      headerBody={item?.description ? <p className="text-meta leading-relaxed text-ink-2">{item.description}</p> : undefined}
      projection={projection}
      slots={{ inbox: sourceContent }}
    />
  );
}

/** Full-width v2 Data Flow pane for the route's assistant. */
function SourcesFlowPane({
  onOpenSource,
  onOpenSent,
  manager,
  reloadKey,
  tab,
  onTabChange,
}: {
  manager: string;
  reloadKey: number;
  tab?: DataFlowTab;
  onTabChange?: (tab: DataFlowTab) => void;
  onOpenSource?: (page: string) => void;
  onOpenSent?: () => void;
}) {
  return (
    <Suspense fallback={<Loading />}>
      <LazyIntegrationsFlow
        key={manager ?? ""}
        manager={manager}
        reloadKey={reloadKey}
        tab={tab}
        onTabChange={onTabChange}
        onOpenSource={onOpenSource}
        onOpenSent={onOpenSent}
      />
    </Suspense>
  );
}

/** A declarative page contributed by an extension, rendered under Settings › Integrations. */
function IntegrationExtensionPage({
  id,
  ui,
  manager,
  onBack,
  onWide,
}: {
  id: string;
  ui: string;
  manager: string;
  onBack?: () => void;
  onWide?: (wide: boolean) => void;
}) {
  const { client } = useExtensionBinding(id, ownedAssistant(manager));
  const [detail, setDetail] = useState<HubExtensionDetail | null>(null);
  const [reloadCount, setReloadCount] = useState(0);
  useEffect(() => {
    extensionDetail(id, undefined, client).then(setDetail, () => {});
  }, [id, client]);
  useEffect(() => () => onWide?.(false), [onWide]);
  const title = detail?.ui?.find((u) => u.id === ui)?.title;
  return (
    <>
      <div className="mb-3 flex items-center gap-2">
        {onBack && (
          <Button tone="quiet" icon="chevronLeft" onClick={onBack} className="-ml-2">
            <span className="max-w-[240px] truncate">{detail?.name ?? id}</span>
          </Button>
        )}
        <span className="flex-1" />
        <IconButton icon="retry" label={t("settings-extensions.redraw")} onClick={() => setReloadCount((x) => x + 1)} />
      </div>
      <ExtensionOwnerScope owner={id}>
        <Suspense fallback={<Loading />}>
          <ExtensionUI key={reloadCount} extension={id} ui={ui} title={title} client={client} onWide={onWide} />
        </Suspense>
      </ExtensionOwnerScope>
    </>
  );
}

export function Integrations(props: IntegrationsProps) {
  const current = useShownManager();
  const owner = integrationManager(props.route.scope) ?? otherManager(current);
  const credential = useSyncExternalStore(subscribeCredentialOwner, credentialOwner, credentialOwner);
  return <IntegrationsForManager key={JSON.stringify([credential, owner ?? current])} {...props} owner={owner} current={current} />;
}

function IntegrationsForManager({
  current,
  owner,
  route,
  prefill,
  onOpen,
  onBack,
  twoCol = false,
  headerBack = false,
  parentView,
  onSettings,
  onPageWide,
}: IntegrationsProps & { owner?: string; current: string }) {
  const { view, filter } = route;
  const roster = useRoster();
  const scope = useScope();
  const shownOffline = useShownOffline();
  const offline = shownOffline?.manager.id === (owner ?? current) ? shownOffline : null;
  const resourceOwner = owner ?? (roster ? current : undefined);
  const go = (view: IntegrationView, manager = resourceOwner, action?: "push" | "replace" | "root") =>
    onOpen({ scope: integrationScope(manager), view, filter }, action);

  const hasExtensions = useStore((s) => hubHasExt(s.features, "manager"));
  const hasChannels = useStore((s) => s.features.includes("channels"));
  const hasConnectors = useStore((s) => s.features.includes("connectors"));
  const hasMail = useMailboxEnabled();
  const hasLark = useLarkOn();
  const larkModule = useStore((s) => hubServes(moduleFeature("lark"), s));
  const announcesLarkModule = useStore((s) => s.features.includes(moduleFeature("lark")));
  const hasSubscriptions = useSubscriptionsShown();
  const hasInboxSources = useInboxSourcesShown();
  const mode = useIntegrationProjectionMode(owner ?? current);
  const legacy = mode.mode === "legacy";
  const showDetail = isIntegrationDetailRoute(view);
  const projectCatalog = mode.mode === "projection" && (view.kind === "list" || showDetail);
  const managerId = owner ?? current;
  const { client } = useScopedAssistant(ownedAssistant(managerId), "integrations", "catalog");
  const catalog = useIntegrationCatalogProjection(managerId, projectCatalog);
  const { value: projectedMarkets, refresh: refreshMarkets } = useProjectedMarkets(managerId, projectCatalog && hasExtensions);
  const requested = projectedResource(view, catalog.value?.items);
  const detail = useIntegrationDetailProjection(managerId, projectCatalog && (view.kind !== "source" || catalog.value) ? requested : null);
  const refreshCatalog = catalog.refresh;
  const refreshDetail = detail.refresh;
  const reloadDetail = useCallback(() => {
    refreshDetail();
    refreshCatalog();
  }, [refreshDetail, refreshCatalog]);
  const projection = useMemo(() => detail.value && { detail: detail.value, refresh: reloadDetail, loading: detail.loading },
    [detail.value, reloadDetail, detail.loading]);

  const [attentionFilter, setAttentionFilter] = useState(false);
  const prevRouteFilter = useRef(filter);
  useEffect(() => {
    if (prevRouteFilter.current !== filter) {
      prevRouteFilter.current = filter;
      setAttentionFilter(false);
    }
  }, [filter]);
  const activeFilter: IntegrationListFilter = attentionFilter ? "attention" : filter;
  const setFilter = (next: IntegrationListFilter) => {
    if (next === "attention") {
      setAttentionFilter(true);
      return;
    }
    setAttentionFilter(false);
    onOpen({ ...route, filter: next }, "replace");
  };

  const [extensions, setExtensions] = useState<HubExtension[]>([]);
  const [legacyMarkets, setMarkets] = useState(false);
  const [channels, setChannels] = useState<Channel[]>([]);
  const [connectors, setConnectors] = useState<HubConnector[]>([]);
  const [subscriptions, setSubscriptions] = useState<HubSubscription[]>([]);
  const [mailAccounts, setMailAccounts] = useState<MailAccount[] | null>();
  const [larkStatus, setLarkStatus] = useState<LarkGatewaySummary | null>();
  const [feishuBotStatus, setFeishuBotStatus] = useState<FeishuBotStatus | null>(null);
  const [legacyLoaded, setLoaded] = useState(false);
  const [legacyLoading, setLoading] = useState(false);
  const [partialErrors, setPartialErrors] = useState<string[]>([]);
  const [subscriptionError, setSubscriptionError] = useState("");
  const [sourcesReload, setSourcesReload] = useState(0);

  const seq = useRef(0);
  const subscriptionSeq = useRef(0);
  const loadSubscriptionsOnly = useCallback(async () => {
    const mine = ++subscriptionSeq.current;
    if (!hasSubscriptions && !hasInboxSources) {
      setSubscriptions([]);
      setSubscriptionError("");
      return;
    }
    try {
      const list = await listSubscriptions(owner, client);
      if (mine !== subscriptionSeq.current) return;
      setSubscriptions(list);
      setSubscriptionError("");
    } catch (error) {
      if (mine === subscriptionSeq.current) setSubscriptionError(errorText(error));
    }
  }, [client, hasSubscriptions, hasInboxSources, owner]);

  const loadAll = useCallback(async () => {
    const mine = ++seq.current;
    setLoading(true);
    setPartialErrors([]);
    // Publish each result on arrival. Only the empty state and final counts need every answer.
    const publish = <T,>(apply: (result: T) => void) => (result: T) => {
      if (mine === seq.current) apply(result);
    };
    const report = publish((error: unknown) => setPartialErrors((errors) => [...errors, errorText(error)]));

    const applyExtensions = (extensions: HubExtension[], markets: boolean) => {
      setExtensions(extensions);
      setMarkets(markets);
    };
    await Promise.all([
      hasExtensions
        ? listExtensionsInfo().then(publish((result) => applyExtensions(result.extensions, result.markets)), report)
        : applyExtensions([], false),
      hasChannels ? listChannels(owner).then(publish(setChannels), report) : setChannels([]),
      hasConnectors ? listConnectors().then(publish(setConnectors), report) : setConnectors([]),
      hasMail ? client.request<{ accounts?: MailAccount[] }>("/mail/accounts").then(publish((result) => setMailAccounts(result.accounts ?? [])), (error) => {
        report(error);
        publish(setMailAccounts)(null);
      }) : setMailAccounts(undefined),
      hasLark ? client.request<LarkGatewaySummary>("/lark/status").then(publish(setLarkStatus), (error) => {
        report(error);
        publish(setLarkStatus)(null);
      }) : setLarkStatus(undefined),
      larkModule ? botStatus(client).then(publish(setFeishuBotStatus), report) : setFeishuBotStatus(null),
      loadSubscriptionsOnly(),
    ]);

    if (mine !== seq.current) return;
    setLoaded(true);
    setLoading(false);
  }, [client, hasExtensions, hasChannels, hasConnectors, hasMail, hasLark, larkModule, loadSubscriptionsOnly, owner]);

  useEffect(() => {
    if (!legacy) return;
    void loadAll();
    return () => {
      seq.current++;
      subscriptionSeq.current++;
    };
  }, [legacy, loadAll]);

  // Refresh subscriptions when a subscription state changes on the hub (at most once per second).
  useEffect(() => {
    if (!legacy && !projectCatalog) return;
    if (!hasSubscriptions && !hasInboxSources) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const off = onHubEvent("subscription", () => {
      clearTimeout(timer);
      timer = setTimeout(() => projectCatalog ? refreshCatalog() : void loadSubscriptionsOnly(), 1000);
    });
    return () => {
      clearTimeout(timer);
      off();
    };
  }, [hasSubscriptions, hasInboxSources, legacy, projectCatalog, loadSubscriptionsOnly, refreshCatalog]);

  const reloadList = useCallback(() => {
    if (legacy) void loadAll();
    if (projectCatalog) {
      refreshCatalog();
      refreshDetail();
      refreshMarkets();
    }
  }, [legacy, projectCatalog, loadAll, refreshCatalog, refreshDetail, refreshMarkets]);

  // Reload list when an extension is installed, upgraded, or uninstalled.
  useEffect(() => {
    let active = true;
    let queued = false;
    const again = () => {
      if (queued) return;
      queued = true;
      queueMicrotask(() => {
        queued = false;
        if (active) reloadList();
      });
    };
    window.addEventListener(EXTENSIONS_CHANGED, again);
    const stop = watchOperations(() => {});
    return () => {
      active = false;
      window.removeEventListener(EXTENSIONS_CHANGED, again);
      stop();
    };
  }, [reloadList]);

  // Keep extension auth updates reflected immediately on list rows.
  useEffect(() => onAuthChange((id, auth, from) => {
    if (legacy) setExtensions((cur) => cur.map((x) => ((x.manager || defaultManager()) === from ? withAuth(x, id, auth) : x)));
    if (projectCatalog && from === managerId) reloadDetail();
  }), [legacy, projectCatalog, managerId, reloadDetail]);

  useEffect(() => onHubEvent("hello", (m) => !isResumed(m) && reloadList()), [reloadList]);

  const named = integrationManager(route.scope);
  const assistantDefault = defaultManager();
  const ownExtensions = useMemo(() => named
    ? extensions.filter((item) => (item.manager || assistantDefault) === named)
    : scoped(extensions, scope), [extensions, scope, named, assistantDefault]);
  const ownConnectors = useMemo(() => named
    ? connectors.filter((item) => (item.manager || assistantDefault) === named)
    : scoped(connectors, scope), [connectors, scope, named, assistantDefault]);

  const items = useMemo(() => {
    if (!legacy) return catalog.value?.items.filter((item) => item.availability.state !== "module_off").map(projectedCatalogItem) ?? [];
    return (
      buildIntegrationCatalog({
        extensions: ownExtensions,
        channels: larkModule ? channels : channels.filter((c) => c.id !== "feishu"),
        connectors: larkModule ? ownConnectors : ownConnectors.filter((c) => c.id !== "larkcli"),
        subscriptions,
        hasMail: hasMail && mailAccounts !== undefined,
        hasLark: hasLark && larkStatus !== undefined,
        hasFeishuBot: larkModule && (announcesLarkModule || feishuBotStatus !== null),
        mailAccounts,
        larkStatus,
        feishuBotStatus,
        ownerManager: owner,
      })
    );
  }, [legacy, catalog.value, ownExtensions, channels, ownConnectors, subscriptions, hasMail, hasLark, larkModule, announcesLarkModule, mailAccounts, larkStatus, feishuBotStatus, owner]);

  const [hideUnconfigured, setHideUnconfiguredState] = useState<boolean>(readHideUnconfigured);
  const setHideUnconfigured = useCallback((next: boolean) => {
    setHideUnconfiguredState(next);
    writeHideUnconfigured(next);
  }, []);
  const [listLayout, setListLayoutState] = useState<IntegrationListLayout>(readListLayout);
  const setListLayout = useCallback((next: IntegrationListLayout) => {
    setListLayoutState(next);
    writeListLayout(next);
  }, []);

  const visibleItems = useMemo(
    () => (hideUnconfigured ? items.filter((it) => !isIntegrationUnconfigured(it)) : items),
    [items, hideUnconfigured],
  );
  const counts = useMemo(
    () => (!legacy && !hideUnconfigured && catalog.value?.counts ? catalog.value.counts : countIntegrationItems(visibleItems)),
    [legacy, hideUnconfigured, catalog.value, visibleItems],
  );
  const loaded = legacy ? legacyLoaded : !!catalog.value;
  const loading = legacy ? legacyLoading : catalog.loading || mode.mode === "pending";
  const markets = legacy ? legacyMarkets : projectedMarkets;

  const attentionItems = useMemo(() => visibleItems.filter((it) => effectiveAlertTone(it) !== undefined), [visibleItems]);
  const attentionCount = attentionItems.length;
  const hasRedAttention = useMemo(() => attentionItems.some((it) => effectiveAlertTone(it) === "red"), [attentionItems]);

  const filtered = useMemo(() => filterIntegrationItems(visibleItems, activeFilter), [visibleItems, activeFilter]);
  const unconfiguredHiddenCount = useMemo(
    () => (hideUnconfigured ? filterIntegrationItems(items, activeFilter).length - filtered.length : 0),
    [hideUnconfigured, items, activeFilter, filtered.length],
  );
  const flatOrdered = useMemo(() => orderFlatIntegrationItems(filtered), [filtered]);
  const capabilityGrouped = useMemo(
    () => groupIntegrationItemsByCapability(filtered, activeFilter),
    [filtered, activeFilter],
  );

  const isSourcesView = view.kind === "data-flow";
  const sourceDetailState = view.kind === "source" ? view.state : null;
  const compactList = showDetail && twoCol;
  const stackedRow = compactList || headerBack;
  const listScrollRef = useRef<HTMLDivElement>(null);
  const detailScrollRef = useRef<HTMLDivElement>(null);
  const viewKey = view.kind === "source" ? view.state : "id" in view ? `${view.kind}:${view.id}` : view.kind;

  const closeDetail = useCallback(() => {
    const nextScope = named && named !== current ? route.scope : integrationScope();
    onOpen({ scope: nextScope, view: { kind: "list" }, filter }, "replace");
  }, [named, current, route.scope, onOpen, filter]);

  useLayoutEffect(() => {
    if (compactList && detailScrollRef.current) {
      detailScrollRef.current.scrollTop = 0;
    }
  }, [compactList, view.kind, viewKey]);

  // Allow closing the desktop split-pane detail panel with Escape when no modal dialog or editable field owns focus.
  useEffect(() => {
    if (!compactList) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || event.defaultPrevented || event.isComposing) return;
      if (event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) return;
      if (document.querySelector('[role="dialog"], [role="alertdialog"], dialog[open]')) return;
      const active = document.activeElement;
      if (active instanceof HTMLElement) {
        const tag = active.tagName;
        if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || active.isContentEditable) return;
        if (active.closest('[role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"], [contenteditable="true"]')) return;
      }
      event.preventDefault();
      closeDetail();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [compactList, closeDetail]);

  // Full-width subviews (Market catalog, Market item, Manage markets, Extension UI page, Sent records).
  if (view.kind === "catalog") {
    return (
      <Suspense fallback={<Loading />}>
        <MarketCatalog
          manager={owner}
          backLabel={t("settings-integrations.back")}
          onBack={headerBack ? undefined : onBack}
          onOpen={(it) => go({ kind: "item", market: it.market, id: it.id })}
          onManageMarkets={() => go({ kind: "markets" })}
        />
      </Suspense>
    );
  }
  if (view.kind === "item") {
    return (
      <Suspense fallback={<Loading />}>
        <MarketItem
          key={`${view.market}/${view.id}`}
          market={view.market}
          id={view.id}
          manager={owner}
          onBack={headerBack ? undefined : onBack}
          onOpenSettings={(id) => {
            if (parentView?.kind === "extension" && parentView.id === id) onBack();
            else go({ kind: "extension", id }, resourceOwner);
          }}
          onInstalled={(id) => {
            if (parentView?.kind === "extension" && parentView.id === id) onBack();
            else go({ kind: "extension", id }, resourceOwner, "replace");
          }}
        />
      </Suspense>
    );
  }
  if (view.kind === "markets") {
    return (
      <Suspense fallback={<Loading />}>
        <Markets manager={owner} onBack={headerBack ? undefined : onBack} />
      </Suspense>
    );
  }
  if (view.kind === "page") {
    return (
      <IntegrationExtensionPage
        key={`${view.id}/${view.ui}`}
        id={view.id}
        ui={view.ui}
        manager={managerId}
        onBack={headerBack ? undefined : onBack}
        onWide={onPageWide}
      />
    );
  }
  if (view.kind === "sent") {
    const sentBackLabel = parentView?.kind === "data-flow"
      ? parentView.tab === "rules"
        ? t("subscriptions.flow_tab_rules")
        : t("settings-integrations.view_sources")
      : t("settings-integrations.back");
    return (
      <>
        {!headerBack && (
          <Button tone="quiet" icon="chevronLeft" onClick={onBack} className="-ml-2 mb-3">
            {sentBackLabel}
          </Button>
        )}
        <h2 className="mb-2 px-1 text-card-title font-semibold text-ink">{t("settings-sent.entry_label")}</h2>
        <SentSettings />
      </>
    );
  }

  const projectedTarget = projection ? projectedIntegrationTarget(projection) : null;
  const resolvedTarget = projectedTarget && view.kind === "channel" ? { ...projectedTarget, channelId: view.id }
    : projection ? projectedTarget
    : legacy && showDetail && !sourceDetailState ? resolveIntegrationTarget(route, items, current) : null;
  const projectedSource = sourceDetailState && projection && projection.detail.item.ref.id === requested?.id &&
    projection.detail.item.ref.kind === requested.kind ? projectedCatalogItem(projection.detail.item) : null;
  const resolvedSourceItem = legacy ? resolveSourceItem(route, items, current) : projectedSource;

  const renderRow = (item: IntegrationItem) => {
    const selected = item.ref && projection ? item.ref.manager === projection.detail.item.ref.manager &&
      item.ref.kind === projection.detail.item.ref.kind && item.ref.id === projection.detail.item.ref.id
      : item.ref && "id" in view ? view.kind === item.view.kind && view.id === item.id
      : isIntegrationRowSelected(route, item, current);
    const alertTone = effectiveAlertTone(item);
    const dotTone: IntegrationTone = alertTone === "red"
      ? "red"
      : item.tone === "red"
        ? "red"
        : alertTone === "orange" || item.tone === "orange"
          ? "orange"
          : item.tone;
    const rowSubtitle = item.subtitle || item.subscriptionAlert?.detailText;
    const attentionGroup = classifyIntegrationAttention(item);
    const status = (
      <span
        className={cx(
          "flex items-center gap-1.5 whitespace-nowrap",
          stackedRow ? "min-w-0 text-submeta" : "shrink-0 text-label",
          alertTone === "red" ? "text-red" : alertTone === "orange" ? "text-orange" : "text-ink-2",
        )}
      >
        <span aria-hidden className={cx("size-1.5 shrink-0 rounded-full", DOT_CLASS[dotTone])} />
        <span className={cx(stackedRow && "truncate")}>{item.statusText}</span>
      </span>
    );
    return (
      <button
        key={item.key}
        type="button"
        data-integration-row={item.key}
        data-integration-kind={item.kind}
        data-integration-source={item.origin ?? item.extension?.source}
        data-integration-id={item.id}
        data-integration-capabilities={item.capabilities.join(",")}
        data-integration-group-key={attentionGroup}
        data-integration-sub-alert={item.subscriptionAlert?.state}
        data-integration-stacked={stackedRow ? "" : undefined}
        aria-current={selected || undefined}
        onClick={() => go(item.view, item.manager ?? resourceOwner, compactList ? "replace" : "push")}
        className={cx(
          "relative flex w-full items-center gap-3 px-4 py-2.5 text-left transition-colors",
          selected ? "bg-hover ring-1 ring-inset ring-line-strong" : "hover:bg-hover",
        )}
      >
        {selected && (
          <span
            aria-hidden
            data-integration-selected-indicator
            className="absolute inset-y-0 left-0 w-[3px] rounded-r-full bg-accent"
          />
        )}
        <ItemMark item={item} />
        <div className="min-w-0 flex-1">
          <div className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1">
            <span className="max-w-full truncate text-meta font-medium text-ink">{item.name}</span>
            {!stackedRow && item.subscriptionAlert && item.kind !== "source" && (
              <SubscriptionAlertBadge alert={item.subscriptionAlert} />
            )}
          </div>
          {stackedRow && (
            <div data-integration-row-status className="mt-0.5 flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1">
              {status}
              {item.subscriptionAlert && item.kind !== "source" && (
                <SubscriptionAlertBadge alert={item.subscriptionAlert} compact />
              )}
            </div>
          )}
          {rowSubtitle && (!compactList || alertTone) && (
            <div
              className={cx(
                "mt-0.5 truncate text-submeta",
                alertTone === "red" ? "text-red" : alertTone === "orange" ? "text-orange" : "text-ink-3",
              )}
            >
              {rowSubtitle}
            </div>
          )}
        </div>
        {!stackedRow && status}
        <Icon name="chevronRight" size={12} stroke={2} className="shrink-0 text-ink-3" />
      </button>
    );
  };

  const crossAssistantSources = isSourcesView && named !== undefined && named !== current;
  const targetAssistantName = named ? managerOf(roster, named)?.name ?? named : "";

  const viewSwitch = hasInboxSources ? (
    <div className="shrink-0" data-integrations-view-switch>
      <Segmented
        label={t("settings-integrations.view_label")}
        value={isSourcesView ? "sources" : "list"}
        compact
        options={[
          { v: "list", label: t("settings-integrations.view_list") },
          { v: "sources", label: t("settings-integrations.view_sources") },
        ]}
        onChange={(v) => {
          if (v === "sources") go({ kind: "data-flow" });
          else if (parentView?.kind === "list") onBack();
          else go({ kind: "list" }, resourceOwner, "root");
        }}
      />
    </div>
  ) : null;

  const compactMarket = headerBack;
  const marketButton = markets ? (
    <Button
      tone="secondary"
      size={compactMarket ? "sm" : undefined}
      icon="search"
      title={compactMarket ? t("settings-integrations.browse_market_action") : undefined}
      testId="integrations-market-entry"
      onClick={() => go({ kind: "catalog" })}
      className={cx("shrink-0 whitespace-nowrap", compactMarket && "px-2")}
    >
      {t(compactMarket ? "settings-integrations.browse_market_compact" : "settings-integrations.browse_market_action")}
    </Button>
  ) : null;

  const showTopBarSwitch = Boolean(viewSwitch && (!isSourcesView || !crossAssistantSources));
  const topBar = (
    <div data-integrations-topbar className="mb-3 flex flex-wrap items-center gap-2">
      {!headerBack && (
        <h1 className="truncate text-card-title font-semibold text-ink">{t("settings-integrations.list_title")}</h1>
      )}
      {showTopBarSwitch && viewSwitch}
      <span className="flex-1" />
      {marketButton}
      <IconButton
        icon="retry"
        label={t("settings-integrations.refresh")}
        onClick={() => isSourcesView ? setSourcesReload((n) => n + 1) : mode.mode === "error" ? mode.retry() : reloadList()}
        disabled={!isSourcesView && loading}
      />
    </div>
  );

  // Full-width Data Flow view:
  // natural single-scroll container so SourcesGraph can use the full wide canvas, with the forwarding setting.
  if (isSourcesView) {
    return (
      <div data-integrations-sources-view>
        {topBar}
        {!headerBack && crossAssistantSources && (
          <div className="mb-3 flex flex-wrap items-center gap-2" data-integrations-cross-assistant-nav>
            <Button
              tone="quiet"
              icon="chevronLeft"
              testId="integrations-cross-assistant-back"
              onClick={onBack}
              className="-ml-2"
            >
              {t("settings-integrations.back")}
            </Button>
            {targetAssistantName && (
              <Button
                tone="secondary"
                size="sm"
                testId="integrations-switch-assistant"
                onClick={() => {
                  chooseManager(otherManager(named) ?? null);
                  onOpen({ scope: integrationScope(), view: { kind: "list" }, filter }, "root");
                }}
              >
                {t("settings-integrations.switch_assistant_integrations", { name: targetAssistantName })}
              </Button>
            )}
          </div>
        )}
        <SourcesFlowPane
          manager={managerId}
          reloadKey={sourcesReload}
          tab={view.tab}
          onTabChange={(tab) => go({ kind: "data-flow", tab }, resourceOwner, "replace")}
          onOpenSource={(state) => go({ kind: "source", state })}
          onOpenSent={() => go({ kind: "sent" })}
        />
      </div>
    );
  }

  const filterChips: { id: IntegrationListFilter; labelKey: string; count?: number; dot?: "red" | "orange" }[] = [
    { id: "all", labelKey: "settings-integrations.filter_all", count: counts?.all },
    ...(attentionCount > 0 || activeFilter === "attention"
      ? [{
          id: "attention" as const,
          labelKey: "settings-integrations.filter_attention",
          count: attentionCount,
          dot: (hasRedAttention ? "red" : "orange") as "red" | "orange",
        }]
      : []),
    ...FILTER_CHIPS.slice(1).map((chip) => ({
      id: chip.id,
      labelKey: chip.labelKey,
      count: counts?.[chip.id],
    })),
  ];

  const filterBar = (
    <div
      role="group"
      aria-label={t("settings-integrations.filter_label")}
      data-integrations-filters
      className="flex flex-wrap items-center gap-1.5"
    >
      {filterChips.map((chip) => {
        const active = activeFilter === chip.id;
        return (
          <button
            key={chip.id}
            type="button"
            data-integration-filter={chip.id}
            aria-pressed={active}
            onClick={() => setFilter(chip.id)}
            className={cx(
              "inline-flex h-7 shrink-0 items-center gap-1.5 rounded-full px-3 text-label whitespace-nowrap transition-colors",
              active
                ? "bg-ink font-medium text-surface"
                : "bg-surface text-ink-2 shadow-hairline hover:bg-hover hover:text-ink",
            )}
          >
            {chip.dot && (
              <span aria-hidden className={cx("size-1.5 shrink-0 rounded-full", DOT_CLASS[chip.dot])} />
            )}
            <span>{t(chip.labelKey)}</span>
            {loaded && chip.count !== undefined && <span className={cx("tabular-nums", active ? "opacity-80" : "text-ink-3")}>{chip.count}</span>}
          </button>
        );
      })}
    </div>
  );

  const controlsBar = (
    <div data-integrations-controls className="flex flex-wrap items-center justify-between gap-2">
      {filterBar}
      <div data-integrations-view-prefs className="flex flex-wrap items-center gap-2">
        <button
          type="button"
          role="switch"
          aria-checked={hideUnconfigured}
          data-integrations-hide-unconfigured
          onClick={() => setHideUnconfigured(!hideUnconfigured)}
          className={cx(
            "inline-flex h-7 shrink-0 items-center gap-1.5 rounded-full px-2.5 text-label whitespace-nowrap transition-colors",
            hideUnconfigured
              ? "bg-accent-tint font-medium text-accent-ink ring-1 ring-inset ring-accent/40"
              : "bg-surface text-ink-2 shadow-hairline hover:bg-hover hover:text-ink",
          )}
        >
          <Icon name={hideUnconfigured ? "eyeOff" : "eye"} size={13} className="shrink-0" />
          <span>{t("settings-integrations.hide_unconfigured")}</span>
        </button>
        <div
          role="radiogroup"
          aria-label={t("settings-integrations.layout_label")}
          data-integrations-layout-switch
          className="inline-flex h-7 shrink-0 items-center rounded-full bg-inset p-0.5 shadow-hairline"
        >
          {(
            [
              { id: "flat", icon: "list", labelKey: "settings-integrations.layout_flat" },
              { id: "grouped", icon: "layers", labelKey: "settings-integrations.layout_grouped" },
            ] as const
          ).map((option) => {
            const active = listLayout === option.id;
            return (
              <button
                key={option.id}
                type="button"
                role="radio"
                aria-checked={active}
                data-integration-layout={option.id}
                onClick={() => setListLayout(option.id)}
                className={cx(
                  "inline-flex h-6 shrink-0 items-center gap-1 rounded-full px-2.5 text-label whitespace-nowrap transition-colors",
                  active
                    ? "bg-surface font-medium text-ink shadow-hairline"
                    : "text-ink-3 hover:text-ink-2",
                )}
              >
                <Icon name={option.icon} size={12} className="shrink-0" />
                <span>{t(option.labelKey)}</span>
              </button>
            );
          })}
        </div>
      </div>
    </div>
  );

  const loadErrors = legacy ? (subscriptionError ? [...partialErrors, subscriptionError] : partialErrors)
    : projectionSourceErrors(catalog.value?.availability ?? []);
  const catalogError = mode.mode === "error" ? mode.error : catalog.error;
  const retryCatalog = mode.mode === "error" ? mode.retry : reloadList;
  const hiddenByToggle = hideUnconfigured && unconfiguredHiddenCount > 0;
  const attentionRows = listLayout === "grouped" ? capabilityGrouped.attention : flatOrdered.attention;
  const flatOtherLabelKey =
    activeFilter === "channels" || activeFilter === "data" || activeFilter === "tools"
      ? CAPABILITY_LABEL_KEY[activeFilter]
      : "settings-integrations.group_other";

  const listBody = (
    <>
      {catalogError && (
        <IntegrationReadProblem text={t("settings-integrations.projection_load_error", { error: catalogError })} retry={retryCatalog} />
      )}
      {loadErrors.length > 0 && (
        <div className="mb-4">
          {legacy ? <Group><SettingsHint alert>{t("settings-integrations.list_partial_error", { error: loadErrors.join(" · ") })}</SettingsHint></Group>
            : <IntegrationReadProblem text={t("settings-integrations.list_partial_error", { error: loadErrors.join(" · ") })} retry={retryCatalog} busy={catalog.loading} />}
        </div>
      )}

      {!loaded && !catalogError && filtered.length === 0 && (
        <Group anchor="integrations">
          <div className="px-4 py-3">
            <Loading />
          </div>
        </Group>
      )}

      {loaded && filtered.length === 0 && !catalogError && (legacy || loadErrors.length === 0) && (
        <Group anchor="integrations">
          {offline && items.length === 0 ? (
            <OfflineState offline={offline} ring="ring-surface" className="py-8" />
          ) : (
            <div className="flex flex-col items-center gap-2 px-6 py-8 text-center" data-integrations-empty>
              <span className="flex size-10 items-center justify-center rounded-card bg-inset text-ink-3 shadow-hairline">
                <Icon name={hiddenByToggle ? "eyeOff" : "plug"} size={18} />
              </span>
              <p className="text-meta font-medium text-ink">
                {t(
                  hiddenByToggle
                    ? "settings-integrations.empty_hidden_title"
                    : activeFilter === "all"
                      ? "settings-integrations.empty_all_title"
                      : "settings-integrations.empty_filtered_title",
                )}
              </p>
              <p className="max-w-[420px] text-label leading-relaxed text-ink-3">
                {t(
                  hiddenByToggle
                    ? "settings-integrations.empty_hidden_detail"
                    : activeFilter === "all"
                      ? "settings-integrations.empty_all_detail"
                      : "settings-integrations.empty_filtered_detail",
                )}
              </p>
              <div className="mt-1 flex flex-wrap items-center justify-center gap-2">
                {hiddenByToggle && (
                  <Button tone="secondary" onClick={() => setHideUnconfigured(false)}>
                    {t("settings-integrations.show_unconfigured")}
                  </Button>
                )}
                {activeFilter !== "all" && (
                  <Button tone={hiddenByToggle ? "quiet" : "secondary"} onClick={() => setFilter("all")}>
                    {t("settings-integrations.show_all")}
                  </Button>
                )}
                {!hiddenByToggle && markets && (
                  <Button tone="accent" icon="search" onClick={() => go({ kind: "catalog" })}>
                    {t("settings-integrations.browse_market_action")}
                  </Button>
                )}
              </div>
            </div>
          )}
        </Group>
      )}

      {attentionRows.length > 0 && (
        <div data-integration-group="attention">
          <Group
            anchor="integrations"
            title={
              <span className="flex items-center gap-1.5">
                <span
                  aria-hidden
                  className={cx(
                    "size-1.5 shrink-0 rounded-full",
                    attentionRows.some((it) => effectiveAlertTone(it) === "red") ? "bg-red" : "bg-orange",
                  )}
                />
                <span
                  className={cx(
                    "font-semibold",
                    attentionRows.some((it) => effectiveAlertTone(it) === "red") ? "text-red" : "text-orange",
                  )}
                >
                  {t("settings-integrations.group_attention")}
                </span>
                <span className="font-normal text-ink-3">{t("settings-integrations.count", { count: attentionRows.length })}</span>
              </span>
            }
          >
            {attentionRows.map((item) => renderRow(item))}
          </Group>
        </div>
      )}

      {listLayout === "flat" && flatOrdered.items.length > 0 && (
        <div data-integration-group="flat">
          <Group
            anchor={attentionRows.length === 0 ? "integrations" : "flat-items"}
            title={
              attentionRows.length > 0 ? (
                <span className="flex items-center gap-2">
                  {t(flatOtherLabelKey)}
                  <span className="font-normal">{t("settings-integrations.count", { count: flatOrdered.items.length })}</span>
                </span>
              ) : undefined
            }
          >
            {flatOrdered.items.map((item) => renderRow(item))}
          </Group>
        </div>
      )}

      {listLayout === "grouped" && capabilityGrouped.groups.map((section, idx) => (
        <div key={section.capability} data-integration-group={section.capability}>
          <Group
            anchor={attentionRows.length === 0 && idx === 0 ? "integrations" : section.capability}
            title={
              <span className="flex items-center gap-2">
                {t(CAPABILITY_LABEL_KEY[section.capability])}
                <span className="font-normal">{t("settings-integrations.count", { count: section.items.length })}</span>
              </span>
            }
          >
            {section.items.map((item) => renderRow(item))}
          </Group>
        </div>
      ))}

      {!hasInboxSources && (
        <Group anchor="sent">
          <Row icon="send" label={t("settings-sent.entry_label")} hint={t("settings-sent.hint")} onClick={() => go({ kind: "sent" })} />
        </Group>
      )}
    </>
  );

  const detailBack = !headerBack && (!twoCol || parentView?.kind !== "list") ? onBack : undefined;
  const pushSourceBackLabel = parentView?.kind === "data-flow" ? t("subscriptions.view_graph")
    : parentView && parentView.kind !== "list" ? t("settings-extensionview.back")
    : t("settings-integrations.back");

  const detailError = mode.mode === "error" ? mode.error : detail.error ?? (sourceDetailState && !catalog.value ? catalog.error : undefined);
  const detailRetry = mode.mode === "error" ? mode.retry : reloadDetail;
  const detailProblem = detailError && (
    <IntegrationReadProblem text={t("settings-integrations.projection_detail_error", { error: detailError })} retry={detailRetry} />
  );
  const waitForProjection = showDetail && !legacy && !projection && (mode.mode !== "projection" || !!requested);
  const pendingBack = detailBack ?? (detailError && !headerBack ? onBack : undefined);

  const detailOwner = managerId;
  const switchDetailAssistant = detailOwner && detailOwner !== current
    ? () => {
        chooseManager(otherManager(detailOwner) ?? null);
        onOpen({ scope: integrationScope(), view: { kind: "list" }, filter }, "root");
      }
    : undefined;

  const openSourceDataFlow = !compactList && hasInboxSources && parentView?.kind !== "data-flow"
    ? () => go({ kind: "data-flow" }, detailOwner ?? resourceOwner)
    : undefined;
  const detailClose = compactList ? closeDetail : undefined;

  const detailPane = waitForProjection ? (
    <>
      {(pendingBack || detailClose) && (
        <div data-integration-detail-bar className="mb-3 flex flex-wrap items-center gap-2">
          {pendingBack && (
            <Button tone="quiet" icon="chevronLeft" onClick={pendingBack} className="touch-hit -ml-2">
              {t("settings-integrations.back")}
            </Button>
          )}
          <span className="flex-1" />
          {detailClose && (
            <span data-integration-detail-close className="inline-flex">
              <IconButton icon="x" label={t("settings-integrations.close_detail")} onClick={detailClose} />
            </span>
          )}
        </div>
      )}
      {detailProblem || <Loading />}
    </>
  ) : sourceDetailState ? (
    <>
      {detailProblem}
      <PushSourceDetailPane
        state={sourceDetailState}
        item={resolvedSourceItem}
        manager={detailOwner}
        onBack={detailBack}
        backLabel={pushSourceBackLabel}
        onClose={detailClose}
        onSwitchAssistant={switchDetailAssistant}
        onOpenDataFlow={openSourceDataFlow}
        reloadKey={sourcesReload}
        onReload={() => {
          if (projection) reloadDetail();
          setSourcesReload((n) => n + 1);
        }}
        projection={projection}
        resourceId={requested?.id}
      />
    </>
  ) : showDetail && resolvedTarget ? (
    <Suspense fallback={<Loading />}>
      {detailProblem}
      <IntegrationDetail
        target={{ ...resolvedTarget, manager: detailOwner }}
        projection={projection}
        prefill={prefill}
        integrationsV2={true}
        onBack={detailBack}
        onClose={detailClose}
        onUnavailableBack={headerBack ? undefined : onBack}
        onSwitchAssistant={switchDetailAssistant}
        onUninstalled={onBack}
        onPage={(id, ui) => go({ kind: "page", id, ui }, detailOwner)}
        onUpgrade={(market, id) => go({ kind: "item", market, id }, detailOwner)}
        onSettings={onSettings && ((url) => onSettings(url, detailOwner))}
        onOpenConnector={(id) => go({ kind: "connector", id }, detailOwner)}
        onOpenBuiltin={(id) => go({ kind: "builtin", id }, detailOwner)}
        hasFeishuBot={
          loaded
            ? items.some((it) => it.kind === "builtin" && it.id === "feishu-bot" && sameManager(it.manager, detailOwner))
            : undefined
        }
        onOpenChannel={(id) => go({ kind: "channel", id }, detailOwner)}
        onOpenSources={(state) => go(state ? { kind: "source", state } : { kind: "data-flow" }, detailOwner)}
      />
    </Suspense>
  ) : null;

  if (detailPane) {
    return (
      <div
        className={compactList ? "flex h-full min-h-0 min-w-0 flex-1 flex-col overflow-hidden" : undefined}
        data-integrations-split={compactList ? "" : undefined}
      >
        {compactList && (
          <div
            data-integrations-toolbar
            className="shrink-0 border-b border-line px-5 pt-4 pb-3 sm:px-6"
          >
            {topBar}
            {controlsBar}
          </div>
        )}
        <div className={compactList ? "flex min-h-0 min-w-0 flex-1 overflow-hidden" : undefined}>
          {compactList && (
            <div
              data-integrations-list
              className="flex h-full min-h-0 w-[300px] shrink-0 flex-col border-r border-line"
            >
              <div
                ref={listScrollRef}
                data-integrations-list-scroll
                className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-3 pt-3 pb-8"
              >
                {listBody}
              </div>
            </div>
          )}
          <div
            ref={detailScrollRef}
            data-integrations-detail-scroll={compactList ? "" : undefined}
            className={compactList ? "min-h-0 min-w-0 flex-1 overflow-y-auto overscroll-contain" : undefined}
          >
            <div className={compactList ? "mx-auto max-w-[820px] px-6 pt-4 pb-12 sm:px-8" : undefined}>
              <IntegrationDetailCloseProvider onClose={detailClose}>
                {detailPane}
              </IntegrationDetailCloseProvider>
            </div>
          </div>
        </div>
      </div>
    );
  }

  return (
    <div data-integrations-list>
      <div data-integrations-toolbar className="mb-4">
        {topBar}
        {controlsBar}
      </div>
      {listBody}
    </div>
  );
}

export default Integrations;
