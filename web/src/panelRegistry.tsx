import { lazy } from "react";
import type { ComponentType, LazyExoticComponent } from "react";
import type { NavigationTabID } from "./navigationSearchAliases";
import type { AgentsPanelProps } from "./panels/agents/AgentsPanel";
import { prefetchFrameworks } from "./panels/frameworks/frameworkPageCache";

const AgentsPanel = lazy(() => import("./panels/AgentsPanel").then((module) => ({ default: module.AgentsPanel })));

const STATIC_PANELS: Partial<Record<NavigationTabID, LazyExoticComponent<ComponentType>>> = {
  overview: lazy(() => loadOverviewPanel().then((module) => ({ default: module.OverviewPanel }))),
  "needs-you": lazy(() => import("./panels/NeedsYouPanel").then((module) => ({ default: module.NeedsYouPanel }))),
  marketplace: lazy(() => import("./panels/MarketplacePanel").then((module) => ({ default: module.MarketplacePanel }))),
  work: lazy(() => import("./panels/WorkPanel").then((module) => ({ default: module.WorkPanel }))),
  frameworks: lazy(() => loadFrameworksPanel().then((module) => ({ default: module.FrameworksPanel }))),
  observability: lazy(() => import("./panels/ObservabilityPanel").then((module) => ({ default: module.ObservabilityPanel }))),
  usage: lazy(() => loadUsagePanel().then((module) => ({ default: module.UsagePanel }))),
  health: lazy(() => loadHealthPanel().then((module) => ({ default: module.HealthPanel }))),
  "machine-status": lazy(() => import("./panels/MachineStatusPanel").then((module) => ({ default: module.MachineStatusPanel }))),
  sessions: lazy(() => import("./panels/SessionsPanel").then((module) => ({ default: module.SessionsPanel }))),
  events: lazy(() => import("./panels/connect/EventsPanel").then((module) => ({ default: module.EventsPanel }))),
  memory: lazy(() => import("./panels/MemoryPanel").then((module) => ({ default: module.MemoryPanel }))),
  skills: lazy(() => import("./panels/SkillsPanel").then((module) => ({ default: module.SkillsPanel }))),
  mcp: lazy(() => import("./panels/MCPPanel").then((module) => ({ default: module.MCPPanel }))),
  feedback: lazy(() => import("./panels/FeedbackPanel").then((module) => ({ default: module.FeedbackPanel }))),
  guard: lazy(() => import("./panels/GuardPanel").then((module) => ({ default: module.GuardPanel }))),
  network: lazy(() => import("./panels/NetworkPanel").then((module) => ({ default: module.NetworkPanel }))),
  accounts: lazy(() => import("./panels/AccountsPanel").then((module) => ({ default: module.AccountsPanel }))),
};

function loadOverviewPanel() {
  return import("./panels/OverviewPanel");
}

function loadFrameworksPanel() {
  return import("./panels/FrameworksPanel");
}

function loadUsagePanel() {
  return import("./panels/UsagePanel");
}

function loadHealthPanel() {
  return import("./panels/HealthPanel");
}

// Pages whose data takes a while to gather (every machine is asked) start
// loading their code and data as soon as their navigation entry is pointed at.
const PREFETCHERS: Partial<Record<NavigationTabID, () => void>> = {
  overview: () => {
    void loadOverviewPanel().then((module) => module.prefetchOverview());
  },
  frameworks: () => {
    void loadFrameworksPanel();
    prefetchFrameworks();
  },
  usage: () => {
    void loadUsagePanel().then((module) => module.prefetchDefaultUsage());
  },
  health: () => {
    void loadHealthPanel().then((module) => module.prefetchHealth());
  },
};

export function prefetchPanel(tab: NavigationTabID) {
  try {
    PREFETCHERS[tab]?.();
  } catch {
    // Prefetching is best effort; the page loads its data when it opens.
  }
}

export function RegisteredPanel({ tab, ...agentProps }: {
  tab: NavigationTabID;
} & AgentsPanelProps) {
  // There is one kind of agent: the former Super Agents page is the Agents
  // page, where each agent's workers and triggers open from its row.
  if (tab === "agents" || tab === "super-agents") return <AgentsPanel {...agentProps} />;
  const Panel = STATIC_PANELS[tab];
  return Panel ? <Panel /> : null;
}
