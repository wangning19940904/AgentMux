import { describe, expect, it } from "vitest";
import {
  MEMBER_LANDING_TAB,
  navigationForRole,
  navigationGroupForTab,
  primaryGroupDestination,
  searchNavigationItems,
  tabAllowedForRole,
} from "./navigationModel";
import { NAVIGATION_SEARCH_ALIASES } from "./navigationSearchAliases";

const groups = [
  { id: "agents", items: [{ id: "agents" }, { id: "frameworks" }] },
  { id: "operations", items: [{ id: "usage" }, { id: "health" }, { id: "work" }] },
  { id: "system", items: [{ id: "machines" }, { id: "events" }, { id: "accounts" }] },
] as const;

describe("sidebar navigation model", () => {
  it("finds the group to expand for a deep-linked child", () => {
    expect(navigationGroupForTab(groups, "events")?.id).toBe("system");
    expect(navigationGroupForTab(groups, "unknown")).toBeNull();
  });

  it("opens runtime analytics on its first dashboard", () => {
    expect(primaryGroupDestination(groups[1], "agents")).toBe("usage");
  });

  it("places account management in the system rail", () => {
    expect(navigationGroupForTab([...groups], "accounts")?.id).toBe("system");
  });

  it("navigates a newly selected primary group to its first child", () => {
    expect(primaryGroupDestination(groups[2], "usage")).toBe("machines");
    expect(primaryGroupDestination(groups[2], "accounts")).toBeNull();
  });

  it("places model configuration with agents and records with runtime analytics", () => {
    expect(navigationGroupForTab([...groups], "frameworks")?.id).toBe("agents");
    expect(navigationGroupForTab([...groups], "work")?.id).toBe("operations");
  });
});

describe("navigation by role", () => {
  // Mirrors the Console's full navigation.
  const consoleGroups = [
    { id: "agents", items: ["agents", "network", "frameworks", "skills", "mcp", "memory", "library"].map((id) => ({ id })) },
    { id: "operations", items: ["usage", "health", "work", "observability"].map((id) => ({ id })) },
    { id: "system", items: ["machines", "events", "guard", "accounts", "settings"].map((id) => ({ id })) },
  ];

  it("shows administrators everything", () => {
    expect(navigationForRole(consoleGroups, "admin")).toEqual(consoleGroups);
    expect(tabAllowedForRole("overview", "admin")).toBe(true);
    expect(tabAllowedForRole("marketplace", "admin")).toBe(true);
    expect(tabAllowedForRole("health", "admin")).toBe(true);
  });

  it("limits member navigation to their account, the Agent Network and client preferences", () => {
    const member = navigationForRole(consoleGroups, "member");
    expect(member.map((group) => group.id)).toEqual(["agents", "system"]);
    expect(member.flatMap((group) => group.items.map((item) => item.id))).toEqual(["network", "accounts", "settings"]);
    expect(MEMBER_LANDING_TAB).toBe("accounts");
    for (const tab of ["overview", "marketplace", "health", "agents", "machines", "events", "usage"]) {
      expect(tabAllowedForRole(tab, "member"), tab).toBe(false);
    }
  });
});

describe("navigation search", () => {
  const items = [
    { id: "usage", label: "用量", groupLabel: "运行与分析", keywords: NAVIGATION_SEARCH_ALIASES.usage },
    { id: "agents", label: "智能体", groupLabel: "智能体", keywords: NAVIGATION_SEARCH_ALIASES.agents },
    { id: "frameworks", label: "Agent 框架", groupLabel: "智能体", keywords: NAVIGATION_SEARCH_ALIASES.frameworks },
  ] as const;

  it("matches labels and route IDs case-insensitively", () => {
    expect(searchNavigationItems(items, "  AGENT  ").map((item) => item.id)).toEqual([
      "agents",
      "frameworks",
    ]);
    expect(searchNavigationItems(items, "frameworks").map((item) => item.id)).toEqual([
      "frameworks",
    ]);
  });

  it("matches multiple words across the searchable metadata", () => {
    expect(searchNavigationItems(items, "agent frame").map((item) => item.id)).toEqual([
      "frameworks",
    ]);
  });

  it("matches full pinyin with or without spaces and pinyin initials", () => {
    expect(searchNavigationItems(items, "zhi neng ti").map((item) => item.id)).toEqual(["agents"]);
    expect(searchNavigationItems(items, "znt").map((item) => item.id)).toEqual(["agents"]);
    expect(searchNavigationItems(items, "ke yong xing").map((item) => item.id)).toEqual(["frameworks"]);
    expect(searchNavigationItems(items, "kyx").map((item) => item.id)).toEqual(["frameworks"]);
  });

  it("matches English names and synonyms in a Chinese UI", () => {
    expect(searchNavigationItems(items, "assistant").map((item) => item.id)).toEqual(["agents"]);
    expect(searchNavigationItems(items, "availability").map((item) => item.id)).toEqual(["frameworks"]);
    expect(searchNavigationItems(items, "magpie").map((item) => item.id)).toEqual(["frameworks"]);
  });

  it("ranks representative intents correctly across the full navigation vocabulary", () => {
    const allItems = Object.entries(NAVIGATION_SEARCH_ALIASES).map(([id, keywords]) => ({
      id,
      label: id,
      keywords,
    }));
    const expectations: Record<string, string> = {
      总览: "overview",
      zl: "overview",
      overview: "overview",
      插件集市: "marketplace",
      cjjs: "marketplace",
      znt: "agents",
      "zhi neng ti": "agents",
      assistant: "agents",
      zcb: "mcp",
      gxk: "library",
      共享库: "library",
      "shared library": "library",
      "agents.md": "library",
      记忆: "memory",
      duihua: "work",
      会话记录: "work",
      jqzt: "health",
      feishu: "agents",
      cron: "agents",
      webhook: "agents",
      会议: "agents",
      事件订阅: "events",
      "event subscription": "events",
      router: "frameworks",
      magpie: "frameworks",
      moxing: "frameworks",
      otel: "observability",
      token: "usage",
      pj: "observability",
      ssh: "machines",
      mingpian: "network",
      "agent card": "network",
      "contact request": "network",
      sz: "settings",
    };

    for (const [query, expectedID] of Object.entries(expectations)) {
      expect(searchNavigationItems(allItems, query)[0]?.id, query).toBe(expectedID);
    }
  });

  it("returns no suggestions for a blank or unmatched query", () => {
    expect(searchNavigationItems(items, "   ")).toEqual([]);
    expect(searchNavigationItems(items, "missing")).toEqual([]);
  });
});
