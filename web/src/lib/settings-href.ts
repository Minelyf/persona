// Settings URL and category types shared by the headless client and the view. Keeping this pure module in lib/
// lets scoped Assistant clients build links without importing the default panel.
export type CoreTab = "general" | "appearance" | "messaging" | "persona" | "prompts" | "notifications" | "models" | "agents" | "integrations" | "channels" | "connectors" | "sources" | "extensions" | "shortcuts" | "advanced" | "devices" | "hub" | "managers" | "knowledge" | "avatar" | "labs";
/** A feature module's category (core/module-host.ts `settingsTabs`): its key, never a core one. */
export type ModuleTab = string & { readonly moduleTab?: never };
/** A category: one of the core's, or an enabled module's. */
export type Tab = CoreTab | ModuleTab;
export const AGENT_KINDS = ["claude", "codex", "agy", "omp", "grok"] as const;
export type AgentTab = (typeof AGENT_KINDS)[number];
export type SettingsSection = "providers" | "model-config" | "runtimes" | "execution-channels" | "execution-pools" | "execution-zones" | "translation" | "repositories" | "knowledge-items" | AgentTab;

// The tab whose page opens one of its items, and the query parameter that names it.
export const SUB: Partial<Record<Tab, string>> = { models: "purpose", channels: "channel", extensions: "extension", connectors: "connector", sources: "state", integrations: "integration", hub: "page" };

/** The URL of a category (and its open item). "General" is plain /settings on a wide screen, where that opens it; on a
 *  phone /settings is the list, so it is named. */
export function settingsHref(tab: Tab, id: string | null, phone: boolean, manager?: string | null, section?: SettingsSection | null): string {
  const param = SUB[tab];
  // Only the Recovery page is a Hub item with its own URL.
  const item = tab === "hub" && id !== "recovery" ? null : id;
  const query = `/settings?tab=${tab}${item && param ? `&${param}=${encodeURIComponent(item)}` : ""}${manager ? `&manager=${encodeURIComponent(manager)}` : ""}`;
  return `${tab === "general" && !phone ? "/settings" : query}${section ? `#settings-${section}` : ""}`;
}
