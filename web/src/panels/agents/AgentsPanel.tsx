import { Cable, Network, Pencil, RefreshCw, Search, Trash2, X } from "lucide-react";
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { api, setMachineOverride, type AgentInstance, type SuperAgent } from "../../api";
import { useI18n } from "../../i18n";
import { useCachedResource } from "../../useCachedResource";
import { TargetBadge, targetKey } from "../../components/TargetBadge";
import { RowDisclosure } from "../../components/RowDisclosure";
import { HeaderActions } from "../../components/ui";
import {
  EMPTY_AGENT,
  agentChannels,
  agentRegistryMetrics,
  agentSourceClass,
  agentSourceDetailKey,
  agentSourceLabelKey,
  agentsWithoutRow,
  boundChannelsForAgent,
  cliCatalogForAgent,
  copyAgent,
  isAgentPart,
  isReadOnlyAgent,
  readOnlyNoticeKey,
  resourceTargetID,
  syncAgentConnectBindings,
  toggleID,
  unifiedAgentFor,
  workPolicy,
  type DrawerMode,
  linkedAgent,
} from "./agentUtils";
import { AgentForm } from "./AgentForm";
import { ChannelLogoGroup } from "./ChannelLogo";
import { AgentAvatar } from "./AgentAvatar";
import { RuntimeBadge } from "./RuntimeBadge";
import { SuperAgentDrawer } from "./SuperAgentForm";
import { NewAgentSetup } from "./AgentSetup";
import { forMachine } from "./agentSetupModel";
import { newSuperAgent } from "../superAgentModel";
import { AgentConnections } from "./AgentConnections";
import {
  subjectBindingID,
  subjectChannels,
  subjectName,
  subjectTargetID,
  subjectTriggers,
  unassignedConnections,
  type AgentSubject,
  type ConnectionSection,
} from "./connectionsModel";
import { confirmAction } from "../../components/ConfirmDialog";

// An agent's workers, triggers and Tickets open over the Agents page.
const AgentWork = lazy(() => import("../SuperAgentsPanel").then((module) => ({ default: module.SuperAgentsPanel })));

// An agent's form and its activity talk to the machine the agent lives on,
// while the list keeps showing every machine.
type AgentView = "edit" | "work";

export type AgentsPanelProps = {
  createRequested?: boolean;
  onCreateRequestHandled?: () => void;
};

export function AgentsPanel({ createRequested = false, onCreateRequestHandled }: AgentsPanelProps = {}) {
  const { t } = useI18n();
  const agents = useCachedResource("agentInstances", () => api.agentInstances());
  const runtimes = useCachedResource("agents", () => api.agents());
  const channels = useCachedResource("channels", () => api.channels());
  const triggers = useCachedResource("triggers", () => api.triggers());
  const mcpServers = useCachedResource("mcp", () => api.mcp());
  const skills = useCachedResource("skills", () => api.skills());
  const tools = useCachedResource("tools", () => api.tools());
  // Workers and triggers may be unavailable on an older daemon; each agent's
  // own settings still show.
  const unified = useCachedResource("unifiedAgents", () => api.superAgents().then((items) => Array.isArray(items) ? items : []).catch(() => [] as SuperAgent[]));
  // The machines a new agent can be made on.
  const machines = useCachedResource("fleetTargets", () => api.fleetTargets());
  const refreshing = [agents, runtimes, channels, triggers, mcpServers, skills, tools, unified]
    .some((resource) => resource.loading);
  const refreshAll = () => Promise.all([
    agents.reload(), runtimes.reload(), channels.reload(),
    triggers.reload(), mcpServers.reload(), skills.reload(), tools.reload(), unified.reload(),
  ]);
  // The open chat, as the agent's machine and id (targetKey).
  const [workAgentKey, setWorkAgentKey] = useState("");
  // The report a link opened the chat at, if any.
  const [workReportID, setWorkReportID] = useState("");
  // Every agent created here is a Super Agent; the Agent form only edits
  // agents made before that.
  const [superDraft, setSuperDraft] = useState<SuperAgent | null>(null);
  // The machine the open agent form talks to; a new agent is made there.
  const [superMachine, setSuperMachine] = useState("local");
  const [superNotice, setSuperNotice] = useState("");
  const [superBusy, setSuperBusy] = useState(false);
  const [drawerMode, setDrawerMode] = useState<DrawerMode | null>(null);
  const [drawerDraft, setDrawerDraft] = useState<AgentInstance | null>(null);
  const [selectedChannelIDs, setSelectedChannelIDs] = useState<string[]>([]);
  const [selectedTriggerIDs, setSelectedTriggerIDs] = useState<string[]>([]);
  const [notice, setNotice] = useState("");
  const [noticeIsError, setNoticeIsError] = useState(false);
  const [busy, setBusy] = useState("");
  const [rowBusy, setRowBusy] = useState("");
  const [deleteCandidate, setDeleteCandidate] = useState<AgentInstance | null>(null);
  const [searchQuery, setSearchQuery] = useState("");
  // The open channels-and-automation view: a row's key (subjectKey), or
  // "unassigned" for what belongs to no agent.
  const [connections, setConnections] = useState<{ key: string; section: ConnectionSection } | null>(null);
  const [statusFilter, setStatusFilter] = useState<"all" | "enabled" | "disabled">("all");
  const createRequestHandled = useRef(false);

  const allInstances = agents.data ?? [];
  // Router agents and auto workers belong to an agent; they are shown through it.
  const items = useMemo(() => allInstances.filter((item) => !isAgentPart(item)), [allInstances]);
  const unifiedItems = unified.data ?? [];
  const routedAgents = useMemo(() => agentsWithoutRow(unifiedItems, allInstances), [unifiedItems, allInstances]);
  const runtimeOptions = runtimes.data ?? [];
  const channelItems = channels.data ?? [];
  const triggerItems = triggers.data ?? [];
  const bindingsReady = channels.hasValue && triggers.hasValue &&
    !channels.loading && !triggers.loading && !channels.error && !triggers.error;
  const bindingError = channels.error || triggers.error;
  const channelStatusLabel = channels.error ? t("agents.channelsLoadFailed")
    : channels.loading ? t("agents.channelsLoading") : t("agents.noBoundChannels");
  const mcpOptions = mcpServers.data ?? [];
  const skillOptions = skills.data ?? [];
  const cliCatalog = tools.data?.cli ?? [];
  const draft = drawerDraft ?? EMPTY_AGENT;
  const drawerOpen = drawerMode !== null && drawerDraft !== null;

  useEffect(() => {
    if (runtimeOptions.length === 0) return;
    setDrawerDraft((current) => {
      if (!current || current.runtime_id) return current;
      const runtime = runtimeOptions[0];
      return {
        ...current,
        runtime_id: runtime,
        memory_scope: current.memory_scope || "agent:auto",
      };
    });
  }, [runtimeOptions]);

  const draftTargetID = draft.target_id;
  const sameTarget = <T extends { target_id?: string }>(item: T) => !draftTargetID || item.target_id === draftTargetID;
  const draftChannels = channelItems.filter(sameTarget);
  const draftTriggers = triggerItems.filter(sameTarget);
  const draftMCPOptions = mcpOptions.filter(sameTarget);
  const draftSkillOptions = skillOptions.filter(sameTarget);
  const draftCLICatalog = cliCatalogForAgent(cliCatalog, draftTargetID);

  const registryMetrics = useMemo(
    () => agentRegistryMetrics(items, channelItems, routedAgents, unifiedItems),
    [items, channelItems, routedAgents, unifiedItems],
  );
  const visibleItems = useMemo(() => {
    const query = searchQuery.trim().toLocaleLowerCase();
    return items.filter((item) => {
      if (statusFilter === "enabled" && !item.enabled) return false;
      if (statusFilter === "disabled" && item.enabled) return false;
      if (!query) return true;
      return [item.name, item.id, item.runtime_id]
        .filter(Boolean)
        .some((value) => String(value).toLocaleLowerCase().includes(query));
    });
  }, [items, searchQuery, statusFilter]);
  const visibleRouted = useMemo(() => {
    const query = searchQuery.trim().toLocaleLowerCase();
    return routedAgents.filter((agent) => {
      if (statusFilter === "enabled" && !agent.enabled) return false;
      if (statusFilter === "disabled" && agent.enabled) return false;
      if (!query) return true;
      return [agent.name, agent.id].some((value) => value.toLocaleLowerCase().includes(query));
    });
  }, [routedAgents, searchQuery, statusFilter]);
  const workAgent = unifiedItems.find((agent) => targetKey(agent.target_id, agent.id) === workAgentKey);
  // The chat shows the agent with the portrait its row has.
  const workAgentRow = workAgent
    ? items.find((item) => resourceTargetID(item) === resourceTargetID(workAgent) && unifiedAgentFor(item, unifiedItems)?.id === workAgent.id)
    : undefined;

  // Every row of the page, as the channels and triggers it owns see it.
  const subjects = useMemo<Array<{ key: string; subject: AgentSubject }>>(() => [
    ...items.map((row) => ({ key: `row:${targetKey(row.target_id, row.id)}`, subject: { row, agent: unifiedAgentFor(row, unifiedItems) } })),
    ...routedAgents.map((agent) => ({ key: `agent:${targetKey(agent.target_id, agent.id)}`, subject: { agent } })),
  ], [items, unifiedItems, routedAgents]);
  // Until every list has loaded, nothing can be called unassigned.
  const unassigned = useMemo(() => bindingsReady && agents.hasValue && unified.hasValue
    ? unassignedConnections(subjects.map((item) => item.subject), channelItems, triggerItems)
    : { channels: [], triggers: [] }, [bindingsReady, agents.hasValue, unified.hasValue, subjects, channelItems, triggerItems]);
  const unassignedCount = unassigned.channels.length + unassigned.triggers.length;
  const reloadConnections = useCallback(
    () => Promise.all([channels.reload(), triggers.reload(), unified.reload()]),
    [channels.reload, triggers.reload, unified.reload],
  );
  const connectionsSubject = connections && connections.key !== "unassigned"
    ? subjects.find((item) => item.key === connections.key)?.subject
    : undefined;

  function openConnections(key: string) {
    setConnections({ key, section: "channels" });
  }

  const workAgentAvatar = workAgent
    ? <AgentAvatar avatar={workAgent.avatar} channels={agentChannels(workAgent, channelItems, workAgentRow ? boundChannelsForAgent(workAgentRow, channelItems) : [])} />
    : undefined;

  // Requests of an open agent go to its machine; the override ends with it.
  useEffect(() => () => setMachineOverride(null), []);

  const startNew = useCallback(() => {
    setMachineOverride("local");
    setSuperMachine("local");
    setSuperDraft(newSuperAgent());
    setSuperNotice("");
    setNotice("");
    setNoticeIsError(false);
  }, []);

  function openAgent(agent: SuperAgent, view: AgentView) {
    const machine = resourceTargetID(agent);
    // Set before the view mounts, so its first requests already go there.
    setMachineOverride(machine);
    if (view === "work") {
      setWorkAgentKey(targetKey(agent.target_id, agent.id));
      return;
    }
    setSuperMachine(machine);
    const draft = structuredClone(agent);
    delete draft.target_id;
    delete draft.target_name;
    setSuperDraft(draft);
    setSuperNotice("");
    setNotice("");
    setNoticeIsError(false);
  }

  function closeWork() {
    setMachineOverride(null);
    setWorkAgentKey("");
    setWorkReportID("");
    // A link that opened this agent has done its work.
    if (linkedAgent(window.location.hash)) window.history.replaceState(null, "", "#agents");
  }

  // A link such as #agents?agent=<id>&report=<id>, as a daily report carries,
  // opens that agent's work on whichever machine keeps it, at that report.
  const openedLink = useRef("");
  useEffect(() => {
    const follow = () => {
      const link = linkedAgent(window.location.hash);
      if (!link || openedLink.current === window.location.hash) return;
      const agent = unifiedItems.find((item) => item.id === link.agent);
      if (!agent) return;
      openedLink.current = window.location.hash;
      openAgent(agent, "work");
      setWorkReportID(link.report);
    };
    follow();
    window.addEventListener("hashchange", follow);
    return () => window.removeEventListener("hashchange", follow);
    // openAgent only sets state; the agents are what the link waits for.
  }, [unified.data]);

  function closeSuperDraft() {
    setMachineOverride(null);
    setSuperDraft(null);
    setSuperNotice("");
  }

  // A new agent is made on the machine picked in its form. The form starts
  // again for that machine: its frameworks and routers are that machine's,
  // while what the person wrote about the agent stays.
  function changeNewAgentMachine(machine: string) {
    setMachineOverride(machine);
    setSuperMachine(machine);
    setSuperDraft((current) => forMachine(current ?? newSuperAgent()));
    setSuperNotice("");
  }

  // after "chat" opens the saved agent's chat, so a new agent can be talked
  // to at once.
  async function saveSuperAgent(prepare: () => Promise<SuperAgent>, after?: "chat") {
    setSuperBusy(true);
    setSuperNotice("");
    try {
      const saved = await api.saveSuperAgent(await prepare());
      setMachineOverride(null);
      const [, listed] = await Promise.all([agents.reload(), unified.reload(), channels.reload()]);
      setSuperDraft(null);
      setNotice(t("agents.saved"));
      const created = after === "chat" ? listed?.find((agent) => agent.id === saved.id && resourceTargetID(agent) === superMachine) : undefined;
      if (created) openAgent(created, "work");
    } catch (error) {
      setSuperNotice(error instanceof Error ? error.message : String(error));
    } finally {
      setSuperBusy(false);
    }
  }

  useEffect(() => {
    if (!createRequested) {
      createRequestHandled.current = false;
      return;
    }
    // StrictMode or a runtime-list refresh must not reset an open draft.
    if (createRequestHandled.current) return;
    createRequestHandled.current = true;
    startNew();
    onCreateRequestHandled?.();
  }, [createRequested, onCreateRequestHandled, startNew]);

  function editAgent(agent: AgentInstance) {
    if (!bindingsReady) return;
    setDrawerMode("edit");
    setDrawerDraft(copyAgent(agent));
    setSelectedChannelIDs(channelItems.filter((channel) => channel.target_id === agent.target_id && channel.agent_id === agent.id).map((channel) => channel.id));
    setSelectedTriggerIDs(triggerItems.filter((trigger) => trigger.target_id === agent.target_id && trigger.agent_id === agent.id).map((trigger) => trigger.id));
    setNotice("");
    setNoticeIsError(false);
  }

  function closeDrawer() {
    setDrawerMode(null);
    setDrawerDraft(null);
    setSelectedChannelIDs([]);
    setSelectedTriggerIDs([]);
    setBusy("");
    setNotice("");
    setNoticeIsError(false);
  }

  function openCLIInstaller(id: string) {
    closeDrawer();
    window.location.hash = `#skills/cli/${encodeURIComponent(id)}`;
  }

  function update<K extends keyof AgentInstance>(key: K, value: AgentInstance[K]) {
    setDrawerDraft((current) => {
      if (!current) return current;
      const runtimeChanged = key === "runtime_id";
      const desktopRuntime = key === "runtime_id" ? String(value) === "codex-app" : current.runtime_id === "codex-app";
      return {
        ...current,
        desktop_thread_id: key === "runtime_id" ? "" : current.desktop_thread_id,
        workspace_mode: desktopRuntime ? "shared" : current.workspace_mode,
        worktree_base_ref: desktopRuntime ? "" : current.worktree_base_ref,
        session_backend: desktopRuntime ? "structured" : current.session_backend,
        default_model: runtimeChanged ? "" : current.default_model,
        default_reasoning_effort: runtimeChanged ? "" : current.default_reasoning_effort,
        default_service_tier: runtimeChanged ? "" : current.default_service_tier,
        default_approval_mode: key === "runtime_id" ? "" : current.default_approval_mode,
        [key]: value,
      };
    });
  }

  async function save() {
    if (!drawerDraft || !bindingsReady) return;
    setBusy("save");
    setNotice("");
    setNoticeIsError(false);
    try {
      const installedCLIIDs = tools.data
        ? new Set(draftCLICatalog.filter((tool) => tool.installed).map((tool) => tool.spec.id))
        : null;
      const saved = await api.upsertAgentInstance({
        ...drawerDraft,
        clis: installedCLIIDs
          ? (drawerDraft.clis ?? []).filter((id) => installedCLIIDs.has(id))
          : drawerDraft.clis,
        source: drawerDraft.source || (drawerMode === "create" ? "manual" : "console"),
        memory_scope: drawerDraft.memory_scope || `agent:${drawerDraft.id || "new"}`,
      });
      await syncAgentConnectBindings(saved.id, selectedChannelIDs, selectedTriggerIDs, channelItems.filter((item) => item.target_id === saved.target_id), triggerItems.filter((item) => item.target_id === saved.target_id));
      await agents.reload();
      void unified.reload();
      await channels.reload();
      await triggers.reload();
      setDrawerMode(null);
      setDrawerDraft(null);
      setSelectedChannelIDs([]);
      setSelectedTriggerIDs([]);
      setNotice(t("agents.saved"));
    } catch (err) {
      setNotice(err instanceof Error ? err.message : String(err));
      setNoticeIsError(true);
    } finally {
      setBusy("");
    }
  }

  async function remove() {
    if (!drawerDraft?.id || isReadOnlyAgent(drawerDraft)) return;
    setBusy("delete");
    setNotice("");
    setNoticeIsError(false);
    try {
      await api.deleteAgentInstance(drawerDraft.id, drawerDraft.target_id);
      setDrawerMode(null);
      setDrawerDraft(null);
      setNotice(t("agents.deleted"));
      await Promise.all([agents.reload(), channels.reload(), unified.reload()]);
    } catch (err) {
      setNotice(err instanceof Error ? err.message : String(err));
      setNoticeIsError(true);
    } finally {
      setBusy("");
    }
  }

  async function toggleAgentEnabled(agent: AgentInstance) {
    if (isReadOnlyAgent(agent) || rowBusy) return;
    const operation = `toggle:${targetKey(agent.target_id, agent.id)}`;
    setRowBusy(operation);
    setNotice("");
    setNoticeIsError(false);
    try {
      await api.upsertAgentInstance({ ...copyAgent(agent), enabled: !agent.enabled });
      await Promise.all([agents.reload(), channels.reload(), unified.reload()]);
      setNotice(t(agent.enabled ? "agents.disabled" : "agents.enabled"));
    } catch (err) {
      setNotice(err instanceof Error ? err.message : String(err));
      setNoticeIsError(true);
    } finally {
      setRowBusy("");
    }
  }

  async function removeAgentFromRow(agent: AgentInstance) {
    if (isReadOnlyAgent(agent) || rowBusy) return;
    const operation = `delete:${targetKey(agent.target_id, agent.id)}`;
    setRowBusy(operation);
    setNotice("");
    setNoticeIsError(false);
    try {
      await api.deleteAgentInstance(agent.id, agent.target_id);
      await Promise.all([agents.reload(), channels.reload(), unified.reload()]);
      setDeleteCandidate(null);
      setNotice(t("agents.deleted"));
    } catch (err) {
      setNotice(err instanceof Error ? err.message : String(err));
      setNoticeIsError(true);
    } finally {
      setRowBusy("");
    }
  }

  // An agent that answers with a router agent is deleted with its router.
  async function removeRoutedAgent(agent: SuperAgent) {
    if (rowBusy || !(await confirmAction(t("agents.work.deleteConfirm", { name: agent.name }), { danger: true, title: t("agents.deleteTitle", { name: agent.name }), confirmLabel: t("common.delete") }))) return;
    setRowBusy(`delete:agent:${targetKey(agent.target_id, agent.id)}`);
    setNotice("");
    setNoticeIsError(false);
    try {
      await api.deleteSuperAgent(agent.id, agent.target_id);
      await Promise.all([agents.reload(), unified.reload()]);
      setNotice(t("agents.deleted"));
    } catch (err) {
      setNotice(err instanceof Error ? err.message : String(err));
      setNoticeIsError(true);
    } finally {
      setRowBusy("");
    }
  }

  const readOnly = isReadOnlyAgent(draft);
  const canSave = Boolean(
    drawerDraft &&
      drawerDraft.name.trim() &&
      drawerDraft.runtime_id &&
      (drawerMode === "edit" || runtimeOptions.includes(drawerDraft.runtime_id)) &&
      (drawerDraft.runtime_id !== "codex-app" || Boolean(drawerDraft.desktop_thread_id)) &&
      !readOnly && bindingsReady
  );
  const noticeClass = noticeIsError ? " error" : "";

  useEffect(() => {
    if (!drawerOpen && !workAgent) return;
    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return;
      if (document.querySelector(".confirm-dialog-layer, .meeting-dialog-layer, .remote-directory-picker")) return;
      if (drawerOpen) {
        event.preventDefault();
        closeDrawer();
      } else if (workAgent) {
        event.preventDefault();
        closeWork();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => {
      document.body.style.overflow = previousOverflow;
      window.removeEventListener("keydown", onKey);
    };
  }, [drawerOpen, workAgent]);

  const maybePortal = (node: ReactNode) =>
    typeof document !== "undefined" && document.getElementById("workspace-header-actions")
      ? createPortal(node, document.body)
      : node;

  return (
    <div className="page-stack agents-page">
      {drawerOpen && maybePortal(
        <div className="provider-drawer-layer">
          <button
            className="provider-drawer-backdrop"
            type="button"
            aria-label={t("common.close")}
            onClick={closeDrawer}
          />
          <aside className="provider-drawer agent-drawer" role="dialog" aria-modal="true" aria-labelledby="agent-drawer-title">
            <div className="provider-builder-head">
              <div className="provider-form-title">
                <AgentAvatar channels={draftChannels.filter((channel) => selectedChannelIDs.includes(channel.id))} />
                <div>
                  <h2 id="agent-drawer-title">
                    {drawerMode === "create" ? t("agents.newDrawerTitle") : draft.name || t("agents.editDrawerTitle")}
                  </h2>
                  <span className="muted">
                    {drawerMode === "create" ? t("agents.newDrawerSubtitle") : t(agentSourceDetailKey(draft))}
                  </span>
                </div>
              </div>
              <div className="table-actions">
                <span className={`source-badge ${agentSourceClass(draft)}`}>{t(agentSourceLabelKey(draft))}</span>
                <button className="ghost-action drawer-close" type="button" onClick={closeDrawer}>
                  <X size={15} aria-hidden="true" />
                  {t("common.close")}
                </button>
              </div>
            </div>

            <div className="surface-body provider-builder-body agent-drawer-body">
              {notice && <div className={`session-notice${noticeClass}`}>{notice}</div>}
              {readOnly && <div className="session-notice">{t(readOnlyNoticeKey(draft))}</div>}
              <AgentForm
                canSave={canSave}
                channelOptions={draftChannels}
                cliOptions={draftCLICatalog.map((tool) => ({
                  id: tool.spec.id,
                  name: tool.spec.name,
                  note: tool.spec.note,
                  installed: tool.installed,
                }))}
                draft={draft}
                mcpOptions={draftMCPOptions.map((server) => server.name)}
                readOnly={readOnly}
                runtimeOptions={runtimeOptions}
                selectedChannelIDs={selectedChannelIDs}
                selectedTriggerIDs={selectedTriggerIDs}
                skillOptions={draftSkillOptions.map((skill) => skill.name)}
                triggerOptions={draftTriggers}
                busy={busy}
                drawerMode={drawerMode}
                onDelete={remove}
                onInstallCLI={openCLIInstaller}
                onSave={save}
                onToggleChannel={(id) => setSelectedChannelIDs((current) => toggleID(current, id))}
                onToggleTrigger={(id) => setSelectedTriggerIDs((current) => toggleID(current, id))}
                onUpdate={update}
                t={t}
              />
            </div>
          </aside>
        </div>
      )}

      {superDraft && (superDraft.id ? (
        <SuperAgentDrawer
          key={superMachine}
          draft={superDraft}
          notice={superNotice}
          busy={superBusy}
          machine={superMachine}
          machines={machines.data ?? []}
          onChange={setSuperDraft}
          onClose={closeSuperDraft}
          onSave={(prepare) => void saveSuperAgent(prepare)}
        />
      ) : (
        <NewAgentSetup
          draft={superDraft}
          notice={superNotice}
          busy={superBusy}
          machine={superMachine}
          machines={machines.data ?? []}
          onMachineChange={changeNewAgentMachine}
          onChange={setSuperDraft}
          onClose={closeSuperDraft}
          onSave={(prepare, after) => void saveSuperAgent(prepare, after)}
        />
      ))}

      {workAgent && maybePortal(
        <div className="provider-drawer-layer">
          <button className="provider-drawer-backdrop" type="button" aria-label={t("common.close")} onClick={closeWork} />
          <aside className="provider-drawer agent-drawer agent-work-drawer" role="dialog" aria-modal="true" aria-labelledby="agent-work-title">
            <div className="provider-builder-head">
              <div className="provider-form-title">
                {workAgentAvatar}
                <div>
                  <h2 id="agent-work-title">{workAgent.name}</h2>
                  <span className="muted">{t("agents.work.title")} <TargetBadge target_id={resourceTargetID(workAgent)} target_name={workAgent.target_name} /></span>
                </div>
              </div>
              <div className="table-actions">
                <button className="ghost-action drawer-close" type="button" onClick={closeWork}><X size={15} aria-hidden="true" />{t("common.close")}</button>
              </div>
            </div>
            <div className="surface-body provider-builder-body agent-drawer-body">
              <Suspense fallback={<div className="empty-state">{t("common.loading")}</div>}>
                <AgentWork
                  agentID={workAgent.id}
                  avatar={workAgentAvatar}
                  reportID={workReportID || undefined}
                  onChanged={() => void Promise.all([unified.reload(), agents.reload(), channels.reload()])}
                />
              </Suspense>
            </div>
          </aside>
        </div>
      )}

      {connections && (connections.key === "unassigned" || connectionsSubject) && (
        <ConnectionsDrawer
          title={connectionsSubject ? subjectName(connectionsSubject) : t("agents.connections.unassignedTitle")}
          subtitle={connectionsSubject
            ? <>{t("agents.connections.open")} <TargetBadge target_id={subjectTargetID(connectionsSubject)} target_name={connectionsSubject.row?.target_name ?? connectionsSubject.agent?.target_name} /></>
            : t("agents.connections.unassignedSubtitle")}
          avatar={connectionsSubject
            ? <AgentAvatar avatar={connectionsSubject.agent?.avatar} channels={subjectChannels(connectionsSubject, channelItems)} />
            : undefined}
          onClose={() => setConnections(null)}
        >
          {connectionsSubject ? (
            <AgentConnections
              section={connections.section}
              onSectionChange={(section: ConnectionSection) => setConnections((current) => current && { ...current, section })}
              channels={subjectChannels(connectionsSubject, channelItems)}
              triggers={subjectTriggers(connectionsSubject, triggerItems, channelItems)}
              loading={channels.loading || triggers.loading}
              machineChannels={channelItems.filter((channel) => resourceTargetID(channel) === subjectTargetID(connectionsSubject))}
              agentOptions={allInstances.filter((agent) => !agent.id.startsWith("config:") && resourceTargetID(agent) === subjectTargetID(connectionsSubject))}
              binding={{ agentID: subjectBindingID(connectionsSubject), targetID: subjectTargetID(connectionsSubject) }}
              superAgent={connectionsSubject.agent}
              onEditAgent={connectionsSubject.agent ? () => {
                const agent = connectionsSubject.agent!;
                setConnections(null);
                openAgent(agent, "edit");
              } : undefined}
              onChanged={reloadConnections}
            />
          ) : (
            <AgentConnections
              section={connections.section}
              onSectionChange={(section: ConnectionSection) => setConnections((current) => current && { ...current, section })}
              channels={unassigned.channels}
              triggers={unassigned.triggers}
              loading={channels.loading || triggers.loading}
              machineChannels={channelItems}
              agentOptions={allInstances.filter((agent) => !agent.id.startsWith("config:"))}
              onChanged={reloadConnections}
            />
          )}
        </ConnectionsDrawer>
      )}

      {deleteCandidate && (
        <DeleteAgentDialog
          agent={deleteCandidate}
          busy={rowBusy === `delete:${targetKey(deleteCandidate.target_id, deleteCandidate.id)}`}
          error={notice}
          onClose={() => {
            if (!rowBusy) {
              setDeleteCandidate(null);
              setNotice("");
              setNoticeIsError(false);
            }
          }}
          onConfirm={() => removeAgentFromRow(deleteCandidate)}
        />
      )}

      <section className="surface agent-registry-surface">
        <div className="surface-header">
          <label className="agent-registry-search">
            <Search size={15} aria-hidden="true" />
            <input
              type="search"
              value={searchQuery}
              placeholder={t("agents.searchPlaceholder")}
              aria-label={t("agents.searchPlaceholder")}
              onChange={(event) => setSearchQuery(event.target.value)}
            />
          </label>
          <div className="agent-registry-summary" aria-label={t("agents.registrySummaryLabel")}>
            <span className="agent-filter-chip">{t("agents.metricAgents", { count: registryMetrics.agentCount })}</span>
            <span className="agent-filter-chip">{t("agents.metricMachines", { count: registryMetrics.machineCount })}</span>
            <span className="agent-filter-chip">{t("agents.metricChannels", { count: registryMetrics.channelCount })}</span>
          </div>
          <div className="agent-status-filter" role="group" aria-label={t("common.status")}>
            {(["all", "enabled", "disabled"] as const).map((option) => (
              <button
                key={option}
                type="button"
                className={`ghost-action agent-status-filter-btn${statusFilter === option ? " active" : ""}`}
                aria-pressed={statusFilter === option}
                onClick={() => setStatusFilter(option)}
              >
                {option === "all" ? t("usage.filterAll") : t(option === "enabled" ? "common.enabled" : "common.disabled")}
              </button>
            ))}
          </div>
          <HeaderActions className="table-actions">
            <button className="ghost-action" onClick={() => void refreshAll()} disabled={refreshing} title={t("common.refresh")}>
              <RefreshCw size={15} />
              {t("common.refresh")}
            </button>
          </HeaderActions>
        </div>
        {!drawerOpen && notice && <div className={`surface-body session-notice${noticeClass}`}>{notice}</div>}
        {bindingError && <div className="surface-body session-notice error" role="alert">
          {t("agents.bindingsLoadFailed")} {bindingError}
        </div>}
        {unassignedCount > 0 && <div className="surface-body session-notice agent-unassigned-notice" role="status">
          <span>{t("agents.connections.unassignedNotice", { count: unassignedCount })}</span>
          <button className="ghost-action" type="button" onClick={() => openConnections("unassigned")}>{t("agents.connections.review")}</button>
        </div>}
        <div className="surface-body agent-registry-list">
          {agents.loading && agents.data === null && <div className="empty-state">{t("common.loading")}</div>}
          {agents.error && <div className="empty-state error">{String(agents.error)}</div>}
          {!agents.loading && !agents.error && visibleItems.length === 0 && visibleRouted.length === 0 && <div className="empty-state">{t("agents.empty")}</div>}
          {visibleItems.map((item) => {
            const itemUnified = unifiedAgentFor(item, unifiedItems);
            const itemChannels = agentChannels(itemUnified, channelItems, boundChannelsForAgent(item, channelItems));
            // Providers and routing belong to the framework, so an agent
            // shows only the model it asks its framework for.
            const routeModelLabel = t("agents.frameworkModel", { model: item.default_model?.trim() || t("agents.defaultModelShort") });
            const itemReadOnly = isReadOnlyAgent(item);
            const policy = workPolicy(itemUnified);
            const itemKey = targetKey(item.target_id, item.id);
            const toggleOperation = `toggle:${itemKey}`;
            const deleteOperation = `delete:${itemKey}`;
            return (
              <RowDisclosure
                className="agent-registry-row resource-card agent-card"
                key={itemKey}
                name={item.name}
                onDoubleClick={() => editAgent(item)}
                quickActions={
                  <>
                    {itemUnified && (
                      <button
                        className="ghost-action icon-action"
                        type="button"
                        title={t("agents.work.open")}
                        aria-label={t("agents.work.open")}
                        onClick={() => openAgent(itemUnified, "work")}
                      >
                        <Network size={14} />
                      </button>
                    )}
                    <button
                      className="ghost-action icon-action"
                      type="button"
                      disabled={!bindingsReady}
                      title={!bindingsReady ? (bindingError ? t("agents.bindingsLoadFailed") : t("agents.channelsLoading")) : t("common.edit")}
                      aria-label={t("common.edit")}
                      onClick={() => editAgent(item)}
                    >
                      <Pencil size={14} />
                    </button>
                  </>
                }
                preview={
                  <div className="agent-list-meta">
                    <TargetBadge target_id={resourceTargetID(item)} target_name={item.target_name} />
                    <span className="pill agent-route-model-pill">{routeModelLabel}
                      {item.default_reasoning_effort?.trim() && ` · ${item.default_reasoning_effort.trim()}`}
                      {item.default_service_tier?.trim() && ` · ${["priority", "fast"].includes(item.default_service_tier.trim())
                        ? t("agents.fastModeShort") : ["default", "normal", "standard"].includes(item.default_service_tier.trim())
                          ? t("agents.normalModeShort") : item.default_service_tier.trim()}`}
                    </span>
                    <ChannelLogoGroup
                      channels={itemChannels}
                      emptyLabel={channelStatusLabel}
                      label={t("agents.boundChannelsShort")}
                    />
                    {itemUnified && <span className="pill agent-work-pill">{t(policy.key, policy.params)}</span>}
                  </div>
                }
                summary={
                  <div className="agent-list-main">
                    {itemUnified ? (
                      <button
                        type="button"
                        className="agent-avatar-button"
                        title={t("agents.work.openChat")}
                        aria-label={t("agents.work.openChatFor", { name: item.name })}
                        onClick={() => openAgent(itemUnified, "work")}
                        onDoubleClick={(event) => event.stopPropagation()}
                      >
                        <AgentAvatar avatar={itemUnified.avatar} channels={itemChannels} />
                      </button>
                    ) : <AgentAvatar channels={itemChannels} />}
                    <span>
                      <span className="agent-list-title-row">
                        <strong>{item.name}</strong>
                        <button
                          className={`agent-status-switch${item.enabled ? " enabled" : ""}`}
                          type="button"
                          role="switch"
                          aria-checked={item.enabled}
                          aria-label={t(item.enabled ? "agents.disableAction" : "agents.enableAction", { name: item.name })}
                          title={itemReadOnly ? t(readOnlyNoticeKey(item)) : t(item.enabled ? "common.enabled" : "common.disabled")}
                          disabled={itemReadOnly || Boolean(rowBusy)}
                          onClick={() => void toggleAgentEnabled(item)}
                          onDoubleClick={(event) => event.stopPropagation()}
                        >
                          <span className="agent-status-switch-thumb">
                            {rowBusy === toggleOperation && <RefreshCw className="spin" size={9} />}
                          </span>
                        </button>
                        {itemReadOnly && <span className="source-badge config compact">{t(agentSourceLabelKey(item))}</span>}
                      </span>
                      <small className="agent-runtime"><RuntimeBadge runtime={item.runtime_id} emptyLabel={t("agents.noRuntime")} /></small>
                    </span>
                  </div>
                }
              >
                <div className="agent-row-actions">
                  <button className="ghost-action" onClick={() => openConnections(`row:${itemKey}`)} onDoubleClick={(event) => event.stopPropagation()}>
                    <Cable size={15} />
                    {t("agents.connections.open")}
                  </button>
                  {itemUnified && (
                    <button className="ghost-action" onClick={() => openAgent(itemUnified, "work")} onDoubleClick={(event) => event.stopPropagation()}>
                      <Network size={15} />
                      {t("agents.work.open")}
                    </button>
                  )}
                  <button className="ghost-action" disabled={!bindingsReady} title={!bindingsReady ? (bindingError ? t("agents.bindingsLoadFailed") : t("agents.channelsLoading")) : undefined} onClick={() => editAgent(item)} onDoubleClick={(event) => event.stopPropagation()}>
                    <Pencil size={15} />
                    {t("common.edit")}
                  </button>
                  <button
                    className="ghost-action danger-action"
                    disabled={itemReadOnly || Boolean(rowBusy)}
                    onClick={() => {
                      setNotice("");
                      setNoticeIsError(false);
                      setDeleteCandidate(copyAgent(item));
                    }}
                    onDoubleClick={(event) => event.stopPropagation()}
                    title={itemReadOnly ? t(readOnlyNoticeKey(item)) : t("common.delete")}
                  >
                    {rowBusy === deleteOperation ? <RefreshCw className="spin" size={15} /> : <Trash2 size={15} />}
                    {t("common.delete")}
                  </button>
                </div>
              </RowDisclosure>
            );
          })}
          {visibleRouted.map((agent) => {
            const router = allInstances.find((item) => item.id === agent.router_agent_id && resourceTargetID(item) === resourceTargetID(agent));
            const policy = workPolicy(agent);
            const agentKey = targetKey(agent.target_id, agent.id);
            const routedChannels = agentChannels(agent, channelItems);
            return (
              <RowDisclosure
                className="agent-registry-row resource-card agent-card"
                key={`agent:${agentKey}`}
                name={agent.name}
                onDoubleClick={() => openAgent(agent, "work")}
                quickActions={
                  <>
                    <button
                      className="ghost-action icon-action"
                      type="button"
                      title={t("agents.work.open")}
                      aria-label={t("agents.work.open")}
                      onClick={() => openAgent(agent, "work")}
                    >
                      <Network size={14} />
                    </button>
                    <button
                      className="ghost-action icon-action"
                      type="button"
                      title={t("common.edit")}
                      aria-label={t("common.edit")}
                      onClick={() => openAgent(agent, "edit")}
                    >
                      <Pencil size={14} />
                    </button>
                  </>
                }
                preview={
                  <div className="agent-list-meta">
                    <TargetBadge target_id={resourceTargetID(agent)} target_name={agent.target_name} />
                    {router && <span className="pill">{t("agents.work.routedBy", { name: router.name })}</span>}
                    <ChannelLogoGroup
                      channels={routedChannels}
                      emptyLabel={channelStatusLabel}
                      label={t("agents.boundChannelsShort")}
                    />
                    <span className="pill agent-work-pill">{t(policy.key, policy.params)}</span>
                  </div>
                }
                summary={
                  <div className="agent-list-main">
                    <button
                      type="button"
                      className="agent-avatar-button"
                      title={t("agents.work.openChat")}
                      aria-label={t("agents.work.openChatFor", { name: agent.name })}
                      onClick={() => openAgent(agent, "work")}
                      onDoubleClick={(event) => event.stopPropagation()}
                    >
                      <AgentAvatar avatar={agent.avatar} channels={routedChannels} />
                    </button>
                    <span>
                      <span className="agent-list-title-row">
                        <strong>{agent.name}</strong>
                        <span className={`status-badge ${agent.enabled ? "success" : ""}`}>
                          <span className="status-dot" />
                          {t(agent.enabled ? "common.enabled" : "common.disabled")}
                        </span>
                      </span>
                      <small className="agent-runtime"><RuntimeBadge runtime={router?.runtime_id ?? ""} emptyLabel={t("agents.noRuntime")} /></small>
                    </span>
                  </div>
                }
              >
                <div className="agent-row-actions">
                  <button className="ghost-action" onClick={() => openConnections(`agent:${agentKey}`)} onDoubleClick={(event) => event.stopPropagation()}>
                    <Cable size={15} />
                    {t("agents.connections.open")}
                  </button>
                  <button className="ghost-action" onClick={() => openAgent(agent, "work")} onDoubleClick={(event) => event.stopPropagation()}>
                    <Network size={15} />
                    {t("agents.work.open")}
                  </button>
                  <button className="ghost-action" onClick={() => openAgent(agent, "edit")} onDoubleClick={(event) => event.stopPropagation()}>
                    <Pencil size={15} />
                    {t("common.edit")}
                  </button>
                  <button className="ghost-action danger-action" disabled={Boolean(rowBusy)} onClick={() => void removeRoutedAgent(agent)} onDoubleClick={(event) => event.stopPropagation()}>
                    {rowBusy === `delete:agent:${agentKey}` ? <RefreshCw className="spin" size={15} /> : <Trash2 size={15} />}
                    {t("common.delete")}
                  </button>
                </div>
              </RowDisclosure>
            );
          })}
        </div>
      </section>
    </div>
  );
}

// ConnectionsDrawer holds an agent's channels and automation over the page,
// as its work opens.
function ConnectionsDrawer({ title, subtitle, avatar, onClose, children }: {
  title: string;
  subtitle: ReactNode;
  avatar?: ReactNode;
  onClose: () => void;
  children: ReactNode;
}) {
  const { t } = useI18n();
  return (
    <div className="provider-drawer-layer">
      <button className="provider-drawer-backdrop" type="button" aria-label={t("common.close")} onClick={onClose} />
      <aside className="provider-drawer agent-drawer agent-work-drawer" role="dialog" aria-modal="true" aria-labelledby="agent-connections-title">
        <div className="provider-builder-head">
          <div className="provider-form-title">
            {avatar}
            <div>
              <h2 id="agent-connections-title">{title}</h2>
              <span className="muted">{subtitle}</span>
            </div>
          </div>
          <div className="table-actions">
            <button className="ghost-action drawer-close" type="button" onClick={onClose}><X size={15} aria-hidden="true" />{t("common.close")}</button>
          </div>
        </div>
        <div className="surface-body provider-builder-body agent-drawer-body">{children}</div>
      </aside>
    </div>
  );
}

function DeleteAgentDialog({
  agent,
  busy,
  error,
  onClose,
  onConfirm,
}: {
  agent: AgentInstance;
  busy: boolean;
  error: string;
  onClose: () => void;
  onConfirm: () => Promise<void>;
}) {
  const { t } = useI18n();
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape" && !busy) {
        event.preventDefault();
        event.stopImmediatePropagation();
        onClose();
      }
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [busy, onClose]);
  return (
    <div className="meeting-dialog-layer" role="presentation">
      <button
        aria-label={t("common.cancel")}
        className="meeting-dialog-backdrop internal-dialog-backdrop"
        disabled={busy}
        onClick={onClose}
        type="button"
      />
      <section
        aria-labelledby="agent-delete-title"
        aria-modal="true"
        className="surface meeting-dialog confirm-delete-dialog"
        role="alertdialog"
      >
        <div className="meeting-dialog-icon confirm-delete-dialog-icon">
          <Trash2 size={22} />
        </div>
        <div className="meeting-dialog-heading">
          <h2 id="agent-delete-title">{t("agents.deleteTitle", { name: agent.name })}</h2>
          <p>{t("agents.deleteConfirm", { name: agent.name })}</p>
        </div>
        {error && <div className="session-notice error">{error}</div>}
        <div className="meeting-dialog-actions">
          <button className="ghost-action" disabled={busy} onClick={onClose} type="button">
            {t("common.cancel")}
          </button>
          <button
            className="ghost-action danger-action"
            disabled={busy}
            onClick={() => void onConfirm()}
            type="button"
          >
            {busy ? <RefreshCw className="spin" size={14} /> : <Trash2 size={14} />}
            {busy ? t("agents.deleting") : t("common.delete")}
          </button>
        </div>
      </section>
    </div>
  );
}
