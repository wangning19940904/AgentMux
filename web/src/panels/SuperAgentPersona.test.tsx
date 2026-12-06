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

describe("MemoryHistory", () => {
  it("lists a file's versions, shows one and restores it", async () => {
    const { MemoryHistory } = await import("./SuperAgentPersona");
    vi.spyOn(api, "superAgentMemoryVersions").mockResolvedValue([{ id: "v2", file: "memory/MEMORY.md", at: "2026-11-21T02:00:00Z", cause: "turn on sat_1 (Mallory (feishu))", size: 40 }]);
    vi.spyOn(api, "superAgentMemoryVersion").mockResolvedValue({ id: "v2", file: "memory/MEMORY.md", at: "2026-11-21T02:00:00Z", cause: "x", size: 40, content: "# Memory\n- [People](people.md)" });
    const restore = vi.spyOn(api, "restoreSuperAgentMemoryVersion").mockResolvedValue({ id: "v2", file: "memory/MEMORY.md", at: "", cause: "", size: 0 });
    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);
    act(() => root!.render(<I18nProvider language="en"><MemoryHistory agentID="sa_1" /></I18nProvider>));
    await settle();
    expect(container.textContent).toContain("turn on sat_1 (Mallory (feishu))");
    const view = [...container.querySelectorAll("button")].find((item) => item.textContent === "View")!;
    await act(async () => { view.click(); });
    expect(container.querySelector("pre")?.textContent).toContain("[People](people.md)");
    const button = [...container.querySelectorAll("button")].find((item) => item.textContent === "Restore")!;
    await act(async () => { button.click(); });
    expect(restore).toHaveBeenCalledWith("sa_1", "memory/MEMORY.md", "v2");
    expect(container.textContent).toContain("Restored.");
  });
});

describe("MemoryTopics", () => {
  it("lists the topics by tier and moves one at a person's request", async () => {
    const { MemoryTopics } = await import("./SuperAgentPersona");
    const hot = { file: "memory/people.md", line: "- [People](people.md) — who decides what", cold: false, bytes: 40, reads: 3, used_at: "2026-12-01T02:00:00Z", cools_at: "2026-12-31T02:00:00Z" };
    const cold = { file: "memory/cold/deploys.md", line: "- [Deploys](deploys.md) — how we ship", cold: true, bytes: 20, reads: 0, cold_since: "2026-11-20T02:00:00Z" };
    vi.spyOn(api, "superAgentMemoryTopics").mockResolvedValue({ topics: [hot, cold], forgetting: false, reason: "observability is off on this machine", cool_after_days: 30, delete_after_days: 0 });
    const move = vi.spyOn(api, "moveSuperAgentMemoryTopic").mockResolvedValue({ topics: [hot, { ...cold, file: "memory/deploys.md", cold: false }], forgetting: true, cool_after_days: 30, delete_after_days: 0 });
    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);
    act(() => root!.render(<I18nProvider language="en"><MemoryTopics agentID="sa_1" /></I18nProvider>));
    await settle();
    expect(container.textContent).toContain("In the index (1)");
    expect(container.textContent).toContain("Cold storage (1)");
    expect(container.textContent).toContain("opened 3 times");
    expect(container.textContent).toContain("Nothing goes cold now: observability is off on this machine.");
    const back = [...container.querySelectorAll("button")].find((item) => item.textContent === "Bring back")!;
    await act(async () => { back.click(); });
    expect(move).toHaveBeenCalledWith("sa_1", "memory/cold/deploys.md", false);
    expect(container.textContent).toContain("In the index (2)");
    expect(container.textContent).not.toContain("Cold storage");
    expect(container.textContent).not.toContain("Nothing goes cold now");
  });
});
