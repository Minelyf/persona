// Lazy-loaded unified Integration Detail view (integrations_v2, #14847 / #17762 / Refs #14802).
// Composes built-in services, standalone channels/connectors, and extensions through the shared
// capability-section IntegrationDetailShell, mounted stably by canonical resource identity
// `(manager, kind, id)` so crossing the 740px split breakpoint preserves configuration state.
import { useMailboxEnabled } from "../../lib/mail";
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { hubServes, moduleFeature } from "../../core/module-host";
import { formatList, t } from "../../i18n";
import { ConnectedWorkGroup, useExternalBindingSummary } from "../../features/external-sources/ConnectedWorkGroup";
import { externalProviderForConnector } from "../../features/external-sources/ExternalSourceSettingsEntry";
import { PolicySummaryGroup } from "../../features/external-sources/PolicySummaryRow";
import { providerLabel } from "../../features/external-sources/ReferenceFields";
import { isExternalSourcesUnsupported } from "../../features/external-sources/api";
import { errorText, isAbort } from "../../lib/api";
import { canBind, isBound, type ChannelDetail } from "../../lib/channels";
import {
  connectorLogout, connectorState, connectorTone, deleteConnectorArchive, deleteConnectorData, deletedLine, imessageAIFooter,
  isEnabled, isSignedIn, logoutMessage, signsInHere, storesData, undescribed, type ConnectorTone, type HubConnector,
} from "../../lib/connectors";
import { authLogout, authStateText, canSignOut, needsSignIn, shownPages, signInAsked, signInLabel, takeSignIn } from "../../lib/extension-auth";
import { marketOf } from "../../lib/extension-market";
import { dependencyText, dependentError, type Contribution, type Dependent } from "../../lib/extension-model";
import {
  channelOf, extensionTone, fieldLabel, permissionDetail, permissionTitle, pointText, runNote, sandboxState,
  saveFooter, secretState, setContribution, setExtensionAutoUpgrade, setExtensionEnabled, setupSecret, stateLine,
  type ExtensionField, type ExtensionSecret, type ExtensionUpgrade, type JsonObject,
} from "../../lib/extensions";
import { ago } from "../../lib/format";
import { useChosenManager } from "../../lib/manager-choice";
import { useRoster } from "../../lib/managers";
import { ownedAssistant } from "../../lib/scoped-assistant-api";
import { useStore } from "../../lib/store";
import { Button, cx, Dialog, Loading, Pill, toast } from "../../ui/atoms";
import { ExtensionLogo } from "../../ui/ExtensionLogo";
import { Icon } from "../../ui/icons";
import { countsOf, useSubscriptionSummary } from "../../lib/subscriptions";
import { Feishu, Mail, MailInboxSwitch } from "./Connectors";
import { ChannelLink } from "./Channels";
import { AuthGroup, SignInDialog } from "./ExtensionAuth";
import { ExtensionInfoAccess } from "./ExtensionInfoAccess";
import { useIMessageSettings } from "./HubConnector";
import { PackMemberRow, UninstallDialog, useInstalledNames } from "./ExtensionMarket";
import {
  FieldRow, hasLauncherField, SandboxGroup, SecretDialog, SecretProviderGroups,
  useFormLaunchers, type FieldProps,
} from "./Extensions";
import {
  enableFooter, Information as ExtensionInformationGroup, lifecycleReason,
  Updates as ExtensionUpdatesGroup,
} from "./ExtensionSettingsPage";
import { ExtensionSetupGuideDialog, hasSetupGuideSteps, SetupGuideButton } from "./ExtensionSetupGuideDialog";
import { Group, Row, SettingsHint, Switch } from "./SettingsParts";
import { useExtensionBinding, useExtensionConfiguration, type ExtensionBinding } from "./integrations/extensionDrafts";
import { useDetailConnectors } from "./integrations/useDetailConnectors";
import { useScopedAssistant } from "./integrations/useScopedAssistant";
import {
  GitHubBuiltinDetail, IMessageBuiltinDetail, IMessageDangerZone, IMessageSettingsRow, LarkCLIIntegratedBanner, LarkGatewayDetail,
  MailBuiltinDetail, PersonaAppDetail,
} from "./integrations/BuiltinDetails";
import {
  canTestChannel, ChannelActivityDisclosure, ChannelBindingBlock, ChannelDeliveryBlock,
  ChannelStateInline, useChannelController,
} from "./integrations/ChannelSection";
import { ConnectorConnectionBlock, connectorHasInbox, ConnectorInboxBlock, hasConnectorEnableSwitch, showHubSideNote } from "./integrations/ConnectorSection";
import {
  BuiltinMark, ConnectorReadError, IntegrationDetailCloseProvider, IntegrationDetailShell, IntegrationSubscriptions,
  isGitHubIntegration, KnowledgeScopeShortcut, LastChannelEvent, originBadgeLabel,
  ProjectedStatus, SavedRepositoriesShortcut, type IntegrationDetailSlots, type IntegrationOrderedSlot,
} from "./integrations/DetailShell";
import { FeishuBotDetail } from "./integrations/FeishuBotSection";
import {
  fieldsHaveError, integrationResourceKey, isIntegrationsV2Active, partitionExtensionFields,
  partitionExtensionSecrets, resolveBuiltinChannelId, resolveBuiltinConnectorId, resolveIntegrationResource,
  type BuiltinIntegrationId, type IntegrationSectionId, type IntegrationTarget,
} from "./integrations/model";
import { DangerZone, DisclosureRow } from "./integrations/primitives";
import { editableSection, projectedSections, type ProjectedDetail } from "./integrations/projectedDetail";

export type { BuiltinIntegrationId, IntegrationSectionId, IntegrationTarget };
export { isIntegrationsV2Active, partitionExtensionFields, partitionExtensionSecrets };

export interface IntegrationDetailProps {
  target: IntegrationTarget & { manager: string };
  /** Read-only metadata for this exact resource when the owning assistant supports projection. */
  projection?: ProjectedDetail;
  /** Proposed configuration from a settings link, kept as an unsaved draft. */
  prefill?: JsonObject;
  /** Back action; omit when the top bar (phone) or desktop split-pane list already provides navigation. */
  onBack?: () => void;
  /** Desktop split-pane close action; renders an explicit close button in the detail bar. */
  onClose?: () => void;
  /** Way back from a disabled integration that has no row in the split-pane catalog. */
  onUnavailableBack?: () => void;
  /** Explicit user-initiated switch to this integration's owning assistant (cross-assistant deep links). */
  onSwitchAssistant?: () => void;
  /** Called after an extension is uninstalled so callers can close the detail pane even when `onBack` is omitted. */
  onUninstalled?: () => void;
  /** Open a declarative UI page contributed by an extension. */
  onPage?: (extensionId: string, uiId: string, manager?: string) => void;
  /** Open the marketplace upgrade confirmation flow for an extension. */
  onUpgrade?: (market: string, id: string, manager?: string) => void;
  /** Navigate to a legacy settings URL when linked by a channel override hint. */
  onSettings?: (url: string, manager?: string) => void;
  /** Open a related connector integration (for example larkcli from Feishu Bot). */
  onOpenConnector?: (id: string, manager?: string) => void;
  /** Open a related built-in service (for example feishu-bot from standalone larkcli). */
  onOpenBuiltin?: (id: string, manager?: string) => void;
  /** Whether the target assistant has `feishu-bot` available (controls the gentle hint on standalone `connector:larkcli`). */
  hasFeishuBot?: boolean;
  onOpenChannel?: (id: string, manager: string) => void;
  /** Open scoped source subscriptions inside unified Integrations instead of leaving Settings. */
  onOpenSources?: (state?: string, manager?: string) => void;
  /**
   * Optional gate override; when omitted, follows the active assistant's `integrations_v2` flag.
   * Always fails closed when `integrations_v2` is false or absent.
   */
  integrationsV2?: boolean;
  /** Rendered when `integrations_v2` is false (defaults to null so legacy pages stay unchanged). */
  fallback?: ReactNode;
}

const NARROW_LIST: Intl.ListFormatOptions = { type: "conjunction", style: "narrow" };
const EXT_DOT: Record<ReturnType<typeof extensionTone>, string> = {
  red: "bg-red",
  orange: "bg-orange",
  green: "bg-green",
  idle: "bg-line-strong",
};
const EXT_TILE: Record<ReturnType<typeof extensionTone>, string> = {
  red: "bg-red-tint text-red",
  orange: "bg-orange-tint text-orange",
  green: "bg-accent-tint text-accent-ink",
  idle: "bg-inset text-ink-3 shadow-hairline",
};
const CONN_DOT: Record<ConnectorTone, string> = {
  green: "bg-green",
  orange: "bg-orange",
  red: "bg-red",
  idle: "bg-line-strong",
};

function hasBinding(d: ChannelDetail | null) {
  return !!d && !d.read_only && d.source !== "market" && (canBind(d) || isBound(d));
}

function projectedChannelController(ctl: ReturnType<typeof useChannelController>, projection?: ProjectedDetail) {
  if (!projection || !ctl.detail) return ctl;
  const section = projectedSections(projection, "conversation_and_push", "channel").find(({ ref }) => ref.id === ctl.detail?.id);
  return section && editableSection(section) ? ctl : { ...ctl, detail: { ...ctl.detail, read_only: true } };
}

/** Renders a slice of extension config fields (flat fields + object groups) in manifest order sharing the unified draft. */
function SectionFieldGroups({
  fields,
  title,
  footer,
  embedded = false,
  fieldProps,
}: {
  fields: ExtensionField[];
  title?: string;
  footer?: string;
  embedded?: boolean;
  fieldProps: Omit<FieldProps, "field" | "path">;
}) {
  if (!fields.length) return null;
  if (embedded) {
    return (
      <div className="divide-y divide-line">
        {fields.map((f) =>
          f.type === "object" ? (
            <div key={f.name} className="divide-y divide-line">
              <div className="px-4 pt-2.5 pb-1 text-label font-medium text-ink-3">{fieldLabel(f)}</div>
              {(f.fields ?? []).map((child) => (
                <FieldRow key={child.name} {...fieldProps} field={child} path={[f.name, child.name]} />
              ))}
              {f.description && <SettingsHint>{f.description}</SettingsHint>}
            </div>
          ) : (
            <FieldRow key={f.name} {...fieldProps} field={f} path={[f.name]} />
          ),
        )}
        {footer && <SettingsHint>{footer}</SettingsHint>}
      </div>
    );
  }
  const runs: Array<{ kind: "flat"; fields: ExtensionField[] } | { kind: "object"; field: ExtensionField }> = [];
  for (const f of fields) {
    if (f.type === "object") {
      runs.push({ kind: "object", field: f });
    } else {
      const last = runs[runs.length - 1];
      if (last && last.kind === "flat") last.fields.push(f);
      else runs.push({ kind: "flat", fields: [f] });
    }
  }
  const firstFlatIndex = runs.findIndex((run) => run.kind === "flat");
  let lastFlatIndex = -1;
  for (let i = 0; i < runs.length; i += 1) {
    if (runs[i].kind === "flat") lastFlatIndex = i;
  }
  return (
    <>
      {runs.map((run, index) =>
        run.kind === "object" ? (
          <Group key={run.field.name} title={fieldLabel(run.field)} footer={run.field.description}>
            {(run.field.fields ?? []).map((child) => (
              <FieldRow key={child.name} {...fieldProps} field={child} path={[run.field.name, child.name]} />
            ))}
          </Group>
        ) : (
          <Group
            key={run.fields[0].name}
            title={index === firstFlatIndex ? title : undefined}
            footer={index === lastFlatIndex ? footer : undefined}
          >
            {run.fields.map((f) => (
              <FieldRow key={f.name} {...fieldProps} field={f} path={[f.name]} />
            ))}
          </Group>
        ),
      )}
    </>
  );
}

/**
 * Unified Integration Detail page under `integrations_v2`.
 * When `integrations_v2` is false, renders `fallback` (default null) with zero side effects or API requests.
 */
export function IntegrationDetail(props: IntegrationDetailProps) {
  const picked = useChosenManager();
  const effectiveManager = props.target.manager;
  const storeEnabled = useStore((s) => isIntegrationsV2Active(s.assistant, effectiveManager, picked));
  const mailEnabled = useMailboxEnabled();
  const larkModule = useStore((s) => hubServes(moduleFeature("lark"), s));
  const enabled = props.integrationsV2 ?? storeEnabled;

  if (!enabled) return <>{props.fallback ?? null}</>;

  const { target, projection } = props;
  const resource = resolveIntegrationResource(target, effectiveManager, projection?.detail.item.ref);
  const resourceKey = integrationResourceKey(resource.manager, resource.kind, resource.id);

  if (target.kind === "builtin") {
    const moduleOff = projection?.detail.item.availability.state === "module_off";
    const mailOff = (projection ? moduleOff : !mailEnabled) && target.id === "mail";
    const feishuOff = (projection ? moduleOff : !larkModule) && (
      target.id === "feishu-bot" || target.id === "feishu" || target.channelId === "feishu" ||
      target.id === "larkcli" || target.connectorId === "larkcli"
    );
    if (mailOff || feishuOff || moduleOff) {
      const back = props.onBack ?? props.onUnavailableBack;
      return (
        <div data-integration-detail={target.id} data-integration-kind="builtin" data-integration-resource={resourceKey}>
          {back && (
            <Button tone="quiet" icon="chevronLeft" onClick={back} className="touch-hit -ml-2 mb-3">
              {t("settings-integrations.back")}
            </Button>
          )}
          <Group title={projection?.detail.item.name ?? t(mailOff ? "settings-connectors.mail" : "settings-feishubot.title")}>
            <SettingsHint>{t(mailOff ? "settings-integrations.mail_module_off" : feishuOff ? "settings-integrations.feishu_module_off" : "settings-integrations.projection_module_off")}</SettingsHint>
          </Group>
        </div>
      );
    }
  }

  const withClose = (node: ReactNode) => (
    <IntegrationDetailCloseProvider onClose={props.onClose}>{node}</IntegrationDetailCloseProvider>
  );

  if (target.kind === "extension") {
    return withClose(
      <ExtensionCapabilityDetail
        key={resourceKey}
        resourceKey={resourceKey}
        target={target}
        projection={projection}
        manager={effectiveManager}
        prefill={props.prefill}
        onBack={props.onBack}
        onSwitchAssistant={props.onSwitchAssistant}
        onUninstalled={props.onUninstalled}
        onPage={props.onPage}
        onUpgrade={props.onUpgrade}
        onSettings={props.onSettings}
        onOpenSources={props.onOpenSources}
        onOpenChannel={props.onOpenChannel}
      />,
    );
  }

  if (target.id === "feishu-bot" && (!projection || projection.detail.item.ref.kind === "service")) {
    return withClose(
      <FeishuBotDetail
        key={resourceKey}
        resourceKey={resourceKey}
        target={target}
        projection={projection}
        manager={effectiveManager}
        onBack={props.onBack}
        onSwitchAssistant={props.onSwitchAssistant}
        onSettings={props.onSettings}
        onOpenSources={props.onOpenSources}
      />,
    );
  }

  const isServiceRef = !projection || projection.detail.item.ref.kind === "service";
  const isPersonaApp = target.id === "apps" ||
    (projection?.detail.item.ref.kind === "channel" && projection.detail.item.ref.id === "apps");
  if (isPersonaApp) {
    return withClose(
      <PersonaAppDetail
        key={resourceKey}
        resourceKey={resourceKey}
        target={target}
        projection={projection}
        manager={effectiveManager}
        onBack={props.onBack}
        onSwitchAssistant={props.onSwitchAssistant}
        onSettings={props.onSettings}
        onOpenSources={props.onOpenSources}
      />,
    );
  }
  if (isServiceRef && target.id === "mail") {
    return withClose(
      <MailBuiltinDetail
        key={resourceKey}
        resourceKey={resourceKey}
        target={target}
        projection={projection}
        manager={effectiveManager}
        onBack={props.onBack}
        onSwitchAssistant={props.onSwitchAssistant}
        onSettings={props.onSettings}
        onOpenSources={props.onOpenSources}
      />,
    );
  }
  if (isServiceRef && target.id === "lark") {
    return withClose(
      <LarkGatewayDetail
        key={resourceKey}
        resourceKey={resourceKey}
        target={target}
        projection={projection}
        manager={effectiveManager}
        onBack={props.onBack}
        onSwitchAssistant={props.onSwitchAssistant}
        onSettings={props.onSettings}
        onOpenSources={props.onOpenSources}
      />,
    );
  }
  const isGitHubBuiltin = target.id === "github" ||
    target.connectorId === "github" ||
    (projection?.detail.item.ref.kind === "connector" && projection.detail.item.ref.id === "github");
  if (isGitHubBuiltin) {
    return withClose(
      <GitHubBuiltinDetail
        key={resourceKey}
        resourceKey={resourceKey}
        target={target}
        projection={projection}
        manager={effectiveManager}
        onBack={props.onBack}
        onSwitchAssistant={props.onSwitchAssistant}
        onSettings={props.onSettings}
        onOpenSources={props.onOpenSources}
      />,
    );
  }
  const isIMessageBuiltin = target.id === "imessage" ||
    target.connectorId === "imessage" ||
    (projection?.detail.item.ref.kind === "connector" && projection.detail.item.ref.id === "imessage");
  if (isIMessageBuiltin) {
    return withClose(
      <IMessageBuiltinDetail
        key={resourceKey}
        resourceKey={resourceKey}
        target={target}
        projection={projection}
        manager={effectiveManager}
        onBack={props.onBack}
        onSwitchAssistant={props.onSwitchAssistant}
        onSettings={props.onSettings}
        onOpenSources={props.onOpenSources}
      />,
    );
  }

  return withClose(
    <BuiltinCapabilityDetail
      key={resourceKey}
      resourceKey={resourceKey}
      target={target}
      projection={projection}
      manager={effectiveManager}
      hasFeishuBot={props.hasFeishuBot ?? larkModule}
      onBack={props.onBack}
      onSwitchAssistant={props.onSwitchAssistant}
      onSettings={props.onSettings}
      onOpenBuiltin={props.onOpenBuiltin}
      onOpenSources={props.onOpenSources}
    />,
  );
}

export default IntegrationDetail;

/** Per-provider L3 ConnectedWorkGroup helper so hook counts stay independent of provider list length. */
function ExtensionConnectedWork({
  manager,
  provider,
}: {
  manager: string;
  provider: string;
}) {
  const summary = useExternalBindingSummary(manager, provider);
  if (isExternalSourcesUnsupported(summary.error)) return null;
  return (
    <ConnectedWorkGroup
      manager={manager}
      provider={provider}
      summary={summary}
      title={t("settings-extensions.source_flows_title")}
      footer={t("settings-extensions.source_flows_hint")}
      hideEmpty
      separateFinishedSection
    />
  );
}

// ── Built-in services, standalone connectors, and standalone channels ────────────────────

function BuiltinCapabilityDetail({
  resourceKey,
  target,
  projection,
  manager,
  hasFeishuBot = false,
  onBack,
  onSwitchAssistant,
  onSettings,
  onOpenBuiltin,
  onOpenSources,
}: {
  resourceKey: string;
  target: Extract<IntegrationTarget, { kind: "builtin" }>;
  projection?: ProjectedDetail;
  manager: string;
  hasFeishuBot?: boolean;
  onBack?: () => void;
  onSwitchAssistant?: () => void;
  onSettings?: (url: string, manager?: string) => void;
  onOpenBuiltin?: (id: string, manager?: string) => void;
  onOpenSources?: (state?: string, manager?: string) => void;
}) {
  const service = !projection || projection.detail.item.ref.kind === "service";
  const isMail = service && target.id === "mail";
  const isLarkGateway = service && target.id === "lark";
  const channelId = projection ? target.channelId ?? null : resolveBuiltinChannelId(target);
  const connectorId = projection ? (isMail || isLarkGateway ? null : target.connectorId ?? null) : resolveBuiltinConnectorId(target);
  const serviceConnection = projectedSections(projection, "connection", "service")[0];
  const editService = !projection || (!!serviceConnection && editableSection(serviceConnection));
  const editConnector = !projection || projectedSections(projection, "connection", "connector").some(editableSection);
  const editConnectorInbox = !projection || projectedSections(projection, "inbox_and_sync", "connector").some(editableSection);

  const { client: connectorClient } = useScopedAssistant(ownedAssistant(manager), "connector", connectorId ?? target.id);
  const channelCtl = projectedChannelController(useChannelController(channelId, manager), projection);

  const { connectors, loaded: connectorsLoaded, load: loadConnector, loading: connectorLoading, error: connectorReadError, onSaved } =
    useDetailConnectors(connectorId ? [connectorId] : [], manager, !!projection);
  const connector = connectors[0];
  const connectorError = connectorReadError || (connectorsLoaded && !connector ? t("settings-hubconnector.not_on_hub") : "");
  const [reloadKey, setReloadKey] = useState(0);
  const [mailHasAccounts, setMailHasAccounts] = useState(false);
  const [dangerAction, setDangerAction] = useState<"" | "logout" | "deleteData" | "deleteArchive">("");
  const [dangerBusy, setDangerBusy] = useState(false);
  const [dangerNotice, setDangerNotice] = useState("");

  const refreshAll = () => {
    projection?.refresh();
    if (isMail || isLarkGateway) setReloadKey((key) => key + 1);
    void loadConnector({ fresh: true });
    if (channelId) void channelCtl.load();
  };

  const title =
    target.name ??
    (isMail
      ? t("settings-connectors.mail")
      : isLarkGateway
        ? t("settings-connectors.lark")
        : connector?.name ?? channelCtl.detail?.name ?? (target.id === "github" ? "GitHub" : undefined));

  const description =
    target.description ??
    (isMail
      ? t("settings-integrations.mail_description")
      : isLarkGateway
        ? t("settings-integrations.lark_gateway_description")
        : channelCtl.detail?.description);

  const subscriptionConnectorId = connectorId ?? (isMail ? "mail" : isLarkGateway ? "lark" : null);
  const subscriptions = countsOf(useSubscriptionSummary(manager), (l) => l.connector === subscriptionConnectorId);
  const isGitHub = (!projection || connectorId !== null) && isGitHubIntegration(target.id, connectorId ? [connectorId] : []);
  const showKnowledgeScope =
    isMail ||
    isLarkGateway ||
    connectorId === "larkcli" ||
    (connector?.capabilities?.includes("history") ?? false);
  const showInboxSection = (!projection || projectedSections(projection, "inbox_and_sync").length > 0) &&
    (showKnowledgeScope || (!!connector && connectorHasInbox(connector) && editConnectorInbox) || !!subscriptions);
  const serviceReadOnly = Boolean(serviceConnection && !editService);
  const hasConnectorConnectionContent = Boolean(
    connectorId && (
      connectorError ||
      !connector ||
      connector.error ||
      (editConnector && showHubSideNote(connector)) ||
      (editConnector && connector.id === "github" && signsInHere(connector)) ||
      (editConnector && connector.id !== "github" && hasConnectorEnableSwitch(connector)) ||
      (connector.status !== "ok" && connector.status !== "starting" && Boolean(connector.guide?.length))
    ),
  );
  const showConnection = (service && editService && (!projection || serviceConnection) && (isMail || isLarkGateway)) ||
    hasConnectorConnectionContent || isGitHub || hasBinding(channelCtl.detail);
  const soleChannelBinding = Boolean(channelId && hasBinding(channelCtl.detail) && !isMail && !isLarkGateway && !hasConnectorConnectionContent && !isGitHub);
  const sourceChannel = channelCtl.detail?.installed && channelCtl.detail.kind !== "app" ? channelId : null;
  const externalSources = projection
    ? projectedSections(projection, "external_sources").filter(editableSection).map(({ ref }) => ref.id)
    : [connectorId ?? "", sourceChannel ?? ""].filter(Boolean);
  const externalProviders = useMemo(
    () => [...new Set(externalSources.filter(Boolean).map(externalProviderForConnector))],
    [externalSources],
  );

  const connectorStatusParts = connector
    ? [
        connectorState(connector),
        connector.account || "",
        connector.via || "",
        connector.last_sync ? ago(connector.last_sync) : "",
      ].filter(Boolean)
    : [];

  const status = projection ? (
    <ProjectedStatus projection={projection} channel={channelCtl.detail} />
  ) : connector ? (
    <>
      <span aria-hidden className={cx("size-1.5 shrink-0 rounded-full", CONN_DOT[connectorTone(connector)])} />
      <span className="truncate">{connectorStatusParts.join(" · ")}</span>
      <LastChannelEvent detail={channelCtl.detail} />
    </>
  ) : channelCtl.detail ? (
    <>
      <ChannelStateInline c={channelCtl.detail} />
      {channelCtl.detail.account?.name && <span className="truncate">{channelCtl.detail.account.name}</span>}
      <LastChannelEvent detail={channelCtl.detail} />
    </>
  ) : undefined;

  const badge = projection
    ? originBadgeLabel(projection.detail.item.origin, "builtin")
    : originBadgeLabel(undefined, "builtin");

  const canConnectorLogout = Boolean(
    editConnector && connector && connector.id !== "imessage" && hasConnectorEnableSwitch(connector) && (isSignedIn(connector) || !!connector.via),
  );
  const canConnectorDeleteData = Boolean(
    editConnector && connector && connector.id !== "imessage" && hasConnectorEnableSwitch(connector) && storesData(connector),
  );
  const canConnectorDeleteArchive = Boolean(
    editConnectorInbox && connector && connector.id !== "imessage" && connector.archive !== undefined,
  );
  const showConnectorDanger = canConnectorLogout || canConnectorDeleteData || canConnectorDeleteArchive;

  const runDangerAction = async () => {
    if (!dangerAction || !connector) return;
    setDangerBusy(true);
    try {
      if (dangerAction === "logout") {
        await connectorLogout(connector.id, connectorClient);
      } else if (dangerAction === "deleteData") {
        const res = await deleteConnectorData(connector.id, connectorClient);
        setDangerNotice(deletedLine(res as object));
      } else if (dangerAction === "deleteArchive") {
        const res = await deleteConnectorArchive(connector.id, connectorClient);
        setDangerNotice(deletedLine(res as object, false));
      }
      await loadConnector({ fresh: true });
      setDangerAction("");
    } catch (e) {
      if (!isAbort(e)) toast(errorText(e), "error");
    } finally {
      setDangerBusy(false);
    }
  };

  const slots: IntegrationDetailSlots = {
    connection: showConnection ? (
      <>
        {isMail && editService && <Mail hideInboxSwitch manager={manager} reloadKey={reloadKey} onHasAccounts={setMailHasAccounts} />}
        {isLarkGateway && editService && <Feishu reloadKey={reloadKey} manager={manager} />}
        {hasConnectorConnectionContent && connectorId && (
          <>
            {connectorError && (
              <ConnectorReadError error={connectorError} onRetry={() => void loadConnector({ fresh: true })} loading={connectorLoading} />
            )}
            {connector && (
              <ConnectorConnectionBlock
                manager={manager}
                connector={connector}
                reload={() => loadConnector({ fresh: true })}
                loading={connectorLoading}
                showStatusCard={false}
                hideDanger
                readOnly={!editConnector}
              />
            )}
            {!connector && !connectorError && <Group><div className="px-4 py-3"><Loading /></div></Group>}
          </>
        )}
        {channelId && <ChannelBindingBlock ctl={channelCtl} hideHeader={soleChannelBinding} />}
        {isGitHub && <SavedRepositoriesShortcut manager={manager} onSettings={onSettings} />}
      </>
    ) : undefined,

    channel: channelId ? (
      <ChannelDeliveryBlock ctl={channelCtl} target={target} onSettings={onSettings && ((url) => onSettings(url, manager))} />
    ) : undefined,

    inbox: showInboxSection ? (
      <>
        {isMail && editService && mailHasAccounts && <MailInboxSwitch key={reloadKey} manager={manager} grouped />}
        {connector && connectorHasInbox(connector) && editConnectorInbox && (
          <ConnectorInboxBlock manager={manager} connector={connector} reload={loadConnector} onSaved={onSaved} hideDelete />
        )}
        {subscriptionConnectorId && subscriptions && (
          <IntegrationSubscriptions
            counts={subscriptions}
            scope={{ c: subscriptionConnectorId }}
            onOpen={onOpenSources ? (st) => onOpenSources(st, manager) : undefined}
          />
        )}
        {showKnowledgeScope && <KnowledgeScopeShortcut manager={manager} onSettings={onSettings} />}
      </>
    ) : undefined,

    externalSources: (!isMail && !isLarkGateway && externalProviders.length > 0) || channelId ? (
      <>
        {!isMail && !isLarkGateway && externalProviders.length > 0 && (
          <div data-external-source-settings>
            <PolicySummaryGroup
              manager={manager}
              anchor="connector-source-policy"
              title={t("external-sources.channel_defaults")}
              footer={t("external-sources.channel_hint")}
              items={externalProviders.map((provider) => ({
                externalRef: { provider },
                fixedProvider: provider,
                label: externalProviders.length > 1
                  ? `${t("external-sources.channel_defaults")} · ${providerLabel(provider)}`
                  : providerLabel(provider),
                icon: "sliders",
              }))}
            />
            {externalProviders.map((provider) => (
              <ExtensionConnectedWork key={provider} manager={manager} provider={provider} />
            ))}
          </div>
        )}
        {channelId && <ChannelActivityDisclosure detail={channelCtl.detail} />}
      </>
    ) : undefined,

    danger: showConnectorDanger && connector ? (
      <DangerZone
        title={t("settings-integrations.danger_data_title")}
        footer={dangerNotice || (canConnectorDeleteData ? t("settings-hubconnector.data_footer") : undefined)}
      >
        {canConnectorLogout && (
          <Row label={t("settings-hubconnector.sign_out")} hint={connector.account}>
            <Button tone="quiet" size="sm" icon="logout" className="whitespace-nowrap text-red" disabled={dangerBusy} onClick={() => setDangerAction("logout")}>
              {t("settings-hubconnector.sign_out")}
            </Button>
          </Row>
        )}
        {canConnectorDeleteData && (
          <Row label={t("settings-hubconnector.delete_data")}>
            <Button tone="quiet" size="sm" className="whitespace-nowrap text-red" disabled={dangerBusy} onClick={() => setDangerAction("deleteData")}>
              {t("settings-hubconnector.delete")}
            </Button>
          </Row>
        )}
        {canConnectorDeleteArchive && (
          <Row label={t("settings-hubconnector.delete_archive")}>
            <Button tone="quiet" size="sm" className="whitespace-nowrap text-red" disabled={dangerBusy} onClick={() => setDangerAction("deleteArchive")}>
              {t("settings-hubconnector.delete")}
            </Button>
          </Row>
        )}
      </DangerZone>
    ) : undefined,
  };

  const isStandaloneLarkCLI = target.id === "larkcli" || connectorId === "larkcli";
  const showLarkCLIBanner = isStandaloneLarkCLI && hasFeishuBot;
  const showChannelTest = canTestChannel(channelCtl.detail);
  const channelReplyOnly = Boolean(channelCtl.detail?.capabilities.reply_only);
  const heroActionStrip = showChannelTest ? (
    <div className="flex flex-col gap-1.5" data-channel-hero-test>
      <div className="flex justify-end">
        <Button
          tone="secondary"
          size="sm"
          icon={channelReplyOnly ? "check" : "send"}
          className="whitespace-nowrap"
          busy={channelCtl.busy === "test"}
          disabled={!!channelCtl.busy && channelCtl.busy !== "test"}
          onClick={() => void channelCtl.runTest()}
        >
          {channelReplyOnly ? t("settings-channels.check_connection") : t("settings-channels.send_test")}
        </Button>
      </div>
      {channelCtl.testFeedback && (
        <p
          role={channelCtl.testFeedback.tone === "error" ? "alert" : "status"}
          className={cx("text-right text-submeta break-words", channelCtl.testFeedback.tone === "error" ? "text-red" : "text-ink-2")}
        >
          {channelCtl.testFeedback.text}
        </p>
      )}
    </div>
  ) : undefined;

  if (channelCtl.detail?.kind === "app") {
    return (
      <PersonaAppDetail
        resourceKey={resourceKey}
        target={target}
        projection={projection}
        manager={manager}
        onBack={onBack}
        onSwitchAssistant={onSwitchAssistant}
        onSettings={onSettings}
        onOpenSources={onOpenSources}
      />
    );
  }

  const dangerDialogCopy = dangerAction && connector
    ? dangerAction === "logout"
      ? {
          title: t("settings-hubconnector.sign_out_title", { name: connector.name }),
          body: logoutMessage(connector),
          action: t("settings-hubconnector.sign_out"),
        }
      : dangerAction === "deleteData"
        ? {
            title: t("settings-hubconnector.delete_data_title", { name: connector.name }),
            body: t("settings-hubconnector.delete_data_message", { name: connector.name }),
            action: t("settings-hubconnector.delete"),
          }
        : {
            title: t("settings-hubconnector.delete_archive_title", { name: connector.name }),
            body: t("settings-hubconnector.delete_archive_message", { name: connector.name }),
            action: t("settings-hubconnector.delete"),
          }
    : null;

  return (
    <IntegrationDetailShell
      id={target.id}
      kind="builtin"
      resourceKey={resourceKey}
      manager={manager}
      onBack={onBack}
      onSwitchAssistant={onSwitchAssistant}
      onRefresh={refreshAll}
      refreshDisabled={connectorLoading || channelCtl.loading || projection?.loading}
      mark={<BuiltinMark id={target.id} channel={channelCtl.detail} />}
      title={title}
      badge={badge}
      status={status}
      headerLoading={(connectorLoading || channelCtl.loading) && !connector && !channelCtl.detail}
      headerBody={description ? <p className="text-meta leading-relaxed text-ink-2">{description}</p> : undefined}
      heroActionStrip={heroActionStrip}
      readOnlyNotice={serviceReadOnly ? `${t("settings-integrations.projection_read_only")} · ${t("settings-integrations.read_only_admin_hint")}` : undefined}
      banner={showLarkCLIBanner ? (
        <LarkCLIIntegratedBanner manager={manager} onOpenBuiltin={onOpenBuiltin} onSettings={onSettings} />
      ) : undefined}
      projection={projection}
      slots={slots}
      dialogs={dangerDialogCopy ? (
        <Dialog
          open
          onClose={() => !dangerBusy && setDangerAction("")}
          title={dangerDialogCopy.title}
          width={420}
          footer={(
            <>
              <Button tone="quiet" onClick={() => setDangerAction("")} disabled={dangerBusy}>{t("common.cancel")}</Button>
              <Button tone="danger" busy={dangerBusy} onClick={() => void runDangerAction()}>{dangerDialogCopy.action}</Button>
            </>
          )}
        >
          <p className="text-meta leading-relaxed text-ink-2">{dangerDialogCopy.body}</p>
        </Dialog>
      ) : undefined}
    />
  );
}

// ── Extensions (built-in & installed, including composite connector + channel + config) ──

type ExtensionCapabilityProps = {
  resourceKey: string;
  target: Extract<IntegrationTarget, { kind: "extension" }>;
  projection?: ProjectedDetail;
  manager: string;
  prefill?: JsonObject;
  onBack?: () => void;
  onSwitchAssistant?: () => void;
  onUninstalled?: () => void;
  onPage?: (extensionId: string, uiId: string, manager?: string) => void;
  onUpgrade?: (market: string, id: string, manager?: string) => void;
  onSettings?: (url: string, manager?: string) => void;
  onOpenSources?: (state?: string, manager?: string) => void;
  onOpenChannel?: (id: string, manager: string) => void;
};

function ExtensionCapabilityDetail(props: ExtensionCapabilityProps) {
  const binding = useExtensionBinding(props.target.id, ownedAssistant(props.manager));
  return <ExtensionCapabilityResource key={binding.client.key} {...props} binding={binding} />;
}

function ExtensionCapabilityResource({
  resourceKey,
  binding,
  target,
  projection,
  manager,
  prefill,
  onBack: back,
  onSwitchAssistant,
  onUninstalled,
  onPage,
  onUpgrade,
  onSettings,
  onOpenSources,
  onOpenChannel,
}: ExtensionCapabilityProps & { binding: ExtensionBinding }) {
  const id = target.id;
  const effectiveManager = binding.client.managerId;

  const roster = useRoster();
  const offline = roster?.managers.find((m) => m.id === binding.client.managerId)?.online === false;
  const {
    detail, error, loading, draft, typed, fieldErrors, checkFailed, saving, toggling, saveBarLabel, pendingCount, editable,
    canSave, problems, load, reload, authChanged, connectorRefreshKey, mutate, remove: exit, edit, type, revert, save, saveNow,
  } = useExtensionConfiguration(id, binding, prefill, onUninstalled ?? back);
  const [secret, setSecret] = useState<ExtensionSecret | null>(null);
  const [removing, setRemoving] = useState(false);
  const [dependents, setDependents] = useState<Dependent[] | null>(null);
  const [packOff, setPackOff] = useState(false);
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [setupGuideOpen, setSetupGuideOpen] = useState(false);
  const [heroSignInOpen, setHeroSignInOpen] = useState(false);
  const [detectedUpgrade, setDetectedUpgrade] = useState<ExtensionUpgrade | null>(null);
  const [dangerAction, setDangerAction] = useState<
    | null
    | { kind: "authLogout" }
    | { kind: "channelUnbind" }
    | { kind: "connectorLogout"; connector: HubConnector }
    | { kind: "deleteData"; connector: HubConnector }
    | { kind: "deleteArchive"; connector: HubConnector }
  >(null);
  const [dangerBusy, setDangerBusy] = useState(false);
  const [dangerNotice, setDangerNotice] = useState("");
  const [startSignIn] = useState(() => signInAsked(id));
  const startedSignIn = useRef(false);
  useEffect(() => void takeSignIn(id), [id]);

  const projectedChannels = projectedSections(projection, "conversation_and_push", "channel");
  const channelId = projection
    ? (target.channelId ? projectedChannels.find(({ ref }) => ref.id === target.channelId) : projectedChannels[0])?.ref.id ?? null
    : target.channelId ?? (detail ? channelOf(detail) : null);
  const channelIds = projection ? projectedChannels.map(({ ref }) => ref.id)
    : target.channelIds ?? detail?.contributes?.channel ?? [];
  const channelContribution = detail?.contributions?.find((c) => c.point === "channel" &&
    (channelId ? c.id === channelId : c.can_disable && !c.via && !c.enabled));
  const independentChannel = channelContribution?.can_disable && !channelContribution.via ? channelContribution : undefined;
  const channelCtl = projectedChannelController(useChannelController(independentChannel?.enabled === false ? null : channelId, manager), projection);

  const projectedDetail = projection?.detail;
  const projectedConnections = useMemo(() => projectedSections(projection, "connection", "connector"), [projection]);
  const connectorIds = useMemo(() => {
    if (projectedDetail) return projectedConnections.map(({ ref }) => ref.id);
    const ids = new Set<string>();
    if (target.connectorId) ids.add(target.connectorId);
    for (const cid of detail?.contributes?.connectors ?? []) {
      if (cid.trim()) ids.add(cid);
    }
    return [...ids];
  }, [projectedConnections, projectedDetail, target.connectorId, detail?.contributes?.connectors]);
  const { connectors, loading: connectorsLoading, error: connectorError, load: loadConnectors, onSaved } = useDetailConnectors(connectorIds, manager, !!projection);
  const { client: messageClient } = useScopedAssistant(ownedAssistant(manager), "connector", "imessage");
  const manageMessages = connectorIds.includes("imessage") && (!projection || projectedConnections.some((section) =>
    section.ref.id === "imessage" && editableSection(section)));
  const messages = useIMessageSettings(messageClient, manageMessages, projection?.refresh);
  const lastConnectorRefresh = useRef(connectorRefreshKey);
  useEffect(() => {
    if (lastConnectorRefresh.current === connectorRefreshKey) return;
    lastConnectorRefresh.current = connectorRefreshKey;
    void loadConnectors({ fresh: true });
  }, [connectorRefreshKey, loadConnectors]);

  const allFields = detail?.form?.fields;
  const editableGroups = useMemo(() => new Set(projectedDetail?.sections
    .filter((section) => section.ref.kind === "extension" && section.ref.id === id && editableSection(section))
    .flatMap((section) => section.configuration_groups ?? [])), [projectedDetail, id]);
  const sections = useMemo(() => {
    const parts = partitionExtensionFields(allFields);
    if (projectedDetail) {
      for (const group of Object.keys(parts) as (keyof typeof parts)[]) {
        if (!editableGroups.has(group)) parts[group] = [];
      }
    }
    return parts;
  }, [allFields, projectedDetail, editableGroups]);

  const v2SaveBarLabel = Object.keys(problems).length
    ? t("settings-extensions.not_a_number")
    : pendingCount > 0
      ? t("settings-integrations.extension_config_unsaved", { count: pendingCount })
      : saveBarLabel;

  const saveBar = useRef<HTMLDivElement>(null);
  const showSaveBar = Boolean(v2SaveBarLabel || fieldErrors[""]);
  useLayoutEffect(() => {
    const field = document.activeElement;
    const bar = saveBar.current;
    if (!bar || !(field instanceof HTMLElement) || !bar.parentElement?.contains(field)) return;
    const bounds = field.getBoundingClientRect();
    const footer = bar.getBoundingClientRect();
    if (bounds.bottom > footer.top && bounds.top < footer.bottom) field.scrollIntoView({ block: "center" });
  }, [showSaveBar]);

  // Auto-open the Advanced disclosure when a validation error targets a field inside it.
  const advancedError = fieldsHaveError(sections.advanced, fieldErrors, problems);
  useEffect(() => {
    if (advancedError) setAdvancedOpen(true);
  }, [advancedError, fieldErrors, problems]);

  const p = detail;
  const lifecycle = projectedSections(projection, "lifecycle", "extension");
  const editableLifecycle = editable && (!projection || lifecycle.some(editableSection));
  const editableConfig = editable && (!projection || editableGroups.size > 0);
  const canConfigureSecrets = editable && (!projection || editableGroups.has("general"));
  const showAuth = !!p?.auth && (!projection || editableLifecycle || (editable && editableGroups.has("connection")));

  useEffect(() => {
    if (startSignIn && !startedSignIn.current && p && p.enabled !== false && showAuth && p.auth) {
      startedSignIn.current = true;
      setHeroSignInOpen(true);
    }
  }, [startSignIn, p, showAuth]);

  const toggle = async (on: boolean, cascade = false) => {
    try {
      const next = await mutate("management", (client) => setExtensionEnabled(id, on, cascade, client));
      setDependents(null);
      setPackOff(false);
      toast(t(on ? "settings-extensions.enabled_name" : "settings-extensions.disabled_name", { name: next.name }), "ok");
    } catch (error) {
      if (isAbort(error)) return;
      const deps = dependentError(error);
      setPackOff(false);
      if (!on && deps) setDependents(deps);
      else toast(t(on ? "settings-extensions.enable_failed" : "settings-extensions.disable_failed", { error: errorText(error) }), "error");
    }
  };

  const toggleAutoUpgrade = async (on: boolean) => {
    try {
      await mutate("management", (client) => setExtensionAutoUpgrade(id, on, client));
      toast(t(on ? "settings-extensions.auto_upgrade_on" : "settings-extensions.auto_upgrade_off"), "ok");
    } catch (error) {
      if (!isAbort(error)) toast(t(on ? "settings-extensions.auto_upgrade_on_failed" : "settings-extensions.auto_upgrade_off_failed", { error: errorText(error) }), "error");
    }
  };

  const toggleContribution = async (c: Contribution, on: boolean) => {
    try {
      await mutate("management", (client) => setContribution(id, c.point, c.id, on, client));
      toast(t(on ? "settings-extensions.contribution_on" : "settings-extensions.contribution_off"), "ok");
    } catch (error) {
      if (!isAbort(error)) toast(t("settings-extensions.change_failed", { error: errorText(error) }), "error");
    }
  };

  const computers = !!detail?.contributes?.computer;
  const nodes = detail?.node_machines ? { field: detail.node_machines, states: detail.nodes ?? [] } : undefined;
  const launchers = useFormLaunchers(hasLauncherField(detail?.form?.fields), detail?.id);
  const memberNames = useInstalledNames(!!detail?.extension_pack?.length);

  const sharedFieldProps: Omit<FieldProps, "field" | "path"> = {
    draft,
    typed,
    errors: fieldErrors,
    problems,
    onEdit: edit,
    onType: type,
    onSaveNow: saveNow,
    computers,
    nodes,
    launchers,
    secrets: detail?.secrets,
    onSecret: setSecret,
  };

  const configurationUnavailable = projectedDetail?.sections.some((section) => section.kind === "extension_configuration" &&
    section.availability.reason === "read_failed");
  const setupTarget = canConfigureSecrets ? setupSecret(p?.needs_setup, p?.secrets) : undefined;
  const topSecrets = canConfigureSecrets ? (p?.secrets ?? []).filter((s) => !s.list) : [];
  const uiPages = p && (!projection || lifecycle.length > 0) ? shownPages(p.ui, p.auth) : [];
  const projectedInbox = projectedSections(projection, "inbox_and_sync");

  const isGitHub = isGitHubIntegration(id, connectorIds, p?.contributes?.repository_providers);
  const showKnowledgeScope = (!projection || projectedInbox.length > 0) &&
    (connectors.some((c) => c.capabilities?.includes("history")) || id === "larkx");

  const showHeroAuthAction = Boolean(p && p.enabled !== false && showAuth && p.auth && needsSignIn(p.auth));
  const showInlineAuth = Boolean(showAuth && p?.auth && !showHeroAuthAction);
  const hasVisibleConnectorConn = connectors.some((c) => {
    const connReadOnly = !!projection && !projectedConnections.some((section) => section.ref.id === c.id && editableSection(section));
    if (!showAuth) return true;
    if (c.error || (c.status !== "ok" && c.status !== "starting" && Boolean(c.guide?.length))) return true;
    if (!connReadOnly && hasConnectorEnableSwitch(c)) return true;
    if (!connReadOnly && (c.id === "imessage" || c.id === "github")) return true;
    if (!connReadOnly && c.enabled === false) return true;
    if (!connReadOnly && isEnabled(c) && !isSignedIn(c) && (undescribed(c) || (signsInHere(c) && !showHeroAuthAction))) return true;
    return false;
  });

  const hasChannelSection = !!p && (!!channelId || !!independentChannel || (editable && sections.channel.length > 0));
  const inboxConnectors = connectors.filter((connector) => connectorHasInbox(connector) && (!projection ||
    projectedInbox.some((section) => section.ref.kind === "connector" && section.ref.id === connector.id && editableSection(section))));
  const subscriptions = countsOf(useSubscriptionSummary(manager), (l) => l.extension === id);
  const showSubscriptions = (p?.enabled ?? true) && !!subscriptions && (projection
    ? projectedInbox.some(({ ref }) => ref.kind === "connector" || ref.kind === "subscription")
    : !!p?.contributes?.connectors?.length);

  const externalSources = projection
    ? projectedSections(projection, "external_sources").filter(editableSection).map(({ ref }) => ref.id)
    : [...connectorIds, ...(p?.contributes?.channel ?? []), channelId ?? ""];
  const externalProviders = useMemo(
    () => [...new Set(externalSources.filter(Boolean).map(externalProviderForConnector))],
    [externalSources],
  );

  const hasInboxSection =
    !!p && (
      inboxConnectors.length > 0 ||
      messages.ai !== undefined ||
      showKnowledgeScope ||
      showSubscriptions ||
      (editable && sections.inbox.length > 0)
    );

  const secretSections = useMemo(
    () => partitionExtensionSecrets(canConfigureSecrets ? p?.secrets : undefined, {
      hasChannelSection,
      hasInboxSection,
    }),
    [canConfigureSecrets, p?.secrets, hasChannelSection, hasInboxSection],
  );
  const hasConnectionSecrets = secretSections.connection.length > 0;
  const hasChannelSecrets = secretSections.channel.length > 0;
  const hasInboxSecrets = secretSections.inbox.length > 0;
  const hasGeneralSecrets = secretSections.general.length > 0;
  const hasAdvancedSecrets = secretSections.advanced.length > 0;
  const allConnectionSecretsRequired = hasConnectionSecrets && secretSections.connection.every((s) => s.required === true);
  const connectionSecretsTitle = allConnectionSecretsRequired
    ? t("settings-integrations.required_secrets_title")
    : t("settings-integrations.connection_secrets_title");

  const hasConnectionSection =
    !!p && (
      showInlineAuth ||
      hasVisibleConnectorConn ||
      !!connectorError ||
      hasBinding(channelCtl.detail) ||
      isGitHub ||
      hasConnectionSecrets ||
      (editable && sections.connection.length > 0)
    );
  const hasAnyConfigElsewhere =
    sections.connection.length > 0 || sections.channel.length > 0 || sections.inbox.length > 0 ||
    hasConnectionSecrets || hasChannelSecrets || hasInboxSecrets ||
    !!p?.auth || connectors.length > 0 || !!channelId;
  const noConfiguration =
    !!p && editable && !configurationUnavailable && !allFields?.length && !topSecrets.length && !uiPages.length && !hasAnyConfigElsewhere;

  const infoAccess = projectedSections(projection, "information_access", "extension")[0];
  const showInfoAccess = !!p && (!projection || !!infoAccess);
  const showLifecycle = !!p && (!projection || lifecycle.length > 0);
  const name = projection?.detail.item.name ?? (p?.name || target.name);

  const market = p ? (marketOf(p.origin) || p.upgrade?.market || "") : "";
  const allowLifecycle = !projection || editableLifecycle;
  const marketManaged = allowLifecycle && !!p && p.source === "installed" && !p.attached && !p.read_only && !!market;
  const uninstallable = allowLifecycle && !!p && p.source === "installed" && !p.attached && !p.read_only && !!marketOf(p.origin);
  const automatic = allowLifecycle && !!p && p.source === "installed" && !p.attached && !p.read_only && p.auto_upgrade !== undefined;
  const marketRemoved = p?.auto_upgrade_paused === "market_removed";
  const noUpdates = !p
    ? ""
    : offline
      ? t("settings-extensions.manager_offline")
      : marketRemoved
        ? t("settings-extensions.market_removed_check")
        : marketManaged && !automatic
          ? t("settings-extensions.action_unknown")
          : lifecycleReason(p, false);
  const noUninstall = !p ? "" : offline ? t("settings-extensions.manager_offline") : lifecycleReason(p, true);
  const blocked = toggling || saving || offline || dangerBusy;
  // A connector-bound channel uses its connector's switch. A contribution without a connector has its own preference.
  const declaredConnectors = p?.contributes?.connectors;
  const sharedConnector = channelContribution?.via === "connector" && p?.enabled !== false && declaredConnectors?.length === 1
    ? connectors.find((c) => c.id === declaredConnectors[0] && hasConnectorEnableSwitch(c) && (!projection ||
      projectedConnections.some((section) => section.ref.id === c.id && editableSection(section))))
    : undefined;
  const channelEnable = independentChannel ? {
    name: independentChannel.title || channelCtl.detail?.name || independentChannel.id,
    on: independentChannel.enabled,
    disabled: blocked || !editableLifecycle || p?.enabled === false,
    paused: !independentChannel.enabled && p?.enabled !== false,
    change: (on: boolean) => void toggleContribution(independentChannel, on),
  } : sharedConnector ? null : undefined;

  const refreshAll = () => {
    projection?.refresh();
    load();
    if (channelId) void channelCtl.load();
    void loadConnectors({ fresh: true });
    messages.load(true);
  };

  const primarySync = connectors.find((c) => c.last_sync)?.last_sync;
  const authSummary = showAuth && p?.auth && p.auth.state === "signed_in" ? authStateText(p.auth) : "";
  const heroStatusParts = [
    p ? stateLine(p) : loading ? t("settings-extensions.loading") : t("settings-extensions.unavailable"),
    authSummary,
    primarySync ? ago(primarySync) : "",
    noConfiguration ? t("settings-integrations.no_config_inline") : "",
  ].filter(Boolean);

  const status = projection ? (
    <>
      <ProjectedStatus projection={projection} channel={channelCtl.detail} />
      {noConfiguration && (
        <span className="truncate">· {t("settings-integrations.no_config_inline")}</span>
      )}
    </>
  ) : (
    <>
      <span aria-hidden className={cx("size-1.5 shrink-0 rounded-full", EXT_DOT[extensionTone(p)])} />
      <span className="truncate">{heroStatusParts.join(" · ")}</span>
      <LastChannelEvent detail={channelCtl.detail} />
    </>
  );

  // L1 Hero top-right master enable switch (promoted out of the bottom L4 lifecycle slot).
  const heroControl = showLifecycle && p ? (
    <Switch
      on={p.enabled ?? true}
      onChange={(on) => (!on && p.pack_members_follow && p.pack_on?.length ? setPackOff(true) : void toggle(on))}
      disabled={blocked || !editableLifecycle}
      label={t("settings-extensions.enable")}
      title={offline ? t("settings-extensions.manager_offline") : editableLifecycle ? enableFooter(p, memberNames) : undefined}
    />
  ) : undefined;

  const setupGuide = hasSetupGuideSteps(p?.setup_guide) ? p.setup_guide : null;
  const hasHeroBody = Boolean(p?.description || (p && runNote(p)) || setupGuide);
  const headerBody = hasHeroBody ? (
    <>
      {p?.description && <p className="text-meta leading-relaxed text-ink-2">{p.description}</p>}
      {p && runNote(p) && <p className="text-submeta text-ink-3">{runNote(p)}</p>}
      {setupGuide && (
        <div className="mt-1 flex flex-wrap items-center gap-2">
          <SetupGuideButton onClick={() => setSetupGuideOpen(true)} />
        </div>
      )}
    </>
  ) : undefined;

  const showChannelTest = Boolean(p && p.enabled !== false && canTestChannel(channelCtl.detail));
  const channelReplyOnly = Boolean(channelCtl.detail?.capabilities.reply_only);
  const heroHasErrors = Boolean(p?.error || error);
  const heroNeedsSetup = Boolean(p?.needs_setup?.length);
  const heroDisabled = Boolean(p && p.enabled === false);

  const heroActionTone: "neutral" | "caution" | "danger" =
    heroHasErrors ? "danger" : (heroNeedsSetup || showHeroAuthAction) ? "caution" : "neutral";

  const heroActionStrip = (heroHasErrors || heroNeedsSetup || showHeroAuthAction || heroDisabled || showChannelTest) ? (
    <>
      {p?.error && <p className="text-label break-words text-red select-text">{p.error}</p>}
      {error && <p className="text-label break-words text-red select-text">{t("settings-extensions.detail_error", { error })}</p>}
      {!!p?.needs_setup?.length && (
        <div className="flex flex-wrap items-center justify-between gap-2" data-extension-needs-setup>
          <span className="min-w-0 flex-1 text-label text-orange">
            {t("settings-extensions.needs_setup", { items: formatList(p.needs_setup, NARROW_LIST) })}
          </span>
          {setupTarget && (
            <Button tone="accent" size="sm" icon="key" className="touch-hit whitespace-nowrap" onClick={() => setSecret(setupTarget)}>
              {setupTarget.title}
            </Button>
          )}
        </div>
      )}
      {showHeroAuthAction && p?.auth && (
        <div className="flex flex-wrap items-center justify-between gap-2" data-extension-hero-auth>
          <span className="min-w-0 flex-1 text-label text-orange">{authStateText(p.auth)}</span>
          <Button tone={heroNeedsSetup && setupTarget ? "secondary" : "accent"} size="sm" icon="key" className="touch-hit whitespace-nowrap" onClick={() => setHeroSignInOpen(true)}>
            {signInLabel(p.auth)}
          </Button>
        </div>
      )}
      {heroDisabled && p && (
        <p className="text-label leading-relaxed text-ink-2" data-extension-disabled-notice>
          {p.pack_members_follow && p.pack_off?.length ? enableFooter(p, memberNames) : t("settings-integrations.extension_disabled_notice")}
        </p>
      )}
      {showChannelTest && (
        <div className="flex flex-col gap-1.5" data-channel-hero-test>
          <div className="flex justify-end">
            <Button
              tone="secondary"
              size="sm"
              icon={channelReplyOnly ? "check" : "send"}
              className="whitespace-nowrap"
              busy={channelCtl.busy === "test"}
              disabled={!!channelCtl.busy && channelCtl.busy !== "test"}
              onClick={() => void channelCtl.runTest()}
            >
              {channelReplyOnly ? t("settings-channels.check_connection") : t("settings-channels.send_test")}
            </Button>
          </div>
          {channelCtl.testFeedback && (
            <p
              role={channelCtl.testFeedback.tone === "error" ? "alert" : "status"}
              className={cx("text-right text-submeta break-words", channelCtl.testFeedback.tone === "error" ? "text-red" : "text-ink-2")}
            >
              {channelCtl.testFeedback.text}
            </p>
          )}
        </div>
      )}
    </>
  ) : undefined;

  const isBuiltinExtension = p?.source === "builtin";
  const readOnlyNotice = p && !editable
    ? t(p.read_only || p.source === "hub.json" ? "settings-extensions.read_only" : "settings-extensions.externally_managed")
    : undefined;
  const readOnlyAction = p && !editable && (p.read_only || p.source === "hub.json") ? (
    <Button tone="secondary" size="sm" icon="external" href={binding.client.adminUrl("extensions")}>
      {t("settings-integrations.open_admin")}
    </Button>
  ) : undefined;

  const banner = (
    <>
      {!p && !error && (
        <Group><div className="px-4 py-3"><Loading /></div></Group>
      )}
      {p && fieldErrors[""] && (
        <p role="alert" className="mb-4 rounded-control bg-red-tint px-3 py-2 text-label break-words text-red">
          {t("settings-extensions.not_saved", { error: fieldErrors[""] })}
        </p>
      )}
    </>
  );

  // Deduplicate redundant group headings when a section holds a single homogeneous card.
  const connectionBlockCount =
    (showInlineAuth ? 1 : 0) +
    (hasVisibleConnectorConn ? connectors.length : 0) +
    (channelId && hasBinding(channelCtl.detail) ? 1 : 0) +
    (editable && sections.connection.length > 0 ? 1 : 0) +
    (hasConnectionSecrets ? 1 : 0) +
    (isGitHub ? 1 : 0);
  const channelBlockCount =
    (channelId || independentChannel ? 1 : 0) +
    (editable && sections.channel.length > 0 ? 1 : 0) +
    (hasChannelSecrets ? 1 : 0);
  const inboxBlockCount =
    inboxConnectors.length +
    (showSubscriptions ? 1 : 0) +
    (externalProviders.length > 0 ? 1 : 0) +
    (editable && sections.inbox.length > 0 ? 1 : 0) +
    (hasInboxSecrets ? 1 : 0) +
    (showKnowledgeScope ? 1 : 0);

  const hasAdvanced = Boolean((editable && sections.advanced.length > 0) || hasAdvancedSecrets);
  const advancedCount = (editable ? sections.advanced.length : 0) + secretSections.advanced.length;
  const hasExtensionSettings = Boolean(
    p && (
      (uiPages.length > 0 && onPage) ||
      (editable && sections.general.length > 0) ||
      hasGeneralSecrets ||
      hasAdvanced
    ),
  );

  // Tool extensions with uiPages (and no auth/channel/connection ahead) promote their workbench & core settings to top of L2.
  const promoteToolWorkspace = Boolean(uiPages.length > 0 && onPage && !hasConnectionSection && !hasChannelSection);
  const slotOrder: readonly IntegrationOrderedSlot[] | undefined = promoteToolWorkspace
    ? ["extensionSettings", "inbox", "externalSources", "connection", "channel"]
    : undefined;

  // L4 maintenance summaries and alert flags.
  const sandbox = p?.sandbox;
  const sandboxDenied = sandbox?.egress?.denied ?? 0;
  const sandboxBlocked = Boolean(sandbox && (sandboxDenied > 0 || sandbox.egress?.last_denied));
  const sandboxWarning = Boolean(sandbox && (sandboxBlocked || (sandbox.enabled && !sandbox.active)));
  const sandboxSummary = sandbox
    ? sandbox.egress
      ? `${sandboxState(sandbox)} · ${sandboxBlocked ? t("settings-extensions.sandbox_blocked_count", { count: sandboxDenied || 1 }) : t("settings-integrations.sandbox_no_blocks")}`
      : sandboxState(sandbox)
    : undefined;

  const effectiveUpgrade = p?.upgrade ?? detectedUpgrade;
  const updatesSummary = p ? [
    p.version ? `v${p.version}` : "",
    p.auto_upgrade_paused
      ? t("settings-integrations.updates_paused")
      : p.auto_upgrade
        ? t("settings-integrations.updates_auto_on")
        : automatic
          ? t("settings-integrations.updates_auto_off")
          : "",
  ].filter(Boolean).join(" · ") : "";

  const aboutSummary = p ? [
    p.version ? `v${p.version}` : "",
    isBuiltinExtension ? t("settings-integrations.builtin_badge") : "",
    p.permissions?.length ? t("settings-integrations.permissions_count", { count: p.permissions.length }) : "",
  ].filter(Boolean).join(" · ") : "";

  // Collect all destructive / account-leaving actions into L4 DangerZone.
  const canAuthLogout = Boolean(showAuth && p?.auth && canSignOut(p.auth) && p.enabled !== false);
  const canChannelUnbind = Boolean(
    channelCtl.detail && !channelCtl.detail.read_only && channelCtl.detail.source !== "market" && isBound(channelCtl.detail),
  );
  const editableConnectors = connectors.filter((c) => c.id !== "imessage" && (!projection ||
    projectedConnections.some((section) => section.ref.id === c.id && editableSection(section))));
  const logoutConnectors = showAuth ? [] : editableConnectors.filter((c) => signsInHere(c) && (isSignedIn(c) || !!c.via));
  const dataConnectors = editableConnectors.filter((c) => storesData(c));
  const archiveConnectors = editableConnectors.filter((c) => c.archive !== undefined);
  const showUninstall = Boolean(
    showLifecycle && p && !isBuiltinExtension && (
      uninstallable || (allowLifecycle && p.source === "installed" && !p.attached && !p.read_only && !!marketOf(p.origin))
    ),
  );
  const showDangerZone = Boolean(
    canAuthLogout ||
    canChannelUnbind ||
    logoutConnectors.length > 0 ||
    dataConnectors.length > 0 ||
    archiveConnectors.length > 0 ||
    showUninstall,
  );

  const runDangerAction = async () => {
    if (!dangerAction || !p) return;
    setDangerBusy(true);
    try {
      switch (dangerAction.kind) {
        case "authLogout": {
          const next = await authLogout(p.id, binding.client);
          authChanged(next);
          toast(t("settings-extensionauth.signed_out"), "ok");
          setDangerAction(null);
          break;
        }
        case "channelUnbind": {
          const ok = await channelCtl.unbind();
          if (ok) {
            toast(t("settings-channels.unbound"), "ok");
            setDangerAction(null);
          }
          break;
        }
        case "connectorLogout": {
          await connectorLogout(dangerAction.connector.id, binding.client);
          await loadConnectors({ fresh: true });
          setDangerAction(null);
          break;
        }
        case "deleteData": {
          const res = await deleteConnectorData(dangerAction.connector.id, binding.client);
          setDangerNotice(deletedLine(res as object));
          await loadConnectors({ fresh: true });
          setDangerAction(null);
          break;
        }
        case "deleteArchive": {
          const res = await deleteConnectorArchive(dangerAction.connector.id, binding.client);
          setDangerNotice(deletedLine(res as object, false));
          await loadConnectors({ fresh: true });
          setDangerAction(null);
          break;
        }
      }
    } catch (e) {
      if (!isAbort(e)) {
        toast(
          dangerAction.kind === "authLogout"
            ? t("settings-extensionauth.sign_out_failed", { error: errorText(e) })
            : errorText(e),
          "error",
        );
      }
    } finally {
      setDangerBusy(false);
    }
  };

  const renderSecretRow = (s: ExtensionSecret) => (
    <Row
      key={s.name}
      label={
        <span className="flex items-center gap-2">
          <Icon name="key" size={13} className="shrink-0 text-ink-3" />
          {s.title}
        </span>
      }
      hint={s.reference ? s.reference.title || s.reference.reference : s.description}
      onClick={() => setSecret(s)}
    >
      <span className={cx(!s.set && s.required && "text-orange")}>{secretState(s)}</span>
    </Row>
  );

  const hasExternalSourcesSlot = externalProviders.length > 0 || Boolean(channelId && channelCtl.detail);

  const slots: IntegrationDetailSlots = p ? {
    connection: hasConnectionSection ? (
      <>
        {showInlineAuth && p.auth && (
          <AuthGroup
            id={p.id}
            client={binding.client}
            auth={p.auth}
            enabled={p.enabled ?? true}
            start={false}
            onChange={authChanged}
            hideHeader={connectionBlockCount === 1}
            hideSignOut
          />
        )}
        {connectorError && (
          <ConnectorReadError error={connectorError} onRetry={() => void loadConnectors({ fresh: true })} loading={connectorsLoading} />
        )}
        {connectors.map((c) => (
          <ConnectorConnectionBlock
            manager={manager}
            key={`${c.manager ?? ""}:${c.id}`}
            connector={c}
            reload={() => loadConnectors({ fresh: true })}
            loading={connectorsLoading}
            showStatusCard={!showAuth}
            hideStatusHeader={connectionBlockCount === 1 && !connectorError}
            authManagedByHost={showAuth}
            hostHasAuth={Boolean(p.auth)}
            hostExtensionSource={p.source}
            hostReadOnly={p.read_only}
            hideDanger
            hideSignIn={showHeroAuthAction}
            readOnly={!!projection && !projectedConnections.some((section) => section.ref.id === c.id && editableSection(section))}
          />
        ))}
        {channelId && <ChannelBindingBlock key={channelCtl.resourceKey} ctl={channelCtl} hideUnbind hideHeader={connectionBlockCount === 1} />}
        {editable && sections.connection.length > 0 && (
          <SectionFieldGroups
            fields={sections.connection}
            title={connectionBlockCount > 1 ? t("settings-integrations.connection_fields_title") : undefined}
            footer={saveFooter(sections.connection)}
            fieldProps={sharedFieldProps}
          />
        )}
        {hasConnectionSecrets && (
          <Group
            anchor="extension-connection-secrets"
            title={connectionBlockCount > 1 ? connectionSecretsTitle : undefined}
            footer={t("settings-extensions.secrets_footer")}
          >
            {secretSections.connection.map(renderSecretRow)}
          </Group>
        )}
        {isGitHub && <SavedRepositoriesShortcut manager={manager} onSettings={onSettings} />}
      </>
    ) : undefined,

    channel: hasChannelSection ? (
      <>
        {onOpenChannel && channelIds.length > 1 && channelIds.filter((cid) => cid !== channelId).map((cid) => (
          <ChannelLink key={cid} id={cid} manager={binding.client.managerId} onOpen={() => onOpenChannel(cid, binding.client.managerId)} />
        ))}
        {(channelId || independentChannel) && (
          <ChannelDeliveryBlock
            key={channelCtl.resourceKey}
            ctl={channelCtl}
            target={target}
            enable={channelEnable}
            cardTitle={channelBlockCount > 1 ? t("settings-integrations.channel_routing_card_title") : undefined}
            onSettings={onSettings && ((url) => onSettings(url, manager))}
          />
        )}
        {editable && sections.channel.length > 0 && (
          <SectionFieldGroups
            fields={sections.channel}
            title={channelBlockCount > 1 ? t("settings-integrations.channel_fields_title") : undefined}
            footer={saveFooter(sections.channel)}
            fieldProps={sharedFieldProps}
          />
        )}
        {hasChannelSecrets && (
          <Group
            anchor="extension-channel-secrets"
            title={channelBlockCount > 1 ? t("settings-extensions.secrets_title") : undefined}
            footer={t("settings-extensions.secrets_footer")}
          >
            {secretSections.channel.map(renderSecretRow)}
          </Group>
        )}
      </>
    ) : undefined,

    inbox: hasInboxSection ? (
      <>
        {messages.ai !== undefined && (
          <Group anchor="imessage-inbox-handling" footer={imessageAIFooter(messages.ai)}>
            <IMessageSettingsRow messages={messages} />
          </Group>
        )}
        {inboxConnectors.map((c) => (
          <ConnectorInboxBlock
            manager={manager}
            key={`${c.manager ?? ""}:${c.id}`}
            connector={c}
            reload={loadConnectors}
            onSaved={onSaved}
            hideDelete
          />
        ))}
        {showSubscriptions && (
          <IntegrationSubscriptions
            counts={subscriptions}
            scope={{ ext: p.id }}
            onOpen={onOpenSources ? (st) => onOpenSources(st, manager) : undefined}
          />
        )}
        {externalProviders.length > 0 && (
          <PolicySummaryGroup
            manager={effectiveManager}
            anchor="extension-source-policy"
            footer={t("settings-extensions.source_defaults_hint")}
            items={externalProviders.map((provider) => ({
              externalRef: { provider },
              fixedProvider: provider,
              label: externalProviders.length > 1 ? `${t("settings-extensions.source_defaults_title")} · ${provider}` : t("settings-extensions.source_defaults_title"),
              icon: "sliders",
            }))}
          />
        )}
        {editable && sections.inbox.length > 0 && (
          <SectionFieldGroups
            fields={sections.inbox}
            title={inboxBlockCount > 1 ? t("settings-integrations.inbox_fields_title") : undefined}
            footer={saveFooter(sections.inbox)}
            fieldProps={sharedFieldProps}
          />
        )}
        {hasInboxSecrets && (
          <Group
            anchor="extension-inbox-secrets"
            title={inboxBlockCount > 1 ? t("settings-extensions.secrets_title") : undefined}
            footer={t("settings-extensions.secrets_footer")}
          >
            {secretSections.inbox.map(renderSecretRow)}
          </Group>
        )}
        {showKnowledgeScope && <KnowledgeScopeShortcut manager={manager} onSettings={onSettings} />}
      </>
    ) : undefined,

    externalSources: hasExternalSourcesSlot ? (
      <>
        {!hasInboxSection && externalProviders.length > 0 && (
          <PolicySummaryGroup
            manager={effectiveManager}
            anchor="extension-source-policy"
            footer={t("settings-extensions.source_defaults_hint")}
            items={externalProviders.map((provider) => ({
              externalRef: { provider },
              fixedProvider: provider,
              label: externalProviders.length > 1 ? `${t("settings-extensions.source_defaults_title")} · ${provider}` : t("settings-extensions.source_defaults_title"),
              icon: "sliders",
            }))}
          />
        )}
        {externalProviders.map((provider) => (
          <ExtensionConnectedWork key={provider} manager={effectiveManager} provider={provider} />
        ))}
        {channelId && <ChannelActivityDisclosure detail={channelCtl.detail} />}
      </>
    ) : undefined,

    extensionSettings: hasExtensionSettings ? (
      <>
        {uiPages.length > 0 && onPage && (
          <Group anchor="extension-ui-pages" title={t("settings-extensions.pages_title")} footer={t("settings-extensions.pages_footer")}>
            {uiPages.map((u) => (
              <Row
                key={u.id}
                label={
                  <span className="flex items-center gap-2">
                    <Icon name="layers" size={13} className="shrink-0 text-ink-3" />
                    {u.title || u.id}
                  </span>
                }
                onClick={() => onPage(p.id, u.id, manager)}
              />
            ))}
          </Group>
        )}
        {editable && sections.general.length > 0 && (
          <SectionFieldGroups
            fields={sections.general}
            title={uiPages.length > 0 ? t("settings-integrations.core_settings_title") : undefined}
            footer={saveFooter(sections.general)}
            fieldProps={sharedFieldProps}
          />
        )}
        {hasGeneralSecrets && (
          <Group
            anchor="extension-general-secrets"
            title={t("settings-extensions.secrets_title")}
            footer={t("settings-extensions.secrets_footer")}
          >
            {secretSections.general.map(renderSecretRow)}
          </Group>
        )}
        {hasAdvanced && (
          <div data-integration-advanced>
            <Group>
              <DisclosureRow
                icon="sliders"
                anchor="advanced"
                title={t("settings-integrations.advanced_title")}
                summary={t("settings-integrations.advanced_count", { count: advancedCount })}
                open={advancedOpen}
                onToggle={setAdvancedOpen}
                tone={advancedError ? "danger" : "default"}
                lazy
              >
                <div className="divide-y divide-line">
                  {editable && sections.advanced.length > 0 && (
                    <SectionFieldGroups
                      fields={sections.advanced}
                      footer={saveFooter(sections.advanced)}
                      embedded
                      fieldProps={sharedFieldProps}
                    />
                  )}
                  {hasAdvancedSecrets && (
                    <div className="divide-y divide-line" data-extension-advanced-secrets>
                      <div className="px-4 pt-2.5 pb-1 text-label font-medium text-ink-3">
                        {t("settings-extensions.secrets_title")}
                      </div>
                      {secretSections.advanced.map(renderSecretRow)}
                      <SettingsHint>{t("settings-extensions.secrets_footer")}</SettingsHint>
                    </div>
                  )}
                </div>
              </DisclosureRow>
            </Group>
          </div>
        )}
      </>
    ) : undefined,

    informationAccess: showInfoAccess ? (
      <ExtensionInfoAccess
        client={binding.client}
        extension={id}
        editable={editable && !offline && (!infoAccess || editableSection(infoAccess))}
        disclosure
      />
    ) : undefined,

    lifecycle: showLifecycle ? (
      <>
        {sandbox && (
          <DisclosureRow
            icon={sandbox.enabled ? "lock" : "unlock"}
            anchor="sandbox"
            title={t("settings-extensions.sandbox_title")}
            summary={sandboxSummary}
            badge={sandboxBlocked ? (
              <Pill tone="orange">{t("settings-extensions.sandbox_blocked_count", { count: sandboxDenied || 1 })}</Pill>
            ) : undefined}
            tone={sandboxWarning ? "caution" : sandbox.active ? "positive" : "default"}
            autoOpen={sandboxWarning}
          >
            <SandboxGroup s={sandbox} id={p.id} name={p.name} assistantId={binding.client.managerId} embedded />
          </DisclosureRow>
        )}

        {!isBuiltinExtension && (
          <DisclosureRow
            icon="download"
            anchor="updates"
            title={t("settings-extensions.upgrade_title")}
            summary={updatesSummary || undefined}
            badge={effectiveUpgrade ? (
              <Pill tone={effectiveUpgrade.state === "needs_permission" ? "orange" : "green"}>
                {t("settings-integrations.updates_available_badge", { version: effectiveUpgrade.to })}
              </Pill>
            ) : undefined}
            tone={effectiveUpgrade ? (effectiveUpgrade.state === "needs_permission" ? "caution" : "positive") : "default"}
            autoOpen={Boolean(effectiveUpgrade)}
          >
            <ExtensionUpdatesGroup
              d={p}
              manager={manager}
              busy={blocked}
              market={market}
              canCheck={marketManaged && !offline && !marketRemoved}
              automatic={automatic}
              reason={noUpdates}
              onToggle={(on) => void toggleAutoUpgrade(on)}
              onUpgrade={(m, extId) => onUpgrade?.(m, extId, manager)}
              onChecked={reload}
              embedded
              onUpgradeDetected={setDetectedUpgrade}
            />
          </DisclosureRow>
        )}

        {!!p.contributions?.length && (
          <DisclosureRow
            icon="sliders"
            anchor="contributions"
            title={t("settings-extensions.contributions_title")}
            summary={t("settings-integrations.contributions_summary", {
              on: p.contributions.filter((c) => c.enabled).length,
              count: p.contributions.length,
            })}
          >
            <div className="divide-y divide-line">
              {p.contributions.map((c) => (
                <Row
                  key={`${c.point}/${c.id}`}
                  label={c.title || c.id}
                  hint={`${pointText(c.point)} · ${c.id}${c.via === "connector" ? t("settings-extensions.via_connector") : c.via === "config" ? t("settings-extensions.via_config") : ""}`}
                >
                  <Switch
                    label={c.title || c.id}
                    on={c.enabled}
                    disabled={!editableLifecycle || toggling || offline || !c.can_disable}
                    onChange={(on) => void toggleContribution(c, on)}
                  />
                </Row>
              ))}
              <SettingsHint>{t("settings-extensions.contributions_footer")}</SettingsHint>
            </div>
          </DisclosureRow>
        )}

        {!!p.depends?.length && (() => {
          const badDeps = p.depends.filter((d) => d.state !== "ok").length;
          return (
            <DisclosureRow
              icon="link"
              anchor="depends"
              title={t("settings-extensions.depends_title")}
              summary={badDeps
                ? t("settings-integrations.depends_summary_issue", { count: badDeps })
                : t("settings-integrations.depends_summary_ok", { count: p.depends.length })}
              tone={badDeps ? "caution" : "default"}
              autoOpen={badDeps > 0}
            >
              <div className="divide-y divide-line">
                {p.depends.map((d) => (
                  <Row key={d.id} label={d.name || d.id} hint={d.version}>
                    <span className={cx(d.state !== "ok" && "text-orange")}>{dependencyText(d)}</span>
                  </Row>
                ))}
                <SettingsHint>{t("settings-extensions.depends_footer")}</SettingsHint>
              </div>
            </DisclosureRow>
          );
        })()}

        {!!p.extension_pack?.length && (
          <DisclosureRow
            icon="layers"
            anchor="pack"
            title={t("settings-extensions.pack_title")}
            summary={t("settings-integrations.count", { count: p.extension_pack.length })}
          >
            <div data-pack-members className="divide-y divide-line">
              {p.extension_pack.map((m) => <PackMemberRow key={m.id} member={m} name={memberNames[m.id]} mono />)}
              <SettingsHint>{t("settings-extensions.pack_footer")}</SettingsHint>
            </div>
          </DisclosureRow>
        )}

        {(!!p.secret_users?.length || !!p.handoff_rules?.length) && (
          <DisclosureRow
            icon="key"
            anchor="secret-provider"
            title={t("settings-extensions.users_title")}
            summary={t("settings-integrations.count", { count: (p.secret_users?.length ?? 0) + (p.handoff_rules?.length ?? 0) })}
          >
            <SecretProviderGroups
              extension={id}
              users={p.secret_users}
              rules={p.handoff_rules}
              editable={editableLifecycle}
              mutate={mutate}
              embedded
            />
          </DisclosureRow>
        )}

        <DisclosureRow
          icon="info"
          anchor="about"
          title={t("settings-integrations.about_and_permissions")}
          summary={aboutSummary || undefined}
        >
          <div className="divide-y divide-line">
            <ExtensionInformationGroup d={p} embedded builtinUpdateNote={isBuiltinExtension} />
            {!p.contributions?.length && p.contributes && Object.keys(p.contributes).length > 0 && (
              <div className="divide-y divide-line">
                <div className="px-4 pt-2.5 pb-1 text-label font-medium text-ink-3">{t("settings-extensions.provides_title")}</div>
                {Object.keys(p.contributes).sort().map((point) => (
                  <Row key={point} label={pointText(point)} mono>
                    <span className="truncate">{formatList(p.contributes?.[point] ?? [], NARROW_LIST)}</span>
                  </Row>
                ))}
              </div>
            )}
            {!!p.permissions?.length && (
              <div className="divide-y divide-line">
                <div className="px-4 pt-2.5 pb-1 text-label font-medium text-ink-3">{t("settings-extensions.permissions_title")}</div>
                {p.permissions.map((perm) => (
                  <div key={perm.key} className="px-4 py-2.5">
                    <div className="text-meta text-ink">{permissionTitle(perm)}</div>
                    {permissionDetail(perm) && <div className="mt-0.5 text-submeta leading-snug text-ink-3">{permissionDetail(perm)}</div>}
                  </div>
                ))}
                <SettingsHint>{t("settings-extensions.permissions_footer")}</SettingsHint>
              </div>
            )}
          </div>
        </DisclosureRow>
      </>
    ) : undefined,

    danger: showDangerZone || messages.ai !== undefined ? (<>
      {messages.ai !== undefined && <IMessageDangerZone messages={messages} />}
      {showDangerZone && (
      <DangerZone
        title={t("settings-integrations.danger_account_data_title")}
        footer={dangerNotice || (showUninstall ? (uninstallable && !offline ? t("settings-extensions.market_installed_footer") : noUninstall) : undefined)}
      >
        {canAuthLogout && p.auth && (
          <Row label={t("settings-extensionauth.sign_out")} hint={p.auth.account}>
            <Button tone="quiet" size="sm" icon="logout" className="whitespace-nowrap text-red" disabled={blocked} onClick={() => setDangerAction({ kind: "authLogout" })}>
              {t("settings-extensionauth.sign_out")}
            </Button>
          </Row>
        )}
        {logoutConnectors.map((c) => (
          <Row key={`logout:${c.id}`} label={t("settings-hubconnector.sign_out")} hint={logoutConnectors.length > 1 ? c.name : c.account}>
            <Button tone="quiet" size="sm" icon="logout" className="whitespace-nowrap text-red" disabled={blocked} onClick={() => setDangerAction({ kind: "connectorLogout", connector: c })}>
              {t("settings-hubconnector.sign_out")}
            </Button>
          </Row>
        ))}
        {canChannelUnbind && channelCtl.detail && (
          <Row label={t("settings-channels.unbind")} hint={channelCtl.detail.account?.name}>
            <Button tone="quiet" size="sm" icon="logout" className="whitespace-nowrap text-red" disabled={blocked || !!channelCtl.busy} onClick={() => setDangerAction({ kind: "channelUnbind" })}>
              {t("settings-channels.unbind")}
            </Button>
          </Row>
        )}
        {dataConnectors.map((c) => (
          <Row key={`data:${c.id}`} label={t("settings-hubconnector.delete_data")} hint={dataConnectors.length > 1 ? c.name : undefined}>
            <Button tone="quiet" size="sm" className="whitespace-nowrap text-red" disabled={blocked} onClick={() => setDangerAction({ kind: "deleteData", connector: c })}>
              {t("settings-hubconnector.delete")}
            </Button>
          </Row>
        ))}
        {archiveConnectors.map((c) => (
          <Row key={`archive:${c.id}`} label={t("settings-hubconnector.delete_archive")} hint={archiveConnectors.length > 1 ? c.name : undefined}>
            <Button tone="quiet" size="sm" className="whitespace-nowrap text-red" disabled={blocked} onClick={() => setDangerAction({ kind: "deleteArchive", connector: c })}>
              {t("settings-hubconnector.delete")}
            </Button>
          </Row>
        ))}
        {showUninstall && (
          <Row label={t("settings-extensions.uninstall")}>
            <Button tone="danger" icon="trash" className="touch-hit whitespace-nowrap" disabled={blocked || !uninstallable} onClick={() => setRemoving(true)}>
              {t("settings-extensions.uninstall")}
            </Button>
          </Row>
        )}
      </DangerZone>
      )}
    </>) : undefined,
  } : {};

  const footer = p && showSaveBar ? (
    <div ref={saveBar} className="sticky bottom-0 z-10 flow-root bg-canvas [&>section]:mb-0">
      <Group anchor="integration-save-bar">
        {checkFailed && <SettingsHint alert>{t("settings-extensions.not_saved", { error: checkFailed })}</SettingsHint>}
        {fieldErrors[""] && fieldErrors[""] !== checkFailed && (
          <SettingsHint alert>{t("settings-extensions.not_saved", { error: fieldErrors[""] })}</SettingsHint>
        )}
        <Row label={v2SaveBarLabel || t("settings-extensions.unsaved")}>
          <Button className="min-h-11" tone="quiet" onClick={revert} disabled={saving}>{t("settings-extensions.revert")}</Button>
          <Button className="min-h-11" tone="accent" busy={saving} disabled={!canSave || !editableConfig || offline} onClick={() => void save()}>{t("common.save")}</Button>
        </Row>
      </Group>
    </div>
  ) : undefined;

  const dangerDialogCopy = dangerAction
    ? dangerAction.kind === "authLogout"
      ? {
          title: t("settings-extensionauth.sign_out"),
          body: t("settings-hubconnector.sign_out_title", { name: p?.name || name || id }),
          action: t("settings-extensionauth.sign_out"),
        }
      : dangerAction.kind === "channelUnbind" && channelCtl.detail
        ? {
            title: t("settings-channels.unbind_title", { name: channelCtl.detail.name }),
            body: t("settings-channels.unbind_body", { name: channelCtl.detail.name }),
            action: t("settings-channels.unbind"),
          }
        : dangerAction.kind === "connectorLogout"
          ? {
              title: t("settings-hubconnector.sign_out_title", { name: dangerAction.connector.name }),
              body: logoutMessage(dangerAction.connector),
              action: t("settings-hubconnector.sign_out"),
            }
          : dangerAction.kind === "deleteData"
            ? {
                title: t("settings-hubconnector.delete_data_title", { name: dangerAction.connector.name }),
                body: t("settings-hubconnector.delete_data_message", { name: dangerAction.connector.name }),
                action: t("settings-hubconnector.delete"),
              }
            : dangerAction.kind === "deleteArchive"
              ? {
                  title: t("settings-hubconnector.delete_archive_title", { name: dangerAction.connector.name }),
                  body: t("settings-hubconnector.delete_archive_message", { name: dangerAction.connector.name }),
                  action: t("settings-hubconnector.delete"),
                }
              : null
    : null;

  const dialogs = (
    <>
      {heroSignInOpen && p?.auth && (
        <SignInDialog
          id={p.id}
          client={binding.client}
          title={p.auth.title}
          flows={p.auth.flows}
          onClose={() => setHeroSignInOpen(false)}
          onDone={() => authChanged()}
        />
      )}
      {dangerDialogCopy && (
        <Dialog
          open
          onClose={() => !dangerBusy && setDangerAction(null)}
          title={dangerDialogCopy.title}
          width={420}
          footer={
            <>
              <Button tone="quiet" disabled={dangerBusy} onClick={() => setDangerAction(null)}>{t("common.cancel")}</Button>
              <Button tone="danger" busy={dangerBusy} onClick={() => void runDangerAction()}>{dangerDialogCopy.action}</Button>
            </>
          }
        >
          <p className="text-meta leading-relaxed text-ink-2">{dangerDialogCopy.body}</p>
        </Dialog>
      )}
      {removing && p && (!projection || uninstallable) && (
        <UninstallDialog
          id={p.id}
          name={p.name}
          version={p.version}
          pack={p.extension_pack}
          client={binding.client}
          onClose={() => setRemoving(false)}
          onDone={exit}
        />
      )}
      {packOff && p && !dependents && (
        <Dialog
          open
          title={t("settings-extensions.disable_pack_title", { name: p.name })}
          onClose={() => !toggling && setPackOff(false)}
          footer={
            <>
              <Button tone="quiet" disabled={toggling} onClick={() => setPackOff(false)}>{t("common.cancel")}</Button>
              <Button tone="danger" busy={toggling} onClick={() => void toggle(false)}>{t("settings-extensions.disable_all")}</Button>
            </>
          }
        >
          <p className="text-ink-2">
            {t("settings-extensions.disable_pack_body", {
              names: (p.pack_on ?? []).map((m) => m.name || m.id).join(t("settings-extensionmarket.list_separator")),
            })}
          </p>
        </Dialog>
      )}
      {dependents && p && (
        <Dialog
          open
          title={t("settings-extensions.disable_dependents_title", { name: p.name })}
          onClose={() => !toggling && setDependents(null)}
          footer={
            <>
              <Button tone="quiet" disabled={toggling} onClick={() => setDependents(null)}>{t("common.cancel")}</Button>
              <Button tone="danger" busy={toggling} onClick={() => void toggle(false, true)}>{t("settings-extensions.disable_all")}</Button>
            </>
          }
        >
          <p className="text-ink-2">
            {t("settings-extensions.dependents_body", { names: formatList(dependents.map((d) => d.name), NARROW_LIST) })}
          </p>
        </Dialog>
      )}
      {secret && (
        <SecretDialog
          extension={id}
          secret={secret.list && secret.entry_title ? { ...secret, title: `${secret.entry_title} · ${secret.title}` } : secret}
          onClose={() => setSecret(null)}
          mutate={mutate}
        />
      )}
      {setupGuide && (
        <ExtensionSetupGuideDialog
          open={setupGuideOpen}
          guide={setupGuide}
          onClose={() => setSetupGuideOpen(false)}
        />
      )}
    </>
  );

  return (
    <IntegrationDetailShell
      id={id}
      kind="extension"
      resourceKey={resourceKey}
      manager={manager}
      onBack={back}
      onSwitchAssistant={onSwitchAssistant}
      onRefresh={refreshAll}
      refreshDisabled={loading || channelCtl.loading || connectorsLoading || projection?.loading}
      mark={
        <ExtensionLogo
          url={p?.icon_url}
          manager={manager ?? ""}
          iconSize={20}
          className={cx("flex size-11 shrink-0 items-center justify-center rounded-card", EXT_TILE[extensionTone(p)])}
        />
      }
      title={name}
      badge={originBadgeLabel(projection?.detail.item.origin, "extension", { builtinExtension: isBuiltinExtension })}
      status={status}
      headerLoading={loading && !p}
      headerBody={headerBody}
      heroControl={heroControl}
      heroActionStrip={heroActionStrip}
      heroActionTone={heroActionTone}
      readOnlyNotice={readOnlyNotice}
      readOnlyAction={readOnlyAction}
      projection={projection}
      banner={banner}
      slots={slots}
      slotOrder={slotOrder}
      footer={footer}
      dialogs={dialogs}
    />
  );
}
