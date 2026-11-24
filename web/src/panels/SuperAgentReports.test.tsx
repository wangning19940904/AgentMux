// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import type { Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "../api";
import type { SuperAgent, SuperAgentActivity, SuperAgentReport } from "../api";
import { I18nProvider } from "../i18n";
import { SuperAgentReports } from "./SuperAgentReports";
import type { CardContext } from "./superAgentCards";
import { linkedAgent } from "./agents/agentUtils";

let root: Root | null = null;
let container: HTMLElement;

async function settle() {
  await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
}

async function until<T>(find: () => T | null | undefined | false): Promise<T> {
  for (let attempt = 0; attempt < 50; attempt++) {
    const found = find();
    if (found) return found;
    await settle();
  }
  throw new Error(`not found in: ${container.textContent}`);
}

const hasText = (text: string) => (container.textContent ?? "").includes(text);
const button = (name: RegExp) => [...container.querySelectorAll("button")].find((item) => name.test((item.textContent ?? "").trim()));

const agent = { id: "sa_1", name: "Work Agent", enabled: true, workers: [], sources: [] } as unknown as SuperAgent;
const activity = {
  tickets: [{ id: "tkt_1", title: "Create the Trace table", status: "failed", worker: { id: "w", agent_id: "coder" }, created_at: "2026-11-21T02:00:00Z", updated_at: "2026-11-21T03:00:00Z" }],
  triggers: [], workers: [], sources: {},
} as unknown as SuperAgentActivity;
const context: CardContext = { agentID: "sa_1", activity, busy: "", run: () => undefined, time: (value) => value ?? "" };

const report: SuperAgentReport = {
  id: "rpt_2", super_agent_id: "sa_1", title: "Daily report 2026-11-22", from: "2026-11-21T01:00:00Z", to: "2026-11-22T01:00:00Z", created_at: "2026-11-22T01:00:00Z",
  summary: "Five regions have the Trace table.",
  sent_to: "chat:oc_team", card: { channel_id: "ch1", chat_id: "oc_team", message_id: "om_1" },
  tasks: [
    { title: "US-East ticket", status: "done", detail: "Approved and run." },
    { title: "US-TTP ticket", status: "waiting", next: "Check every 6 hours.", ticket_ids: ["tkt_1"] },
  ],
  lessons: [
    { id: "l1", kind: "procedure", title: "Multi-region DDL tickets", when: "A schema change must reach every region.", why: "One ticket cannot span regions.", detail: "1. One ticket per region.\n2. NoC approves the child ticket.", source: "Wang Ning", status: "proposed" },
    { id: "l2", kind: "rule", title: "Reports at nine", file: "memory/reports.md", status: "saved" },
  ],
  needs_attention: [{ title: "Approve the child ticket", who: "NoC", detail: "Waiting since Monday.", action: "Approve 6212554.", ticket_ids: ["tkt_1"] }],
};
const older: SuperAgentReport = { id: "rpt_1", super_agent_id: "sa_1", title: "Daily report 2026-11-21", from: "2026-11-20T01:00:00Z", to: "2026-11-21T01:00:00Z", created_at: "2026-11-21T01:00:00Z", text: "A plain report." };

function render(reportID?: string) {
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  act(() => root!.render(
    <I18nProvider language="en">
      <SuperAgentReports agent={agent} context={context} reportID={reportID} declineNotes={{}} onDeclineNote={() => undefined} />
    </I18nProvider>,
  ));
}

beforeEach(() => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.spyOn(api, "superAgentReports").mockResolvedValue([report, older]);
});

afterEach(() => {
  act(() => root?.unmount());
  root = null;
  container.remove();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("SuperAgentReports", () => {
  it("shows the newest report's tasks, lessons and what needs attention", async () => {
    render();
    await until(() => hasText("Daily report 2026-11-22"));
    expect(hasText("Five regions have the Trace table.")).toBe(true);
    expect(hasText("sent to chat:oc_team as a card")).toBe(true);
    expect(hasText("1 done")).toBe(true);
    expect(hasText("1 waiting")).toBe(true);
    expect(hasText("Next: Check every 6 hours.")).toBe(true);
    // A lesson's steps are shown in full, as a list.
    expect([...container.querySelectorAll(".super-agent-report-prose li")].map((item) => item.textContent)).toEqual(["One ticket per region.", "NoC approves the child ticket."]);
    // The Console keeps what the card leaves out: when a lesson applies and why.
    expect(hasText("When A schema change must reach every region.")).toBe(true);
    expect(hasText("Why One ticket cannot span regions.")).toBe(true);
    expect(hasText("Approved and run.")).toBe(true);
    expect(hasText("Waiting since Monday.")).toBe(true);
    expect(hasText("The agent already saved this in memory/reports.md.")).toBe(true);
    expect(hasText("Approve 6212554.")).toBe(true);
    // The Tickets a task or an item names can be acted on here.
    expect(hasText("Create the Trace table")).toBe(true);
    expect(button(/^Retry$/)).toBeTruthy();
  });

  it("confirms and rejects a lesson", async () => {
    const decide = vi.spyOn(api, "decideSuperAgentReportLesson").mockResolvedValue(report);
    render();
    await until(() => button(/^Confirm$/));
    await act(async () => { button(/^Confirm$/)!.click(); });
    expect(decide).toHaveBeenCalledWith("sa_1", "rpt_2", "l1", "confirm");
    await until(() => button(/^Remove$/) && !button(/^Remove$/)!.disabled);
    await act(async () => { button(/^Remove$/)!.click(); });
    expect(decide).toHaveBeenCalledWith("sa_1", "rpt_2", "l2", "reject");
  });

  it("opens the report a link names, and shows one without parts as text", async () => {
    render("rpt_1");
    await until(() => hasText("Daily report 2026-11-21"));
    expect(hasText("A plain report.")).toBe(true);
    expect(hasText("kept here only")).toBe(true);
  });

  it("says who decided a lesson", async () => {
    vi.spyOn(api, "superAgentReports").mockResolvedValue([{ ...report, lessons: [{ ...report.lessons![0], status: "confirmed", decided_by: "Wang Ning", decided_at: "2026-11-22T02:00:00Z", file: "memory/lesson-20261122-ddl.md" }] }]);
    render();
    await until(() => hasText("confirmed by Wang Ning"));
    expect(hasText("memory/lesson-20261122-ddl.md")).toBe(true);
    expect(button(/^Confirm$/)).toBeUndefined();
  });
});

describe("linkedAgent", () => {
  it("reads a report link and nothing else", () => {
    expect(linkedAgent("#agents?agent=sa_1&report=rpt_2")).toEqual({ agent: "sa_1", report: "rpt_2" });
    expect(linkedAgent("#agents?agent=sa%201")).toEqual({ agent: "sa 1", report: "" });
    expect(linkedAgent("#agents")).toBeNull();
    expect(linkedAgent("#work?agent=sa_1")).toBeNull();
  });
});
