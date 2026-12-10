import {
  AlarmClock,
  AlertTriangle,
  ArrowRight,
  Bot,
  Brain,
  Cable,
  CheckCircle2,
  CircleDollarSign,
  Clock3,
  DatabaseZap,
  FolderGit2,
  Gauge,
  ListChecks,
  MonitorDot,
  RefreshCw,
} from "lucide-react";
import { useCallback, useMemo, useState, type ReactNode } from "react";
import {
  api,
  type AgentInstance,
  type Channel,
  type CursorUsageSourceStatus,
  type FleetView,
  type FrameworkSmokeResult,
  type MachineWork,
  type Status,
  type SuperAgent,
  type Targeted,
  type UsageDisplaySettings,
} from "../api";
import { BrandIcon } from "../components/BrandIcon";
import { SlidingSelection } from "../components/SlidingSelection";
import { TargetBadge, targetKey } from "../components/TargetBadge";
import { HeaderActions } from "../components/ui";
import { formatUsageCost, validCNYRate } from "../currency";
import { usePolling } from "../hooks/usePolling";
import { useI18n } from "../i18n";
import { prefetchCachedResource, useCachedResource } from "../useCachedResource";
import { AgentAvatar } from "./agents/AgentAvatar";
import {
  agentChannels,
  agentRegistryMetrics,
  agentsWithoutRow,
  boundChannelsForAgent,
  isAgentPart,
  resourceTargetID,
  runtimeLabel,
  unifiedAgentFor,
} from "./agents/agentUtils";
import {
  channelIsHealthy,
  latestFrameworkResults,
  summarizeChannelHealth,
  summarizeFrameworkHealth,
  summarizeMachines,
  summarizeUsageSources,
  usageSourceIssue,
  type HealthSummary,
} from "./health/healthSummary";
import { sourceStatusLabel } from "./usage/UsageSources";
import { UsageTrendChart } from "./usage/UsageTrendChart";
import { agentLabel, formatShare, formatTokens, totalTokens, type AgentNames } from "./usage/format";
import { prefetchUsage, useUsageReport, type UsageRequest } from "./usage/usageData";
import {
  DEFAULT_VIEW,
  formatLocalDate,
  rangeBounds,
  resolvePeriod,
  viewToHashQuery,
  type FilterDimension,
} from "./usage/usageQuery";
import { TREND_DIMENSIONS, buildTrendSeries, timelineFor, type TrendDimension } from "./usage/usageTrend";
import { boardCounts, buildTasks, flattenWork, formatDuration, timerTitle } from "./workModel";
import { localMachineLabel } from "../machineLabel";

const OVERVIEW_RANGES = ["today", "7d", "30d"] as const;
type OverviewRange = (typeof OVERVIEW_RANGES)[number];
type Translate = (key: string, values?: Record<string, string | number>) => string;

const LIVE_POLL_MS = 30_000;
const USAGE_POLL_MS = 60_000;
const STALE_MS = 15_000;
const MAX_ATTENTION_ITEMS = 5;
const MAX_WORK_ITEMS = 5;
const MAX_AGENT_ITEMS = 6;

const loaders = {
  agentInstances: () => api.agentInstances().then((items) => items ?? []),
  unifiedAgents: () => api.superAgents().then((items) => (Array.isArray(items) ? items : [])).catch(() => [] as SuperAgent[]),
  channelHealth: () => api.channelHealth().then((items) => items ?? []),
  frameworkHealth: () => api.frameworkHealthOverview(),
  fleet: () => api.fleet().catch((): FleetView => ({ source: "local", fetched_at: new Date().toISOString(), machines: [] })),
  usageSources: () => api.usageSources(),
  usageDisplaySettings: () => api.usageDisplaySettings(),
  localStatus: () => api.localStatus(),
  work: () => api.superAgentWork().catch(() => [] as MachineWork[]),
};

export function prefetchOverview() {
  const today = formatLocalDate(new Date());
  const bounds = rangeBounds({ preset: "today", from: "", to: "" }, today);
  prefetchUsage({
    period: resolvePeriod("auto", bounds),
    from: bounds.from,
    to: bounds.to,
    filter: {},
    machines: [],
  });
  prefetchCachedResource("agentInstances", loaders.agentInstances, STALE_MS);
  prefetchCachedResource("unifiedAgents", loaders.unifiedAgents, STALE_MS);
  prefetchCachedResource("channelHealth", loaders.channelHealth, STALE_MS);
  prefetchCachedResource("frameworkHealth", loaders.frameworkHealth, STALE_MS);
  prefetchCachedResource("fleetPresence", loaders.fleet, STALE_MS);
  prefetchCachedResource("usageSources", loaders.usageSources, STALE_MS);
  prefetchCachedResource("usageDisplaySettings", loaders.usageDisplaySettings, 60_000);
  prefetchCachedResource("localStatus", loaders.localStatus, 60_000);
  prefetchCachedResource("overviewWork", loaders.work, STALE_MS);
}

type AttentionItem = {
  id: string;
  category: string;
  title: string;
  detail: string;
  href: string;
  targetID?: string;
  targetName?: string;
};

type AgentOverviewEntry = {
  key: string;
  name: string;
  runtime: string;
  enabled: boolean;
  avatar?: string;
  channels: Channel[];
  channelCount: number;
  activeWorkCount: number;
  targetID?: string;
  targetName?: string;
};

export function OverviewPanel() {
  const { language, t } = useI18n();
  const [range, setRange] = useState<OverviewRange>("today");
  const [trendDimension, setTrendDimension] = useState<TrendDimension>("total");
  const [today, setToday] = useState(() => formatLocalDate(new Date()));

  const bounds = useMemo(() => rangeBounds({ preset: range, from: "", to: "" }, today), [range, today]);
  const period = resolvePeriod("auto", bounds);
  const usageRequest = useMemo<UsageRequest>(() => ({
    period,
    from: bounds.from,
    to: bounds.to,
    filter: {},
    machines: [],
  }), [period, bounds.from, bounds.to]);

  const usage = useUsageReport(usageRequest, { pollMs: USAGE_POLL_MS, live: true });
  const settings = useCachedResource<UsageDisplaySettings>("usageDisplaySettings", loaders.usageDisplaySettings, 60_000);
  const agentInstances = useCachedResource<AgentInstance[]>("agentInstances", loaders.agentInstances, STALE_MS);
  const unifiedAgents = useCachedResource<SuperAgent[]>("unifiedAgents", loaders.unifiedAgents, STALE_MS);
  const channels = useCachedResource<Targeted<Channel>[] | Channel[]>("channelHealth", loaders.channelHealth, STALE_MS);
  const frameworks = useCachedResource<Targeted<FrameworkSmokeResult>[]>("frameworkHealth", loaders.frameworkHealth, STALE_MS);
  const fleet = useCachedResource<FleetView>("fleetPresence", loaders.fleet, STALE_MS);
  const sources = useCachedResource<Targeted<CursorUsageSourceStatus>[] | CursorUsageSourceStatus[]>("usageSources", loaders.usageSources, STALE_MS);
  const localStatus = useCachedResource<Status>("localStatus", loaders.localStatus, 60_000);
  const work = useCachedResource<MachineWork[]>("overviewWork", loaders.work, STALE_MS);

  const followDate = useCallback(() => {
    const current = formatLocalDate(new Date());
    setToday((previous) => (previous === current ? previous : current));
  }, []);
  usePolling(followDate, USAGE_POLL_MS);

  const reloadLive = useCallback(() => {
    void agentInstances.reload();
    void unifiedAgents.reload();
    void channels.reload();
    void frameworks.reload();
    void fleet.reload();
    void sources.reload();
    void work.reload();
  }, [
    agentInstances.reload,
    unifiedAgents.reload,
    channels.reload,
    frameworks.reload,
    fleet.reload,
    sources.reload,
    work.reload,
  ]);
  usePolling(reloadLive, LIVE_POLL_MS);

  const reloadAll = useCallback(() => {
    followDate();
    void usage.reload();
    void settings.reload();
    void localStatus.reload();
    reloadLive();
  }, [followDate, usage.reload, settings.reload, localStatus.reload, reloadLive]);

  const preferences = settings.data;
  const cnyRate = validCNYRate(preferences?.cny_rate ?? 7);
  const currency = preferences?.currency ?? "cny";
  const formatCost = useCallback(
    (costUSD: number) => formatUsageCost(costUSD, currency, cnyRate, language),
    [currency, cnyRate, language],
  );
  const secondaryCurrency = currency === "cny" ? "usd" : "cny";
  const secondaryCurrencyLabel = currency === "cny" ? "USD" : "RMB";

  const allInstances = agentInstances.data ?? [];
  const primaryInstances = useMemo(() => allInstances.filter((item) => !isAgentPart(item)), [allInstances]);
  const unifiedList = unifiedAgents.data ?? [];
  const routedAgents = useMemo(() => agentsWithoutRow(unifiedList, allInstances), [unifiedList, allInstances]);
  const channelList = (channels.data ?? []) as Targeted<Channel>[];
  const frameworkResults = useMemo(() => latestFrameworkResults(frameworks.data ?? []), [frameworks.data]);
  const fleetMachines = fleet.data?.machines ?? [];
  const sourceList = (sources.data ?? []) as Targeted<CursorUsageSourceStatus>[];

  const registryMetrics = useMemo(
    () => agentRegistryMetrics(primaryInstances, channelList, routedAgents, unifiedList),
    [primaryInstances, channelList, routedAgents, unifiedList],
  );
  const enabledAgentCount = useMemo(
    () => primaryInstances.filter((item) => item.enabled).length + routedAgents.filter((item) => item.enabled).length,
    [primaryInstances, routedAgents],
  );

  const liveWork = useMemo(() => flattenWork(work.data ?? []), [work.data]);
  const workBoard = useMemo(() => buildTasks(liveWork), [liveWork]);
  const workCounts = useMemo(() => boardCounts(workBoard), [workBoard]);
  const activeTasks = useMemo(() => workBoard.tasks.filter((task) => task.active), [workBoard.tasks]);
  const activeTimers = useMemo(
    () => workBoard.timers.filter(({ timer }) => timer.status === "active"),
    [workBoard.timers],
  );
  const activeWorkCount = workCounts.tasks + workCounts.routing;

  const activeWorkByAgent = useMemo(() => {
    const counts = new Map<string, number>();
    const bump = (targetID: string, superAgentID: string) => {
      const key = `${targetID || "local"}::${superAgentID}`;
      counts.set(key, (counts.get(key) ?? 0) + 1);
    };
    for (const task of activeTasks) bump(task.target_id, task.super_agent_id);
    for (const item of workBoard.incoming) bump(item.target_id, item.super_agent_id);
    return counts;
  }, [activeTasks, workBoard.incoming]);

  const agentEntries = useMemo<AgentOverviewEntry[]>(() => {
    const entries: AgentOverviewEntry[] = [];
    for (const instance of primaryInstances) {
      const unified = unifiedAgentFor(instance, unifiedList);
      const bound = boundChannelsForAgent(instance, channelList);
      const mergedChannels = unified ? agentChannels(unified, channelList, bound) : bound;
      const machineID = resourceTargetID(instance);
      const busyCount = unified ? (activeWorkByAgent.get(`${machineID}::${unified.id}`) ?? 0) : 0;
      entries.push({
        key: targetKey(instance.target_id, instance.id),
        name: instance.name || instance.id,
        runtime: instance.runtime_id || unified?.router_runtime || "",
        enabled: instance.enabled,
        avatar: unified?.avatar,
        channels: mergedChannels,
        channelCount: mergedChannels.length,
        activeWorkCount: busyCount,
        targetID: instance.target_id,
        targetName: instance.target_name,
      });
    }
    for (const agent of routedAgents) {
      const bound = agentChannels(agent, channelList);
      const machineID = resourceTargetID(agent);
      entries.push({
        key: targetKey(agent.target_id, agent.id),
        name: agent.name || agent.id,
        runtime: agent.router_runtime || agent.worker_runtimes?.[0] || "",
        enabled: agent.enabled,
        avatar: agent.avatar,
        channels: bound,
        channelCount: bound.length,
        activeWorkCount: activeWorkByAgent.get(`${machineID}::${agent.id}`) ?? 0,
        targetID: agent.target_id,
        targetName: agent.target_name,
      });
    }
    return entries.sort((left, right) => (
      right.activeWorkCount - left.activeWorkCount
      || Number(right.enabled) - Number(left.enabled)
      || right.channelCount - left.channelCount
      || left.name.localeCompare(right.name)
    ));
  }, [primaryInstances, routedAgents, unifiedList, channelList, activeWorkByAgent]);

  const channelSummary = useMemo(() => summarizeChannelHealth(channelList), [channelList]);
  const frameworkSummary = useMemo(
    () => summarizeFrameworkHealth(frameworks.data ?? [], (kind) => runtimeLabel(kind, t)),
    [frameworks.data, t],
  );
  const fleetMachineSummary = useMemo(() => summarizeMachines(fleetMachines), [fleetMachines]);
  const machineSummary = useMemo<HealthSummary>(() => {
    if (fleetMachines.length > 0) return fleetMachineSummary;
    if (localStatus.data?.ok) {
      return { total: 1, healthy: 1, issues: 0, inactive: 0, pending: 0, issueLabels: [], level: "healthy" };
    }
    return fleetMachineSummary;
  }, [fleetMachines.length, fleetMachineSummary, localStatus.data?.ok]);
  const sourceSummary = useMemo(() => summarizeUsageSources(sourceList), [sourceList]);

  const healthResources = [channels, frameworks, fleet, sources];
  const healthFirstLoad = healthResources.some((resource) => resource.loading && !resource.hasValue);
  const healthLoadErrors = healthResources.filter((resource) => resource.error && !resource.loading).length;
  const healthAttentionCount = channelSummary.issues
    + frameworkSummary.issues
    + fleetMachineSummary.issues
    + sourceSummary.issues
    + healthLoadErrors;
  const healthConfiguredCount = channelSummary.total
    + frameworkSummary.total
    + machineSummary.total
    + sourceSummary.total;

  const attentionItems = useMemo<AttentionItem[]>(() => {
    const items: AttentionItem[] = [];
    for (const channel of channelList) {
      if (!channel.enabled || channelIsHealthy(channel)) continue;
      items.push({
        id: `channel:${targetKey(channel.target_id, channel.id)}`,
        category: t("overview.channelConnections"),
        title: channel.bot_name || channel.name || channel.id,
        detail: channel.error || channel.state || t("common.disconnected"),
        href: "#channels",
        targetID: channel.target_id,
        targetName: channel.target_name,
      });
    }
    for (const result of frameworkResults) {
      if (result.ok) continue;
      items.push({
        id: `framework:${targetKey(result.target_id, result.kind)}`,
        category: t("overview.frameworkAvailability"),
        title: runtimeLabel(result.kind, t),
        detail: result.error_detail || result.error_kind || t("health.testFailed"),
        href: "#frameworks",
        targetID: result.target_id,
        targetName: result.target_name,
      });
    }
    for (const machine of fleetMachines) {
      if (machine.online) continue;
      items.push({
        id: `machine:${machine.id}`,
        category: t("health.machines"),
        title: machine.name || machine.id,
        detail: t("health.offlineDetail"),
        href: "#machines",
      });
    }
    for (const source of sourceList) {
      const issue = usageSourceIssue(source);
      if (!source.connected || !issue) continue;
      items.push({
        id: `source:${targetKey(source.target_id, source.source)}`,
        category: t("health.usageSources"),
        title: "Cursor",
        detail: issue === source.last_error ? issue : sourceStatusLabel(issue, t),
        href: "#usage",
        targetID: source.target_id,
        targetName: source.target_name,
      });
    }
    return items;
  }, [channelList, frameworkResults, fleetMachines, sourceList, t]);

  const agentNames = useMemo<AgentNames>(() => {
    const agents = new Map<string, string>();
    for (const agent of allInstances) if (agent.name) agents.set(agent.id, agent.name);
    for (const agent of unifiedList) {
      if (!agent.name) continue;
      agents.set(agent.id, agent.name);
      agents.set(agent.id.replace(/^sa_/, "sar_"), agent.name);
    }
    const channelNames = new Map<string, string>();
    for (const channel of channelList) channelNames.set(channel.id, channel.bot_name || channel.name);
    return { agents, channels: channelNames };
  }, [allInstances, unifiedList, channelList]);

  const labelAgent = useCallback((key: string) => {
    const worker = key.match(/^agent:saw_(sa_[^_]+)_(.+)$/);
    if (worker) {
      const name = agentNames.agents.get(worker[1]);
      if (name) return `${name} · ${runtimeLabel(worker[2], t)}`;
    }
    return agentLabel(key, agentNames, t);
  }, [agentNames, t]);
  const labelMachine = useCallback((id: string, name: string) => (id === "local" ? localMachineLabel(t) : name || id), [t]);
  const labelModel = useCallback((model: string) => model.trim() || t("overview.unknownModel"), [t]);

  const report = usage.report;
  const totals = report?.totals;
  const tokens = totals ? totalTokens(totals) : 0;
  const cacheTokens = (totals?.cache_read_tokens ?? 0) + (totals?.cache_write_tokens ?? 0);
  const usageMachines = report?.by_machine ?? [];
  const showMachines = usage.targets.length > 1 || usageMachines.length > 1;
  const rangeLabel = t(`range.${range}`);

  const now = useMemo(() => new Date(), [usage.updatedAt, today]);
  const timeline = useMemo(() => timelineFor(report, bounds, period, now), [report, bounds, period, now]);
  const trendSeries = useMemo(() => buildTrendSeries(trendDimension, report, timeline, period, {
    total: t("overview.trend.total"),
    other: t("overview.trend.other"),
    unknownModel: t("overview.unknownModel"),
    unattributed: t("overview.trend.unattributedModel"),
    runtime: (id) => runtimeLabel(id, t),
    machine: labelMachine,
  }), [trendDimension, report, timeline, period, t, labelMachine]);

  const usageHrefFor = useCallback((filter?: { dimension: FilterDimension; value: string }) => {
    const filters = {
      machines: [] as string[],
      runtimes: [] as string[],
      models: [] as string[],
      agents: [] as string[],
    };
    if (filter) filters[filter.dimension] = [filter.value];
    const query = viewToHashQuery({ ...DEFAULT_VIEW, preset: range, filters });
    return `#usage${query ? `?${query}` : ""}`;
  }, [range]);

  const usageHref = usageHrefFor();
  const refreshing = usage.loading
    || agentInstances.loading
    || unifiedAgents.loading
    || channels.loading
    || frameworks.loading
    || fleet.loading
    || sources.loading
    || work.loading;
  const updatedAt = Math.max(
    usage.updatedAt || 0,
    agentInstances.updatedAt || 0,
    channels.updatedAt || 0,
    frameworks.updatedAt || 0,
    fleet.updatedAt || 0,
    work.updatedAt || 0,
  );
  const locale = language === "zh" ? "zh-CN" : "en-US";
  const formatShortTime = (value?: string) => (
    value ? new Date(value).toLocaleString(locale, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" }) : ""
  );
  const elapsed = (value?: string) => (value ? formatDuration(Date.now() - Date.parse(value)) : "");
  const agentsLoaded = agentInstances.hasValue || unifiedAgents.hasValue;
  const workLoaded = work.hasValue;
  const dimmedUsage = usage.stale || (usage.loading && !report);

  const visibleWorkItems = useMemo(() => {
    const items: Array<
      | { kind: "routing"; rank: number; key: string; title: string; agent: string; targetID?: string; targetName?: string; detail: string; duration: string }
      | { kind: "task"; rank: number; key: string; status: "running" | "queued"; title: string; agent: string; targetID?: string; targetName?: string; detail: string; duration: string }
    > = [];
    for (const incoming of workBoard.incoming) {
      items.push({
        kind: "routing",
        rank: 1,
        key: `routing:${targetKey(incoming.target_id, incoming.id)}`,
        title: incoming.title || incoming.text || incoming.thread_key || incoming.id,
        agent: incoming.super_agent_name || incoming.super_agent_id,
        targetID: incoming.target_id,
        targetName: incoming.target_name,
        detail: incoming.actor_name || incoming.actor || "",
        duration: elapsed(incoming.received_at),
      });
    }
    for (const task of activeTasks) {
      const status = task.tally.running > 0 ? "running" : "queued";
      items.push({
        kind: "task",
        rank: status === "running" ? 0 : 2,
        key: `task:${task.key}`,
        status,
        title: task.title || task.key,
        agent: task.super_agent_name || task.super_agent_id,
        targetID: task.target_id,
        targetName: task.target_name,
        detail: t("overview.workWorkersTally", {
          running: task.tally.running,
          queued: task.tally.queued,
          done: task.tally.done,
        }),
        duration: elapsed(task.started_at),
      });
    }
    return items.sort((left, right) => left.rank - right.rank);
  }, [workBoard.incoming, activeTasks, t]);

  const machineTileText = fleetMachines.length > 0
    ? t("health.machinesSummary", { healthy: fleetMachineSummary.healthy, total: fleetMachineSummary.total })
    : localStatus.data?.ok
      ? (localStatus.data.version
        ? t("overview.localMachineOnline", { version: `v${localStatus.data.version}` })
        : t("overview.localMachineOnlineShort"))
      : t("health.noFleet");

  return (
    <div className="page-stack overview-dashboard">
      <section className="surface overview-lead">
        <div className="surface-header statistics-header">
          <div>
            <h2 className="sr-only">{t("nav.overview")}</h2>
            <p className="subtle-copy">{t("overview.subtitle")}</p>
          </div>
          <div className="statistics-header-actions">
            <a
              href="#health"
              className={`status-badge overview-health-pill ${healthFirstLoad || healthConfiguredCount === 0 ? "" : healthAttentionCount > 0 ? "warning" : "success"}`}
              role="status"
            >
              {healthFirstLoad
                ? <Clock3 size={13} />
                : healthAttentionCount > 0
                  ? <AlertTriangle size={13} />
                  : <CheckCircle2 size={13} />}
              {healthFirstLoad
                ? t("common.loading")
                : healthAttentionCount > 0
                  ? t("overview.healthAttention", { count: healthAttentionCount })
                  : healthConfiguredCount === 0
                    ? t("overview.healthNotConfigured")
                    : t("health.allGood")}
            </a>
            <SlidingSelection
              className="segmented statistics-range"
              selected={range}
              role="group"
              aria-label={t("overview.statisticsRange")}
            >
              {OVERVIEW_RANGES.map((value) => (
                <button
                  key={value}
                  type="button"
                  className={range === value ? "active" : ""}
                  aria-pressed={range === value}
                  onClick={() => setRange(value)}
                >
                  {t(`range.${value}`)}
                </button>
              ))}
            </SlidingSelection>
            <div className="activity-line overview-updated-at" aria-live="polite">
              <Clock3 size={14} />
              <span>{t("overview.lastUpdated")} {updatedAt ? new Date(updatedAt).toLocaleTimeString() : "—"}</span>
            </div>
            <HeaderActions>
              <button className="ghost-action" type="button" onClick={reloadAll} disabled={refreshing}>
                <RefreshCw size={14} className={refreshing ? "spin" : undefined} />
                {t("common.refresh")}
              </button>
            </HeaderActions>
          </div>
        </div>

        <div className="overview-kpi-grid">
          <OverviewKpiTile
            href="#agents"
            icon={<Bot size={15} />}
            label={t("overview.kpiAgents")}
            value={agentsLoaded ? formatTokens(registryMetrics.agentCount) : "—"}
            detail={agentsLoaded
              ? (registryMetrics.agentCount > 0
                ? t("overview.kpiAgentsDetail", { enabled: enabledAgentCount, channels: registryMetrics.channelCount })
                : t("overview.kpiAgentsEmpty"))
              : t("common.loading")}
          />
          <OverviewKpiTile
            href="#work"
            icon={<ListChecks size={15} />}
            label={t("overview.kpiActiveWork")}
            value={workLoaded ? formatTokens(activeWorkCount) : "—"}
            detail={workLoaded
              ? (activeWorkCount > 0
                ? t("overview.kpiWorkDetail", { running: workCounts.running, queued: workCounts.queued, timers: workCounts.timers })
                : workCounts.timers > 0
                  ? t("overview.kpiWorkIdleWithTimers", { timers: workCounts.timers })
                  : t("overview.kpiWorkIdle"))
              : t("common.loading")}
          />
          <OverviewKpiTile
            href={usageHref}
            icon={<Gauge size={15} />}
            label={`${t("overview.totalTokens")} · ${rangeLabel}`}
            value={totals ? formatTokens(tokens) : "—"}
            detail={totals
              ? `${t("overview.input")} ${formatTokens(totals.input_tokens)} · ${t("overview.output")} ${formatTokens(totals.output_tokens)}${cacheTokens > 0 ? ` · ${t("usage.cacheRead")} ${formatTokens(totals.cache_read_tokens)}` : ""}`
              : t("common.loading")}
          />
          <OverviewKpiTile
            href={usageHref}
            icon={<CircleDollarSign size={15} />}
            label={`${t("overview.estimatedAmount")} · ${rangeLabel}`}
            value={totals ? formatCost(totals.cost_usd) : "—"}
            detail={totals
              ? `${t("overview.kpiCostDetail", { sessions: formatTokens(totals.sessions ?? 0), requests: formatTokens(totals.records ?? 0) })} · ${formatUsageCost(totals.cost_usd, secondaryCurrency, cnyRate, language)} ${secondaryCurrencyLabel}`
              : t("common.loading")}
          />
        </div>
      </section>

      {usage.error && <div className="surface surface-body error" role="alert">{usage.error}</div>}
      {(report?.warnings ?? []).map((warning) => <div className="surface surface-body warning" key={warning}>{warning}</div>)}

      <section className={`surface overview-statistics${dimmedUsage ? " is-loading" : ""}`} aria-busy={usage.loading}>
        <div className="surface-body statistics-body">
          <div className="usage-trend-card">
            <div className="usage-trend-heading">
              <div>
                <div className="usage-trend-title">
                  <h3>{t("overview.tokenTrend")}</h3>
                  <span className="usage-trend-total">{formatTokens(tokens)}</span>
                </div>
                <span>{rangeLabel} · {t(`period.${period}`)}</span>
              </div>
              <div className="overview-trend-controls">
                <SlidingSelection
                  className="trend-dimension-toggle"
                  selected={trendDimension}
                  role="group"
                  aria-label={t("overview.trendBreakdown")}
                >
                  {TREND_DIMENSIONS.filter((dimension) => dimension !== "machine" || showMachines).map((dimension) => (
                    <button
                      key={dimension}
                      className={trendDimension === dimension ? "active" : ""}
                      type="button"
                      aria-pressed={trendDimension === dimension}
                      onClick={() => setTrendDimension(dimension)}
                    >
                      {t(`overview.trend.${dimension}`)}
                    </button>
                  ))}
                </SlidingSelection>
                <a className="ghost-action" href={usageHref}>
                  {t("overview.openUsage")}
                  <ArrowRight size={14} />
                </a>
              </div>
            </div>
            <UsageTrendChart keys={timeline} series={trendSeries} period={period} totalTokens={tokens} loading={usage.loading && !report} />
          </div>

          <div className={`overview-rankings${showMachines ? " with-machines" : ""}`}>
            <OverviewRanking
              title={t("overview.frameworkRanking")}
              icon={<Bot size={16} />}
              emptyText={t("overview.noFrameworkUsage")}
              totalTokens={tokens}
              items={(report?.by_runtime ?? []).map((runtime) => ({
                id: runtime.runtime,
                label: runtimeLabel(runtime.runtime, t),
                tokens: runtime.tokens,
                href: usageHrefFor({ dimension: "runtimes", value: runtime.runtime }),
                icon: <BrandIcon name={runtime.runtime} />,
              }))}
            />
            <OverviewRanking
              title={t("overview.modelRanking")}
              icon={<Brain size={16} />}
              emptyText={t("overview.noModelUsage")}
              totalTokens={tokens}
              items={(report?.by_model ?? []).map((model) => ({
                id: model.model,
                label: labelModel(model.model),
                tokens: model.tokens,
                href: usageHrefFor({ dimension: "models", value: model.model }),
                icon: <BrandIcon name={model.model} kind="model" />,
              }))}
            />
            <OverviewRanking
              title={t("usage.agentRanking")}
              icon={<FolderGit2 size={16} />}
              emptyText={t("usage.noAgentUsage")}
              totalTokens={tokens}
              items={(report?.by_agent ?? []).map((agent) => ({
                id: agent.agent,
                label: labelAgent(agent.agent),
                title: agent.agent,
                tokens: agent.tokens,
                href: usageHrefFor({ dimension: "agents", value: agent.agent }),
                icon: agent.agent.startsWith("agent:") || agent.agent.startsWith("channel:")
                  ? <Bot size={16} />
                  : <FolderGit2 size={16} />,
              }))}
            />
            {showMachines && (
              <OverviewRanking
                title={t("usage.machineRanking")}
                icon={<MonitorDot size={16} />}
                emptyText={t("usage.noMachineUsage")}
                totalTokens={tokens}
                items={usageMachines.map((machine) => ({
                  id: machine.target_id,
                  label: labelMachine(machine.target_id, machine.target_name),
                  tokens: totalTokens(machine.totals),
                  href: usageHrefFor({ dimension: "machines", value: machine.target_id }),
                  icon: <MonitorDot size={16} />,
                }))}
              />
            )}
          </div>
        </div>
      </section>

      <section className="surface overview-health-section">
        <div className="surface-header overview-health-header">
          <div>
            <h2>{t("overview.systemHealth")}</h2>
            <p className="subtle-copy">{t("overview.systemHealthHint")}</p>
          </div>
          <a className="ghost-action" href="#health">
            {t("overview.openHealth")}
            <ArrowRight size={14} />
          </a>
        </div>
        <div className="health-summary-grid">
          <OverviewHealthTile
            icon={<Cable size={18} />}
            title={t("overview.channelConnections")}
            summary={channelSummary}
            loading={channels.loading && !channels.hasValue}
            error={channels.error}
            href="#channels"
            t={t}
            text={channelSummary.total > 0
              ? t("overview.channelHealthSummary", {
                healthy: channelSummary.healthy,
                enabled: Math.max(0, channelSummary.total - channelSummary.inactive),
                inactive: channelSummary.inactive,
              })
              : t("overview.noChannelsConfigured")}
          />
          <OverviewHealthTile
            icon={<DatabaseZap size={18} />}
            title={t("overview.frameworkAvailability")}
            summary={frameworkSummary}
            loading={frameworks.loading && !frameworks.hasValue}
            error={frameworks.error}
            href="#frameworks"
            t={t}
            text={frameworkSummary.total > 0
              ? t("overview.frameworkHealthSummary", { healthy: frameworkSummary.healthy, total: frameworkSummary.total })
              : t("overview.noFrameworkTests")}
          />
          <OverviewHealthTile
            icon={<MonitorDot size={18} />}
            title={t("health.machines")}
            summary={machineSummary}
            loading={fleet.loading && !fleet.hasValue && localStatus.loading && !localStatus.hasValue}
            error={fleet.error}
            href="#machines"
            t={t}
            text={machineTileText}
          />
          <OverviewHealthTile
            icon={<Gauge size={18} />}
            title={t("health.usageSources")}
            summary={sourceSummary}
            loading={sources.loading && !sources.hasValue}
            error={sources.error}
            href="#usage"
            t={t}
            text={sourceSummary.total > 0
              ? t("health.sourcesSummary", { healthy: sourceSummary.healthy, total: sourceSummary.total })
              : t("health.noSourcesConnected")}
          />
        </div>

        {attentionItems.length > 0 && (
          <div className="overview-attention-block" aria-label={t("overview.needsAttention")}>
            <div className="overview-attention-heading">
              <AlertTriangle size={14} aria-hidden="true" />
              <span>{t("overview.needsAttention")} ({attentionItems.length})</span>
            </div>
            <div className="overview-list">
              {attentionItems.slice(0, MAX_ATTENTION_ITEMS).map((item) => (
                <div className="overview-row overview-attention-row" key={item.id}>
                  <span className="status-badge warning">
                    <span className="status-dot" />
                    {item.category}
                  </span>
                  <div className="overview-row-copy">
                    <div className="overview-row-title">
                      <strong>{item.title}</strong>
                      <TargetBadge target_id={item.targetID} target_name={item.targetName} />
                    </div>
                    {item.detail && <small className="overview-row-warning">{item.detail}</small>}
                  </div>
                  <a className="ghost-action" href={item.href}>
                    {t("overview.resolveHealth")}
                    <ArrowRight size={13} />
                  </a>
                </div>
              ))}
            </div>
          </div>
        )}
      </section>

      <div className="overview-pulse-grid">
        <section className="surface overview-pulse-section">
          <div className="surface-header">
            <div>
              <h2>{t("overview.activeWorkTitle")}</h2>
              <p className="subtle-copy">{t("overview.activeWorkHint")}</p>
            </div>
            <a className="ghost-action" href="#work">
              {t("overview.openWork")}
              <ArrowRight size={14} />
            </a>
          </div>
          {visibleWorkItems.length > 0 ? (
            <div className="overview-list">
              {visibleWorkItems.slice(0, MAX_WORK_ITEMS).map((item) => {
                const statusLabel = item.kind === "routing"
                  ? t("overview.statusRouting")
                  : item.status === "running"
                    ? t("overview.statusRunning")
                    : t("overview.statusQueued");
                const tone = item.kind === "task" && item.status === "running" ? "success" : "warning";
                return (
                  <a className="overview-row overview-work-row overview-row-link" href="#work" key={item.key}>
                    <span className={`status-badge ${tone}`}>
                      <span className="status-dot" />
                      {statusLabel}
                    </span>
                    <div className="overview-row-copy">
                      <div className="overview-row-title">
                        <strong title={item.title}>{item.title}</strong>
                        <TargetBadge target_id={item.targetID} target_name={item.targetName} />
                      </div>
                      <small>{[item.agent, item.detail].filter(Boolean).join(" · ")}</small>
                    </div>
                    {item.duration && <span className="overview-row-meta">{item.duration}</span>}
                  </a>
                );
              })}
              {visibleWorkItems.length > MAX_WORK_ITEMS && (
                <a className="overview-more-link" href="#work">
                  {t("overview.moreItems", { count: visibleWorkItems.length - MAX_WORK_ITEMS })}
                  <ArrowRight size={13} />
                </a>
              )}
            </div>
          ) : activeTimers.length > 0 ? (
            <div className="overview-list">
              {activeTimers.slice(0, 4).map(({ timer }) => (
                <a className="overview-row overview-work-row overview-row-link" href="#work" key={targetKey(timer.target_id, timer.id)}>
                  <span className="status-badge">
                    <AlarmClock size={12} />
                    {t("overview.statusFollowUp")}
                  </span>
                  <div className="overview-row-copy">
                    <div className="overview-row-title">
                      <strong>{timerTitle(timer)}</strong>
                      <TargetBadge target_id={timer.target_id} target_name={timer.target_name} />
                    </div>
                    <small>{timer.super_agent_name || timer.super_agent_id}</small>
                  </div>
                  {timer.due_at && (
                    <span className="overview-row-meta">{t("overview.dueAt", { time: formatShortTime(timer.due_at) })}</span>
                  )}
                </a>
              ))}
            </div>
          ) : (
            <div className="overview-empty-row">{work.loading && !work.hasValue ? t("common.loading") : t("overview.activeWorkEmpty")}</div>
          )}
        </section>

        <section className="surface overview-pulse-section">
          <div className="surface-header">
            <div>
              <h2>{t("overview.agentsTitle")}</h2>
              <p className="subtle-copy">{t("overview.agentsHint")}</p>
            </div>
            <a className="ghost-action" href="#agents">
              {t("overview.openAgents")}
              <ArrowRight size={14} />
            </a>
          </div>
          {agentEntries.length > 0 ? (
            <div className="overview-list">
              {agentEntries.slice(0, MAX_AGENT_ITEMS).map((agent) => (
                <a className="overview-row overview-row-link overview-agent-row" href="#agents" key={agent.key}>
                  <AgentAvatar avatar={agent.avatar} channels={agent.channels} iconSize={15} />
                  <div className="overview-row-copy">
                    <div className="overview-row-title">
                      <strong>{agent.name}</strong>
                      <TargetBadge target_id={agent.targetID} target_name={agent.targetName} />
                    </div>
                    <small>
                      {[
                        agent.runtime ? runtimeLabel(agent.runtime, t) : "",
                        agent.channelCount > 0 ? t("overview.agentChannelsCount", { count: agent.channelCount }) : "",
                      ].filter(Boolean).join(" · ") || "—"}
                    </small>
                  </div>
                  <span className={`status-badge ${agent.activeWorkCount > 0 ? "success" : agent.enabled ? "" : "warning"}`}>
                    <span className="status-dot" />
                    {agent.activeWorkCount > 0
                      ? t("overview.agentBusy", { count: agent.activeWorkCount })
                      : agent.enabled
                        ? t("overview.agentEnabled")
                        : t("overview.agentDisabled")}
                  </span>
                </a>
              ))}
              {agentEntries.length > MAX_AGENT_ITEMS && (
                <a className="overview-more-link" href="#agents">
                  {t("overview.moreItems", { count: agentEntries.length - MAX_AGENT_ITEMS })}
                  <ArrowRight size={13} />
                </a>
              )}
            </div>
          ) : (
            <div className="overview-empty-row">
              {agentInstances.loading && !agentsLoaded ? t("common.loading") : t("overview.agentsEmpty")}
            </div>
          )}
        </section>
      </div>
    </div>
  );
}

function OverviewKpiTile({
  href,
  icon,
  label,
  value,
  detail,
}: {
  href: string;
  icon: ReactNode;
  label: string;
  value: ReactNode;
  detail: ReactNode;
}) {
  return (
    <a className="overview-kpi-tile" href={href}>
      <span className="overview-kpi-label">
        {icon}
        <span>{label}</span>
      </span>
      <strong>{value}</strong>
      <small>{detail}</small>
    </a>
  );
}

type RankingEntry = {
  id: string;
  label: string;
  title?: string;
  tokens: number;
  href: string;
  icon: ReactNode;
};

function OverviewRanking({
  title,
  icon,
  emptyText,
  totalTokens: total,
  items,
}: {
  title: string;
  icon: ReactNode;
  emptyText: string;
  totalTokens: number;
  items: RankingEntry[];
}) {
  const ranked = items
    .filter((item) => item.tokens > 0)
    .sort((left, right) => right.tokens - left.tokens || left.id.localeCompare(right.id))
    .slice(0, 3);

  return (
    <section className="statistics-summary-card framework-ranking-card" aria-label={title}>
      <header>
        <span className="statistics-summary-title">{icon}{title}</span>
        <span className="ranking-top-label">TOP 3</span>
      </header>
      <div className="framework-ranking-list">
        {ranked.length > 0 ? ranked.map((item) => (
          <a
            key={item.id}
            href={item.href}
            className="framework-rank-row overview-rank-link"
            title={item.title ?? item.label}
          >
            <span className="framework-rank-icon">{item.icon}</span>
            <span className="framework-rank-copy">
              <strong>{item.label}</strong>
              <span>{formatTokens(item.tokens)} tokens</span>
            </span>
            <span className="framework-rank-share">{formatShare(item.tokens, total)}</span>
          </a>
        )) : <div className="framework-ranking-empty">{emptyText}</div>}
      </div>
    </section>
  );
}

function OverviewHealthTile({
  icon,
  title,
  summary,
  loading,
  error,
  text,
  href,
  t,
}: {
  icon: ReactNode;
  title: string;
  summary: HealthSummary;
  loading: boolean;
  error: string | null;
  text: string;
  href: string;
  t: Translate;
}) {
  const attention = Boolean(error) || summary.issues > 0;
  const status = loading
    ? t("common.loading")
    : error
      ? t("overview.healthUnavailable")
      : summary.issues > 0
        ? t("overview.healthIssues", { count: summary.issues })
        : summary.total === 0
          ? t("overview.healthNotConfigured")
          : t("overview.healthNormal");
  return (
    <a className="health-summary-tile" href={href}>
      <span className={`overview-health-icon ${attention ? "warning" : summary.total > 0 ? "success" : ""}`}>{icon}</span>
      <span className="health-summary-copy">
        <strong>{title}</strong>
        <span>{loading ? t("common.loading") : error ? t("overview.healthLoadFailed") : text}</span>
      </span>
      <span className={`status-badge ${attention ? "warning" : summary.total > 0 && !loading ? "success" : ""}`}>
        <span className="status-dot" />
        {status}
      </span>
    </a>
  );
}
