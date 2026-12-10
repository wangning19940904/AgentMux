// REST data layer. cc-switch used Tauri IPC (invoke); here we talk to the Go
// daemon's HTTP API so the same React UI serves both the WebUI and the Wails
// desktop shell.

export * from "./types";
export * from "./client";
export * from "./desktop";
export * from "./fleet";
export * from "./mailbox";
export * from "./phoneCalls";
export * from "./library";
export * from "./frameworkOperations";
export * from "./diagnostics";
import { activeMachineScope, activeRemoteID, APIError, fleetMonitorQuery, fleetQuery, get, getChecked, getLocal, post, put, putChecked, putLocal, postChecked, postProgress, postQuery, postQueryChecked, del, delChecked } from "./client";
import type { Targeted } from "./fleet";
import { fleetCall, fleetGet, fleetMode, fleetReadArray, fleetReadValues, interactiveFleetGet, operationFor, singleTargetID, writeTargetIDs } from "./fleet";
import { observationGet, observationPost } from "./observability";
import { FrameworkOperationBody, FrameworkOperationsUnsupported, followFrameworkOperationJob, startFrameworkOperationJob } from "./frameworkOperations";
import { testRemoteHost, updateRemoteHost, statusRemoteHost, importRemoteHost } from "./remote";
import { selectSystemDirectory } from "./desktop";
import type {
  FleetView,
  HubClientLink,
  HubBackupView,
  HubReplicationInfo,
  HubFrontView,
  FeishuAddBotResult,
  FeishuChatList,
  FeishuScopeStatus,
  FeishuUser,
  FeishuUserAuth,
  FeishuUserAuthPoll,
  FeishuUserAuthStart,
  FeishuUserList,
  SlackChatList,
  SlackScopeStatus,
  SlackUser,
  SlackUserList,
  SlackVerifyResult,
  SuperAgent,
  SuperAgentActivity,
  SuperAgentWork,
  SuperAgentTaskPage,
  MachineWork,
  SuperAgentPlan,
  SuperAgentQuestionAsk,
  NeedsYouItem,
  SuperAgentPersona,
  SuperAgentMemoryTiers,
  SuperAgentMemoryVersion,
  SuperAgentTicketDiff,
  SuperAgentTicket,
  SuperAgentReviewNote,
  SuperAgentReport,
  SuperAgentRouter,
  SuperAgentPromptPart,
  SuperAgentRouterList,
  SuperAgentGitHubSetup,
  SuperAgentSetupResult,
  SuperAgentTrigger,
  AgentInstance,
  AgentSession,
  BundleInstallResult,
  CLIAuthSession,
  CLIAuthStatus,
  CLIInstallResult,
  CLIUpdateCheck,
  Channel,
  ChannelConversation,
  ChannelFeedback,
  ChannelInteraction,
  ChannelTask,
  DevicePairingCode,
  PassiveDeviceAdded,
  DiscoveredRemoteHost,
  FeishuSetupBeginResponse,
  WeChatSetupBeginResponse,
  WeChatSetupPollResponse,
  FeishuSetupPollResponse,
  FeishuAutomationBeginResponse,
  FeishuAutomationPollResponse,
  FeishuAutomationResult,
  GitHubAccount,
  GitHubAccountRequest,
  GitHubAgentLogin,
  GitHubOperator,
  FeedbackReport,
  FleetBatchResult,
  FleetSyncApplyResult,
  FleetSyncPathMapping,
  FleetSyncPreview,
  FrameworkAuthStatus,
  FrameworkRuntimeSettings,
  FrameworkSmokeResult,
  FrameworkHealthRecord,
  FrameworkHealthResponse,
  FrameworkHealthSettings,
  FrameworkTestRequest,
  FrameworkInstallResult,
  FrameworkInstallSettings,
  FrameworkInstallSettingsResponse,
  FrameworkLoginResult,
  FrameworkLoginSessionStatus,
  FrameworkUpdateCheck,
  FrameworksResponse,
  GuardPolicy,
  KeepAwakeRequest,
  KeepAwakeStatus,
  MCPServer,
  MarketplaceSkill,
  MachineTarget,
  SystemMetrics,
  MemoryEntry,
  HistorySearchRequest,
  HistorySearchResult,
  UsageDisplaySettings,
  MeetingInvitation,
	MeetingDetail,
  MeetingJoinResult,
  MeetingOverview,
	MeetingResponseMode,
	MeetingTurn,
  ObservationInsight,
  ObservationIntegration,
  ObservationIntegrationActionResult,
  ObservationOverview,
  ObservationSettings,
  ObservationTrace,
  ObservationTraceDetail,
  ObservationTraceFilters,
  Orchestration,
  OrchestrationTask,
  OperationProgress,
  RemoteHost,
  RemoteSSHConfigSyncResult,
  SessionMessage,
  Skill,
  Status,
  SystemDirectoryListing,
  Account,
  AccountData,
  AccountIdentity,
  OwnAccount,
  AccountRole,
  AuthSession,
  IdentifyResult,
  DeviceApproval,
  PairedDevice,
  PhoneDevice,
  TerminalSessionView,
  ToolsResponse,
	TTSCatalogStatus,
	TTSModel,
  Trigger, EventSource, EventSubscription, EventSubscriptionInput, EventSubscriptionResult, EventDelivery, EventDeliveryPage,
  UsageReport,
  UsageReportFilter,
  UsageTarget,
  UsageTotals,
  CursorUsageActionResult,
  CursorUsageSourceStatus,
  WorkspaceInitResult,
} from "./types";
import { confirmAction } from "../components/ConfirmDialog";

// A machine on a build from before usage filters ignores them and answers
// with all of its usage. Adding that to a filtered report would be wrong, so
// such a machine is left out and named. Every build that filters also sends
// the filter choices (facets), which is how the two are told apart.
export function usageFilterActive(filter: UsageReportFilter = {}) {
  return Boolean(filter.models?.length || filter.runtimes?.length || filter.agents?.length);
}

export function mergeFleetUsage(batch: FleetBatchResult<UsageReport>, options: { filtered?: boolean } = {}): UsageReport {
  const reports: Array<{ targetID: string; targetName: string; report: UsageReport }> = [];
  const warnings: string[] = [];
  for (const target of batch.targets) {
    const response = operationFor<UsageReport>(target.responses, "usage");
    if (options.filtered && response?.ok && response.data?.totals && !response.data.facets) {
      warnings.push(`${target.target.name}: runs an older AgentMux that cannot filter usage, so it is left out of this view; update it to include it`);
    } else if (response?.ok && response.data?.totals) {
      reports.push({ targetID: target.target.id, targetName: target.target.name, report: response.data });
    } else {
      warnings.push(`${target.target.name}: ${response?.error || "unavailable"}`);
    }
  }
  if (reports.length === 0) throw new Error(warnings.join("; ") || "No machine returned usage data.");

  const totals = emptyUsageTotals();
  const buckets = new Map<string, UsageTotals>();
  const bucketRuntimes = new Map<string, Map<string, { tokens: number; cost_usd: number; estimated_tokens: number }>>();
  const bucketModels = new Map<string, Map<string, { tokens: number; cost_usd: number; estimated_tokens: number }>>();
  const models = new Map<string, { tokens: number; cost_usd: number; estimated_tokens: number }>();
  const sources = new Map<string, { tokens: number; cost_usd: number; estimated_tokens: number }>();
  const agents = new Map<string, { tokens: number; cost_usd: number; estimated_tokens: number }>();
  const runtimes = new Map<string, { tokens: number; cost_usd: number; estimated_tokens: number }>();
  const facets = { models: new Map<string, number>(), runtimes: new Map<string, number>(), agents: new Map<string, number>() };
  for (const item of reports) {
    addUsageTotals(totals, item.report.totals);
    for (const bucket of item.report.buckets ?? []) {
      addUsageTotalsMap(buckets, bucket.key, bucket.totals);
      const runtimesForBucket = bucketRuntimes.get(bucket.key) ?? new Map<string, { tokens: number; cost_usd: number; estimated_tokens: number }>();
      for (const runtime of bucket.by_runtime ?? []) {
        addUsageStat(runtimesForBucket, runtime.runtime, runtime.tokens, runtime.cost_usd, runtime.estimated_tokens);
      }
      bucketRuntimes.set(bucket.key, runtimesForBucket);
      const modelsForBucket = bucketModels.get(bucket.key) ?? new Map<string, { tokens: number; cost_usd: number; estimated_tokens: number }>();
      for (const model of bucket.by_model ?? []) {
        addUsageStat(modelsForBucket, model.model, model.tokens, model.cost_usd, model.estimated_tokens);
      }
      bucketModels.set(bucket.key, modelsForBucket);
    }
    for (const stat of item.report.by_model ?? []) addUsageStat(models, stat.model, stat.tokens, stat.cost_usd, stat.estimated_tokens);
    for (const stat of item.report.by_source ?? []) addUsageStat(sources, stat.source, stat.tokens, stat.cost_usd, stat.estimated_tokens);
    // An agent or project key means the same thing on every machine: agent
    // IDs are unique, and a project directory names one repository.
    for (const stat of item.report.by_agent ?? []) addUsageStat(agents, stat.agent, stat.tokens, stat.cost_usd);
    for (const dimension of ["models", "runtimes", "agents"] as const) {
      for (const facet of item.report.facets?.[dimension] ?? []) {
        facets[dimension].set(facet.value, (facets[dimension].get(facet.value) ?? 0) + (facet.tokens || 0));
      }
    }
    for (const stat of item.report.by_runtime ?? []) addUsageStat(runtimes, stat.runtime, stat.tokens, stat.cost_usd, stat.estimated_tokens);
  }
  const first = reports[0].report;
  const requestedTimezone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  for (const item of reports) {
    if (requestedTimezone && item.report.timezone && item.report.timezone !== requestedTimezone) {
      warnings.push(`${item.targetName}: usage buckets use ${item.report.timezone} instead of ${requestedTimezone}`);
    }
  }
  return {
    period: first.period,
    from: first.from,
    to: first.to,
    timezone: requestedTimezone || first.timezone,
    totals,
    buckets: [...buckets].sort(([left], [right]) => left.localeCompare(right)).map(([key, value]) => ({
      key,
      totals: value,
      by_model: usageStats(bucketModels.get(key) ?? new Map(), "model"),
      by_runtime: usageStats(bucketRuntimes.get(key) ?? new Map(), "runtime"),
    })),
    by_model: usageStats(models, "model"),
    by_source: usageStats(sources, "source"),
    by_agent: usageStats(agents, "agent"),
    by_runtime: usageStats(runtimes, "runtime"),
    by_machine: reports.map((item) => ({
      target_id: item.targetID,
      target_name: item.targetName,
      totals: item.report.totals,
      buckets: item.report.buckets ?? [],
    })),
    facets: { models: usageFacetValues(facets.models), runtimes: usageFacetValues(facets.runtimes), agents: usageFacetValues(facets.agents) },
    warnings,
  };
}

function usageFacetValues(totals: Map<string, number>) {
  return [...totals].map(([value, tokens]) => ({ value, tokens }))
    .sort((left, right) => right.tokens - left.tokens || left.value.localeCompare(right.value));
}

export function usagePath(period: string, from = "", to = "", filter: UsageReportFilter = {}) {
  const params = new URLSearchParams({ period });
  if (from) params.set("from", from);
  if (to) params.set("to", to);
  const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  if (timezone) params.set("timezone", timezone);
  for (const model of filter.models ?? []) params.append("model", model);
  for (const runtime of filter.runtimes ?? []) params.append("runtime", runtime);
  for (const agent of filter.agents ?? []) params.append("agent", agent);
  return `/api/v1/usage?${params.toString()}`;
}

function emptyUsageTotals(): UsageTotals {
  return { input_tokens: 0, output_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0, cost_usd: 0, records: 0, sessions: 0, estimated_tokens: 0, estimated_records: 0 };
}

function addUsageTotals(target: UsageTotals, value: UsageTotals) {
  target.input_tokens += value.input_tokens || 0;
  target.output_tokens += value.output_tokens || 0;
  target.cache_read_tokens += value.cache_read_tokens || 0;
  target.cache_write_tokens += value.cache_write_tokens || 0;
  target.cost_usd += value.cost_usd || 0;
  target.records += value.records || 0;
  target.sessions += value.sessions || 0;
  target.estimated_tokens += value.estimated_tokens || 0;
  target.estimated_records += value.estimated_records || 0;
}

function addUsageTotalsMap(target: Map<string, UsageTotals>, key: string, value: UsageTotals) {
  const current = target.get(key) ?? emptyUsageTotals();
  addUsageTotals(current, value);
  target.set(key, current);
}

function addUsageStat(target: Map<string, { tokens: number; cost_usd: number; estimated_tokens: number }>, key: string, tokens: number, cost: number, estimated = 0) {
  const current = target.get(key) ?? { tokens: 0, cost_usd: 0, estimated_tokens: 0 };
  current.tokens += tokens || 0;
  current.cost_usd += cost || 0;
  current.estimated_tokens += estimated || 0;
  target.set(key, current);
}

function usageStats(target: Map<string, { tokens: number; cost_usd: number; estimated_tokens: number }>, key: "model" | "source" | "agent" | "runtime") {
  return [...target].map(([name, value]) => ({ [key]: name, ...value })).sort((left, right) => right.cost_usd - left.cost_usd) as never;
}

export function mergeFleetObservationOverview(batch: FleetBatchResult<ObservationOverview>): ObservationOverview {
  const merged: ObservationOverview = {
    traces: 0, spans: 0, events: 0, model_requests: 0, tool_calls: 0,
    failed_traces: 0, partial_traces: 0, active_agents: 0, usage: {}, coverage: [], recent_traces: [],
  };
  let success = 0;
  const warnings: string[] = [];
  for (const target of batch.targets) {
    const response = operationFor<ObservationOverview>(target.responses, "overview");
    if (!response?.ok || !response.data) {
      warnings.push(`${target.target.name}: ${response?.error || "unavailable"}`);
      continue;
    }
    success += 1;
    const value = response.data;
    for (const key of ["traces", "spans", "events", "model_requests", "tool_calls", "failed_traces", "partial_traces", "active_agents"] as const) {
      merged[key] = (merged[key] ?? 0) + (value[key] ?? 0);
    }
    for (const key of ["input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens", "reasoning_tokens", "tool_tokens", "total_tokens", "cost_usd"] as const) {
      merged.usage![key] = (merged.usage?.[key] ?? 0) + (value.usage?.[key] ?? 0);
    }
    merged.coverage!.push(...(value.coverage ?? []).map((coverage) => ({
      ...coverage,
      source: `${target.target.name} · ${coverage.source}`,
    })));
    merged.recent_traces!.push(...(value.recent_traces ?? []).map((trace) => ({
      ...trace, target_id: target.target.id, target_name: target.target.name,
    })));
  }
  if (!success) throw new Error(warnings.join("; ") || "No machine returned observability data.");
  merged.error_rate = (merged.traces ?? 0) > 0 ? (merged.failed_traces ?? 0) / (merged.traces ?? 1) : 0;
  merged.recent_traces = (merged.recent_traces ?? [])
    .sort((left, right) => Date.parse(right.started_at) - Date.parse(left.started_at))
    .slice(0, 20);
  (merged as ObservationOverview & { warnings?: string[] }).warnings = warnings;
  return merged;
}

function mergeFleetFrameworks(batch: FleetBatchResult<FrameworksResponse>): FrameworksResponse {
  const result: FrameworksResponse = { prereqs: { node: true, npm: true }, frameworks: [], warnings: [] };
  let success = 0;
  for (const target of batch.targets) {
    const response = operationFor<FrameworksResponse>(target.responses, "frameworks");
    if (!response?.ok || !response.data) {
      result.warnings!.push(`${target.target.name}: ${response?.error || "unavailable"}`);
      continue;
    }
    success += 1;
    result.prereqs.node = result.prereqs.node && response.data.prereqs.node;
    result.prereqs.npm = result.prereqs.npm && response.data.prereqs.npm;
    result.frameworks.push(...(response.data.frameworks ?? []).map((item) => ({ ...item, target_id: target.target.id, target_name: target.target.name })));
  }
  if (!success) throw new Error(result.warnings?.join("; ") || "No machine returned framework data.");
  return result;
}

function mergeFleetTools(batch: FleetBatchResult<ToolsResponse>): ToolsResponse {
  const result: ToolsResponse = { cli: [], bundles: [], frameworks: [], skills: [], mcp: [], marketplace: [], warnings: [] };
  const marketplace = new Map<string, MarketplaceSkill>();
  let success = 0;
  for (const target of batch.targets) {
    const response = operationFor<ToolsResponse>(target.responses, "tools");
    if (!response?.ok || !response.data) {
      result.warnings!.push(`${target.target.name}: ${response?.error || "unavailable"}`);
      continue;
    }
    success += 1;
    result.cli.push(...(response.data.cli ?? []).map((item) => ({ ...item, target_id: target.target.id, target_name: target.target.name })));
    result.bundles.push(...(response.data.bundles ?? []).map((item) => ({ ...item, target_id: target.target.id, target_name: target.target.name })));
    result.frameworks.push(...(response.data.frameworks ?? []).map((item) => ({ ...item, target_id: target.target.id, target_name: target.target.name })));
    result.skills.push(...(response.data.skills ?? []).map((item) => ({ ...item, target_id: target.target.id, target_name: target.target.name })));
    result.mcp.push(...(response.data.mcp ?? []).map((item) => ({ ...item, target_id: target.target.id, target_name: target.target.name })));
    for (const item of response.data.marketplace ?? []) marketplace.set(`${item.repo}:${item.path}`, item);
  }
  result.marketplace = [...marketplace.values()];
  if (!success) throw new Error(result.warnings?.join("; ") || "No machine returned tool data.");
  return result;
}

// superAgentAction runs a Ticket or timer action on the machine that keeps it.
async function superAgentAction(path: string, id: string, targetID?: string) {
  if (!targetID || targetID === activeMachineScope()) return post<{ ok: boolean }>(path, { id });
  return (await fleetCall<{ ok: boolean }>({ key: "action", method: "POST", path, body: { id } }, [targetID], { confirm: false })).first;
}

// superAgentRead asks one machine for a read of its agents' work: the
// machine the open view talks to, or a machine of the fleet. null when the
// machine is on a build without the route.
async function superAgentRead<T>(targetID: string, path: string): Promise<T | null> {
  if (!fleetMode()) {
    try {
      return await getChecked<T>(path);
    } catch (error) {
      if (error instanceof APIError && [404, 405].includes(error.status) && !String(error.body.error ?? "").includes("task not found")) return null;
      throw error;
    }
  }
  const batch = await fleetMonitorQuery<T>([{ key: "read", path }], [targetID]);
  const response = operationFor<T>(batch.targets[0]?.responses ?? [], "read");
  if (response?.ok && response.data) return response.data;
  if (response && [404, 405].includes(response.status) && !String(response.error ?? "").includes("task not found")) return null;
  throw new Error(response?.error || "unavailable");
}

export const api = {
  eventSources: () => getChecked<EventSource[]>("/api/v1/event-sources"),
  eventSubscriptions: () => getChecked<EventSubscription[]>("/api/v1/event-subscriptions"),
  saveEventSubscription: (sub: EventSubscriptionInput) => postChecked<EventSubscriptionResult>("/api/v1/event-subscriptions", sub),
  deleteEventSubscription: (id: string) => del(`/api/v1/event-subscriptions?id=${encodeURIComponent(id)}`),
  testEventSubscription: (id: string) => postChecked("/api/v1/event-subscriptions/test", { id }),
  rotateEventSecret: (id: string) => postChecked<{signing_secret: string}>("/api/v1/event-subscriptions/rotate-secret", { id }),
  eventDeliveries: (subscriptionID = "", status = "", offset = 0) => getChecked<EventDeliveryPage>(`/api/v1/event-deliveries?subscription_id=${encodeURIComponent(subscriptionID)}&status=${encodeURIComponent(status)}&limit=25&offset=${offset}`),
  eventDelivery: (id: string) => getChecked<EventDelivery>(`/api/v1/event-deliveries?id=${encodeURIComponent(id)}`),
  retryEventDelivery: (id: string) => postChecked("/api/v1/event-deliveries/retry", { id }),

  // SSH remote control. These paths intentionally bypass the selected target.
  remoteHosts: () => get<RemoteHost[]>("/api/v1/remote/hosts"),
  fleetTargets: () => getLocal<MachineTarget[]>("/api/v1/remote/fleet/targets"),
  machineStatus: (targetIDs?: string[]) =>
    fleetMonitorQuery<SystemMetrics>([{ key: "metrics", path: "/api/v1/system/metrics" }], targetIDs),
  discoveredRemoteHosts: () =>
    get<DiscoveredRemoteHost[]>("/api/v1/remote/discovered-hosts"),
  upsertRemoteHost: (host: Partial<RemoteHost>) =>
    postChecked<RemoteHost>("/api/v1/remote/hosts", host),
  syncRemoteHostsFromSSHConfig: () =>
    postChecked<RemoteSSHConfigSyncResult>("/api/v1/remote/hosts/sync-ssh-config", {}),
  importRemoteHost,
  createDevicePairingCode: (name: string) =>
    postChecked<DevicePairingCode>("/api/v1/devices/pairing-codes", { name }, { local: true }),
  addPassiveDevice: (invite: string, name: string) =>
    postChecked<PassiveDeviceAdded>("/api/v1/devices/passive", { invite, name }, { local: true }),
  deleteRemoteHost: (id: string) =>
    del<{ ok: boolean }>(`/api/v1/remote/hosts?id=${encodeURIComponent(id)}`),
  testRemoteHost,
  statusRemoteHost,
  updateRemoteHost,
  previewFleetSync: (payload: {
    source_target_id: string;
    destination_target_ids: string[];
    categories?: string[];
    include_credentials?: boolean;
    preserve_activation?: boolean;
    path_mappings?: Record<string, FleetSyncPathMapping[]>;
  }) => postChecked<FleetSyncPreview>("/api/v1/remote/sync/preview", payload),
  applyFleetSync: (planID: string) =>
    postChecked<FleetSyncApplyResult>("/api/v1/remote/sync/apply", { plan_id: planID }),

  status: () => get<Status>("/api/v1/status"),
  localStatus: () => getLocal<Status>("/api/v1/status"),
  hubReplication: () => getLocal<HubReplicationInfo>("/api/v1/hub/replication"),
  hubBackup: () => getLocal<HubBackupView>("/api/v1/hub/backup"),
  startHubBackup: (hostID: string) => postChecked<HubBackupView>("/api/v1/hub/backup", { host_id: hostID }, { local: true }),
  stopHubBackup: () => delChecked<{ ok: boolean; warning?: string }>("/api/v1/hub/backup"),
  // A machine as the primary hub behind this server (hub_front.go).
  hubFront: () => getLocal<HubFrontView>("/api/v1/hub/front"),
  setHubPrimary: (deviceID: string) => postChecked<HubFrontView>("/api/v1/hub/front/primary", { device_id: deviceID }, { local: true }),
  stopHubFront: () => delChecked<{ front: HubFrontView; warning?: string }>("/api/v1/hub/front"),
  hubClientLink: () => getChecked<HubClientLink>("/api/v1/hub/client-link", { local: true }),
  fleet: () => getLocal<FleetView>("/api/v1/fleet"),
  keepAwakeStatus: () => get<KeepAwakeStatus>("/api/v1/system/keep-awake"),
  setKeepAwake: (request: KeepAwakeRequest) =>
    put<KeepAwakeStatus>("/api/v1/system/keep-awake", request),
  requestKeepAwakeAccessibility: () => postChecked<{ opened: boolean }>("/api/v1/system/keep-awake/accessibility", {}),
  platforms: () => fleetMode() ? fleetReadValues<string>("/api/v1/platforms") : get<string[]>("/api/v1/platforms"),
  agents: () => fleetMode() ? fleetReadValues<string>("/api/v1/agents") : get<string[]>("/api/v1/agents"),
  agentInstances: () => fleetMode() ? fleetReadArray<AgentInstance>("/api/v1/agent-instances") : get<AgentInstance[] | null>("/api/v1/agent-instances"),
  upsertAgentInstance: async (agent: Partial<AgentInstance>, targetIDs?: string[]) => {
    const targets = targetIDs ?? writeTargetIDs(agent.target_id);
    if (targets.length === 1 && targets[0] === activeMachineScope() && activeMachineScope() !== "all") {
      return postChecked<AgentInstance>("/api/v1/agent-instances", agent);
    }
    const payload = { ...agent };
    delete payload.target_id;
    delete payload.target_name;
    if (!payload.id && targets[0] === "all") payload.id = `agent-${crypto.randomUUID().replace(/-/g, "").slice(0, 12)}`;
    return (await fleetCall<AgentInstance>({ key: "agent", method: "POST", path: "/api/v1/agent-instances", body: payload }, targets)).first;
  },
  initializeAgentWorkspace: (payload: { id?: string } | Partial<AgentInstance>) =>
    postChecked<WorkspaceInitResult>("/api/v1/agent-instances/initialize", payload),
  deleteAgentInstance: async (id: string, targetID?: string) => {
    const targets = writeTargetIDs(targetID);
    const path = `/api/v1/agent-instances?id=${encodeURIComponent(id)}`;
    if (targets.length === 1 && targets[0] === activeMachineScope() && activeMachineScope() !== "all") return del<{ ok: boolean }>(path);
    return (await fleetCall<{ ok: boolean }>({ key: "agent", method: "DELETE", path }, targets)).first;
  },

  // Accounts and sign-in always concern this Console's own origin, never the
  // selected remote machine.
  authSession: () => getChecked<AuthSession>("/api/v1/auth/session", { local: true }),
  identify: (login: string) =>
    postChecked<IdentifyResult>("/api/v1/auth/identify", { login }, { local: true }),
  // requestSignupCode mails a 6-digit code to the address someone signs up
  // with; register then sends it as email_code.
  requestSignupCode: (email: string) =>
    postChecked<{ ok: boolean; expires_in_minutes: number }>("/api/v1/auth/register/code", { email }, { local: true }),
  register: (payload: { login: string; display_name?: string; password: string; email?: string; email_code?: string }) =>
    postChecked<{ account: AccountIdentity; status: "pending" }>("/api/v1/auth/register", payload, { local: true }),
  // A forgotten password: a reset link goes to the account's confirmed
  // address. The answer is the same whether or not an account matches.
  forgotPassword: (login: string) =>
    postChecked<{ ok: boolean; message: string }>("/api/v1/auth/password/forgot", { login }, { local: true }),
  resetPassword: (token: string, password: string) =>
    postChecked<{ account: AccountIdentity; signed_in: boolean }>("/api/v1/auth/password/reset", { token, password }, { local: true }),
  verifyEmail: (token: string) =>
    postChecked<{ email: string; email_verified: boolean }>("/api/v1/auth/email/verify", { token }, { local: true }),
  ownAccount: () => getChecked<OwnAccount>("/api/v1/auth/account", { local: true }),
  setOwnEmail: (email: string) =>
    postChecked<{ account: Account; verification_sent: boolean }>("/api/v1/auth/email", { email }, { local: true }),
  resendVerification: () => postChecked<{ account: Account }>("/api/v1/auth/email/resend", {}, { local: true }),
  unlinkGoogle: () => postChecked<{ account: Account }>("/api/v1/auth/google/unlink", {}, { local: true }),
  signIn: (login: string, password: string) =>
    postChecked<{ account: AccountIdentity }>("/api/v1/auth/sign-in", { login, password }, { local: true }),
  // The device calls sign this machine itself in or out: one account per
  // machine, kept by its AgentMux. Only the machine's own app may make them.
  deviceIdentify: (login: string) =>
    postChecked<IdentifyResult>("/api/v1/auth/device/identify", { login }, { local: true }),
  deviceRequestSignupCode: (email: string) =>
    postChecked<{ ok: boolean; expires_in_minutes: number }>("/api/v1/auth/device/register/code", { email }, { local: true }),
  deviceRegister: (payload: { login: string; display_name?: string; password: string; email?: string; email_code?: string }) =>
    postChecked<{ account: AccountIdentity; status: "pending" }>("/api/v1/auth/device/register", payload, { local: true }),
  deviceForgotPassword: (login: string) =>
    postChecked<{ ok: boolean; message: string }>("/api/v1/auth/device/password/forgot", { login }, { local: true }),
  // googleExchange collects a Google sign-in an app started in the system
  // browser (the desktop app in hosted mode); it answers 202 until the
  // browser part is done.
  googleExchange: (verifier: string) =>
    postChecked<{ account: AccountIdentity }>("/api/v1/auth/google/exchange", { verifier }, { local: true }),
  // deviceGoogleExchange collects the Google sign-in the desktop app started
  // in the system browser; it answers 202 until the browser part is done.
  deviceGoogleExchange: (verifier: string) =>
    postChecked<{ account: AccountIdentity }>("/api/v1/auth/device/google/exchange", { verifier }, { local: true }),
  deviceSignIn: (login: string, password: string) =>
    postChecked<{ account: AccountIdentity }>("/api/v1/auth/device/sign-in", { login, password }, { local: true }),
  deviceSetup: (payload: { login: string; display_name?: string; password: string }) =>
    postChecked<{ account: AccountIdentity; existing?: boolean }>("/api/v1/auth/device/setup", payload, { local: true }),
  deviceSignOut: () => postChecked<{ ok: boolean }>("/api/v1/auth/device/sign-out", {}, { local: true }),
  deviceForget: (login: string) => postChecked<{ ok: boolean }>("/api/v1/auth/device/forget", { login }, { local: true }),
  // A node signs in with its hub's account: by password, or once a hub
  // approves. Any other account means leaving the hub first.
  deviceRequestApproval: (login: string) =>
    postChecked<{ approval: DeviceApproval }>("/api/v1/auth/device/approval", { login }, { local: true }),
  deviceApprovalStatus: (id: string) =>
    getChecked<{ approval?: DeviceApproval; account?: AccountIdentity }>(`/api/v1/auth/device/approval?id=${encodeURIComponent(id)}`, { local: true }),
  deviceLeaveHub: (payload: { login: string; display_name?: string; password: string }) =>
    postChecked<{ account: AccountIdentity }>("/api/v1/auth/device/leave-hub", payload, { local: true }),
  // Sign-ins from other machines waiting for the signed-in account.
  pendingApprovals: () => getChecked<{ approvals: DeviceApproval[] }>("/api/v1/auth/approvals", { local: true }),
  decideApproval: (id: string, approve: boolean) =>
    postChecked<{ approval: DeviceApproval }>("/api/v1/auth/approvals/decide", { id, approve }, { local: true }),
  signOut: () => postChecked<{ ok: boolean }>("/api/v1/auth/sign-out", {}, { local: true }),
  setupFirstAdmin: (payload: { login: string; display_name?: string; password: string }) =>
    // existing: accounts already existed at the authority (another hub of
    // the group) and this login and password signed in to one of them.
    postChecked<{ account: Account; existing?: boolean }>("/api/v1/auth/setup", payload, { local: true }),
  changeOwnPassword: (currentPassword: string, newPassword: string) =>
    postChecked<{ ok: boolean }>("/api/v1/auth/password", { current_password: currentPassword, new_password: newPassword }, { local: true }),
  accounts: () => getChecked<Account[]>("/api/v1/accounts", { local: true }),
  saveAccount: (payload: { id?: string; login?: string; display_name?: string; role?: AccountRole; status?: Account["status"]; password?: string; email?: string }) =>
    postChecked<{ account: Account; password?: string }>("/api/v1/accounts", payload, { local: true }),
  resetAccountPassword: (id: string, password?: string) =>
    postChecked<{ ok: boolean; password?: string }>("/api/v1/accounts/password", { id, password }, { local: true }),
  // rejectRegistration turns a pending registration down; approving one is
  // saveAccount with status "active".
  rejectRegistration: (id: string) =>
    postChecked<{ ok: boolean }>("/api/v1/accounts/reject", { id }, { local: true }),
  // accountData counts what an account owns; deleteAccount deletes it, and
  // what it owns too when deleteData is set (otherwise that passes to the
  // administrators).
  accountData: (id: string) => getChecked<AccountData>(`/api/v1/accounts/data?id=${encodeURIComponent(id)}`, { local: true }),
  deleteAccount: (id: string, deleteData: boolean) =>
    postChecked<{ ok: boolean }>("/api/v1/accounts/delete", { id, delete_data: deleteData }, { local: true }),
  pairedDevices: () => getChecked<{ devices: PairedDevice[] }>("/api/v1/devices", { local: true }).then((result) => result.devices ?? []),
  removePairedDevice: (id: string) => delChecked(`/api/v1/devices?id=${encodeURIComponent(id)}`),
  // phones lists the phone apps signed in (an administrator sees every
  // account's, a member their own); signOutPhone ends one's session.
  phones: () => getChecked<{ phones: PhoneDevice[] | null }>("/api/v1/devices/phones", { local: true }).then((result) => result.phones ?? []),
  signOutPhone: (id: string) => delChecked(`/api/v1/devices/phones?id=${encodeURIComponent(id)}`),
  // assignDeviceOwner hands a device to an account; an empty accountID
  // returns it to administrators only. Administrator-only. The device
  // registry lives on the hub this Console talks to, so the call stays local
  // unless a linked machine is named.
  assignDeviceOwner: (id: string, accountID: string, targetID?: string) => {
    const body = { id, account_id: accountID };
    if (targetID && targetID !== "local") {
      return fleetCall<{ ok: boolean }>({ key: "owner", method: "POST", path: "/api/v1/devices/owner", body }, [targetID], { confirm: false })
        .then((result) => result.first);
    }
    return postChecked<{ ok: boolean }>("/api/v1/devices/owner", body, { local: true });
  },
  tools: () => activeMachineScope() === "all"
    ? fleetQuery<ToolsResponse>([{ key: "tools", path: "/api/v1/tools" }]).then(mergeFleetTools)
    : get<ToolsResponse>("/api/v1/tools"),
  updateToolDescription: (kind: "cli" | "skill", id: string, description: string, targetID: string) =>
    fleetCall<{ ok: boolean; description: string; warning?: string }>({
      key: "description", method: "POST", path: "/api/v1/tools/description", body: { kind, id, description },
    }, [targetID], { confirm: false }).then((result) => result.first),
	ttsModels: () => getChecked<TTSCatalogStatus>("/api/v1/tts/models"),
	downloadTTSModel: (id: string, onProgress: (progress: OperationProgress) => void) =>
		postProgress<TTSModel>("/api/v1/tts/models/download/stream", { id }, onProgress),
	deleteTTSModel: (id: string) =>
		del<TTSCatalogStatus>(`/api/v1/tts/models?id=${encodeURIComponent(id)}`),
  installCLI: (
    id: string,
    action: "install" | "update" | "uninstall",
    onProgress?: (progress: OperationProgress) => void,
    acknowledgeInternal = false,
    targetIDs?: string[],
  ) => {
    if (targetIDs || fleetMode()) {
      const targets = targetIDs ?? ["all"];
      onProgress?.({ phase: "fleet", detail: "Applying to selected machines", percent: 10 });
      return fleetCall<CLIInstallResult>({
        key: "install", method: "POST", path: "/api/v1/tools/cli/install",
        body: { id, action, acknowledge_internal: acknowledgeInternal },
      }, targets, { confirm: targetIDs ? false : undefined }).then((result) => {
        onProgress?.({ phase: "complete", percent: 100 });
        return result;
      });
    }
    const request = onProgress
      ? postProgress<CLIInstallResult>("/api/v1/tools/cli/install/stream", { id, action, acknowledge_internal: acknowledgeInternal }, onProgress)
      : postChecked<CLIInstallResult>("/api/v1/tools/cli/install", { id, action, acknowledge_internal: acknowledgeInternal });
    return request.then((result) => ({ first: result, successes: [result], errors: [] as string[] }));
  },
  installBundle: (id: string, onProgress?: (progress: OperationProgress) => void, acknowledgeInternal = false) =>
    fleetMode()
      ? (onProgress?.({ phase: "fleet", detail: "Applying to all available machines", percent: 10 }), fleetCall<BundleInstallResult>({ key: "install", method: "POST", path: "/api/v1/tools/bundles/install", body: { id, acknowledge_internal: acknowledgeInternal } }, ["all"]).then((result) => { onProgress?.({ phase: "complete", percent: 100 }); return result.first; }))
      : onProgress
      ? postProgress<BundleInstallResult>("/api/v1/tools/bundles/install/stream", { id, acknowledge_internal: acknowledgeInternal }, onProgress)
      : postChecked<BundleInstallResult>("/api/v1/tools/bundles/install", { id, acknowledge_internal: acknowledgeInternal }),
  checkCLIUpdate: (id: string, targetID?: string) => targetID
    ? fleetCall<CLIUpdateCheck>({ key: "check", method: "POST", path: "/api/v1/tools/cli/check", body: { id } }, [targetID], { confirm: false }).then((result) => result.first)
    : post<CLIUpdateCheck>("/api/v1/tools/cli/check", { id }),
  cliAuth: (id: string, targetID?: string) => targetID
    ? fleetGet<CLIAuthStatus>(`/api/v1/tools/cli/auth?id=${encodeURIComponent(id)}`, targetID)
    : getChecked<CLIAuthStatus>(`/api/v1/tools/cli/auth?id=${encodeURIComponent(id)}`),
  startCLIAuth: (id: string, force = false, targetID?: string) => targetID
    ? fleetCall<CLIAuthSession>({ key: "login", method: "POST", path: "/api/v1/tools/cli/auth/login", body: { id, force } }, [targetID], { confirm: false }).then((result) => result.first)
    : postChecked<CLIAuthSession>("/api/v1/tools/cli/auth/login", { id, force }),
  cliAuthSession: (sessionID: string, targetID?: string) => targetID
    ? fleetGet<CLIAuthSession>(`/api/v1/tools/cli/auth/login?session_id=${encodeURIComponent(sessionID)}`, targetID)
    : getChecked<CLIAuthSession>(`/api/v1/tools/cli/auth/login?session_id=${encodeURIComponent(sessionID)}`),
  cancelCLIAuth: (sessionID: string, targetID?: string) => targetID
    ? fleetCall<{ ok: boolean }>({ key: "login", method: "POST", path: "/api/v1/tools/cli/auth/login/cancel", body: { session_id: sessionID } }, [targetID], { confirm: false }).then((result) => result.first)
    : postChecked<{ ok: boolean }>("/api/v1/tools/cli/auth/login/cancel", { session_id: sessionID }),
  syncCLISkills: (id: string, onProgress?: (progress: OperationProgress) => void) =>
    fleetMode()
      ? (onProgress?.({ phase: "fleet", percent: 10 }), fleetCall<CLIInstallResult>({ key: "sync", method: "POST", path: "/api/v1/tools/cli/skills/sync", body: { id } }, ["all"]).then((result) => { onProgress?.({ phase: "complete", percent: 100 }); return result.first; }))
      : onProgress
      ? postProgress<CLIInstallResult>("/api/v1/tools/cli/skills/sync/stream", { id }, onProgress)
      : postChecked<CLIInstallResult>("/api/v1/tools/cli/skills/sync", { id }),
  selectDirectory: (defaultDirectory = "") => selectSystemDirectory(defaultDirectory),
  directories: (path = "", targetID?: string) => {
    const remoteID = targetID ? (targetID === "local" ? "" : targetID) : activeRemoteID();
    return remoteID
      ? getChecked<SystemDirectoryListing>(
          `/api/v1/remote/directories?id=${encodeURIComponent(remoteID)}&path=${encodeURIComponent(path)}`, { local: true }
        )
      : getChecked<SystemDirectoryListing>(`/api/v1/system/directories?path=${encodeURIComponent(path)}`, { local: true });
  },
  ensureDirectory: (path: string, targetID?: string) => {
    const remoteID = targetID ? (targetID === "local" ? "" : targetID) : activeRemoteID();
    return postChecked<{ path: string }>(
      remoteID
        ? `/api/v1/remote/directories?id=${encodeURIComponent(remoteID)}`
        : "/api/v1/system/directories",
      { path },
      { local: true },
    );
  },

  // AgentMux Frameworks: detect & install agent frameworks
  frameworks: () => activeMachineScope() === "all"
    ? fleetQuery<FrameworksResponse>([{ key: "frameworks", path: "/api/v1/frameworks" }]).then(mergeFleetFrameworks)
    : get<FrameworksResponse>("/api/v1/frameworks"),
  frameworkRuntimeSettings: (kind: string, workDir = "", targetID?: string) => {
    const path =
      `/api/v1/frameworks/runtime-settings?kind=${encodeURIComponent(kind)}` +
        (workDir ? `&work_dir=${encodeURIComponent(workDir)}` : "");
    return interactiveFleetGet<FrameworkRuntimeSettings>(path, targetID);
  },
  // Runs the framework with a model and checks that it replies "ok". It spends
  // one short model call, so it only runs when a user asks for it.
  frameworkTest: (request: FrameworkTestRequest, targetID?: string) => targetID && targetID !== "local"
    ? fleetCall<FrameworkSmokeResult>({ key: "test", method: "POST", path: "/api/v1/frameworks/test", body: request }, [targetID], { confirm: false }).then((result) => result.first)
    : postChecked<FrameworkSmokeResult>("/api/v1/frameworks/test", request),
  frameworkHealth: (targetID?: string) =>
    interactiveFleetGet<FrameworkHealthResponse>("/api/v1/frameworks/health", targetID)
      .then((value): FrameworkHealthResponse => ({ ...value, results: value?.results ?? [] })),
  // Checks one framework now. The machine shares concurrent rechecks, skips
  // one within 30 seconds of the last check and a usage limit before its reset.
  recheckFramework: (kind: string, targetID?: string) => targetID && targetID !== "local"
    ? fleetCall<FrameworkHealthRecord>({ key: "recheck", method: "POST", path: "/api/v1/frameworks/health/recheck", body: { kind } }, [targetID], { confirm: false }).then((result) => result.first)
    : postChecked<FrameworkHealthRecord>("/api/v1/frameworks/health/recheck", { kind }),
  // Periodic checks are set per machine.
  saveFrameworkHealthSettings: (settings: FrameworkHealthSettings, targetID?: string) => targetID && targetID !== "local"
    ? fleetCall<FrameworkHealthSettings>({ key: "health-settings", method: "PUT", path: "/api/v1/frameworks/health/settings", body: settings }, [targetID], { confirm: false }).then((result) => result.first)
    : putChecked<FrameworkHealthSettings>("/api/v1/frameworks/health/settings", settings),
  // The latest test results of every framework on the machines in view.
  frameworkHealthOverview: async (): Promise<Targeted<FrameworkSmokeResult>[]> => {
    if (activeMachineScope() !== "all") {
      return (await get<{ results: FrameworkSmokeResult[] }>("/api/v1/frameworks/health")).results ?? [];
    }
    const batch = await fleetQuery<{ results: FrameworkSmokeResult[] }>([{ key: "health", path: "/api/v1/frameworks/health" }]);
    return batch.targets.flatMap((target) => {
      const response = operationFor<{ results: FrameworkSmokeResult[] }>(target.responses, "health");
      return response?.ok ? (response.data?.results ?? []).map((result) => ({ ...result, target_id: target.target.id, target_name: target.target.name })) : [];
    });
  },
  frameworkAuth: (kind: string, targetID?: string) =>
    interactiveFleetGet<FrameworkAuthStatus>(`/api/v1/frameworks/auth?kind=${encodeURIComponent(kind)}`, targetID),
  logoutFramework: (kind: string, targetID?: string) =>
    fleetCall<FrameworkAuthStatus>({
      key: "logout", method: "POST", path: "/api/v1/frameworks/auth/logout", body: { kind },
    }, [singleTargetID(targetID)], { confirm: false }).then((result) => result.first),
  startFrameworkLogin: (kind: string, targetID?: string) =>
    fleetCall<FrameworkLoginResult>({ key: "login", method: "POST", path: "/api/v1/frameworks/login", body: { kind } }, [singleTargetID(targetID)], { confirm: false }).then((result) => result.first),
  frameworkLoginSession: (sessionID: string, targetID?: string) =>
    fleetGet<FrameworkLoginSessionStatus>(`/api/v1/frameworks/login?session_id=${encodeURIComponent(sessionID)}`, singleTargetID(targetID)),
  cancelFrameworkLogin: (sessionID: string, targetID?: string) =>
    fleetCall<{ ok: boolean }>({ key: "login", method: "POST", path: "/api/v1/frameworks/login/cancel", body: { session_id: sessionID } }, [singleTargetID(targetID)], { confirm: false }).then((result) => result.first),
  completeFrameworkLogin: (sessionID: string, code: string, targetID?: string) =>
    fleetCall<{ ok: boolean }>({ key: "login", method: "POST", path: "/api/v1/frameworks/login/complete", body: { session_id: sessionID, code } }, [singleTargetID(targetID)], { confirm: false }).then((result) => result.first),
  installFramework: (
    kind: string,
    action: "install" | "update" | "uninstall" = "install",
    onProgress?: (progress: OperationProgress) => void,
    acknowledgeInternal = false,
    targetID?: string,
    confirmedCommand?: string,
  ) => {
    const body = { kind, action, acknowledge_internal: acknowledgeInternal, ...(confirmedCommand ? { confirmed_command: confirmedCommand } : {}) };
    if (targetID) return installFrameworkOnTarget(body, targetID, onProgress);
    return fleetMode()
      ? (onProgress?.({ phase: "fleet", detail: "Applying to selected machine", percent: 10 }), fleetCall<FrameworkInstallResult>({ key: "install", method: "POST", path: "/api/v1/frameworks/install", body }, targetID ? [targetID] : ["all"], { confirm: Boolean(targetID) ? false : undefined }).then((result) => { onProgress?.({ phase: "complete", percent: 100 }); return result.first; }))
      : onProgress
      ? postProgress<FrameworkInstallResult>("/api/v1/frameworks/install/stream", body, onProgress)
      : postChecked<FrameworkInstallResult>("/api/v1/frameworks/install", body);
  },
  // Install settings are per machine and always read and written on this
  // machine; the server refuses changes relayed from another machine.
  frameworkInstallSettings: () =>
    getChecked<FrameworkInstallSettingsResponse>("/api/v1/frameworks/install-settings", { local: true }),
  saveFrameworkInstallSettings: (settings: FrameworkInstallSettings) =>
    putChecked<FrameworkInstallSettingsResponse>("/api/v1/frameworks/install-settings", settings, { local: true }),
  checkFrameworkUpdate: (kind: string, targetID?: string) => targetID
    ? fleetCall<FrameworkUpdateCheck>({ key: "check", method: "POST", path: "/api/v1/frameworks/check", body: { kind } }, [targetID], { confirm: false }).then((result) => result.first)
    : postQuery<FrameworkUpdateCheck>("/api/v1/frameworks/check", { kind }),
  usage: (period: string, from = "", to = "", filter: UsageReportFilter = {}) => {
    const path = usagePath(period, from, to, filter);
    if (activeMachineScope() !== "all") return get<UsageReport>(path);
    return fleetQuery<UsageReport>([{ key: "usage", path }]).then((batch) => mergeFleetUsage(batch, { filtered: usageFilterActive(filter) }));
  },
  // The machines a fleet-wide usage report is read from: this one and every
  // trusted machine, as the hub's fleet query selects them.
  usageTargets: async (): Promise<UsageTarget[]> => {
    const hosts = await get<RemoteHost[]>("/api/v1/remote/hosts");
    return [
      { id: "local", name: "Local machine" },
      ...(hosts ?? []).filter((host) => host.trusted !== false).map((host) => ({ id: host.id, name: host.name })),
    ];
  },
  // One machine's part of a usage report, in the fleet's answer format so the
  // parts merge as a fleet-wide answer does.
  usageFromTarget: (path: string, targetID: string) =>
    fleetQuery<UsageReport>([{ key: "usage", path }], [targetID]),
  usageSources: () => fleetMode()
    ? fleetReadArray<CursorUsageSourceStatus>("/api/v1/usage/sources", "usage_sources")
    : get<CursorUsageSourceStatus[]>("/api/v1/usage/sources"),
  cursorUsageAction: async (action: "preview" | "connect" | "sync" | "repair" | "disconnect", targetID?: string) => {
    const path = `/api/v1/usage/sources/cursor/${encodeURIComponent(action)}`;
    if (targetID || activeMachineScope() === "all") {
      return (await fleetCall<CursorUsageActionResult>({ key: "cursor_usage", method: "POST", path }, writeTargetIDs(targetID))).first;
    }
    return postChecked<CursorUsageActionResult>(path, {});
  },
  usageDisplaySettings: () => getLocal<UsageDisplaySettings>("/api/v1/usage/display-settings"),
  saveUsageDisplaySettings: (settings: UsageDisplaySettings) =>
    putLocal<UsageDisplaySettings>("/api/v1/usage/display-settings", settings),

  // AgentMux Observability
  observationOverview: () => activeMachineScope() === "all"
    ? fleetQuery<ObservationOverview>([{ key: "overview", path: "/api/v1/observability/overview" }]).then(mergeFleetObservationOverview)
    : observationGet<ObservationOverview>("/api/v1/observability/overview"),
  observationTraces: ({
    agentID = "",
    runtimeID = "",
    sessionID = "",
    status = "",
    source = "",
    limit = 100,
    offset = 0,
  }: ObservationTraceFilters = {}) =>
    (activeMachineScope() === "all" ? fleetReadArray<ObservationTrace>(
      `/api/v1/observability/traces?agent_id=${encodeURIComponent(agentID)}&runtime_id=${encodeURIComponent(
        runtimeID
      )}&session_id=${encodeURIComponent(sessionID)}&status=${encodeURIComponent(status)}&source=${encodeURIComponent(
        source
      )}&limit=${limit}&offset=${offset}`
    ) : observationGet<ObservationTrace[] | { traces: ObservationTrace[]; total?: number }>(
      `/api/v1/observability/traces?agent_id=${encodeURIComponent(agentID)}&runtime_id=${encodeURIComponent(
        runtimeID
      )}&session_id=${encodeURIComponent(sessionID)}&status=${encodeURIComponent(status)}&source=${encodeURIComponent(
        source
      )}&limit=${limit}&offset=${offset}`
    )),
  observationTrace: (traceID: string, targetID?: string) => targetID
    ? fleetGet<ObservationTraceDetail>(`/api/v1/observability/traces/${encodeURIComponent(traceID)}`, targetID)
    : observationGet<ObservationTraceDetail>(`/api/v1/observability/traces/${encodeURIComponent(traceID)}`),
  observationInsights: ({
    agentID = "",
    status = "",
    ruleID = "",
    limit = 100,
  }: {
    agentID?: string;
    status?: string;
    ruleID?: string;
    limit?: number;
  } = {}) =>
    (activeMachineScope() === "all" ? fleetReadArray<ObservationInsight>(
      `/api/v1/observability/insights?agent_id=${encodeURIComponent(agentID)}&status=${encodeURIComponent(
        status
      )}&rule_id=${encodeURIComponent(ruleID)}&limit=${limit}`
    ) : observationGet<ObservationInsight[] | { insights: ObservationInsight[]; total?: number }>(
      `/api/v1/observability/insights?agent_id=${encodeURIComponent(agentID)}&status=${encodeURIComponent(
        status
      )}&rule_id=${encodeURIComponent(ruleID)}&limit=${limit}`
    )),
  observationSettings: () => observationGet<ObservationSettings>("/api/v1/observability/settings"),
  observationIntegrations: () => activeMachineScope() === "all"
    ? fleetReadArray<ObservationIntegration>("/api/v1/observability/integrations")
    : observationGet<ObservationIntegration[] | { integrations: ObservationIntegration[] }>("/api/v1/observability/integrations"),
  observationIntegrationAction: (
    host: string,
    action: "preview" | "install" | "repair" | "uninstall" | "doctor",
    body: Record<string, unknown> = {},
    targetID?: string,
  ) => targetID
    ? fleetCall<ObservationIntegrationActionResult>({
        key: "integration", method: "POST",
        path: `/api/v1/observability/integrations/${encodeURIComponent(host)}/${action}`,
        body,
      }, [targetID]).then((result) => result.first)
    : observationPost<ObservationIntegrationActionResult>(
        `/api/v1/observability/integrations/${encodeURIComponent(host)}/${action}`,
        body,
      ),

  // AgentMux Connect: channels & triggers
  channels: () => fleetMode() ? fleetReadArray<Channel>("/api/v1/channels") : get<Channel[] | null>("/api/v1/channels"),
  channelHealth: () => fleetMode()
    ? fleetReadArray<Channel>("/api/v1/channels?view=health")
    : get<Channel[] | null>("/api/v1/channels?view=health"),
  upsertChannel: async (ch: Partial<Channel>) => {
    const targetID = ch.target_id || activeRemoteID();
    const channel = { ...ch };
    delete channel.target_id;
    delete channel.target_name;
    if (activeMachineScope() === "all" && !ch.target_id) {
      const chinese = document.documentElement.lang.toLowerCase().startsWith("zh");
      if (!(await confirmAction(chinese ? "确定在所有可用机器上保存这个 Channel 吗？" : "Save this channel on every available machine?"))) {
        throw new Error(chinese ? "已取消多机操作。" : "Fleet operation cancelled.");
      }
      if (!channel.id) channel.id = `channel-${crypto.randomUUID().replace(/-/g, "").slice(0, 12)}`;
      const targets = (await getLocal<MachineTarget[]>("/api/v1/remote/fleet/targets")).filter((target) => target.trusted);
      const results = await Promise.allSettled(targets.map((target) => postChecked<Channel>("/api/v1/remote/channels/claim", {
        target_id: target.id === "local" ? "" : target.id,
        channel,
      }).then((saved) => ({ ...saved, target_id: target.id, target_name: target.name }))));
      const success = results.find((result) => result.status === "fulfilled");
      if (!success || success.status !== "fulfilled") throw new Error(results.map((result) => result.status === "rejected" ? String(result.reason) : "").filter(Boolean).join("; "));
      return success.value;
    }
    return postChecked<Channel>("/api/v1/remote/channels/claim", {
      target_id: targetID === "local" ? "" : targetID,
      channel,
    });
  },
  deleteChannel: async (id: string, targetID?: string) =>
    (await fleetCall<{ ok: boolean }>({ key: "channel", method: "DELETE", path: `/api/v1/channels?id=${encodeURIComponent(id)}` }, writeTargetIDs(targetID))).first,
  restartChannel: async (id: string, targetID?: string) =>
    (await fleetCall<{ ok: boolean }>({ key: "channel", method: "POST", path: `/api/v1/channels/restart?id=${encodeURIComponent(id)}`, body: {} }, writeTargetIDs(targetID))).first,
  channelConversations: (channelID: string, targetID?: string) => {
    const path = `/api/v1/channel-conversations?channel_id=${encodeURIComponent(channelID)}`;
    return targetID ? fleetGet<ChannelConversation[] | null>(path, targetID) : get<ChannelConversation[] | null>(path);
  },
  bindChannelConversation: (channelID: string, conversationID: string, threadID: string, targetID?: string) =>
    fleetCall<{ ok: boolean; thread_id: string }>({ key: "bind", method: "POST", path: "/api/v1/channel-conversations/bind", body: {
      channel_id: channelID,
      conversation_id: conversationID,
      thread_id: threadID,
    } }, writeTargetIDs(targetID)).then((result) => result.first),
  openCodexThread: (threadID: string, targetID?: string) =>
    fleetCall<{ ok: boolean; thread_id: string; command?: string; opened?: boolean; status_message?: string }>({
      key: "open", method: "POST", path: "/api/v1/channel-conversations/open", body: { thread_id: threadID },
    }, writeTargetIDs(targetID)).then((result) => result.first),
  channelTasks: (channelID = "", conversationID = "", targetID?: string) => {
    const path = `/api/v1/channel-tasks?channel_id=${encodeURIComponent(channelID)}&conversation_id=${encodeURIComponent(conversationID)}`;
    return targetID ? fleetGet<ChannelTask[] | null>(path, targetID) : get<ChannelTask[] | null>(path);
  },
  channelInteractions: (channelID = "", conversationID = "", targetID?: string) => {
    const path = `/api/v1/channel-interactions?channel_id=${encodeURIComponent(channelID)}&conversation_id=${encodeURIComponent(conversationID)}`;
    return targetID ? fleetGet<ChannelInteraction[] | null>(path, targetID) : get<ChannelInteraction[] | null>(path);
  },
  respondChannelInteraction: (
    interactionID: string,
    nonce: string,
    decision: string,
    answers: Record<string, string[]>,
    targetID?: string,
  ) => fleetCall<{ ok: boolean }>({ key: "interaction", method: "POST", path: "/api/v1/channel-interactions/respond", body: {
      interaction_id: interactionID,
      nonce,
      decision,
      answers,
    } }, writeTargetIDs(targetID)).then((result) => result.first),
  meetingOverview: () => getChecked<MeetingOverview>(`/api/v1/remote/meetings?target_id=${encodeURIComponent(activeMachineScope())}`),
  respondMeetingInvitation: (invitation: MeetingInvitation, decision: "join" | "reject") =>
    postChecked<MeetingInvitation>("/api/v1/remote/meetings/invitations/respond", {
      target_id: invitation.target_id ?? "",
      channel_id: invitation.channel_id,
      invitation_id: invitation.id,
      nonce: invitation.nonce,
      decision,
    }),
  joinMeeting: (targetID: string, channelID: string, meetingNumber: string) =>
    postChecked<MeetingJoinResult>("/api/v1/remote/meetings/join", {
      target_id: targetID,
      channel_id: channelID,
      meeting_number: meetingNumber,
    }),
  meetingActivity: async (targetID: string, channelID: string, meetingID: string) => {
    const detail = await getChecked<MeetingDetail>(`/api/v1/remote/meetings/activity?target_id=${encodeURIComponent(targetID)}&channel_id=${encodeURIComponent(channelID)}&meeting_id=${encodeURIComponent(meetingID)}`);
    return {
      ...detail,
      // Older remote AgentMux instances may still encode empty Go slices as
      // null. Keep the UI-facing contract stable while mixed versions run.
      items: Array.isArray(detail.items) ? detail.items : [],
      turns: Array.isArray(detail.turns) ? detail.turns : [],
    };
  },
  sendMeetingMessage: (targetID: string, channelID: string, meetingID: string, text: string) =>
    postChecked<{ sent: boolean }>("/api/v1/remote/meetings/messages", {
      target_id: targetID, channel_id: channelID, meeting_id: meetingID, text,
    }),
  askMeeting: (targetID: string, channelID: string, meetingID: string, question: string) =>
    postChecked<MeetingTurn>("/api/v1/remote/meetings/questions", {
      target_id: targetID, channel_id: channelID, meeting_id: meetingID, question,
    }),
  setMeetingResponseMode: (targetID: string, channelID: string, mode: MeetingResponseMode) =>
    postChecked<{ channel_id: string; response_mode: MeetingResponseMode }>("/api/v1/remote/meetings/response-mode", {
      target_id: targetID, channel_id: channelID, mode,
    }),
  beginWeChatSetup: () => postChecked<WeChatSetupBeginResponse>("/api/v1/setup/wechat/begin", {}),
  pollWeChatSetup: (qrcode: string, pollBaseUrl = "", verifyCode = "") =>
    postChecked<WeChatSetupPollResponse>("/api/v1/setup/wechat/poll", {
      qrcode, poll_base_url: pollBaseUrl, verify_code: verifyCode,
    }),
  beginFeishuSetup: () => postChecked<FeishuSetupBeginResponse>("/api/v1/setup/feishu/begin", {}),
  pollFeishuSetup: (deviceCode: string, baseUrl = "") =>
    postChecked<FeishuSetupPollResponse>("/api/v1/setup/feishu/poll", { device_code: deviceCode, base_url: baseUrl }),
  beginFeishuAutomation: () =>
    postChecked<FeishuAutomationBeginResponse>("/api/v1/setup/feishu/automation/begin", {}),
  pollFeishuAutomation: (sessionID: string) =>
    postChecked<FeishuAutomationPollResponse>("/api/v1/setup/feishu/automation/poll", { session_id: sessionID }),
  // userScopes also enables what a person grants when they authorize the app
  // as themselves, for Super Agent triggers.
  configureFeishuAutomation: (sessionID: string, appID: string, visibility: "owner" | "all", documents = false, userScopes = false) =>
    postChecked<FeishuAutomationResult>("/api/v1/setup/feishu/automation/configure", {
      session_id: sessionID,
      app_id: appID,
      publish: true,
      visibility,
      documents,
      user_scopes: userScopes,
    }),
  triggers: () => fleetMode() ? fleetReadArray<Trigger>("/api/v1/triggers") : get<Trigger[] | null>("/api/v1/triggers"),
  upsertTrigger: async (tr: Partial<Trigger>) => {
    const payload = { ...tr }; delete payload.target_id; delete payload.target_name;
    return (await fleetCall<Trigger>({ key: "trigger", method: "POST", path: "/api/v1/triggers", body: payload }, writeTargetIDs(tr.target_id))).first;
  },
  deleteTrigger: async (id: string, targetID?: string) =>
    (await fleetCall<{ ok: boolean }>({ key: "trigger", method: "DELETE", path: `/api/v1/triggers?id=${encodeURIComponent(id)}` }, writeTargetIDs(targetID))).first,
  runTrigger: async (id: string, targetID?: string) =>
    (await fleetCall<{ ok: boolean }>({ key: "trigger", method: "POST", path: `/api/v1/triggers/run?id=${encodeURIComponent(id)}`, body: {} }, writeTargetIDs(targetID))).first,

  // AgentMux Memory
  memory: (scope = "", q = "", limit = 50) =>
    (fleetMode() ? fleetReadArray<MemoryEntry>(
      `/api/v1/memory?scope=${encodeURIComponent(scope)}&q=${encodeURIComponent(q)}&limit=${limit}`
    ) : get<MemoryEntry[] | null>(
      `/api/v1/memory?scope=${encodeURIComponent(scope)}&q=${encodeURIComponent(q)}&limit=${limit}`
    )),
  putMemory: async (e: Partial<MemoryEntry>, targetIDs?: string[]) => {
    const targets = targetIDs ?? writeTargetIDs(e.target_id);
    const payload = { ...e }; delete payload.target_id; delete payload.target_name;
    if (!payload.id && targets[0] === "all") payload.id = crypto.randomUUID().replace(/-/g, "").slice(0, 16);
    return (await fleetCall<{ id: string }>({ key: "memory", method: "POST", path: "/api/v1/memory", body: payload }, targets)).first;
  },
  // History search runs on the machine the Console is looking at.
  searchHistory: (request: HistorySearchRequest) =>
    postQueryChecked<HistorySearchResult>("/api/v1/history/search", request),
  deleteMemory: async (id: string, targetID?: string) =>
    (await fleetCall<{ ok: boolean }>({ key: "memory", method: "DELETE", path: `/api/v1/memory?id=${encodeURIComponent(id)}` }, writeTargetIDs(targetID))).first,

  // AgentMux Skills
  skills: () => fleetMode() ? fleetReadArray<Skill>("/api/v1/skills") : get<Skill[] | null>("/api/v1/skills"),
  skillMarketplace: (q = "", source = "", category = "") =>
    get<MarketplaceSkill[] | null>(
      `/api/v1/skills/marketplace?q=${encodeURIComponent(q)}&source=${encodeURIComponent(source)}&category=${encodeURIComponent(category)}`
    ),
  installSkill: (skill: Pick<MarketplaceSkill, "repo" | "path" | "name">, targetIDs?: string[]) => {
    if (targetIDs || fleetMode()) {
      return fleetCall<Skill>({ key: "skill", method: "POST", path: "/api/v1/skills/install", body: skill }, targetIDs ?? ["all"], { confirm: targetIDs ? false : undefined });
    }
    return postChecked<Skill>("/api/v1/skills/install", skill)
      .then((result) => ({ first: result, successes: [result], errors: [] as string[] }));
  },
  uninstallSkill: (name: string, targetID?: string) => {
    const path = `/api/v1/skills?name=${encodeURIComponent(name)}`;
    if (targetID) {
      return fleetCall<{ ok: boolean }>({ key: "skill", method: "DELETE", path }, [targetID], { confirm: false }).then((result) => result.first);
    }
    return del<{ ok: boolean }>(path);
  },
  toggleSkill: async (name: string, enabled: boolean, targetID?: string) =>
    (await fleetCall<{ ok: boolean }>({ key: "skill", method: "POST", path: "/api/v1/skills/toggle", body: { name, enabled } }, writeTargetIDs(targetID))).first,

  // AgentMux MCP Registry
  mcp: () => fleetMode() ? fleetReadArray<MCPServer>("/api/v1/mcp") : get<MCPServer[] | null>("/api/v1/mcp"),
  upsertMCP: async (m: MCPServer, targetIDs?: string[]) => {
    const targets = targetIDs ?? writeTargetIDs(m.target_id);
    const payload = { ...m }; delete payload.target_id; delete payload.target_name;
    return (await fleetCall<MCPServer>({ key: "mcp", method: "POST", path: "/api/v1/mcp", body: payload }, targets)).first;
  },
  deleteMCP: async (name: string, targetID?: string) =>
    (await fleetCall<{ ok: boolean }>({ key: "mcp", method: "DELETE", path: `/api/v1/mcp?name=${encodeURIComponent(name)}` }, writeTargetIDs(targetID))).first,

  // AgentMux Guard
  guardPolicies: () => fleetMode() ? fleetReadArray<GuardPolicy>("/api/v1/guard/policies") : get<GuardPolicy[] | null>("/api/v1/guard/policies"),
  evaluateGuard: async (req: { agent_id?: string; runtime_id?: string; tool: string; action?: string }, targetIDs?: string[]) =>
    (await fleetCall<{ decision: string }>({ key: "guard", method: "POST", path: "/api/v1/guard/evaluate", body: req }, targetIDs ?? writeTargetIDs(), { confirm: false })).first,

  // Claude Code / Codex Sessions
  sessions: (provider = "", surface = "") =>
    (fleetMode() ? fleetReadArray<AgentSession>(
      `/api/v1/sessions?provider=${encodeURIComponent(provider)}&surface=${encodeURIComponent(surface)}`
    ) : get<AgentSession[] | null>(
      `/api/v1/sessions?provider=${encodeURIComponent(provider)}&surface=${encodeURIComponent(surface)}`
    )),
  codexDesktopThreads: (targetID?: string) => interactiveFleetGet<AgentSession[] | null>("/api/v1/codex/desktop-threads", targetID),
  sessionMessages: (session: Pick<AgentSession, "provider_id" | "surface" | "session_id" | "source_path" | "project_dir" | "conversation_id" | "target_id">) => {
    const path = `/api/v1/sessions/messages?provider=${encodeURIComponent(session.provider_id)}&surface=${encodeURIComponent(
        session.surface
      )}&session_id=${encodeURIComponent(session.session_id)}&source_path=${encodeURIComponent(
        session.source_path ?? ""
      )}&project_dir=${encodeURIComponent(session.project_dir ?? "")}&conversation_id=${encodeURIComponent(
        session.conversation_id ?? ""
      )}`;
    return session.target_id ? fleetGet<SessionMessage[] | null>(path, session.target_id) : get<SessionMessage[] | null>(path);
  },
  sendSessionMessage: (
    session: Pick<AgentSession, "channel_id" | "conversation_id" | "target_id">,
    text: string
  ) => fleetCall<{ ok: boolean; answer: string }>({ key: "message", method: "POST", path: "/api/v1/sessions/messages", body: {
      channel_id: session.channel_id,
      conversation_id: session.conversation_id,
      text,
    } }, writeTargetIDs(session.target_id)).then((result) => result.first),
  resumeSession: (session: Pick<AgentSession, "provider_id" | "surface" | "session_id" | "source_path" | "project_dir" | "target_id">, openTerminal = false) =>
    fleetCall<{ ok: boolean; command?: string; thread_id?: string; opened?: boolean; status_message?: string }>({
      key: "resume", method: "POST", path: "/api/v1/sessions/resume", body: {
        provider_id: session.provider_id,
        surface: session.surface,
        session_id: session.session_id,
        source_path: session.source_path,
        project_dir: session.project_dir,
        open_terminal: openTerminal,
		} }, writeTargetIDs(session.target_id)).then((result) => result.first),
	stopSession: (session: Pick<AgentSession, "channel_id" | "conversation_id" | "active_task_id" | "target_id">) =>
		fleetCall<{ ok: boolean; status: string; can_stop: boolean; task_id?: string }>({ key: "stop", method: "POST", path: "/api/v1/sessions/stop", body: {
			channel_id: session.channel_id,
			conversation_id: session.conversation_id,
			active_task_id: session.active_task_id,
		} }, writeTargetIDs(session.target_id)).then((result) => result.first),
  terminalSession: (session: Pick<AgentSession, "channel_id" | "conversation_id" | "target_id">) => {
    const path = `/api/v1/sessions/terminal?channel_id=${encodeURIComponent(session.channel_id ?? "")}&conversation_id=${encodeURIComponent(session.conversation_id ?? "")}`;
    return session.target_id ? fleetGet<TerminalSessionView>(path, session.target_id) : get<TerminalSessionView>(path);
  },
  writeTerminal: (session: Pick<AgentSession, "channel_id" | "conversation_id" | "target_id">, text: string, submit = true) =>
    fleetCall<{ ok: boolean }>({ key: "terminal", method: "POST", path: "/api/v1/sessions/terminal/input", body: {
      channel_id: session.channel_id,
      conversation_id: session.conversation_id,
      text,
      submit,
    } }, writeTargetIDs(session.target_id)).then((result) => result.first),
  resizeTerminal: (session: Pick<AgentSession, "channel_id" | "conversation_id" | "target_id">, columns: number, rows: number) =>
    fleetCall<{ ok: boolean }>({ key: "terminal", method: "POST", path: "/api/v1/sessions/terminal/resize", body: {
      channel_id: session.channel_id,
      conversation_id: session.conversation_id,
      columns,
      rows,
    } }, writeTargetIDs(session.target_id)).then((result) => result.first),
  feedback: (filters: { channelID?: string; taskID?: string; limit?: number } = {}) => {
    const path = `/api/v1/feedback?channel_id=${encodeURIComponent(filters.channelID ?? "")}&task_id=${encodeURIComponent(filters.taskID ?? "")}&limit=${filters.limit ?? 200}`;
    if (!fleetMode()) return get<FeedbackReport>(path);
    return fleetQuery<FeedbackReport>([{ key: "feedback", path }]).then((batch) => {
      const report: FeedbackReport = { items: [], counts: { positive: 0, progress: 0, negative: 0 }, total: 0 };
      for (const target of batch.targets) {
        const response = operationFor<FeedbackReport>(target.responses, "feedback");
        if (!response?.ok || !response.data) continue;
        report.items.push(...(response.data.items ?? []).map((item) => ({ ...item, target_id: target.target.id, target_name: target.target.name })));
        for (const semantic of ["positive", "progress", "negative"] as const) report.counts[semantic] += response.data.counts?.[semantic] || 0;
        report.total += response.data.total || 0;
      }
      report.items.sort((left, right) => Date.parse(right.updated_at) - Date.parse(left.updated_at));
      return report;
    });
  },
  updateFeedbackDetail: (feedback: Pick<ChannelFeedback, "id" | "target_id"> & { reason?: string; comment?: string }) => {
    const body = { ...feedback }; delete body.target_id;
    return fleetCall<{ ok: boolean }>({ key: "feedback", method: "POST", path: "/api/v1/feedback/detail", body }, writeTargetIDs(feedback.target_id)).then((result) => result.first);
  },
  // With all machines selected, each agent says which machine it lives on; a
  // machine too old to have agents is left out. Everything else about an agent
  // (its router, activity and form) talks to the selected machine, or this one
  // when all are selected.
  superAgents: () => fleetMode() ? fleetReadArray<SuperAgent>("/api/v1/super-agents", "data", fleetMonitorQuery) : get<SuperAgent[]>("/api/v1/super-agents"),
  superAgentActivity: (id: string) => get<SuperAgentActivity>(`/api/v1/super-agents/activity?id=${encodeURIComponent(id)}`),
  saveSuperAgent: (agent: SuperAgent) => {
    const body = { ...agent };
    delete body.target_id;
    delete body.target_name;
    return post<SuperAgent>("/api/v1/super-agents", body);
  },
  deleteSuperAgent: async (id: string, targetID?: string) => {
    const path = `/api/v1/super-agents?id=${encodeURIComponent(id)}`;
    if (!targetID || targetID === activeMachineScope()) return del<{ ok: boolean }>(path);
    return (await fleetCall<{ ok: boolean }>({ key: "agent", method: "DELETE", path }, [targetID])).first;
  },
  superAgentRouters: () => get<SuperAgentRouterList>("/api/v1/super-agents/routers"),
  superAgentPrompts: () => get<SuperAgentPromptPart[]>("/api/v1/super-agents/prompts"),
  saveSuperAgentRouter: (router: SuperAgentRouter) => post<SuperAgentRouter>("/api/v1/super-agents/routers", router),
  deleteSuperAgentRouter: (id: string) => del<{ ok: boolean }>(`/api/v1/super-agents/routers?id=${encodeURIComponent(id)}`),
  setupSuperAgent: (draft: SuperAgent, instruction: string, conversationID?: string) => post<SuperAgentSetupResult>("/api/v1/super-agents/setup", { draft, instruction, conversation_id: conversationID }),
  triggerSuperAgent: (id: string, text: string) => post<SuperAgentTrigger>("/api/v1/super-agents/trigger", { id, text }),
  // targetID names the machine the agent lives on; without it the request
  // goes to the machine the open view talks to.
  stopSuperAgentTicket: (id: string, targetID?: string) => superAgentAction("/api/v1/super-agents/tickets/stop", id, targetID),
  retrySuperAgentTicket: (id: string) => post<{ ok: boolean }>("/api/v1/super-agents/tickets/retry", { id }),
  cancelSuperAgentTimer: (id: string, targetID?: string) => superAgentAction("/api/v1/super-agents/timers/cancel", id, targetID),
  // Writes an agent's daily report now, covering the time since the last one.
  runSuperAgentDailyReport: (id: string, targetID?: string) => superAgentAction("/api/v1/super-agents/daily-report/run", id, targetID),
  // What every agent on every machine is doing now, one entry per machine.
  // A machine without agents (or too old to list their work) is left out.
  // Each machine is asked on its own, so a slow one holds up only its own
  // part: onAnswer gets the entries of one machine as soon as it answers.
  superAgentWork: async (onAnswer?: (targetID: string, machines: MachineWork[]) => void): Promise<MachineWork[]> => {
    const path = "/api/v1/super-agents/work";
    if (!fleetMode()) {
      const scope = activeMachineScope();
      const machines = [{ target_id: scope, work: await get<SuperAgentWork>(path) }];
      onAnswer?.(scope, machines);
      return machines;
    }
    const query = (targetIDs?: string[]) => fleetMonitorQuery<SuperAgentWork>([{ key: "work", path }], targetIDs);
    const machineWork = (batch: Awaited<ReturnType<typeof query>>) => batch.targets.flatMap((target): MachineWork[] => {
      const response = operationFor<SuperAgentWork>(target.responses, "work");
      const machine = { target_id: target.target.id, target_name: target.target.name };
      if (response?.ok && response.data) return [{ ...machine, work: response.data }];
      if (response && [404, 405, 503].includes(response.status)) return [];
      return [{ ...machine, error: response?.error || "unavailable" }];
    });
    // The host list is a cheap local read; without it, ask all at once.
    let hosts: RemoteHost[];
    try {
      hosts = (await get<RemoteHost[]>("/api/v1/remote/hosts")).filter((host) => host.trusted);
    } catch {
      return machineWork(await query());
    }
    const targets = [{ id: "local", name: "" }, ...hosts.map((host) => ({ id: host.id, name: host.name || host.host }))];
    const answers = await Promise.all(targets.map(async (target) => {
      let machines: MachineWork[];
      try {
        machines = machineWork(await query([target.id]));
      } catch (error) {
        machines = [{ target_id: target.id, target_name: target.name, error: error instanceof Error ? error.message : String(error) }];
      }
      onAnswer?.(target.id, machines);
      return machines;
    }));
    return answers.flat();
  },
  // A page of one machine's finished tasks, newest first: offset and limit
  // count tasks, agent keeps one agent's and q those that mention it. null
  // when the machine is on a build without it.
  superAgentTaskPage: (targetID: string, query: { offset: number; limit: number; q?: string; agent?: string }) => {
    const params = new URLSearchParams({ offset: String(query.offset), limit: String(query.limit) });
    if (query.q) params.set("q", query.q);
    if (query.agent) params.set("agent", query.agent);
    return superAgentRead<SuperAgentTaskPage>(targetID, `/api/v1/super-agents/work/tasks?${params}`);
  },
  // The work of the finished task a Ticket belongs to, for drawing its flow.
  superAgentTaskWork: (targetID: string, ticketID: string) =>
    superAgentRead<SuperAgentWork>(targetID, `/api/v1/super-agents/work/task?id=${encodeURIComponent(ticketID)}`),
  approveSuperAgentPlan: (agentID: string, planID: string, remember: boolean) =>
    postChecked<SuperAgentPlan>("/api/v1/super-agents/plans/approve", { agent_id: agentID, plan_id: planID, remember }),
  declineSuperAgentPlan: (agentID: string, planID: string, note = "") =>
    postChecked<SuperAgentPlan>("/api/v1/super-agents/plans/decline", { agent_id: agentID, plan_id: planID, note }),
  // An agent's PERSONA.md: its standing character and role.
  superAgentPersona: (agentID: string) =>
    getChecked<SuperAgentPersona>(`/api/v1/super-agents/persona?agent_id=${encodeURIComponent(agentID)}`),
  saveSuperAgentPersona: (agentID: string, text: string) =>
    putChecked<SuperAgentPersona>("/api/v1/super-agents/persona", { agent_id: agentID, text }),
  // Earlier versions of a memory file (PERSONA.md or memory/*.md), newest first.
  superAgentMemoryVersions: (agentID: string, file: string) =>
    getChecked<{ versions: SuperAgentMemoryVersion[] }>(`/api/v1/super-agents/memory/history?agent_id=${encodeURIComponent(agentID)}&file=${encodeURIComponent(file)}`).then((response) => response.versions ?? []),
  superAgentMemoryVersion: (agentID: string, file: string, version: string) =>
    getChecked<SuperAgentMemoryVersion>(`/api/v1/super-agents/memory/history?agent_id=${encodeURIComponent(agentID)}&file=${encodeURIComponent(file)}&version=${encodeURIComponent(version)}`),
  restoreSuperAgentMemoryVersion: (agentID: string, file: string, version: string) =>
    postChecked<SuperAgentMemoryVersion>("/api/v1/super-agents/memory/restore", { agent_id: agentID, file, version }),
  // An agent's memory topics by tier, and moving one between the tiers.
  superAgentMemoryTopics: (agentID: string) =>
    getChecked<SuperAgentMemoryTiers>(`/api/v1/super-agents/memory/topics?agent_id=${encodeURIComponent(agentID)}`),
  moveSuperAgentMemoryTopic: (agentID: string, file: string, cold: boolean) =>
    postChecked<SuperAgentMemoryTiers>("/api/v1/super-agents/memory/topics/move", { agent_id: agentID, file, cold }),
  // A Ticket's change, and a person's notes on its lines sent to its worker.
  superAgentTicketDiff: (ticketID: string) =>
    getChecked<SuperAgentTicketDiff>(`/api/v1/super-agents/tickets/diff?id=${encodeURIComponent(ticketID)}`),
  sendSuperAgentReviewNotes: (ticketID: string, notes: SuperAgentReviewNote[], summary = "") =>
    postChecked<SuperAgentTicket>("/api/v1/super-agents/tickets/notes", { id: ticketID, notes, summary }),
  // Everything waiting on the signed-in person, oldest first.
  needsYou: () => getChecked<{ items: NeedsYouItem[]; problems?: string[] }>("/api/v1/needs-you"),
  // Answer questions of a post: each by index, with an option (choice, from 1) or text.
  answerSuperAgentQuestions: (agentID: string, askID: string, answers: Array<{ index: number; choice?: number; text?: string }>) =>
    postChecked<SuperAgentQuestionAsk>("/api/v1/super-agents/questions/answer", { agent_id: agentID, ask_id: askID, answers }),
  // An agent's kept daily reports, newest first, on the machine that keeps it.
  superAgentReports: (agentID: string) =>
    getChecked<{ reports: SuperAgentReport[] }>(`/api/v1/super-agents/reports?agent_id=${encodeURIComponent(agentID)}`).then((response) => response.reports ?? []),
  decideSuperAgentReportLesson: (agentID: string, reportID: string, lessonID: string, verdict: "confirm" | "reject") =>
    postChecked<SuperAgentReport>("/api/v1/super-agents/reports/lesson", { agent_id: agentID, report_id: reportID, lesson_id: lessonID, verdict }),
  revokeSuperAgentTrust: (agentID: string, requester: string) =>
    del<{ ok: boolean }>(`/api/v1/super-agents/trust?agent_id=${encodeURIComponent(agentID)}&requester=${encodeURIComponent(requester)}`),
  superAgentGitHubSetup: () => getChecked<SuperAgentGitHubSetup>("/api/v1/super-agents/github/setup"),
  githubOperator: (apiBase = "") =>
    getChecked<GitHubOperator>(`/api/v1/super-agents/github/operator?api_base=${encodeURIComponent(apiBase)}`),
  startGitHubAgentLogin: (apiBase = "") => postChecked<GitHubAgentLogin>("/api/v1/super-agents/github/login", { api_base: apiBase }),
  pollGitHubAgentLogin: (sessionID: string) => postChecked<GitHubAgentLogin>("/api/v1/super-agents/github/login/poll", { session_id: sessionID }),
  cancelGitHubAgentLogin: (sessionID: string) => postChecked<{ ok: boolean }>("/api/v1/super-agents/github/login/cancel", { session_id: sessionID }),
  // invite: false only accepts an invitation the operator sent by hand.
  inviteGitHubAgent: (request: GitHubAccountRequest & { repo: string; agent_login: string; invite: boolean }) =>
    postChecked<{ invited: boolean; accepted: boolean }>("/api/v1/super-agents/github/invite", request),
  checkGitHubAccount: (request: GitHubAccountRequest) =>
    postChecked<GitHubAccount>("/api/v1/super-agents/github/account", request),
  feishuChats: (channelID: string) =>
    getChecked<FeishuChatList>(`/api/v1/super-agents/feishu/chats?channel_id=${encodeURIComponent(channelID)}`),
  feishuMembers: (channelID: string, chatIDs: string[]) =>
    getChecked<FeishuUserList>(`/api/v1/super-agents/feishu/members?channel_id=${encodeURIComponent(channelID)}&chat_ids=${encodeURIComponent(chatIDs.join(","))}`),
  feishuUsers: (channelID: string, lookup: { open_ids?: string[]; emails?: string[] }) =>
    postChecked<FeishuUser[]>(`/api/v1/super-agents/feishu/users?channel_id=${encodeURIComponent(channelID)}`, lookup),
  // As the person who authorized the channel's app with their own account.
  feishuUserAuth: (channelID: string) =>
    getChecked<{ user: FeishuUserAuth | null }>(`/api/v1/super-agents/feishu/user-auth?channel_id=${encodeURIComponent(channelID)}`),
  startFeishuUserAuth: (channelID: string) =>
    postChecked<FeishuUserAuthStart>(`/api/v1/super-agents/feishu/user-auth/start?channel_id=${encodeURIComponent(channelID)}`, {}),
  pollFeishuUserAuth: (channelID: string, sessionID: string) =>
    postChecked<FeishuUserAuthPoll>(`/api/v1/super-agents/feishu/user-auth/poll?channel_id=${encodeURIComponent(channelID)}`, { session_id: sessionID }),
  forgetFeishuUserAuth: (channelID: string) =>
    del<{ ok: boolean }>(`/api/v1/super-agents/feishu/user-auth?channel_id=${encodeURIComponent(channelID)}`),
  feishuMyChats: (channelID: string) =>
    getChecked<FeishuChatList>(`/api/v1/super-agents/feishu/my-chats?channel_id=${encodeURIComponent(channelID)}`),
  findFeishuMyChats: (channelID: string, lookup: { query?: string; chat_ids?: string[] }) =>
    postChecked<FeishuChatList>(`/api/v1/super-agents/feishu/my-chats/find?channel_id=${encodeURIComponent(channelID)}`, lookup),
  feishuScopeStatus: (channelID: string, documents = false) =>
    getChecked<FeishuScopeStatus>(`/api/v1/super-agents/feishu/scopes?channel_id=${encodeURIComponent(channelID)}${documents ? "&documents=true" : ""}`),
  addFeishuBotToChat: (channelID: string, chatID: string) =>
    postChecked<FeishuAddBotResult>(`/api/v1/super-agents/feishu/my-chats/add-bot?channel_id=${encodeURIComponent(channelID)}`, { chat_id: chatID }),
  feishuContacts: (channelID: string, lookup: { query?: string; open_ids?: string[] }) =>
    postChecked<FeishuUserList>(`/api/v1/super-agents/feishu/contacts?channel_id=${encodeURIComponent(channelID)}`, lookup),
  slackChats: (channelID: string) =>
    getChecked<SlackChatList>(`/api/v1/super-agents/slack/chats?channel_id=${encodeURIComponent(channelID)}`),
  slackMembers: (channelID: string, chatIDs: string[]) =>
    getChecked<SlackUserList>(`/api/v1/super-agents/slack/members?channel_id=${encodeURIComponent(channelID)}&chat_ids=${encodeURIComponent(chatIDs.join(","))}`),
  slackUsers: (channelID: string, lookup: { user_ids?: string[]; emails?: string[] }) =>
    postChecked<SlackUser[]>(`/api/v1/super-agents/slack/users?channel_id=${encodeURIComponent(channelID)}`, lookup),
  slackScopeStatus: (channelID: string) =>
    getChecked<SlackScopeStatus>(`/api/v1/super-agents/slack/scopes?channel_id=${encodeURIComponent(channelID)}`),
  verifySlackSetup: (body: { channel_id?: string; bot_token?: string; app_token?: string }, targetID?: string) => {
    const target = targetID?.trim();
    if (target && target !== "local") {
      return fleetCall<SlackVerifyResult>(
        { key: "verify", method: "POST", path: "/api/v1/setup/slack/verify", body },
        [target],
        { confirm: false },
      ).then((result) => result.first);
    }
    return postChecked<SlackVerifyResult>("/api/v1/setup/slack/verify", body, target === "local" ? { local: true } : {});
  },
  remoteAgentInstances: (hostID: string) => getLocal<AgentInstance[] | null>(`/api/v1/remote/proxy/${encodeURIComponent(hostID)}/agent-instances`),
  orchestrations: (active = false) =>
    fleetMode() ? fleetReadArray<Orchestration>(`/api/v1/orchestrations?active=${active}`) : get<Orchestration[] | null>(`/api/v1/orchestrations?active=${active}`),
  orchestration: (id: string, targetID?: string) => targetID
    ? fleetGet<Orchestration>(`/api/v1/orchestrations?id=${encodeURIComponent(id)}`, targetID)
    : get<Orchestration>(`/api/v1/orchestrations?id=${encodeURIComponent(id)}`),
	createOrchestration: (payload: { name?: string; max_concurrency?: number; tasks: Array<Pick<OrchestrationTask, "id" | "agent_id" | "input" | "depends_on">>; target_id?: string }) => {
    const body = { ...payload }; delete body.target_id;
    return fleetCall<Orchestration>({ key: "orchestration", method: "POST", path: "/api/v1/orchestrations", body }, writeTargetIDs(payload.target_id)).then((result) => result.first);
  },
  cancelOrchestration: (id: string, targetID?: string) =>
    fleetCall<{ ok: boolean }>({ key: "orchestration", method: "POST", path: "/api/v1/orchestrations/cancel", body: { id } }, writeTargetIDs(targetID)).then((result) => result.first),
  deleteSession: (session: Pick<AgentSession, "provider_id" | "surface" | "session_id" | "source_path" | "target_id">) => {
    const path = `/api/v1/sessions?provider=${encodeURIComponent(session.provider_id)}&surface=${encodeURIComponent(
        session.surface
      )}&session_id=${encodeURIComponent(session.session_id)}&source_path=${encodeURIComponent(session.source_path ?? "")}`;
    return fleetCall<{ ok: boolean }>({ key: "session", method: "DELETE", path }, writeTargetIDs(session.target_id)).then((result) => result.first);
  },
};

// A framework action on one machine runs there in the background and is
// polled, so its phase and command output stay visible even through the
// fleet relay. Machines without background operations get the old single
// request, which reports nothing until it finishes.
async function installFrameworkOnTarget(
  body: FrameworkOperationBody,
  targetID: string,
  onProgress?: (progress: OperationProgress) => void,
): Promise<FrameworkInstallResult> {
  let job;
  try {
    job = await startFrameworkOperationJob(body, targetID);
  } catch (error) {
    if (!(error instanceof FrameworkOperationsUnsupported)) throw error;
    onProgress?.({ phase: "fleet", detail: "Applying to selected machine", percent: 10 });
    const result = await fleetCall<FrameworkInstallResult>({ key: "install", method: "POST", path: "/api/v1/frameworks/install", body }, [targetID], { confirm: false });
    onProgress?.({ phase: "complete", percent: 100 });
    return result.first;
  }
  return followFrameworkOperationJob(job, targetID, onProgress);
}
