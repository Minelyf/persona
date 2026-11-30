// @vitest-environment jsdom
// Unit & component tests for ConnectorSection's explicit host-auth contract (#17803).
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../../i18n";
import type { HubConnector } from "../../../lib/connectors";
import { ConnectorConnectionBlock, showHubSideNote } from "./ConnectorSection";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const HUB_CONFIGURED_CONNECTOR: HubConnector = {
  id: "storefront",
  name: "Storefront",
  status: "not_signed_in",
  via: "manager.json",
  enabled: true,
  capabilities: ["read"],
  config_source: "hub_config",
  auth_mode: "account",
};

const ACCOUNTLESS_EXTENSION_CONNECTOR: HubConnector = {
  id: "publiccatalog",
  name: "Public Catalog",
  status: "ok",
  via: "publiccatalog",
  enabled: true,
  capabilities: ["status", "tools"],
  config_source: "extension",
  auth_mode: "none",
};

describe("showHubSideNote", () => {
  it("shows hub_side_note for standalone hub-configured connectors without login capability", () => {
    expect(showHubSideNote(HUB_CONFIGURED_CONNECTOR)).toBe(true);
    expect(showHubSideNote(HUB_CONFIGURED_CONNECTOR, false)).toBe(true);
  });

  it("hides hub_side_note when the host integration already manages interactive auth", () => {
    expect(showHubSideNote(HUB_CONFIGURED_CONNECTOR, true)).toBe(false);
  });

  it("hides hub_side_note for UI-managed extensions and accountless connectors", () => {
    expect(showHubSideNote(ACCOUNTLESS_EXTENSION_CONNECTOR)).toBe(false);
    expect(showHubSideNote({ ...ACCOUNTLESS_EXTENSION_CONNECTOR, auth_mode: "account" })).toBe(false);
    expect(showHubSideNote({ ...HUB_CONFIGURED_CONNECTOR, status: "ok", auth_mode: "none" })).toBe(false);
    // Older hub fallback (omitted config_source/auth_mode) with extension host context.
    expect(showHubSideNote({
      id: "publiccatalog",
      name: "Public Catalog",
      status: "not_signed_in",
      enabled: true,
      capabilities: ["read"],
    }, { hostExtensionSource: "installed" })).toBe(false);
  });

  it("hides hub_side_note for iMessage, login-capable connectors, and undescribed connectors", () => {
    expect(showHubSideNote({ ...HUB_CONFIGURED_CONNECTOR, id: "imessage" }, false)).toBe(false);
    expect(showHubSideNote({ ...HUB_CONFIGURED_CONNECTOR, capabilities: ["login", "read"] }, false)).toBe(false);
    expect(showHubSideNote({ ...HUB_CONFIGURED_CONNECTOR, capabilities: [] }, false)).toBe(false);
  });
});

describe("ConnectorConnectionBlock", () => {
  let host: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
  });

  it("renders hub_side_note and signed_in_via for manager.json configured connectors", () => {
    act(() => {
      root.render(
        <ConnectorConnectionBlock
          manager="assistant"
          connector={HUB_CONFIGURED_CONNECTOR}
          reload={vi.fn(async () => {})}
        />,
      );
    });

    expect(host.textContent).toContain(t("settings-integrations.connector_status_title"));
    expect(host.textContent).toContain(t("lib-connectors.state_not_signed_in"));
    expect(host.textContent).toContain(t("settings-hubconnector.signed_in_via"));
    expect(host.textContent).toContain("manager.json");
    expect(host.textContent).toContain(t("settings-hubconnector.hub_side_note"));
  });

  it("suppresses hub_side_note when authManagedByHost is true while keeping the status card and signed_in_via", () => {
    act(() => {
      root.render(
        <ConnectorConnectionBlock
          manager="assistant"
          connector={HUB_CONFIGURED_CONNECTOR}
          reload={vi.fn(async () => {})}
          authManagedByHost
        />,
      );
    });

    expect(host.textContent).toContain(t("settings-integrations.connector_status_title"));
    expect(host.textContent).toContain(t("lib-connectors.state_not_signed_in"));
    expect(host.textContent).toContain(t("settings-hubconnector.signed_in_via"));
    expect(host.textContent).not.toContain(t("settings-hubconnector.hub_side_note"));
  });

  it("hides hub_side_note and uses neutral connection_via label for accountless extensions", () => {
    act(() => {
      root.render(
        <ConnectorConnectionBlock
          manager="assistant"
          connector={ACCOUNTLESS_EXTENSION_CONNECTOR}
          reload={vi.fn(async () => {})}
          hostExtensionSource="installed"
          hostHasAuth={false}
        />,
      );
    });

    expect(host.textContent).toContain("Public Catalog");
    expect(host.textContent).toContain(t("lib-connectors.state_ok"));
    expect(host.textContent).toContain(t("settings-hubconnector.connection_via"));
    expect(host.textContent).toContain("publiccatalog");
    expect(host.textContent).not.toContain(t("settings-hubconnector.signed_in_via"));
    expect(host.textContent).not.toContain(t("settings-hubconnector.hub_side_note"));
  });

  it("falls back cleanly on older hubs omitting config_source and auth_mode", () => {
    const legacyAccountless: HubConnector = {
      id: "publiccatalog",
      name: "Public Catalog",
      status: "ok",
      via: "publiccatalog",
      enabled: true,
      capabilities: ["status", "tools"],
    };
    act(() => {
      root.render(
        <ConnectorConnectionBlock
          manager="assistant"
          connector={legacyAccountless}
          reload={vi.fn(async () => {})}
          hostExtensionSource="installed"
          hostHasAuth={false}
        />,
      );
    });

    expect(host.textContent).toContain(t("settings-hubconnector.connection_via"));
    expect(host.textContent).not.toContain(t("settings-hubconnector.signed_in_via"));
    expect(host.textContent).not.toContain(t("settings-hubconnector.hub_side_note"));
  });

  it("renders starting connectors calmly with no alert, guide, or premature sign-in form", () => {
    const startingConnector: HubConnector = {
      id: "extchat",
      name: "Extension Chat",
      status: "starting",
      error: "Preparing runtime environment, may take a couple of minutes.",
      guide: ["Check logs"],
      enabled: true,
      capabilities: ["status", "login"],
    };
    act(() => {
      root.render(
        <ConnectorConnectionBlock
          manager="assistant"
          connector={startingConnector}
          reload={vi.fn(async () => {})}
        />,
      );
    });

    expect(host.textContent).toContain(t("lib-connectors.state_starting"));
    expect(host.textContent).toContain("Preparing runtime environment, may take a couple of minutes.");
    expect(host.querySelector(".bg-line-strong")).not.toBeNull();
    expect(host.querySelector(".bg-red")).toBeNull();
    expect(host.querySelector(".text-red")).toBeNull();
    expect(host.querySelector('[role="alert"]')).toBeNull();
    expect(host.textContent).not.toContain(t("settings-hubconnector.fix_title"));
    expect(host.textContent).not.toContain("Check logs");
    expect(Array.from(host.querySelectorAll("button")).map((b) => b.textContent?.trim())).not.toContain(t("settings-hubconnector.sign_in"));
    expect(host.textContent).not.toContain(t("lib-connectors.sign_in_footer"));
    expect(host.textContent).not.toContain(t("settings-hubconnector.starting", { name: "Extension Chat" }));
  });
});
