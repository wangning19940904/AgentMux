import { describe, expect, it } from "vitest";
import type { LibraryItem, LibraryScan } from "../api/library";
import {
  credentialLines,
  failedImportIDs,
  groupScan,
  importRequests,
  itemNeedsReplace,
  itemSelectable,
  libraryReadOnly,
  mcpCommandLine,
  scanItems,
  selectedItems,
  selectionNeedsReplace,
  syncMinutes,
  syncNotice,
  topicFileFromTitle,
  validTopicFile,
} from "./libraryModel";

function item(id: string, kind: LibraryItem["kind"], patch: Partial<LibraryItem> = {}): LibraryItem {
  const [framework] = id.split(":");
  return { id, framework, kind, name: id.split(":").pop()!, path: `/home/u/${id}`, state: "new", ...patch };
}

const scan: LibraryScan = {
  scanned_at: "2026-12-04T08:00:00Z",
  frameworks: [
    {
      framework: "claudecode",
      name: "Claude Code",
      root: "/home/u/.claude",
      items: [
        item("claudecode:skill:review", "skill", { state: "differs" }),
        item("claudecode:mcp_server:github", "mcp_server"),
        item("claudecode:memory:a.md", "memory", { group: "AgentMux", state: "differs" }),
        item("claudecode:instructions:CLAUDE.md", "instructions", { state: "imported" }),
        item("claudecode:memory:big.md", "memory", { blocked: true, note: "larger than 256 KB" }),
      ],
    },
    { framework: "codex", name: "", root: "/home/u/.codex", items: [item("codex:skill:deploy", "skill")] },
    { framework: "cursor", name: "Cursor", root: "/home/u/.cursor", items: null },
  ],
};

describe("grouping a scan", () => {
  it("lists frameworks, then kinds in a fixed order, without empty ones", () => {
    const groups = groupScan(scan);
    expect(groups.map((group) => [group.framework, group.name, group.count])).toEqual([
      ["claudecode", "Claude Code", 5],
      ["codex", "codex", 1],
    ]);
    expect(groups[0].kinds.map((kind) => [kind.kind, kind.items.map((found) => found.name)])).toEqual([
      ["instructions", ["CLAUDE.md"]],
      ["memory", ["a.md", "big.md"]],
      ["mcp_server", ["github"]],
      ["skill", ["review"]],
    ]);
    expect(groups[1].kinds.map((kind) => kind.kind)).toEqual(["skill"]);
  });

  it("reads an empty or missing scan as nothing", () => {
    expect(groupScan(null)).toEqual([]);
    expect(groupScan({ frameworks: null, scanned_at: "" })).toEqual([]);
    expect(scanItems(undefined)).toEqual([]);
  });
});

describe("what an import can take", () => {
  it("leaves out blocked items and items the library already holds", () => {
    expect(itemSelectable(item("x:skill:a", "skill"))).toBe(true);
    expect(itemSelectable(item("x:skill:a", "skill", { state: "differs" }))).toBe(true);
    expect(itemSelectable(item("x:skill:a", "skill", { state: "imported" }))).toBe(false);
    expect(itemSelectable(item("x:skill:a", "skill", { blocked: true }))).toBe(false);
  });

  it("keeps only the picked items that can be imported, in scan order", () => {
    const picked = new Set([
      "codex:skill:deploy",
      "claudecode:memory:big.md",
      "claudecode:instructions:CLAUDE.md",
      "claudecode:mcp_server:github",
      "gone:skill:removed",
    ]);
    expect(selectedItems(scan, picked).map((found) => found.id)).toEqual([
      "claudecode:mcp_server:github",
      "codex:skill:deploy",
    ]);
  });
});

describe("replacing what the library holds", () => {
  it("is needed for a skill or MCP server that differs, not for documents", () => {
    expect(itemNeedsReplace(item("x:skill:a", "skill", { state: "differs" }))).toBe(true);
    expect(itemNeedsReplace(item("x:mcp_server:a", "mcp_server", { state: "differs" }))).toBe(true);
    expect(itemNeedsReplace(item("x:memory:a", "memory", { state: "differs" }))).toBe(false);
    expect(itemNeedsReplace(item("x:instructions:a", "instructions", { state: "differs" }))).toBe(false);
    expect(itemNeedsReplace(item("x:skill:a", "skill"))).toBe(false);
  });

  it("says whether a selection needs it", () => {
    const all = scanItems(scan);
    expect(selectionNeedsReplace(all)).toBe(true);
    expect(selectionNeedsReplace(all.filter((found) => found.kind !== "skill"))).toBe(false);
    expect(selectionNeedsReplace([])).toBe(false);
  });

  it("sends replace only with the items that need it", () => {
    const picked = selectedItems(scan, new Set(scanItems(scan).map((found) => found.id)));
    expect(importRequests(picked)).toEqual([
      { ids: ["claudecode:memory:a.md", "claudecode:mcp_server:github", "codex:skill:deploy"], replace: false },
      { ids: ["claudecode:skill:review"], replace: true },
    ]);
    expect(importRequests(picked.filter((found) => found.kind !== "skill"))).toEqual([
      { ids: ["claudecode:memory:a.md", "claudecode:mcp_server:github"], replace: false },
    ]);
    expect(importRequests(picked.filter((found) => found.id === "claudecode:skill:review"))).toEqual([
      { ids: ["claudecode:skill:review"], replace: true },
    ]);
    expect(importRequests([])).toEqual([]);
  });

  it("names the items an import refused", () => {
    expect(failedImportIDs([{ id: "a", target: "a" }, { id: "b", error: "no" }, { id: "c", error: "" }])).toEqual(["b"]);
  });
});

describe("shared memory file names", () => {
  it("follows the server's rule", () => {
    for (const file of ["deploys.md", "a.md", "team-rules_2.v1.md", "0.md"]) expect(validTopicFile(file), file).toBe(true);
    for (const file of ["", "Deploys.md", "deploys", "deploys.txt", "-a.md", "a b.md", "../a.md", "memory.md", "MEMORY.md", `${"a".repeat(97)}.md`]) {
      expect(validTopicFile(file), file).toBe(false);
    }
  });

  it("proposes a name from a title", () => {
    expect(topicFileFromTitle("Deploy rules")).toBe("deploy-rules.md");
    expect(topicFileFromTitle("  API: v2 / staging!  ")).toBe("api-v2-staging.md");
    expect(topicFileFromTitle("部署规则")).toBe("");
    expect(topicFileFromTitle("Memory")).toBe("");
    expect(validTopicFile(topicFileFromTitle("x".repeat(200)))).toBe(true);
  });
});

it("shows how an MCP server is started or reached", () => {
  expect(mcpCommandLine(item("x:mcp_server:a", "mcp_server", { mcp: { transport: "stdio", command: "npx", args: ["-y", "server", "****"] } }))).toBe("npx -y server ****");
  expect(mcpCommandLine(item("x:mcp_server:b", "mcp_server", { mcp: { transport: "http", url: "https://mcp.example.test" } }))).toBe("https://mcp.example.test");
  expect(mcpCommandLine(item("x:skill:c", "skill"))).toBe("");
});

describe("a library that follows its hub", () => {
  it("is read-only as soon as either answer says it follows", () => {
    expect(libraryReadOnly({ following: true }, { following: true })).toBe(true);
    expect(libraryReadOnly({ following: true }, null)).toBe(true);
    expect(libraryReadOnly({ following: false }, { following: true })).toBe(true);
    expect(libraryReadOnly({ following: false }, { following: false })).toBe(false);
    expect(libraryReadOnly(null, undefined)).toBe(false);
  });

  it("gets a notice on a node and on the hub, and none on a machine linked to none", () => {
    expect(syncNotice({ role: "node" })).toBe("node");
    expect(syncNotice({ role: "hub" })).toBe("hub");
    expect(syncNotice({ role: "standalone" })).toBeNull();
    expect(syncNotice(null)).toBeNull();
    expect(syncNotice({ role: "other" as never })).toBeNull();
  });

  it("lists the credentials each MCP server still needs, by server name", () => {
    expect(credentialLines({ slack: ["SLACK_TOKEN"], github: ["GITHUB_TOKEN", "GH_HOST"], empty: [], none: null })).toEqual([
      { server: "github", variables: ["GITHUB_TOKEN", "GH_HOST"] },
      { server: "slack", variables: ["SLACK_TOKEN"] },
    ]);
    expect(credentialLines(undefined)).toEqual([]);
    expect(credentialLines({})).toEqual([]);
  });

  it("reads the sync interval in minutes", () => {
    expect(syncMinutes("5m0s")).toBe(5);
    expect(syncMinutes("1h30m0s")).toBe(90);
    expect(syncMinutes("10m")).toBe(10);
    expect(syncMinutes("45s")).toBe(1);
    expect(syncMinutes("90s")).toBe(2);
    for (const other of ["", "soon", "0s", "5 minutes", undefined, null]) expect(syncMinutes(other), String(other)).toBe(5);
  });
});
