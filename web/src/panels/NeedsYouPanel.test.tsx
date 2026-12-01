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
  { kind: "decision", id: "tkt_1", ticket_id: "tkt_1", title: "Discounts", detail: "Bob must choose the rate", waiting: "alice", where: "GitHub o/r#4", since: "2026-11-21T03:00:00Z", action: "reply", agent_id: "sa_1" },
  { kind: "paused_thread", id: "th_1", title: "Conversation between Ops and Planner paused", waiting: "Ops, Planner", since: "2026-11-21T04:00:00Z", action: "extend" },
  { kind: "contact_request", id: "mct_1", title: "Planner asks to write to bob", waiting: "alice", since: "2026-11-21T05:00:00Z", action: "accept" },
];

afterEach(() => {
  act(() => root?.unmount());
  root = null;
  container?.remove();
  vi.restoreAllMocks();
});

const button = (label: string) => [...container.querySelectorAll("button")].find((item) => (item.textContent ?? "").trim() === label)!;

describe("NeedsYouPanel", () => {
  it("lists what waits and takes the quick decisions in place", async () => {
    const list = vi.spyOn(api, "needsYou").mockResolvedValue({ items });
    const approve = vi.spyOn(api, "approveSuperAgentPlan").mockResolvedValue({} as never);
    const extend = vi.spyOn(networkAPI, "extendThread").mockResolvedValue({} as never);
    const accept = vi.spyOn(mailboxAPI, "acceptContact").mockResolvedValue({} as never);
    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);
    act(() => root!.render(<I18nProvider language="en"><NeedsYouPanel /></I18nProvider>));
    await settle();
    const text = container.textContent ?? "";
    for (const want of ["Fix and document", "Plan to approve", "alice waits", "Bob must choose the rate", "Reply in GitHub o/r#4", "Paused conversation", "Contact request"]) {
      expect(text).toContain(want);
    }
    expect(container.querySelector("a[href='#agents?agent=sa_1']")?.textContent).toBe("Answer");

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
    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);
    act(() => root!.render(<I18nProvider language="en"><NeedsYouPanel /></I18nProvider>));
    await settle();
    expect(container.textContent).toContain("Nothing is waiting on you.");
    expect(container.textContent).toContain("agents: no store");
  });
});
