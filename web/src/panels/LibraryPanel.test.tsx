// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import type { Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { APIError, libraryAPI } from "../api";
import type { LibraryItem, LibraryScan, LibrarySyncStatus, LibraryView } from "../api";
import { I18nProvider } from "../i18n";
import { LibraryPanel } from "./LibraryPanel";

let root: Root | null = null;
let container: HTMLElement;

async function settle() {
  await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
}

const view: LibraryView = {
  dir: "/home/u/.agentmux/library",
  instructions_path: "/home/u/.agentmux/library/AGENTS.md",
  instructions: "Be brief.\n",
  memory: [
    { file: "deploys.md", title: "Deploys", description: "When we deploy", bytes: 40 },
    { file: "claudecode-style-ab12cd.md", title: "Style", bytes: 20, source: "claudecode:memory:projects/x/memory/style.md" },
  ],
  frameworks: ["claudecode", "codex"],
  following: false,
};

const standalone: LibrarySyncStatus = { role: "standalone", following: false, interval: "5m0s" };

const node: LibrarySyncStatus = {
  role: "node",
  following: true,
  digest: "sha256:ab12",
  synced_at: "2026-12-04T08:00:00Z",
  checked_at: "2026-12-04T08:05:00Z",
  error: "the hub did not answer: timeout",
  skills: { review: "sha256:cd34" },
  mcp_servers: ["github", "slack"],
  conflicts: ["The skill deploy is this machine's own and differs from the hub's."],
  needs_credentials: { slack: ["SLACK_TOKEN"], github: ["GITHUB_TOKEN", "GH_HOST"] },
  skipped: ["The MCP server local-db runs a command that only exists on the hub."],
  interval: "5m0s",
};

const refusal = "this machine's shared library follows its hub: change it on the hub, and it arrives here within minutes";

function item(id: string, kind: LibraryItem["kind"], patch: Partial<LibraryItem> = {}): LibraryItem {
  const [framework] = id.split(":");
  return { id, framework, kind, name: id.split(":").pop()!, path: `/home/u/.${framework}/${id.split(":").pop()}`, state: "new", ...patch };
}

const scan: LibraryScan = {
  scanned_at: "2026-12-04T08:00:00Z",
  frameworks: [
    {
      framework: "claudecode",
      name: "Claude Code",
      root: "/home/u/.claude",
      items: [
        item("claudecode:instructions:CLAUDE.md", "instructions", { preview: "Always run the tests." }),
        item("claudecode:memory:style.md", "memory", { state: "imported", group: "AgentMux", description: "House style" }),
        item("claudecode:memory:big.md", "memory", { blocked: true, note: "larger than 256 KB; shorten it in the framework first" }),
        item("claudecode:mcp_server:github", "mcp_server", {
          mcp: { transport: "stdio", command: "npx", args: ["-y", "github-mcp"], env_keys: ["GITHUB_TOKEN"] },
        }),
        item("claudecode:skill:review", "skill", { state: "differs", description: "Review a change" }),
      ],
    },
    { framework: "codex", name: "Codex", root: "/home/u/.codex", items: [item("codex:skill:deploy", "skill", { description: "Ship it" })] },
  ],
};

function mockAPI() {
  return {
    get: vi.spyOn(libraryAPI, "get").mockResolvedValue(view),
    sync: vi.spyOn(libraryAPI, "sync").mockResolvedValue(standalone),
    syncNow: vi.spyOn(libraryAPI, "syncNow").mockResolvedValue(standalone),
    discover: vi.spyOn(libraryAPI, "discover").mockResolvedValue(scan),
    importItems: vi.spyOn(libraryAPI, "importItems").mockResolvedValue({ results: [] }),
    saveInstructions: vi.spyOn(libraryAPI, "saveInstructions").mockResolvedValue({ ok: true }),
    topic: vi.spyOn(libraryAPI, "topic").mockResolvedValue({ ...view.memory![0], content: "Deploy on Tuesdays." }),
    saveTopic: vi.spyOn(libraryAPI, "saveTopic").mockResolvedValue({ ok: true }),
    deleteTopic: vi.spyOn(libraryAPI, "deleteTopic").mockResolvedValue({ ok: true }),
  };
}

async function renderPanel() {
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  act(() => root!.render(<I18nProvider language="en"><LibraryPanel /></I18nProvider>));
  await settle();
}

const button = (label: string) => [...container.querySelectorAll("button")].find((found) => (found.textContent ?? "").trim() === label)!;
const found = (id: string) => container.querySelector<HTMLElement>(`[data-item-id="${id}"]`)!;
const checkbox = (id: string) => found(id).querySelector<HTMLInputElement>("input[type='checkbox']")!;

async function click(element: HTMLElement) {
  await act(async () => { element.click(); });
  await settle();
}

async function type(element: HTMLTextAreaElement, value: string) {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(element, value);
    element.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
});

afterEach(() => {
  act(() => root?.unmount());
  root = null;
  container?.remove();
  localStorage.clear();
  vi.restoreAllMocks();
});

describe("LibraryPanel", () => {
  it("shows the library and reads the frameworks only when asked", async () => {
    const api = mockAPI();
    await renderPanel();

    const text = container.textContent ?? "";
    for (const want of [
      "Shared instructions", "every router and every worker", "/home/u/.agentmux/library/AGENTS.md",
      "Shared memory", "Deploys", "When we deploy", "deploys.md",
      "Imported from claudecode:memory:projects/x/memory/style.md",
      "From your frameworks", "Not scanned yet.",
    ]) {
      expect(text, want).toContain(want);
    }
    expect(container.querySelector<HTMLTextAreaElement>(".library-instructions-editor")?.value).toBe("Be brief.\n");
    expect(text).not.toContain("Another machine is selected");
    expect(api.discover).not.toHaveBeenCalled();
    // A machine linked to no hub: the library is its own, and nothing says otherwise.
    expect(api.sync).toHaveBeenCalledTimes(1);
    expect(container.querySelector(".library-sync")).toBeNull();
    expect(text).not.toContain("hub");
    expect(text).not.toContain("Read-only");
    expect(container.querySelector<HTMLTextAreaElement>(".library-instructions-editor")?.readOnly).toBe(false);
    expect(button("Sync now")).toBeUndefined();
    expect(button("Add topic")).toBeDefined();

    await click(button("Scan"));
    expect(api.discover).toHaveBeenCalledTimes(1);
    const scanned = container.textContent ?? "";
    for (const want of [
      "Claude Code", "/home/u/.claude", "Codex", "Instructions", "MCP servers", "Skills",
      "An import copies the real values into this machine's MCP registry.",
      "Always run the tests.", "Project: AgentMux", "npx -y github-mcp", "Environment: GITHUB_TOKEN",
      "larger than 256 KB; shorten it in the framework first", "Cannot import", "Differs", "Imported",
    ]) {
      expect(scanned, want).toContain(want);
    }
    expect(checkbox("claudecode:memory:style.md").disabled).toBe(true);
    expect(checkbox("claudecode:memory:big.md").disabled).toBe(true);
    expect(checkbox("claudecode:mcp_server:github").disabled).toBe(false);
    expect(checkbox("claudecode:skill:review").disabled).toBe(false);
    expect(button("Import selected (0)").disabled).toBe(true);
  });

  it("imports the picked items, shows each failure by its item, and reads everything again", async () => {
    const api = mockAPI();
    api.importItems.mockResolvedValue({
      results: [
        { id: "claudecode:mcp_server:github", target: "github" },
        { id: "codex:skill:deploy", error: "the skill library is unavailable" },
      ],
    });
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(true);
    await renderPanel();
    await click(button("Scan"));

    await click(checkbox("claudecode:mcp_server:github"));
    await click(checkbox("codex:skill:deploy"));
    await click(button("Import selected (2)"));

    expect(confirm).not.toHaveBeenCalled();
    expect(api.importItems.mock.calls).toEqual([[["claudecode:mcp_server:github", "codex:skill:deploy"], false]]);
    expect(found("codex:skill:deploy").textContent).toContain("the skill library is unavailable");
    expect(found("claudecode:mcp_server:github").querySelector("[role='alert']")).toBeNull();
    expect(container.textContent).toContain("Imported 1 of 2.");
    expect(api.discover).toHaveBeenCalledTimes(2);
    expect(api.get).toHaveBeenCalledTimes(2);
    expect(api.sync).toHaveBeenCalledTimes(2);
    // What failed stays picked.
    expect(checkbox("codex:skill:deploy").checked).toBe(true);
    expect(checkbox("claudecode:mcp_server:github").checked).toBe(false);
  });

  it("asks before replacing, and sends replace only with the items that differ", async () => {
    const api = mockAPI();
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(false);
    await renderPanel();
    await click(button("Scan"));
    await click(checkbox("claudecode:skill:review"));
    await click(checkbox("codex:skill:deploy"));

    await click(button("Import selected (2)"));
    expect(confirm).toHaveBeenCalledTimes(1);
    expect(confirm.mock.calls[0]?.[0]).toContain("Skills: review");
    expect(confirm.mock.calls[0]?.[0]).not.toContain("deploy");
    expect(api.importItems).not.toHaveBeenCalled();

    confirm.mockReturnValue(true);
    await click(button("Import selected (2)"));
    expect(api.importItems.mock.calls).toEqual([
      [["codex:skill:deploy"], false],
      [["claudecode:skill:review"], true],
    ]);
  });

  it("saves the shared instructions, and holds an instruction import while edits are unsaved", async () => {
    const api = mockAPI();
    await renderPanel();
    await click(button("Scan"));
    expect(button("Save").disabled).toBe(true);

    await type(container.querySelector<HTMLTextAreaElement>(".library-instructions-editor")!, "Be brief.\nCite sources.");
    await click(checkbox("claudecode:instructions:CLAUDE.md"));
    await click(button("Import selected (1)"));
    expect(api.importItems).not.toHaveBeenCalled();
    expect(container.textContent).toContain("Save or reset your edits to the shared instructions");

    await click(button("Save"));
    expect(api.saveInstructions).toHaveBeenCalledWith("Be brief.\nCite sources.");
    expect(container.textContent).toContain("Saved");
  });

  it("opens a topic to edit it, and deletes one after asking", async () => {
    const api = mockAPI();
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(true);
    await renderPanel();

    await click(container.querySelector<HTMLButtonElement>("button[aria-label='Edit · Deploys']")!);
    expect(api.topic).toHaveBeenCalledWith("deploys.md");
    const editor = container.querySelector<HTMLTextAreaElement>("#library-topic-editor textarea")!;
    expect(editor.value).toBe("Deploy on Tuesdays.");
    await type(editor, "Deploy on Wednesdays.");
    await click(container.querySelector<HTMLButtonElement>("#library-topic-editor button[type='submit']")!);
    expect(api.saveTopic).toHaveBeenCalledWith({ file: "deploys.md", title: "Deploys", description: "When we deploy", content: "Deploy on Wednesdays." });
    expect(container.querySelector("#library-topic-editor")).toBeNull();

    await click(button("Delete"));
    expect(confirm.mock.calls[0]?.[0]).toContain("Deploys");
    expect(api.deleteTopic).toHaveBeenCalledWith("deploys.md");
    expect(api.get).toHaveBeenCalledTimes(3);
  });

  it("shows a node its hub's library read-only, with what the last sync left open", async () => {
    const api = mockAPI();
    api.get.mockResolvedValue({ ...view, following: true });
    api.sync.mockResolvedValue(node);
    await renderPanel();

    const notice = container.querySelector<HTMLElement>(".library-sync")!;
    for (const want of [
      "This library follows the hub",
      "Changes are made on the hub and arrive here within about 5 minutes.",
      "Credentials for MCP servers are set on each machine.",
      `Last synced ${new Date(node.synced_at!).toLocaleString("en-US")}`,
      "The last sync failed: the hub did not answer: timeout",
      "The library stays as it was last synced.",
      "Not taken from the hub", "The skill deploy is this machine's own and differs from the hub's.",
      "Credentials to set", "Set these variables in the MCP registry on this machine.",
      "The hub does not share", "The MCP server local-db runs a command that only exists on the hub.",
    ]) {
      expect(notice.textContent, want).toContain(want);
    }
    expect([...notice.querySelectorAll(".library-sync-group li")].map((line) => line.textContent)).toEqual([
      "The skill deploy is this machine's own and differs from the hub's.",
      "github GITHUB_TOKEN, GH_HOST",
      "slack SLACK_TOKEN",
      "The MCP server local-db runs a command that only exists on the hub.",
    ]);

    // The instructions can be read, not changed.
    const editor = container.querySelector<HTMLTextAreaElement>(".library-instructions-editor")!;
    expect(editor.value).toBe("Be brief.\n");
    expect(editor.readOnly).toBe(true);
    expect(button("Save")).toBeUndefined();
    expect(button("Reset")).toBeUndefined();
    expect(container.textContent).toContain("Read-only");

    // Frameworks are imported on the hub.
    expect(button("Scan")).toBeUndefined();
    expect(container.textContent).toContain("Frameworks are imported on the hub.");
    expect(container.textContent).not.toContain("Not scanned yet.");

    // A topic opens to be read; none can be added, saved or deleted.
    expect(button("Add topic")).toBeUndefined();
    expect(button("Delete")).toBeUndefined();
    expect(container.querySelector("button[aria-label='Edit · Deploys']")).toBeNull();
    await click(container.querySelector<HTMLButtonElement>("button[aria-label='View · Deploys']")!);
    expect(api.topic).toHaveBeenCalledWith("deploys.md");
    const form = container.querySelector<HTMLFormElement>("#library-topic-editor")!;
    expect(form.querySelector<HTMLTextAreaElement>("textarea")!.value).toBe("Deploy on Tuesdays.");
    expect(form.querySelector<HTMLTextAreaElement>("textarea")!.readOnly).toBe(true);
    expect([...form.querySelectorAll("input")].every((input) => input.readOnly)).toBe(true);
    expect(form.querySelector("button[type='submit']")).toBeNull();
    await act(async () => { form.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })); });
    expect(api.saveTopic).not.toHaveBeenCalled();
    await click(button("Close"));
    expect(container.querySelector("#library-topic-editor")).toBeNull();
    expect(api.get).toHaveBeenCalledTimes(1);
  });

  it("asks the hub when told to, then reads the library and the status again", async () => {
    const api = mockAPI();
    api.get.mockResolvedValue({ ...view, following: true });
    api.sync.mockResolvedValue(node);
    await renderPanel();
    expect(container.textContent).toContain("The last sync failed");
    expect(api.syncNow).not.toHaveBeenCalled();

    // The new answer leaves out what is empty now; nothing of the old one stays.
    const synced: LibrarySyncStatus = { role: "node", following: true, synced_at: "2026-12-04T09:00:00Z", interval: "5m0s" };
    api.syncNow.mockResolvedValue(synced);
    api.sync.mockResolvedValue(synced);
    api.get.mockResolvedValue({ ...view, following: true, instructions: "Be brief.\nFrom the hub.\n" });
    await click(button("Sync now"));

    expect(api.syncNow).toHaveBeenCalledTimes(1);
    expect(api.get).toHaveBeenCalledTimes(2);
    expect(api.sync).toHaveBeenCalledTimes(2);
    expect(container.querySelector<HTMLTextAreaElement>(".library-instructions-editor")!.value).toBe("Be brief.\nFrom the hub.\n");
    const notice = container.querySelector<HTMLElement>(".library-sync")!;
    expect(notice.textContent).toContain(`Last synced ${new Date(synced.synced_at!).toLocaleString("en-US")}`);
    for (const gone of ["The last sync failed", "Not taken from the hub", "Credentials to set", "The hub does not share"]) {
      expect(notice.textContent, gone).not.toContain(gone);
    }
    expect(button("Sync now").disabled).toBe(false);
  });

  it("says why when the request to sync fails, and still reads the library again", async () => {
    const api = mockAPI();
    api.get.mockResolvedValue({ ...view, following: true });
    api.sync.mockResolvedValue({ role: "node", following: true, synced_at: node.synced_at, interval: "5m0s" });
    api.syncNow.mockRejectedValue(new APIError("shared library is unavailable", 503, {}));
    await renderPanel();

    await click(button("Sync now"));
    expect(container.querySelector(".library-sync [role='alert']")?.textContent).toBe("shared library is unavailable");
    expect(api.get).toHaveBeenCalledTimes(2);
  });

  it("keeps a node editable until its library follows the hub", async () => {
    const api = mockAPI();
    api.sync.mockResolvedValue({ role: "node", following: false, error: "the link to the hub is not up", interval: "5m0s" });
    await renderPanel();

    const notice = container.querySelector<HTMLElement>(".library-sync")!;
    for (const want of [
      "This library does not follow the hub yet", "Not synced yet", "The last sync failed: the link to the hub is not up",
    ]) {
      expect(notice.textContent, want).toContain(want);
    }
    expect(notice.textContent).not.toContain("The library stays as it was last synced.");
    expect(button("Sync now")).toBeDefined();
    expect(container.querySelector<HTMLTextAreaElement>(".library-instructions-editor")!.readOnly).toBe(false);
    expect(button("Save")).toBeDefined();
    expect(button("Add topic")).toBeDefined();
    expect(button("Scan")).toBeDefined();
    expect(container.textContent).not.toContain("Read-only");

    // The first sync that succeeds makes it the hub's: edits not saved go.
    await type(container.querySelector<HTMLTextAreaElement>(".library-instructions-editor")!, "Mine.");
    const synced: LibrarySyncStatus = { role: "node", following: true, synced_at: "2026-12-04T09:00:00Z", interval: "5m0s" };
    api.syncNow.mockResolvedValue(synced);
    api.sync.mockResolvedValue(synced);
    api.get.mockResolvedValue({ ...view, following: true, instructions: "The hub's.\n" });
    await click(button("Sync now"));
    const editor = container.querySelector<HTMLTextAreaElement>(".library-instructions-editor")!;
    expect(editor.value).toBe("The hub's.\n");
    expect(editor.readOnly).toBe(true);
    expect(button("Save")).toBeUndefined();
  });

  it("shows the server's reason when a change is refused because the library follows the hub", async () => {
    const api = mockAPI();
    const refused = new APIError(refusal, 409, { error: refusal });
    api.saveInstructions.mockRejectedValue(refused);
    api.saveTopic.mockRejectedValue(refused);
    api.deleteTopic.mockRejectedValue(refused);
    api.importItems.mockRejectedValue(refused);
    vi.spyOn(window, "confirm").mockReturnValue(true);
    await renderPanel();

    await type(container.querySelector<HTMLTextAreaElement>(".library-instructions-editor")!, "Mine.");
    await click(button("Save"));
    expect(container.querySelector(".library-instructions .session-notice.error")?.textContent).toBe(refusal);

    await click(button("Delete"));
    expect(container.querySelector(".surface-body.error")?.textContent).toBe(refusal);

    await click(container.querySelector<HTMLButtonElement>("button[aria-label='Edit · Deploys']")!);
    await click(container.querySelector<HTMLButtonElement>("#library-topic-editor button[type='submit']")!);
    expect(container.querySelector("#library-topic-editor .session-notice.error")?.textContent).toBe(refusal);
    await click(button("Cancel"));

    // The import reads the library again, which now says it follows: the
    // scan gives way to one line, and the reason stays.
    await click(button("Scan"));
    await click(checkbox("codex:skill:deploy"));
    api.get.mockResolvedValue({ ...view, following: true });
    api.sync.mockResolvedValue({ role: "node", following: true, synced_at: node.synced_at, interval: "5m0s" });
    await click(button("Import selected (1)"));
    const discovery = container.querySelector<HTMLElement>(".library-discovery")!;
    expect(discovery.textContent).toContain("Frameworks are imported on the hub.");
    expect(discovery.querySelector(".session-notice.error")?.textContent).toBe(refusal);
    expect(button("Scan")).toBeUndefined();
  });

  it("tells the hub that linked machines mirror its library, and leaves it editable", async () => {
    const api = mockAPI();
    api.sync.mockResolvedValue({
      role: "hub",
      following: false,
      without_share: ["The MCP server local-db runs a command that only exists on this machine."],
      interval: "5m0s",
    });
    await renderPanel();

    const notice = container.querySelector<HTMLElement>(".library-sync")!;
    expect(notice.textContent).toContain("Machines linked to this hub mirror this library. Credentials are not shared.");
    expect(notice.textContent).toContain("Not shared with linked machines");
    expect([...notice.querySelectorAll("li")].map((line) => line.textContent)).toEqual([
      "The MCP server local-db runs a command that only exists on this machine.",
    ]);
    expect(button("Sync now")).toBeUndefined();
    expect(container.textContent).not.toContain("Read-only");
    expect(container.querySelector<HTMLTextAreaElement>(".library-instructions-editor")!.readOnly).toBe(false);
    expect(button("Add topic")).toBeDefined();
    expect(button("Scan")).toBeDefined();

    await type(container.querySelector<HTMLTextAreaElement>(".library-instructions-editor")!, "Be brief.\nCite sources.");
    await click(button("Save"));
    expect(api.saveInstructions).toHaveBeenCalledWith("Be brief.\nCite sources.");
  });

  it("says whose library it shows when another machine is selected", async () => {
    mockAPI();
    localStorage.setItem("agentmux:active-remote", "ssh-1");
    await renderPanel();
    expect(container.textContent).toContain("This page shows the shared library of this machine.");
  });
});
