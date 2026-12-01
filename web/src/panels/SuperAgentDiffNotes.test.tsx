// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import type { Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { api } from "../api";
import type { SuperAgentTicket, SuperAgentTicketDiff } from "../api";
import { I18nProvider } from "../i18n";
import { TicketDiffReview } from "./SuperAgentDiffNotes";

let root: Root | null = null;
let container: HTMLElement;

async function settle() {
  await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
}

const diff: SuperAgentTicketDiff = {
  ticket_id: "tkt_1", base: "abc", head: "def",
  files: [{ path: "calc.go", status: "modified", hunks: [{ header: "@@ -3,3 +3,3 @@", lines: [
    { kind: "context", old: 3, new: 3, text: "func Add(a, b int) int {" },
    { kind: "del", old: 4, text: "\treturn a + b" },
    { kind: "add", new: 4, text: "\treturn a - b" },
  ] }] }],
};

afterEach(() => {
  act(() => root?.unmount());
  root = null;
  container?.remove();
  vi.restoreAllMocks();
});

const typeInto = async (element: HTMLTextAreaElement, value: string) => {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(element, value);
    element.dispatchEvent(new Event("input", { bubbles: true }));
  });
};

describe("TicketDiffReview", () => {
  it("collects notes on lines and sends them as one batch", async () => {
    vi.spyOn(api, "superAgentTicketDiff").mockResolvedValue(diff);
    const send = vi.spyOn(api, "sendSuperAgentReviewNotes").mockResolvedValue({} as SuperAgentTicket);
    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);
    act(() => root!.render(<I18nProvider language="en"><TicketDiffReview ticketID="tkt_1" /></I18nProvider>));
    await settle();
    expect(container.textContent).toContain("+\treturn a - b");
    const sendButton = () => [...container.querySelectorAll("button")].find((item) => (item.textContent ?? "").includes("notes to the worker"))!;
    expect(sendButton().disabled).toBe(true);

    await act(async () => { (container.querySelector("button[aria-label='Note on calc.go:4']") as HTMLButtonElement).click(); });
    await typeInto(container.querySelector("textarea[aria-label='Note']") as HTMLTextAreaElement, "This subtracts.");
    await act(async () => { [...container.querySelectorAll("button")].find((item) => item.textContent === "Keep note")!.click(); });
    // The removed line has its own number, in the old version.
    const removed = container.querySelector("button[aria-label='Note on removed line calc.go:4']") as HTMLButtonElement;
    await act(async () => { removed.click(); });
    await typeInto(container.querySelector("textarea[aria-label='Note']") as HTMLTextAreaElement, "Keep this.");
    await act(async () => { [...container.querySelectorAll("button")].find((item) => item.textContent === "Keep note")!.click(); });
    expect(sendButton().textContent).toContain("Send notes to the worker (2)");
    await act(async () => { sendButton().click(); });
    expect(send).toHaveBeenCalledWith("tkt_1", [
      { file: "calc.go", line: 4, side: "new", code: "\treturn a - b", text: "This subtracts." },
      { file: "calc.go", line: 4, side: "old", code: "\treturn a + b", text: "Keep this." },
    ], "");
    expect(container.textContent).toContain("Sent.");
  });

  it("says why a change cannot be shown", async () => {
    vi.spyOn(api, "superAgentTicketDiff").mockResolvedValue({ ticket_id: "tkt_2", files: [], unavailable: "its worker runs on another machine, whose files this machine cannot read" });
    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);
    act(() => root!.render(<I18nProvider language="en"><TicketDiffReview ticketID="tkt_2" /></I18nProvider>));
    await settle();
    expect(container.textContent).toContain("cannot be shown here: its worker runs on another machine");
    expect(container.textContent).not.toContain("notes to the worker");
  });
});
