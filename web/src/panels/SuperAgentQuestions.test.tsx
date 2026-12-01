// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import type { Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { api } from "../api";
import type { SuperAgentActivity, SuperAgentQuestionAsk } from "../api";
import { I18nProvider } from "../i18n";
import { QuestionCard } from "./SuperAgentQuestions";
import type { CardContext } from "./superAgentCards";

let root: Root | null = null;
let container: HTMLElement;

const ask: SuperAgentQuestionAsk = {
  id: "qa_1", place: "chat:ch1:oc_team", on_behalf_of: "GitHub o/r#1", text: "Two choices for the export:", asked_at: "2026-11-21T02:00:00Z",
  questions: [
    { question: "Which format?", options: ["CSV", "JSON"] },
    { question: "Who signs off?", answer: "Dana", answered_by: "Bob" },
  ],
};

function render(run: CardContext["run"]) {
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  const context: CardContext = { agentID: "sa_1", activity: {} as SuperAgentActivity, busy: "", run, time: (value) => value ?? "" };
  act(() => root!.render(<I18nProvider language="en"><QuestionCard ask={ask} context={context} /></I18nProvider>));
}

afterEach(() => {
  act(() => root?.unmount());
  root = null;
  container?.remove();
  vi.restoreAllMocks();
});

describe("QuestionCard", () => {
  it("answers with an option or in the person's own words", async () => {
    const answer = vi.spyOn(api, "answerSuperAgentQuestions").mockResolvedValue(ask);
    const run: CardContext["run"] = (_label, action) => { void action(); };
    render(run);
    expect(container.textContent).toContain("Answered: Dana (Bob)");
    expect(container.textContent).toContain("Asked in chat:ch1:oc_team for GitHub o/r#1");
    const json = [...container.querySelectorAll("button")].find((item) => item.textContent === "JSON")!;
    await act(async () => { json.click(); });
    expect(answer).toHaveBeenCalledWith("sa_1", "qa_1", [{ index: 0, choice: 2 }]);

    const input = container.querySelector("input")!;
    const send = [...container.querySelectorAll("button")].find((item) => (item.textContent ?? "").includes("Answer"))!;
    expect(send.disabled).toBe(true);
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
      setter.call(input, "Parquet");
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await act(async () => { send.click(); });
    expect(answer).toHaveBeenLastCalledWith("sa_1", "qa_1", [{ index: 0, text: "Parquet" }]);
  });
});
