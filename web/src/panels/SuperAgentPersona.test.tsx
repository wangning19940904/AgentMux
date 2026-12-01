// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import type { Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { api } from "../api";
import { I18nProvider } from "../i18n";
import { PersonaEditor } from "./SuperAgentPersona";

let root: Root | null = null;
let container: HTMLElement;

async function settle() {
  await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
}

afterEach(() => {
  act(() => root?.unmount());
  root = null;
  container?.remove();
  vi.restoreAllMocks();
});

describe("PersonaEditor", () => {
  it("shows the persona and saves the whole file", async () => {
    vi.spyOn(api, "superAgentPersona").mockResolvedValue({ text: "# Persona\n\nReviews Go changes.\n", seed: false, summary: "Reviews Go changes." });
    const save = vi.spyOn(api, "saveSuperAgentPersona").mockResolvedValue({ text: "x", seed: false });
    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);
    act(() => root!.render(<I18nProvider language="en"><PersonaEditor agentID="sa_1" /></I18nProvider>));
    await settle();
    const area = container.querySelector("textarea")!;
    expect(area.value).toBe("# Persona\n\nReviews Go changes.\n");
    expect(container.textContent).toContain("Card description if you write none: Reviews Go changes.");
    const button = [...container.querySelectorAll("button")].find((item) => (item.textContent ?? "").includes("Update persona"))!;
    expect(button.disabled).toBe(true);
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!;
      setter.call(area, "Plans releases.");
      area.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await act(async () => { button.click(); });
    expect(save).toHaveBeenCalledWith("sa_1", "Plans releases.");
  });
});
