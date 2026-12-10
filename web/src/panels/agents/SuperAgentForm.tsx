import { BellOff, Bot, ChevronRight, FolderOpen, HardDrive, Plus, Save, Server, Trash2, X, Zap } from "lucide-react";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { api } from "../../api";
import { isDesktopApp, isHostedDesktop } from "../../api/desktop";
import type { MachineTarget, SuperAgent, SuperAgentDelivery, SuperAgentMachine, SuperAgentRouter, SuperAgentSource, SuperAgentSourceKind, SuperAgentWorker } from "../../api";
import { useI18n } from "../../i18n";
import { useAsync } from "../../useAsync";
import { confirmAction } from "../../components/ConfirmDialog";
import { SourceEditor } from "../superAgentSetup";
import { RemoteDirectoryPicker } from "./RemoteDirectoryPicker";
import { SuperAgentPrompts, promptProblems } from "./SuperAgentPrompts";
import { WorkerProfiles } from "./WorkerProfiles";
import { agentChannels, workDirErrorMessage } from "./agentUtils";
import { AvatarPicker } from "./AvatarPicker";
import { ModelPicker } from "../superAgentModelPicker";
import type { ModelChoice } from "../superAgentModelPicker";
import { isReachableOrigin } from "../superAgentSetupModel";
import { SOURCE_KINDS, isChannelSource, newRouter, newSource, ownsBrain, superAgentProblems, withWorkerRuntimes } from "../superAgentModel";
import { localMachineLabel } from "../../machineLabel";

// Every agent a person creates is a Super Agent: a router agent of its own reads
// each request and starts workers for the work. This form is the whole agent:
// who it is, how its router thinks, where and with what its workers run, and
// what wakes it up. There is no Provider to pick: the router and workers use
// each framework's own login or active route.

type FrameworkOption = { kind: string; display: string };

export type SuperAgentFormProps = {
  draft: SuperAgent;
  notice: string;
  busy: boolean;
  // machine is where the agent lives and where this form's requests go. A new
  // agent's machine is picked with onMachineChange; a saved one's is fixed.
  machine?: string;
  machines?: MachineTarget[];
  onMachineChange?: (machine: string) => void;
  onChange: (next: SuperAgent) => void;
  onClose: () => void;
  // prepare saves the agent's router and returns the Super Agent to save.
  onSave: (prepare: () => Promise<SuperAgent>) => void;
  // The new router's draft, when whoever opened the form keeps it: a new
  // agent's setup does, so it survives a move between its two setups.
  router?: SuperAgentRouter | null;
  onRouterChange?: (router: SuperAgentRouter | null) => void;
  // Shown in the form's head, before Close.
  headerActions?: ReactNode;
};

const isLocal = (item: { target_id?: string }) => !item.target_id || item.target_id === "local";

export function machineName(target: MachineTarget | undefined, id: string, localLabel: string) {
  if (id === "local" || target?.kind === "local") return localLabel;
  return target?.name || id;
}

// MachineField names the machine an agent lives on, and picks it for a new one.
export function MachineField({ machine, machines, onChange }: { machine: string; machines: MachineTarget[]; onChange?: (machine: string) => void }) {
  const { t } = useI18n();
  const local = localMachineLabel(t);
  const current = machines.find((target) => target.id === machine);
  if (!onChange) {
    return (
      <div className="field"><span>{t("superAgentForm.machine")}</span>
        <div><span className="target-badge"><Server size={12} aria-hidden="true" /> {machineName(current, machine, local)}</span></div>
        <small>{t("superAgentForm.machineFixed")}</small>
      </div>
    );
  }
  const options = machines.filter((target) => target.trusted);
  return (
    <label className="field"><span>{t("superAgentForm.machine")}</span>
      <select value={machine} aria-label={t("superAgentForm.machine")} onChange={(event) => onChange(event.target.value)}>
        {!options.some((target) => target.id === machine) && <option value={machine}>{machineName(current, machine, local)}</option>}
        {options.map((target) => (
          <option key={target.id} value={target.id} disabled={!target.online && target.id !== machine}>
            {machineName(target, target.id, local)}{!target.online ? ` · ${t("remote.offlineShort")}` : ""}
          </option>
        ))}
      </select>
      <small>{t("superAgentForm.machineHelp")}</small>
    </label>
  );
}

// routerNameFor is the name a router takes from its agent. The host names an
// unnamed agent after the framework.
export function routerNameFor(agent: SuperAgent, runtime: string) {
  return `${agent.name.trim() || (runtime ? `Super Agent (${runtime})` : "Super Agent")} router`;
}

export function modelChoice(router: SuperAgentRouter): ModelChoice {
  return { model: router.model ?? "", reasoning_effort: router.reasoning_effort ?? "", service_tier: router.service_tier ?? "" };
}

// editableRouter is a saved router as the forms edit it.
export function editableRouter(router: SuperAgentRouter): SuperAgentRouter {
  return { ...router, ...modelChoice(router), approval_mode: router.approval_mode ?? "", mcp_servers: [...router.mcp_servers] };
}

// saveAgentRouter saves the router an agent's form holds and returns it with
// the agent that now names it. A new router is named after its agent.
export async function saveAgentRouter(agent: SuperAgent, router: SuperAgentRouter, approvalMode: string): Promise<{ agent: SuperAgent; router: SuperAgentRouter }> {
  const name = router.id ? router.name : agent.name.trim() ? routerNameFor(agent, router.runtime_id) : "";
  const saved = await api.saveSuperAgentRouter({ ...router, name, approval_mode: approvalMode });
  return { agent: { ...agent, router_agent_id: saved.id, router_runtime: "" }, router: editableRouter(saved) };
}

export function SuperAgentDrawer({ draft, notice, busy, machine = "local", machines = [], onMachineChange, onChange, onClose, onSave, router, onRouterChange, headerActions }: SuperAgentFormProps) {
  const { t } = useI18n();
  const hosts = useAsync(() => api.remoteHosts().catch(() => []), []);
  const channels = useAsync(() => api.channels(), []);
  const frameworks = useAsync(() => api.frameworks(), []);
  const routers = useAsync(() => api.superAgentRouters(), []);
  const agents = useAsync(() => api.agentInstances().catch(() => []), []);
  // The built-in prompt parts and their defaults. A host too old to list them
  // shows none, and the agent runs on its defaults.
  const promptParts = useAsync(() => api.superAgentPrompts().then((parts) => Array.isArray(parts) ? parts : []).catch(() => []), []);
  const setPrompts = (prompts: SuperAgent["prompts"]) => onChange({ ...draft, prompts });
  const [ownRouter, setOwnRouter] = useState<SuperAgentRouter | null>(null);
  const routerDraft = onRouterChange ? router ?? null : ownRouter;
  const setRouterDraft = onRouterChange ?? setOwnRouter;
  const [routerError, setRouterError] = useState("");

  const feishuChannels = useMemo(() => (channels.data ?? []).filter((channel) => isLocal(channel) && (channel.type === "feishu" || channel.type === "lark")), [channels.data]);
  const slackChannels = useMemo(() => (channels.data ?? []).filter((channel) => isLocal(channel) && channel.type === "slack"), [channels.data]);
  const frameworkOptions: FrameworkOption[] = useMemo(() => (frameworks.data?.frameworks ?? [])
    .filter((item) => item.installed && item.spec.supported && item.registered && isLocal(item))
    .map((item) => ({ kind: item.spec.kind, display: item.spec.display })), [frameworks.data]);
  const display = (kind: string) => frameworkOptions.find((item) => item.kind === kind)?.display ?? kind;
  const capability = (kind: string) => routers.data?.frameworks.find((item) => item.runtime_id === kind);
  const canRoute = (kind: string) => capability(kind)?.can_route !== false;
  const routableFramework = frameworkOptions.find((item) => canRoute(item.kind))?.kind ?? "";

  // The router this agent routes with. An agent made before routers existed may
  // answer with an ordinary Agent; that one is shown, not edited, here.
  const savedRouter = routers.data?.routers.find((router) => router.id === draft.router_agent_id);
  const legacyBrain = Boolean(draft.router_agent_id && routers.data && !savedRouter);
  const legacyAgent = (agents.data ?? []).find((agent) => agent.id === draft.router_agent_id);

  const workerRuntimes = draft.worker_runtimes ?? [];
  const workerFrameworks = [
    ...frameworkOptions,
    ...workerRuntimes.filter((kind) => !frameworkOptions.some((item) => item.kind === kind)).map((kind) => ({ kind, display: kind })),
  ];

  // Each agent has exactly one router, made with it. A new agent starts one on
  // the first framework that can route, and its workers on the same framework.
  const started = useRef(false);
  useEffect(() => {
    if (started.current || !routers.data || frameworks.loading) return;
    started.current = true;
    if (savedRouter) {
      setRouterDraft(editableRouter(savedRouter));
    } else if (!draft.router_agent_id) {
      // A router chosen in the other setup is kept.
      if (!routerDraft) setRouterDraft(newRouter(routableFramework));
      if (routableFramework && workerRuntimes.length === 0 && draft.workers.length === 0) onChange(withWorkerRuntimes(draft, [routableFramework]));
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [routers.data, frameworks.loading]);

  const changeRouterFramework = (runtime: string) => {
    if (!routerDraft) return;
    setRouterDraft({ ...routerDraft, runtime_id: runtime, model: "", reasoning_effort: "", service_tier: "", approval_mode: "", mcp_servers: [] });
    // Workers follow the router's framework until someone picks their own.
    const onlyRouters = workerRuntimes.length === 0 || (workerRuntimes.length === 1 && workerRuntimes[0] === routerDraft.runtime_id);
    if (runtime && onlyRouters) onChange(withWorkerRuntimes(draft, [runtime]));
  };

  async function prepare(): Promise<SuperAgent> {
    if (!routerDraft) return draft;
    try {
      const saved = await saveAgentRouter(draft, routerDraft, routerApproval);
      setRouterDraft(saved.router);
      onChange(saved.agent);
      return saved.agent;
    } catch (error) {
      setRouterError(error instanceof Error ? error.message : String(error));
      throw error;
    }
  }

  const applyRoutingTemplate = async () => {
    const text = t("superAgents.routerPromptTemplateText");
    const current = draft.router_prompt ?? "";
    if (!current.trim() || current === text || await confirmAction(t("superAgents.replaceRoutingRules"))) onChange({ ...draft, router_prompt: text });
  };

  // Working directories: this machine's default one always, plus any paths
  // the operator lists, here or on other machines. A path chosen before there
  // could be several (auto_worker_dir) is shown, and saved, as the first one.
  const hostList = hosts.data ?? [];
  const paths: SuperAgentMachine[] = [
    ...(draft.auto_worker_dir ? [{ host_id: "", dir: draft.auto_worker_dir }] : []),
    ...(draft.worker_machines ?? []),
  ];
  const setPaths = (list: SuperAgentMachine[]) => onChange({ ...draft, auto_worker_dir: "", worker_machines: list });
  const updatePath = (index: number, patch: Partial<SuperAgentMachine>) =>
    setPaths(paths.map((path, position) => position === index ? { ...path, ...patch } : path));
  const [picking, setPicking] = useState<{ index: number; target: string } | null>(null);
  const [pathNotice, setPathNotice] = useState<{ index: number; text: string } | null>(null);
  // choosePath opens the system's folder dialog for this machine in the
  // desktop app, and otherwise browses the machine's folders here.
  const choosePath = async (index: number) => {
    const path = paths[index];
    const target = path.host_id || "local";
    setPathNotice(null);
    // The native picker sees this Mac, which is "local" only when AgentMux
    // runs here.
    if (target !== "local" || !isDesktopApp() || isHostedDesktop()) {
      setPicking({ index, target });
      return;
    }
    try {
      const selected = await api.selectDirectory(path.dir ?? "");
      if (selected.path) updatePath(index, { dir: selected.path });
    } catch (error) {
      setPathNotice({ index, text: workDirErrorMessage(error, t) });
    }
  };
  const toggleWorkerRuntime = (kind: string, checked: boolean) =>
    onChange(withWorkerRuntimes(draft, checked ? [...workerRuntimes, kind] : workerRuntimes.filter((item) => item !== kind)));

  const updateSource = (index: number, patch: Partial<SuperAgentSource>) =>
    onChange({ ...draft, sources: draft.sources.map((source, position) => position === index ? { ...source, ...patch } : source) });
  const channelSources = draft.sources.filter(isChannelSource);
  // The bots the agent answers through, whose portrait it shows by default.
  // Requests from this form go to the agent's machine, so every channel
  // listed is one of its own.
  const avatarChannels = agentChannels({ ...draft, target_id: undefined }, (channels.data ?? []).map(({ target_id: _target, ...channel }) => channel));

  const routerCapability = routerDraft ? capability(routerDraft.runtime_id) : undefined;
  // Routers always run in their framework's default mode, Auto where it has
  // one; saving moves an older router onto it.
  const routerApproval = routerCapability?.default_approval_mode ?? "";
  const availableMCP = [...new Set([...(routers.data?.mcp_servers ?? []), ...(routerDraft?.mcp_servers ?? [])])];
  const toggleMCP = (name: string, checked: boolean) => routerDraft &&
    setRouterDraft({ ...routerDraft, mcp_servers: checked ? [...routerDraft.mcp_servers, name] : routerDraft.mcp_servers.filter((item) => item !== name) });

  const problems = superAgentProblems(draft, routerDraft);
  if (!draft.name.trim()) problems.unshift("superAgentForm.problem.name");
  if (promptProblems(promptParts.data ?? [], draft.prompts)) problems.push("superAgentPrompts.problem");

  useEffect(() => {
    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return;
      if (document.querySelector(".confirm-dialog-layer, .meeting-dialog-layer, .remote-directory-picker, .model-picker-popover")) return;
      event.preventDefault();
      onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => {
      document.body.style.overflow = previousOverflow;
      window.removeEventListener("keydown", onKey);
    };
  }, [onClose]);

  const usePortal = typeof document !== "undefined" && Boolean(document.getElementById("workspace-header-actions"));
  const drawerLayer = (
    <div className="provider-drawer-layer">
      <button className="provider-drawer-backdrop" type="button" aria-label={t("common.close")} onClick={onClose} />
      <aside className="provider-drawer agent-drawer" role="dialog" aria-modal="true" aria-labelledby="super-agent-drawer-title">
        <div className="provider-builder-head">
          <div className="provider-form-title">
            <div>
              <h2 id="super-agent-drawer-title">{draft.id ? draft.name : t("superAgentForm.newTitle")}</h2>
              <span className="muted">{t("superAgentForm.subtitle")}</span>
            </div>
          </div>
          <div className="table-actions">
            {headerActions}
            <button className="ghost-action drawer-close" type="button" onClick={onClose}><X size={15} aria-hidden="true" />{t("common.close")}</button>
          </div>
        </div>
        <div className="surface-body provider-builder-body agent-drawer-body super-agent-form">

          <section className="super-agent-section" aria-labelledby="saf-identity">
            <header><h3 id="saf-identity">{t("superAgentForm.section.identity")}</h3></header>
            <MachineField machine={machine} machines={machines} onChange={onMachineChange} />
            <label className="field"><span>{t("superAgentForm.name")}</span>
              <input value={draft.name} placeholder={t("superAgentForm.namePlaceholder")} onChange={(event) => onChange({ ...draft, name: event.target.value })} />
              <small>{t("superAgentForm.nameHelp")}</small>
            </label>
            <label className="field"><span>{t("superAgentForm.description")}</span>
              <input value={draft.description ?? ""} placeholder={t("superAgentForm.descriptionPlaceholder")} onChange={(event) => onChange({ ...draft, description: event.target.value })} />
              <small>{t("superAgentForm.descriptionHelp")}</small>
            </label>
            <AvatarPicker value={draft.avatar ?? ""} channels={avatarChannels} onChange={(avatar) => onChange({ ...draft, avatar: avatar || undefined })} />
          </section>

          <section className="super-agent-section" aria-labelledby="saf-router">
            <header><h3 id="saf-router"><Bot size={15} aria-hidden="true" /> {t("superAgentForm.section.router")}</h3><p>{t("superAgentForm.section.routerHelp")}</p></header>
            {legacyBrain ? (
              <div className="super-agent-card super-agent-router-summary">
                <span>{[legacyAgent?.name, legacyAgent?.runtime_id, legacyAgent?.default_model].filter(Boolean).join(" · ") || draft.router_agent_id}</span>
                <small className="muted">{t(ownsBrain(draft) ? "superAgentForm.legacyOwnBrain" : "superAgentForm.legacyRouter")}</small>
              </div>
            ) : routerDraft ? (
              <>
                <div className="field-grid super-agent-router-grid">
                  {routerDraft.id ? (
                    <div className="field"><span>{t("superAgentForm.routerFramework")}</span><strong>{display(routerDraft.runtime_id)}</strong><small>{t("superAgentForm.routerFrameworkFixed")}</small></div>
                  ) : (
                    <label className="field"><span>{t("superAgentForm.routerFramework")}</span>
                      <select value={routerDraft.runtime_id} onChange={(event) => changeRouterFramework(event.target.value)}>
                        <option value="">{t("superAgents.chooseFramework")}</option>
                        {frameworkOptions.map((item) => (
                          <option key={item.kind} value={item.kind} disabled={!canRoute(item.kind)}>
                            {item.display}{canRoute(item.kind) ? "" : ` (${t("superAgents.routerCannotRoute")})`}
                          </option>
                        ))}
                      </select>
                      <small>{frameworkOptions.length === 0 ? t("superAgents.noFramework") : t("superAgentForm.routerFrameworkHelp")}</small>
                    </label>
                  )}
                  <div className="field">
                    <span id="saf-router-model">{t("superAgentForm.routerModel")}</span>
                    {routerDraft.runtime_id ? (
                      <ModelPicker runtime={routerDraft.runtime_id} labelledBy="saf-router-model" value={modelChoice(routerDraft)}
                        onChange={(choice) => setRouterDraft({ ...routerDraft, ...choice })} />
                    ) : <small>{t("superAgents.modelChooseFramework")}</small>}
                  </div>
                </div>
              </>
            ) : <div className="empty-state">{t("common.loading")}</div>}
            {(routerError || routers.error) && <div className="session-notice error" role="alert">{routerError || String(routers.error)}</div>}
            <label className="field"><span>{t("superAgentForm.routerPrompt")}</span>
              <textarea rows={5} placeholder={t("superAgents.routerPromptPlaceholder")} value={draft.router_prompt ?? ""} onChange={(event) => onChange({ ...draft, router_prompt: event.target.value })} />
              <small>{t("superAgents.routerPromptHelp")}</small>
            </label>
            <button className="ghost-action super-agent-template-action" type="button" onClick={applyRoutingTemplate}>{t("superAgents.routerPromptTemplate")}</button>
            {(promptParts.data ?? []).length > 0 && (
              <>
                <div className="field" role="group" aria-labelledby="saf-router-prompts">
                  <span id="saf-router-prompts">{t("superAgentPrompts.routerTitle")}</span>
                  <small>{t("superAgentPrompts.routerHelp")}</small>
                  <SuperAgentPrompts parts={promptParts.data ?? []} roles={["router"]} value={draft.prompts} onChange={setPrompts} />
                </div>
                <div className="field" role="group" aria-labelledby="saf-chat-prompts">
                  <span id="saf-chat-prompts">{t("superAgentPrompts.chatTitle")}</span>
                  <small>{t("superAgentPrompts.chatHelp")}</small>
                  <SuperAgentPrompts parts={promptParts.data ?? []} roles={["chat"]} value={draft.prompts} onChange={setPrompts} />
                </div>
              </>
            )}
          </section>

          <section className="super-agent-section" aria-labelledby="saf-dirs">
            <header className="super-agent-section-head">
              <div><h3 id="saf-dirs"><FolderOpen size={15} aria-hidden="true" /> {t("superAgentForm.section.dirs")}</h3><p>{t("superAgentForm.section.dirsHelp")}</p></div>
              <button className="ghost-action" type="button" onClick={() => setPaths([...paths, { host_id: "" }])}><Plus size={14} /> {t("superAgentForm.addDir")}</button>
            </header>
            <div className="super-agent-card">
              <strong><HardDrive size={14} aria-hidden="true" /> {localMachineLabel(t)}</strong>
              <div className="field"><span>{t("superAgentForm.defaultDir")}</span>
                <code>{`super-agents/${draft.id || "<id>"}/tickets/<ticket>/work`}</code>
                <small>{t("superAgentForm.defaultDirHelp")}</small>
              </div>
            </div>
            {paths.map((path, index) => {
              const local = !path.host_id;
              return (
                <div className="super-agent-card" key={path.id || `path-${index}`}>
                  <div className="field-grid super-agent-path-grid">
                    <label className="field"><span>{local ? <HardDrive size={13} aria-hidden="true" /> : <Server size={13} aria-hidden="true" />} {t("superAgents.machine")}</span>
                      <select value={path.host_id} onChange={(event) => updatePath(index, { host_id: event.target.value, id: undefined })}>
                        <option value="">{localMachineLabel(t)}</option>
                        {path.host_id && !hostList.some((host) => host.id === path.host_id) && <option value={path.host_id}>{path.host_id}</option>}
                        {hostList.map((host) => <option key={host.id} value={host.id}>{host.name}</option>)}
                      </select>
                    </label>
                    <label className="field"><span>{t("superAgentForm.pathDir")}</span>
                      <div className="directory-input-row">
                        <input placeholder={local ? t("superAgentForm.localPathPlaceholder") : t("superAgents.machineDirPlaceholder")} value={path.dir ?? ""}
                          onChange={(event) => updatePath(index, { dir: event.target.value })} />
                        <button className="ghost-action icon-action" type="button" title={t("superAgentForm.chooseDir")} aria-label={t("superAgentForm.chooseDir")}
                          onClick={() => void choosePath(index)}><FolderOpen size={15} /></button>
                      </div>
                      {pathNotice?.index === index ? <small className="directory-notice" role="status">{pathNotice.text}</small>
                        : <small>{local ? t("superAgentForm.localPathHelp") : t("superAgentForm.remotePathHelp")}</small>}
                    </label>
                  </div>
                  <label className="field"><span>{t("superAgents.machineCapabilities")}</span>
                    <input placeholder={t("superAgents.machineCapabilitiesPlaceholder")} value={path.capabilities ?? ""} onChange={(event) => updatePath(index, { capabilities: event.target.value })} />
                  </label>
                  <button className="ghost-action danger-action" type="button" onClick={() => setPaths(paths.filter((_, position) => position !== index))}><Trash2 size={13} /> {t("superAgents.remove")}</button>
                </div>
              );
            })}
            {picking && (
              <RemoteDirectoryPicker
                initialPath={paths[picking.index]?.dir ?? ""}
                targetID={picking.target}
                onClose={() => setPicking(null)}
                onSelect={(dir) => { updatePath(picking.index, { dir }); setPicking(null); }}
                t={t}
              />
            )}
          </section>

          <section className="super-agent-section" aria-labelledby="saf-workers">
            <header><h3 id="saf-workers"><Zap size={15} aria-hidden="true" /> {t("superAgentForm.section.workers")}</h3><p>{t("superAgentForm.section.workersHelp")}</p></header>
            <label className="field"><span>{t("superAgentForm.workerApproval")}</span>
              <select value={draft.auto_worker_approval_mode ?? ""} onChange={(event) => onChange({ ...draft, auto_worker_approval_mode: event.target.value })}>
                <option value="auto">{t("approval.auto")}</option>
                <option value="auto_edit">{t("approval.auto_edit")}</option>
                <option value="yolo">{t("approval.yolo")}</option>
                <option value="">{t("superAgents.autoWorkerApprovalDefault")}</option>
              </select>
              <small>{t("superAgents.autoWorkerApprovalHelp")}</small>
            </label>
            {draft.auto_workers && (
              <WorkerProfiles runtimes={workerFrameworks.filter((item) => workerRuntimes.includes(item.kind))}
                value={draft.worker_profiles ?? []} onChange={(worker_profiles) => onChange({ ...draft, worker_profiles })} />
            )}
            {draft.workers.length > 0 && (
              <div className="field">
                <span>{t("superAgentForm.legacyWorkers")}</span>
                <div className="super-agent-chips">
                  {draft.workers.map((worker, index) => (
                    <span key={worker.id || index} className="super-agent-chip">
                      {worker.label || worker.agent_id}
                      <select aria-label={t("superAgentForm.costTier")} value={worker.cost_tier ?? ""} onChange={(event) => onChange({ ...draft, workers: draft.workers.map((item, position) => position === index ? { ...item, cost_tier: (event.target.value || undefined) as SuperAgentWorker["cost_tier"] } : item) })}>
                        <option value="">{t("superAgentForm.costTier.default")}</option>
                        {(["low", "medium", "high"] as const).map((tier) => <option key={tier} value={tier}>{t(`superAgents.costTier.${tier}`)}</option>)}
                      </select>
                      <button className="ghost-action icon-action" type="button" title={t("superAgents.remove")} onClick={() => onChange({ ...draft, workers: draft.workers.filter((_, position) => position !== index) })}><X size={12} /></button>
                    </span>
                  ))}
                </div>
                <small>{t("superAgentForm.legacyWorkersHelp")}</small>
              </div>
            )}
          </section>

          <section className="super-agent-section" aria-labelledby="saf-triggers">
            <header className="super-agent-section-head">
              <div><h3 id="saf-triggers">{t("superAgentForm.section.triggers")}</h3><p>{t("superAgents.section.triggersHelp")}</p></div>
              <select aria-label={t("superAgents.addSource")} value="" onChange={(event) => {
                if (event.target.value) onChange({ ...draft, sources: [...draft.sources, newSource(event.target.value as SuperAgentSourceKind, isReachableOrigin(window.location.origin))] });
              }}>
                <option value="">{t("superAgents.addSource")}</option>
                {SOURCE_KINDS.map((kind) => <option key={kind} value={kind}>{t(`superAgents.kind.${kind}`)}</option>)}
              </select>
            </header>
            {channelSources.length > 0 && (
              <div className="field">
                <span>{t("superAgents.kind.channel")}</span>
                <div className="super-agent-chips">
                  {channelSources.map((source) => <span key={source.id} className="super-agent-chip"><i className={source.enabled ? "online" : "offline"} />{source.name || source.config.channel_id}</span>)}
                </div>
                <small>{t("agents.work.channelSourceHelp")}</small>
              </div>
            )}
            {draft.sources.map((source, index) => isChannelSource(source) ? null : (
              <SourceEditor
                key={source.id || `new-${index}`}
                source={source}
                superAgentID={draft.id}
                feishuChannels={feishuChannels}
                slackChannels={slackChannels}
                onFeishuChannelCreated={async () => { await channels.reload(); }}
                onChange={(patch) => updateSource(index, patch)}
                onRemove={() => onChange({ ...draft, sources: draft.sources.filter((_, position) => position !== index) })}
              />
            ))}
          </section>

          <section className="super-agent-section" aria-labelledby="saf-a2a">
            <header><h3 id="saf-a2a">{t("superAgentForm.section.a2a")}</h3><p>{t("superAgentForm.section.a2aHelp")}</p></header>
            <label className="field"><span>{t("superAgentForm.a2a")}</span>
              <span className="super-agent-check"><input type="checkbox" checked={draft.a2a ?? false} onChange={(event) => onChange({ ...draft, a2a: event.target.checked })} /> {t("superAgentForm.a2aOn")}</span>
              <small>{t(draft.a2a ? "superAgentForm.a2aOnHelp" : "superAgentForm.a2aHelp")}</small>
            </label>
          </section>

          <section className="super-agent-section" aria-labelledby="saf-advanced">
            <details className="super-agent-advanced-section">
              <summary>
                <h3 id="saf-advanced"><ChevronRight size={15} aria-hidden="true" className="super-agent-advanced-chevron" /> {t("superAgents.advanced")}</h3>
                <p>{t("superAgentForm.section.advancedHelp")}</p>
              </summary>
              <div className="super-agent-form">
                <h4 className="super-agent-subhead"><Zap size={13} aria-hidden="true" /> {t("superAgentForm.section.workers")}</h4>
                <div className="field" role="group" aria-labelledby="saf-worker-frameworks">
                  <span id="saf-worker-frameworks">{t("superAgentForm.workerFrameworks")}</span>
                  <div className="super-agent-chips">
                    {workerFrameworks.map((item) => (
                      <label key={item.kind} className="super-agent-chip super-agent-toggle">
                        <input type="checkbox" checked={workerRuntimes.includes(item.kind)} onChange={(event) => toggleWorkerRuntime(item.kind, event.target.checked)} />
                        {item.display}
                      </label>
                    ))}
                  </div>
                  <small>{t("superAgentForm.workerFrameworksHelp")}</small>
                </div>
                <label className="field"><span>{t("superAgents.concurrency")}</span>
                  <input type="number" min={1} max={32} value={draft.max_concurrency} onChange={(event) => onChange({ ...draft, max_concurrency: Number(event.target.value) })} />
                  <small>{t("superAgentForm.concurrencyHelp")}</small>
                </label>
                <label className="field"><span>{t("superAgentForm.supervision")}</span>
                  <select value={draft.supervision || "observe"} onChange={(event) => onChange({ ...draft, supervision: event.target.value as SuperAgent["supervision"] })}>
                    <option value="observe">{t("superAgentForm.supervision.observe")}</option>
                    <option value="act">{t("superAgentForm.supervision.act")}</option>
                    <option value="off">{t("superAgentForm.supervision.off")}</option>
                  </select>
                  <small>{t("superAgentForm.supervisionHelp")}</small>
                </label>
                <label className="field"><span>{t("superAgentForm.progress")}</span>
                  <select value={draft.progress || "text"} onChange={(event) => onChange({ ...draft, progress: event.target.value as SuperAgent["progress"] })}>
                    {(["text", "card", "reaction", "off"] as const).map((style) => <option key={style} value={style}>{t(`superAgentForm.progress.${style}`)}</option>)}
                  </select>
                  <small>{t("superAgentForm.progressHelp")}</small>
                </label>
                <label className="field"><span>{t("superAgentForm.planApproval")}</span>
                  <select value={draft.plan_approval || "off"} onChange={(event) => onChange({ ...draft, plan_approval: event.target.value as SuperAgent["plan_approval"] })}>
                    {(["off", "always", "above_low", "above_medium"] as const).map((mode) => <option key={mode} value={mode}>{t(`superAgentForm.planApproval.${mode}`)}</option>)}
                  </select>
                  <small>{t("superAgentForm.planApprovalHelp")}</small>
                </label>
                <label className="field"><span>{t("superAgentForm.reviewRuntime")}</span>
                  <select value={draft.review_runtime ?? ""} onChange={(event) => onChange({ ...draft, review_runtime: event.target.value })}>
                    <option value="">{t("superAgentForm.reviewRuntime.off")}</option>
                    {[...frameworkOptions, ...(draft.review_runtime && !frameworkOptions.some((item) => item.kind === draft.review_runtime) ? [{ kind: draft.review_runtime, display: draft.review_runtime }] : [])].map((item) => (
                      <option key={item.kind} value={item.kind}>{item.display}</option>
                    ))}
                  </select>
                  <small>{t("superAgentForm.reviewRuntimeHelp")}</small>
                </label>
                <label className="field"><span>{t("superAgentForm.dispatch")}</span>
                  <span className="super-agent-check"><input type="checkbox" checked={draft.dispatch ?? false} onChange={(event) => onChange({ ...draft, dispatch: event.target.checked })} /> {t("superAgentForm.dispatchOn")}</span>
                  <small>{t("superAgentForm.dispatchHelp")}</small>
                </label>
                <label className="field"><span>{t("superAgentForm.memoryOwners")}</span>
                  <input value={(draft.memory_owners ?? []).join(", ")} onChange={(event) => onChange({ ...draft, memory_owners: event.target.value.split(/[,\s]+/).filter(Boolean) })} />
                  <small>{t("superAgentForm.memoryOwnersHelp")}</small>
                </label>
                <label className="field"><span>{t("superAgentForm.sharedMemory")}</span>
                  <span className="super-agent-check"><input type="checkbox" checked={draft.shared_memory !== "off"} onChange={(event) => onChange({ ...draft, shared_memory: event.target.checked ? undefined : "off" })} /> {t("superAgentForm.sharedMemoryOn")}</span>
                  <small>{t("superAgentForm.sharedMemoryHelp")}</small>
                </label>
                <ForgettingFields draft={draft} onChange={onChange} />
                <DailyReportFields draft={draft} machine={machine} onChange={onChange} />
                <DeliveryFields value={draft.delivery ?? {}} onChange={(delivery) => onChange({ ...draft, delivery })} />
                {(promptParts.data ?? []).length > 0 && (
                  <div className="field" role="group" aria-labelledby="saf-worker-prompts">
                    <span id="saf-worker-prompts">{t("superAgentPrompts.workerTitle")}</span>
                    <small>{t("superAgentPrompts.workerHelp")}</small>
                    <SuperAgentPrompts parts={promptParts.data ?? []} roles={["worker"]} value={draft.prompts} onChange={setPrompts} />
                  </div>
                )}
                {routerDraft && !legacyBrain && (
                  <>
                    <h4 className="super-agent-subhead"><Bot size={13} aria-hidden="true" /> {t("superAgentForm.routerAdvanced")}</h4>
                    {routerApproval && (
                      <div className="field">
                        <span>{t("superAgents.routerApproval")}</span>
                        <small>{routerApproval === "auto" ? t("superAgents.routerApprovalAuto")
                          : t("superAgents.routerApprovalFallback", { mode: t(`superAgents.routerApprovalShort.${routerApproval}`) })}</small>
                      </div>
                    )}
                    <div className="field" role="group" aria-labelledby="saf-router-tools">
                      <span id="saf-router-tools">{t("superAgents.routerToolsTitle")}</span>
                      {routerDraft.runtime_id && !routerCapability?.mcp_servers ? (
                        <small>{t("superAgents.routerToolsMCPUnsupported")}</small>
                      ) : availableMCP.length === 0 ? (
                        <small>{t("superAgents.routerToolsNoMCP")}</small>
                      ) : (
                        <div className="super-agent-chips">
                          {availableMCP.map((name) => (
                            <label key={name} className="super-agent-chip super-agent-toggle">
                              <input type="checkbox" checked={routerDraft.mcp_servers.includes(name)} onChange={(event) => toggleMCP(name, event.target.checked)} />
                              {name}
                            </label>
                          ))}
                        </div>
                      )}
                      <small>{t("superAgents.routerToolsNever")}</small>
                    </div>
                  </>
                )}
                <label className="super-agent-check"><input type="checkbox" checked={draft.enabled} onChange={(event) => onChange({ ...draft, enabled: event.target.checked })} /> {t("common.enabled")}</label>
              </div>
            </details>
          </section>

          {problems.length > 0 && <ul className="super-agent-problems">{problems.map((problem) => <li key={problem}>{t(problem)}</li>)}</ul>}
          <div className="agent-drawer-actions">
            {notice && <div className="session-notice error super-agent-save-error" role="alert">{notice}</div>}
            <button className="ghost-action" onClick={onClose}>{t("common.cancel")}</button>
            <button className="action" disabled={busy || problems.length > 0} onClick={() => onSave(prepare)}><Save size={15} /> {t("common.save")}</button>
          </div>
        </div>
      </aside>
    </div>
  );
  return usePortal ? createPortal(drawerLayer, document.body) : drawerLayer;
}

// How the agent's memory forgets (core.SuperAgent.MemoryForgetting). Empty
// fields follow the defaults: cold after 30 days, never deleted.
function ForgettingFields({ draft, onChange }: { draft: SuperAgent; onChange: (draft: SuperAgent) => void }) {
  const { t } = useI18n();
  const forgetting = draft.memory_forgetting ?? {};
  const update = (patch: NonNullable<SuperAgent["memory_forgetting"]>) => onChange({ ...draft, memory_forgetting: { ...forgetting, ...patch } });
  const days = (value: string) => Math.max(0, Math.min(3650, Math.floor(Number(value) || 0)));
  return (
    <div className="field" role="group" aria-labelledby="saf-forgetting">
      <span id="saf-forgetting">{t("superAgentForm.forgetting")}</span>
      <span className="super-agent-check"><input type="checkbox" checked={!forgetting.disabled} onChange={(event) => update({ disabled: !event.target.checked })} /> {t("superAgentForm.forgetting.on")}</span>
      {!forgetting.disabled && (
        <>
          <label className="field"><span>{t("superAgentForm.forgetting.coolAfter")}</span>
            <input type="number" min={1} max={3650} value={forgetting.cool_after_days || ""} placeholder="30" onChange={(event) => update({ cool_after_days: days(event.target.value) })} />
          </label>
          <label className="field"><span>{t("superAgentForm.forgetting.deleteAfter")}</span>
            <input type="number" min={0} max={3650} value={forgetting.delete_after_days || ""} placeholder={t("superAgentForm.forgetting.deleteNever")} onChange={(event) => update({ delete_after_days: days(event.target.value) })} />
          </label>
        </>
      )}
      <small>{t("superAgentForm.forgettingHelp")}</small>
    </div>
  );
}

function DailyReportFields({ draft, machine, onChange }: { draft: SuperAgent; machine: string; onChange: (draft: SuperAgent) => void }) {
  const { t } = useI18n();
  const [running, setRunning] = useState(false);
  const [status, setStatus] = useState("");
  const report = draft.daily_report ?? { enabled: false };
  const update = (patch: Partial<NonNullable<SuperAgent["daily_report"]>>) => onChange({ ...draft, daily_report: { ...report, ...patch } });
  const runNow = async () => {
    if (!draft.id) return;
    setRunning(true);
    setStatus("");
    try {
      await api.runSuperAgentDailyReport(draft.id, machine === "local" ? undefined : machine);
      setStatus(t("superAgentForm.dailyReport.started"));
    } catch (error) {
      setStatus(error instanceof Error ? error.message : String(error));
    } finally {
      setRunning(false);
    }
  };
  return (
    <div className="field" role="group" aria-labelledby="saf-daily-report">
      <span id="saf-daily-report">{t("superAgentForm.dailyReport")}</span>
      <span className="super-agent-check"><input type="checkbox" checked={report.enabled} onChange={(event) => update({ enabled: event.target.checked })} /> {t("superAgentForm.dailyReport.on")}</span>
      {report.enabled && (
        <>
          <label className="field"><span>{t("superAgentForm.dailyReport.at")}</span>
            <input type="time" value={report.at || "09:00"} onChange={(event) => update({ at: event.target.value })} />
          </label>
          <label className="field"><span>{t("superAgentForm.dailyReport.timezone")}</span>
            <input value={report.timezone ?? ""} placeholder="Asia/Shanghai" onChange={(event) => update({ timezone: event.target.value })} />
          </label>
          <label className="field"><span>{t("superAgentForm.dailyReport.to")}</span>
            <input value={report.to ?? ""} placeholder="chat:oc_… / person:<login>" onChange={(event) => update({ to: event.target.value })} />
            <small>{t("superAgentForm.dailyReport.toHelp")}</small>
          </label>
          <span className="super-agent-check"><input type="checkbox" checked={report.always ?? false} onChange={(event) => update({ always: event.target.checked })} /> {t("superAgentForm.dailyReport.always")}</span>
        </>
      )}
      <small>{t("superAgentForm.dailyReportHelp")}</small>
      {draft.id && (
        <span>
          <button type="button" disabled={running} onClick={() => void runNow()}>{t("superAgentForm.dailyReport.runNow")}</button>
          {status && <small role="status"> {status}</small>}
        </span>
      )}
    </div>
  );
}

// DeliveryFields edits the rules for messages an agent sends on its own.
function DeliveryFields({ value, onChange }: { value: SuperAgentDelivery; onChange: (value: SuperAgentDelivery) => void }) {
  const { t } = useI18n();
  const quiet = Boolean(value.quiet_start || value.quiet_end);
  const number = (raw: string) => Math.max(0, Math.floor(Number(raw) || 0));
  return (
    <>
      <h4 className="super-agent-subhead"><BellOff size={13} aria-hidden="true" /> {t("superAgentForm.delivery")}</h4>
      <small className="muted">{t("superAgentForm.deliveryHelp")}</small>
      <label className="field"><span>{t("superAgentForm.delivery.quiet")}</span>
        <span className="super-agent-check"><input type="checkbox" checked={quiet} onChange={(event) => onChange(event.target.checked ? { ...value, quiet_start: "22:00", quiet_end: "08:00" } : { ...value, quiet_start: "", quiet_end: "" })} /> {t("superAgentForm.delivery.quietOn")}</span>
      </label>
      {quiet && (
        <div className="form-row">
          <label className="field"><span>{t("superAgentForm.delivery.quietStart")}</span>
            <input type="time" value={value.quiet_start ?? ""} onChange={(event) => onChange({ ...value, quiet_start: event.target.value })} />
          </label>
          <label className="field"><span>{t("superAgentForm.delivery.quietEnd")}</span>
            <input type="time" value={value.quiet_end ?? ""} onChange={(event) => onChange({ ...value, quiet_end: event.target.value })} />
          </label>
        </div>
      )}
      <label className="field"><span>{t("superAgentForm.delivery.timeZone")}</span>
        <input value={value.time_zone ?? ""} placeholder={Intl.DateTimeFormat().resolvedOptions().timeZone} onChange={(event) => onChange({ ...value, time_zone: event.target.value })} />
        <small>{t("superAgentForm.delivery.timeZoneHelp")}</small>
      </label>
      <label className="field"><span>{t("superAgentForm.delivery.dailyCap")}</span>
        <input type="number" min={0} max={100} value={value.daily_cap ?? 0} onChange={(event) => onChange({ ...value, daily_cap: number(event.target.value) })} />
        <small>{t("superAgentForm.delivery.dailyCapHelp")}</small>
      </label>
      <label className="field"><span>{t("superAgentForm.delivery.quietChat")}</span>
        <input type="number" min={0} max={60} value={value.quiet_chat_minutes ?? 0} onChange={(event) => onChange({ ...value, quiet_chat_minutes: number(event.target.value) })} />
        <small>{t("superAgentForm.delivery.quietChatHelp")}</small>
      </label>
      <label className="field"><span>{t("superAgentForm.delivery.held")}</span>
        <select value={value.held || "queue"} onChange={(event) => onChange({ ...value, held: event.target.value as SuperAgentDelivery["held"] })}>
          <option value="queue">{t("superAgentForm.delivery.held.queue")}</option>
          <option value="digest">{t("superAgentForm.delivery.held.digest")}</option>
        </select>
      </label>
      <label className="field"><span>{t("superAgentForm.delivery.oncePerDay")}</span>
        <span className="super-agent-check"><input type="checkbox" checked={value.once_per_day ?? false} onChange={(event) => onChange({ ...value, once_per_day: event.target.checked })} /> {t("superAgentForm.delivery.oncePerDayOn")}</span>
        <small>{t("superAgentForm.delivery.oncePerDayHelp")}</small>
      </label>
    </>
  );
}
