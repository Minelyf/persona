// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it } from "vitest";
import { t } from "../../i18n";
import type { FeedItem } from "../../lib/feed";
import MachineHandoffLine from "./MachineHandoffLine";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

it("keeps one collapsed summary and updates the expanded per-Agent outcomes in place", () => {
  const host = document.createElement("div");
  const root = createRoot(host);
  const item: FeedItem = {
    id: "move-one", kind: "machine_handoff", at: "2026-11-29T09:00:00Z", conversation: "main",
    body: {
      source_name: "Original computer", target_name: "Backup computer", target_machine_id: "backup",
      total: 2, moved: 0, failed: 0, unconfirmed: 0, state: "pending",
      items: [
        { session_id: "a", title: "Prepare notes", state: "waiting_for_source" },
        { session_id: "b", title: "Review queue", state: "waiting_for_source" },
      ],
    },
  };

  try {
    act(() => root.render(<MachineHandoffLine item={item} />));
    const details = host.querySelector("details")!;
    expect(details.open).toBe(false);
    expect(details.querySelector("summary")?.textContent).toContain("Backup computer");
    expect(details.querySelector("[data-handoff-state=waiting_for_source]")?.textContent).toContain(t("machines-alerts.handoff_waiting"));
    details.open = true;

    act(() => root.render(<MachineHandoffLine item={{
      ...item,
      body: {
        ...item.body, state: "finished", moved: 1, failed: 1,
        items: [
          { session_id: "a", title: "Prepare notes", state: "moved", target_session_id: "new-a" },
          { session_id: "b", title: "Review queue", state: "failed", reason: "workspace_unavailable" },
        ],
      },
    }} />));
    expect(host.querySelectorAll("details")).toHaveLength(1);
    expect(host.querySelector("details")).toBe(details);
    expect(details.open).toBe(true);
    expect(details.querySelector("[data-handoff-state=moved] a")?.getAttribute("href")).toBe("/s/backup/new-a");
    expect(details.querySelector("[data-handoff-state=failed]")?.textContent).toContain(t("machines-alerts.handoff_workspace_unavailable"));
    expect(details.querySelector("summary")?.textContent).toContain(t("machines-alerts.handoff_moved_count", { count: 1, total: 2 }));
  } finally {
    act(() => root.unmount());
  }
});
