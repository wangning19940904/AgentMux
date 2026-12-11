// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import type { Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { api } from "../api";
import type { NeedsYouItem } from "../api";
import { mailboxAPI } from "../api/mailbox";
import { networkAPI } from "../api/network";
import { I18nProvider } from "../i18n";
import { NeedsYouPanel } from "./NeedsYouPanel";

let root: Root | null = null;
let container: HTMLElement;

async function settle() {
  await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
}

const items: NeedsYouItem[] = [
  { kind: "plan", id: "pln_1", title: "Fix and document", detail: "Two steps.", waiting: "alice", since: "2026-11-21T01:00:00Z", action: "approve", agent_id: "sa_1", agent_name: "Work Agent" },
  { kind: "questions", id: "qa_1", title: "Which format?", waiting: "GitHub o/r#1", since: "2026-11-21T02:00:00Z", action: "answer", agent_id: "sa_1", agent_name: "Work Agent" },
  { kind: "decision", id: "tkt_1", ticket_id: "tkt_1", title: "Discounts", detail: "Bob must choose the rate", waiting: "alice", where: "Feishu group oc_1, a thread", place_kind: "feishu", place_name: "Pricing", since: "2026-11-21T03:00:00Z", action: "reply", agent_id: "sa_1", ticket_status: "failed", ticket_ask: "Set the discount table.", worker: "Builder" },
  { kind: "paused_thread", id: "th_1", title: "Conversation between Ops and Planner paused", waiting: "Ops, Planner", since: "2026-11-21T04:00:00Z", action: "extend" },
  { kind: "contact_request", id: "mct_1", title: "Planner asks to write to bob", waiting: "alice", since: "2026-11-21T05:00:00Z", action: "accept" },
];

// The list is read on 2026-11-22, so the items above are a day old.
const NOW = new Date("2026-11-22T00:00:00Z").getTime();

afterEach(() => {
  act(() => root?.unmount());
  root = null;
  container?.remove();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

function mount() {
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  act(() => root!.render(<I18nProvider language="en"><NeedsYouPanel /></I18nProvider>));
}

const button = (label: string) => [...container.querySelectorAll("button")].find((item) => (item.textContent ?? "").trim() === label)!;

describe("NeedsYouPanel", () => {
  it("lists what waits and takes the quick decisions in place", async () => {
    const list = vi.spyOn(api, "needsYou").mockResolvedValue({ items });
    const approve = vi.spyOn(api, "approveSuperAgentPlan").mockResolvedValue({} as never);
    const extend = vi.spyOn(networkAPI, "extendThread").mockResolvedValue({} as never);
    const accept = vi.spyOn(mailboxAPI, "acceptContact").mockResolvedValue({} as never);
    vi.spyOn(Date, "now").mockReturnValue(NOW);
    mount();
    await settle();
    const text = container.textContent ?? "";
    for (const want of [
      "Fix and document", "Plan to approve", "alice waits", "Bob must choose the rate", "Paused conversation", "Contact request",
      // A decision names its task and says how to settle it, in words.
      "Linked task", "Failed", "Builder", "Set the discount table.", "tkt_1", "Reply to the agent in the Feishu group \"Pricing\" thread",
      "Last 7 days", "23 h ago",
    ]) {
      expect(text).toContain(want);
    }
    expect(text).not.toContain("probably stale");
    expect(container.querySelector(".needs-you-questions a[href='#agents?agent=sa_1']")?.textContent).toBe("Answer");

    await act(async () => { button("Approve").click(); });
    expect(approve).toHaveBeenCalledWith("sa_1", "pln_1", false);
    await act(async () => { button("Extend").click(); });
    expect(extend).toHaveBeenCalledWith("th_1");
    await act(async () => { button("Accept").click(); });
    expect(accept).toHaveBeenCalledWith("mct_1");
    expect(list).toHaveBeenCalledTimes(4);
  });

  it("says when nothing waits", async () => {
    vi.spyOn(api, "needsYou").mockResolvedValue({ items: [], problems: ["agents: no store"] });
    mount();
    await settle();
    expect(container.textContent).toContain("Nothing is waiting on you.");
    expect(container.textContent).toContain("agents: no store");
  });

  it("folds away what has gone stale and closes those tasks", async () => {
    const old = (id: string, days: number): NeedsYouItem => ({
      kind: "decision", id, ticket_id: id, title: `Old ${id}`, detail: "Choose.", waiting: "alice",
      since: new Date(NOW - days * 86_400_000).toISOString(), action: "reply", agent_id: "sa_1", ticket_status: "ready",
    });
    vi.spyOn(api, "needsYou").mockResolvedValue({ items: [old("tkt_new", 1), old("tkt_a", 20), old("tkt_b", 9)] });
    const stop = vi.spyOn(api, "stopSuperAgentTicket").mockResolvedValue({} as never);
    vi.spyOn(window, "confirm").mockReturnValue(true);
    vi.spyOn(Date, "now").mockReturnValue(NOW);
    mount();
    await settle();
    const stale = container.querySelector("details.needs-you-stale") as HTMLDetailsElement;
    expect(stale.open).toBe(false);
    expect(stale.textContent).toContain("probably stale");
    expect([...stale.querySelectorAll(".needs-you-card > header strong")].map((node) => node.textContent)).toEqual(["Old tkt_b", "Old tkt_a"]);
    // Filters count by kind and by age.
    expect(button("Over 7 days 2")).toBeTruthy();

    await act(async () => { button("Close these 2 tasks").click(); });
    await settle();
    expect(stop.mock.calls.map((call) => call[0])).toEqual(["tkt_b", "tkt_a"]);

    stop.mockClear();
    const recent = container.querySelector(".needs-you-group:not(.needs-you-stale) .needs-you-card")!;
    await act(async () => { [...recent.querySelectorAll("button")].find((node) => node.textContent?.includes("Close task"))!.click(); });
    await settle();
    expect(stop).toHaveBeenCalledWith("tkt_new");
  });
});
