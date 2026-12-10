import {
  ArrowLeft, ArrowRight, BookOpen, Bot, Check, Code2, FilePlus2, FolderOpen, FolderPlus, HardDrive, Headset, MessageCircle,
  Plus, Search, Server, Sparkles, Trash2, X, Zap,
} from "lucide-react";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { api, libraryAPI } from "../../api";
import { isDesktopApp, isHostedDesktop } from "../../api/desktop";
import type { Channel, SuperAgent, SuperAgentMachine, SuperAgentRouter, SuperAgentSource, SuperAgentSourceKind } from "../../api";
import { useI18n } from "../../i18n";
import { useAsync } from "../../useAsync";
import { SourceEditor } from "../superAgentSetup";
import { isReachableOrigin } from "../superAgentSetupModel";
import { SOURCE_KINDS, isChannelSource, newRouter, newSource, profileProblem, withWorkerRuntimes } from "../superAgentModel";
import { ModelPicker, describeModelChoice, useModelCatalog } from "../superAgentModelPicker";
import { RemoteDirectoryPicker } from "./RemoteDirectoryPicker";
import { RuntimeBadge } from "./RuntimeBadge";
import { MachineField, editableRouter, machineName, modelChoice, saveAgentRouter, type SuperAgentFormProps } from "./SuperAgentForm";
import { workDirErrorMessage } from "./agentUtils";
import {
  AGENT_TEMPLATES, SETUP_STEPS, addProfile, agentTemplate, applyTemplate, removeProfile, setupProblems, toggleWorkerFramework,
  withProfile, withWorkFolders, withWorkerUse, workFolders, workerUse,
  type AgentTemplateID, type SetupStep, type WorkerUse,
} from "./agentSetupModel";

// Standard Setup: a template, then four short steps. Every step starts with a
// choice that already works, so a person can create the agent from any of
// them. It edits the same draft the full form does.

type FrameworkOption = { kind: string; display: string };

export type AgentWizardProps = Omit<SuperAgentFormProps, "onSave" | "router" | "onRouterChange"> & {
  router: SuperAgentRouter | null;
  onRouterChange: (router: SuperAgentRouter | null) => void;
  template: AgentTemplateID;
  onTemplateChange: (template: AgentTemplateID) => void;
  // prepare saves the agent's router and returns the Super Agent to create.
  onCreate: (prepare: () => Promise<SuperAgent>) => void;
};

const TEMPLATE_ICONS: Record<AgentTemplateID, typeof Bot> = {
  assistant: Sparkles, coding: Code2, research: Search, helpdesk: Headset, blank: FilePlus2,
};

const isLocal = (item: { target_id?: string }) => !item.target_id || item.target_id === "local";

// How many tasks an agent runs at once, as the wizard offers it.
const CONCURRENCY_CHOICES = [1, 2, 3, 5];

export function AgentWizard({
  draft, router, notice, busy, machine = "local", machines = [], template, headerActions,
  onMachineChange, onChange, onRouterChange, onTemplateChange, onClose, onCreate,
}: AgentWizardProps) {
  const { t } = useI18n();
  const [step, setStep] = useState<SetupStep>("start");
  const [routerError, setRouterError] = useState("");
  const hosts = useAsync(() => api.remoteHosts().catch(() => []), []);
  const channels = useAsync(() => api.channels().catch(() => []), []);
  const frameworks = useAsync(() => api.frameworks(), []);
  const routers = useAsync(() => api.superAgentRouters(), []);
  // The shared memory this machine's agents read. Only this machine's Console
  // can list it; elsewhere the choice is made without a count.
  const library = useAsync(() => machine === "local" ? libraryAPI.get().catch(() => null) : Promise.resolve(null), []);

  const frameworkOptions: FrameworkOption[] = useMemo(() => (frameworks.data?.frameworks ?? [])
    .filter((item) => item.installed && item.spec.supported && item.registered && isLocal(item))
    .map((item) => ({ kind: item.spec.kind, display: item.spec.display })), [frameworks.data]);
  const capability = (kind: string) => routers.data?.frameworks.find((item) => item.runtime_id === kind);
  const canRoute = (kind: string) => capability(kind)?.can_route !== false;
  const routableFramework = frameworkOptions.find((item) => canRoute(item.kind))?.kind ?? "";
  const ready = Boolean(routers.data) && !frameworks.loading;
  const loadError = routers.error || frameworks.error;

  const workerRuntimes = draft.worker_runtimes ?? [];
  const workerFrameworks = [
    ...frameworkOptions,
    ...workerRuntimes.filter((kind) => !frameworkOptions.some((item) => item.kind === kind)).map((kind) => ({ kind, display: kind })),
  ];
  const display = (kind: string) => workerFrameworks.find((item) => item.kind === kind)?.display ?? kind;

  // The agent starts on the first framework that can be its main agent, with
  // workers on the same one, unless the other setup already chose.
  const started = useRef(false);
  useEffect(() => {
    if (started.current || !ready) return;
    started.current = true;
    const saved = routers.data?.routers.find((item) => item.id === draft.router_agent_id);
    if (saved) {
      onRouterChange(editableRouter(saved));
      return;
    }
    if (!router) onRouterChange(newRouter(routableFramework));
    if (routableFramework && workerRuntimes.length === 0 && draft.workers.length === 0) onChange(withWorkerRuntimes(draft, [router?.runtime_id || routableFramework]));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ready]);

  const changeRouterFramework = (runtime: string) => {
    if (!router || router.runtime_id === runtime) return;
    onRouterChange({ ...router, runtime_id: runtime, model: "", reasoning_effort: "", service_tier: "", approval_mode: "", mcp_servers: [] });
    // Workers follow the main agent's framework until someone picks their own.
    const follows = workerRuntimes.length === 0 || (workerRuntimes.length === 1 && workerRuntimes[0] === router.runtime_id && (draft.worker_profiles ?? []).length === 0);
    if (follows) onChange(withWorkerRuntimes(draft, [runtime]));
  };

  async function prepare(): Promise<SuperAgent> {
    if (!router) return draft;
    setRouterError("");
    try {
      const saved = await saveAgentRouter(draft, router, capability(router.runtime_id)?.default_approval_mode ?? "");
      onRouterChange(saved.router);
      onChange(saved.agent);
      return saved.agent;
    } catch (error) {
      setRouterError(error instanceof Error ? error.message : String(error));
      throw error;
    }
  }

  const chooseTemplate = (id: AgentTemplateID) => {
    if (id === template) return;
    onChange(applyTemplate(draft, id, t, template));
    onTemplateChange(id);
  };

  const problems = ready ? setupProblems(draft, router) : [];
  const noFramework = ready && frameworkOptions.length === 0;
  const stepIndex = SETUP_STEPS.indexOf(step);
  const last = stepIndex === SETUP_STEPS.length - 1;
  const canCreate = ready && !busy && problems.length === 0;
  const needed = problems[0];
  // A problem is said in the wizard's own words where it has them.
  const problemText = (key: string) => {
    const own = `agentSetup.problem.${key.slice(key.lastIndexOf(".") + 1)}`;
    const text = t(own);
    return text === own ? t(key) : text;
  };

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

  // A step starts at its top.
  const body = useRef<HTMLDivElement>(null);
  useEffect(() => { body.current?.scrollTo?.({ top: 0 }); }, [step]);

  const openPage = (hash: string) => {
    onClose();
    window.location.hash = hash;
  };

  const usePortal = typeof document !== "undefined" && Boolean(document.getElementById("workspace-header-actions"));
  const layer = (
    <div className="provider-drawer-layer">
      <button className="provider-drawer-backdrop" type="button" aria-label={t("common.close")} onClick={onClose} />
      <aside className="provider-drawer agent-drawer" role="dialog" aria-modal="true" aria-labelledby="agent-setup-title">
        <div className="provider-builder-head">
          <div className="provider-form-title">
            <div>
              <h2 id="agent-setup-title">{t("superAgentForm.newTitle")}</h2>
              <span className="muted">{t("agentSetup.subtitle")}</span>
            </div>
          </div>
          <div className="table-actions">
            {headerActions}
            <button className="ghost-action drawer-close" type="button" onClick={onClose}><X size={15} aria-hidden="true" />{t("common.close")}</button>
          </div>
        </div>
        <div ref={body} className="surface-body provider-builder-body agent-drawer-body agent-setup">
          <ol className="agent-setup-steps" aria-label={t("agentSetup.steps")}>
            {SETUP_STEPS.map((item, index) => {
              const state = item === step ? "current" : problems.some((problem) => problem.step === item) ? "needed" : index < stepIndex ? "done" : "todo";
              return (
                <li key={item} data-state={state}>
                  <button type="button" aria-current={item === step ? "step" : undefined} onClick={() => setStep(item)}>
                    <span className="agent-setup-step-mark" aria-hidden="true">{state === "done" ? <Check size={12} /> : index + 1}</span>
                    <span>{t(`agentSetup.step.${item}`)}</span>
                  </button>
                </li>
              );
            })}
          </ol>

          {loadError && <div className="session-notice error" role="alert">{String(loadError)}</div>}
          {noFramework && (
            <div className="session-notice warning agent-setup-callout" role="alert">
              <span>{t("agentSetup.noFramework")}</span>
              <button className="ghost-action" type="button" onClick={() => openPage("#frameworks")}>{t("agentSetup.openFrameworks")}</button>
            </div>
          )}

          {step === "start" && (
            <section className="agent-setup-step" aria-labelledby="agent-setup-start">
              <header><h3 id="agent-setup-start">{t("agentSetup.start.title")}</h3><p>{t("agentSetup.start.help")}</p></header>
              <div className="agent-setup-templates" role="radiogroup" aria-labelledby="agent-setup-start">
                {AGENT_TEMPLATES.map((item) => {
                  const Icon = TEMPLATE_ICONS[item.id];
                  return (
                    <button key={item.id} type="button" role="radio" aria-checked={item.id === template} className="agent-setup-choice agent-setup-template" onClick={() => chooseTemplate(item.id)}>
                      <span className="agent-setup-choice-icon" aria-hidden="true"><Icon size={18} /></span>
                      <strong>{t(`agentSetup.template.${item.id}.title`)}</strong>
                      <small>{t(`agentSetup.template.${item.id}.summary`)}</small>
                      <Check size={15} className="agent-setup-choice-check" aria-hidden="true" />
                    </button>
                  );
                })}
              </div>
              <label className="field"><span>{t("superAgentForm.name")}</span>
                <input value={draft.name} placeholder={t("superAgentForm.namePlaceholder")} onChange={(event) => onChange({ ...draft, name: event.target.value })} />
                <small>{t("agentSetup.nameHelp")}</small>
              </label>
              {machines.filter((target) => target.trusted).length > 1 && <MachineField machine={machine} machines={machines} onChange={onMachineChange} />}
            </section>
          )}

          {step === "models" && (
            <section className="agent-setup-step" aria-labelledby="agent-setup-models">
              <header><h3 id="agent-setup-models">{t("agentSetup.models.title")}</h3><p>{t("agentSetup.models.help")}</p></header>
              <div className="agent-setup-block">
                <div className="agent-setup-block-head">
                  <h4 id="agent-setup-router"><Bot size={15} aria-hidden="true" /> {t("agentSetup.router.title")}</h4>
                  <p>{t("agentSetup.router.help")}</p>
                </div>
                {!ready ? <div className="empty-state">{t("common.loading")}</div> : (
                  <>
                    <div className="agent-setup-frameworks" role="radiogroup" aria-labelledby="agent-setup-router">
                      {frameworkOptions.map((item) => (
                        <button key={item.kind} type="button" role="radio" aria-checked={router?.runtime_id === item.kind} disabled={!canRoute(item.kind)}
                          className="agent-setup-choice agent-setup-framework" title={canRoute(item.kind) ? undefined : t("superAgents.routerCannotRoute")}
                          onClick={() => changeRouterFramework(item.kind)}>
                          <RuntimeBadge runtime={item.kind} />
                          {!canRoute(item.kind) && <small>{t("superAgents.routerCannotRoute")}</small>}
                          <Check size={15} className="agent-setup-choice-check" aria-hidden="true" />
                        </button>
                      ))}
                    </div>
                    {router?.runtime_id && (
                      <div className="agent-setup-model-row">
                        <span id="agent-setup-router-model">{t("agentSetup.model")}</span>
                        <ModelPicker runtime={router.runtime_id} labelledBy="agent-setup-router-model" value={modelChoice(router)}
                          onChange={(choice) => onRouterChange({ ...router, ...choice })} />
                        <small>{t("agentSetup.modelHelp")}</small>
                      </div>
                    )}
                  </>
                )}
              </div>

              <div className="agent-setup-block">
                <div className="agent-setup-block-head">
                  <h4 id="agent-setup-workers"><Zap size={15} aria-hidden="true" /> {t("agentSetup.workers.title")}</h4>
                  <p>{t("agentSetup.workers.help")}</p>
                </div>
                <div className="super-agent-chips" role="group" aria-labelledby="agent-setup-workers">
                  {workerFrameworks.map((item) => (
                    <label key={item.kind} className="super-agent-chip super-agent-toggle agent-setup-worker-toggle">
                      <input type="checkbox" checked={workerRuntimes.includes(item.kind)} onChange={(event) => onChange(toggleWorkerFramework(draft, item.kind, event.target.checked))} />
                      <RuntimeBadge runtime={item.kind} />
                    </label>
                  ))}
                </div>
                {workerRuntimes.map((kind) => (
                  <WorkerModels key={kind} runtime={kind} name={display(kind)} draft={draft} onChange={onChange} />
                ))}
                {ready && workerRuntimes.length > 0 && <small className="agent-setup-note">{t("agentSetup.workers.allAvailable")}</small>}
              </div>
            </section>
          )}

          {step === "places" && (
            <PlacesStep draft={draft} hosts={hosts.data ?? []} onChange={onChange}
              machine={machineName(machines.find((target) => target.id === machine), machine, t("remote.localMachine"))}
              local={machine === "local" || machines.find((target) => target.id === machine)?.kind === "local"} />
          )}

          {step === "rules" && (
            <section className="agent-setup-step" aria-labelledby="agent-setup-rules">
              <header><h3 id="agent-setup-rules">{t("agentSetup.rules.title")}</h3><p>{t("agentSetup.rules.help")}</p></header>

              <div className="agent-setup-block">
                <div className="agent-setup-block-head">
                  <h4>{t("agentSetup.rules.routing")}</h4>
                  <p>{t("agentSetup.rules.routingHelp")}</p>
                </div>
                <textarea rows={6} aria-label={t("agentSetup.rules.routing")} placeholder={t("superAgents.routerPromptPlaceholder")} value={draft.router_prompt ?? ""}
                  onChange={(event) => onChange({ ...draft, router_prompt: event.target.value })} />
                {agentTemplate(template).rules && (draft.router_prompt ?? "") !== t(`agentSetup.template.${template}.rules`) && (
                  <button className="ghost-action super-agent-template-action" type="button"
                    onClick={() => onChange({ ...draft, router_prompt: t(`agentSetup.template.${template}.rules`) })}>{t("agentSetup.rules.useTemplate")}</button>
                )}
              </div>

              <div className="agent-setup-block">
                <div className="agent-setup-block-head">
                  <h4><BookOpen size={15} aria-hidden="true" /> {t("agentSetup.memory.title")}</h4>
                  <p>{t("agentSetup.memory.help")}</p>
                </div>
                <label className="agent-setup-switch">
                  <input type="checkbox" checked={draft.shared_memory !== "off"} onChange={(event) => onChange({ ...draft, shared_memory: event.target.checked ? undefined : "off" })} />
                  <span>
                    <strong>{t("agentSetup.memory.shared")}</strong>
                    <small>{!library.data?.memory ? t("agentSetup.memory.sharedHelp")
                      : library.data.memory.length > 0 ? t("agentSetup.memory.sharedCount", { count: library.data.memory.length }) : t("agentSetup.memory.sharedNone")}</small>
                  </span>
                </label>
                <button className="ghost-action super-agent-template-action" type="button" onClick={() => openPage("#library")}>{t("agentSetup.memory.manage")}</button>
              </div>

              <TriggersBlock draft={draft} channels={(channels.data ?? []).filter(isLocal)} reloadChannels={async () => { await channels.reload(); }} onChange={onChange} />

              <div className="agent-setup-block">
                <div className="agent-setup-block-head"><h4>{t("agentSetup.options.title")}</h4></div>
                <div className="agent-setup-option">
                  <div><strong id="agent-setup-access">{t("agentSetup.options.access")}</strong><small>{t(draft.auto_worker_approval_mode === "yolo" ? "agentSetup.options.access.fullHelp" : "agentSetup.options.access.safeHelp")}</small></div>
                  <Segmented labelledBy="agent-setup-access" value={draft.auto_worker_approval_mode === "yolo" ? "yolo" : ["", "auto"].includes(draft.auto_worker_approval_mode ?? "") ? "" : "other"}
                    options={[
                      { value: "", label: t("agentSetup.options.access.safe") },
                      { value: "yolo", label: t("agentSetup.options.access.full") },
                      ...(["", "auto", "yolo"].includes(draft.auto_worker_approval_mode ?? "") ? [] : [{ value: "other", label: t(`approval.${draft.auto_worker_approval_mode}`) }]),
                    ]}
                    onChange={(value) => { if (value !== "other") onChange({ ...draft, auto_worker_approval_mode: value }); }} />
                </div>
                <div className="agent-setup-option">
                  <div><strong id="agent-setup-concurrency">{t("agentSetup.options.concurrency")}</strong><small>{t("agentSetup.options.concurrencyHelp")}</small></div>
                  <Segmented labelledBy="agent-setup-concurrency" value={String(draft.max_concurrency)}
                    options={[...new Set([...CONCURRENCY_CHOICES, draft.max_concurrency])].sort((a, b) => a - b).map((count) => ({ value: String(count), label: String(count) }))}
                    onChange={(value) => onChange({ ...draft, max_concurrency: Number(value) })} />
                </div>
                <label className="agent-setup-switch">
                  <input type="checkbox" checked={Boolean(draft.plan_approval) && draft.plan_approval !== "off"}
                    onChange={(event) => onChange({ ...draft, plan_approval: event.target.checked ? "always" : undefined })} />
                  <span><strong>{t("agentSetup.options.plan")}</strong><small>{t("agentSetup.options.planHelp")}</small></span>
                </label>
                <label className="agent-setup-switch">
                  <input type="checkbox" checked={draft.daily_report?.enabled ?? false}
                    onChange={(event) => onChange({ ...draft, daily_report: event.target.checked ? { ...draft.daily_report, enabled: true } : draft.daily_report ? { ...draft.daily_report, enabled: false } : undefined })} />
                  <span><strong>{t("agentSetup.options.report")}</strong><small>{t("agentSetup.options.reportHelp", { time: draft.daily_report?.at || "09:00" })}</small></span>
                </label>
              </div>

              <SetupSummary draft={draft} router={router} template={template} display={display} />
            </section>
          )}

          <div className="agent-drawer-actions agent-setup-actions">
            {(notice || routerError) && <div className="session-notice error super-agent-save-error" role="alert">{notice || routerError}</div>}
            {needed && !noFramework && (
              <button className="agent-setup-needed" type="button" onClick={() => setStep(needed.step)}>
                {needed.step === step ? problemText(needed.key) : t("agentSetup.needed", { problem: problemText(needed.key), step: t(`agentSetup.step.${needed.step}`) })}
              </button>
            )}
            {stepIndex > 0 && <button className="ghost-action" type="button" onClick={() => setStep(SETUP_STEPS[stepIndex - 1])}><ArrowLeft size={15} /> {t("agentSetup.back")}</button>}
            {last ? (
              <button className="action" type="button" disabled={!canCreate} onClick={() => onCreate(prepare)}><Check size={15} /> {t("agentSetup.create")}</button>
            ) : (
              <>
                <button className="ghost-action" type="button" disabled={!canCreate} title={t("agentSetup.createNowHelp")} onClick={() => onCreate(prepare)}>{t("agentSetup.createNow")}</button>
                <button className="action" type="button" onClick={() => setStep(SETUP_STEPS[stepIndex + 1])}>{t("agentSetup.next")} <ArrowRight size={15} /></button>
              </>
            )}
          </div>
        </div>
      </aside>
    </div>
  );
  return usePortal ? createPortal(layer, document.body) : layer;
}

// Segmented is a short either-or choice shown whole.
function Segmented({ value, options, onChange, labelledBy }: {
  value: string;
  options: { value: string; label: string }[];
  onChange: (value: string) => void;
  labelledBy: string;
}) {
  return (
    <div className="agent-setup-seg" role="radiogroup" aria-labelledby={labelledBy}>
      {options.map((option) => (
        <button key={option.value} type="button" role="radio" aria-checked={option.value === value} onClick={() => onChange(option.value)}>
          {option.label}
        </button>
      ))}
    </div>
  );
}

// WorkerModels lists what workers of one framework may run on: its default
// model always, and any others the person adds. The router is offered all of
// them and picks one for each task.
function WorkerModels({ runtime, name, draft, onChange }: { runtime: string; name: string; draft: SuperAgent; onChange: (next: SuperAgent) => void }) {
  const { t } = useI18n();
  const catalog = useModelCatalog(runtime);
  const profiles = draft.worker_profiles ?? [];
  const own = profiles.map((profile, index) => ({ profile, index })).filter((item) => item.profile.runtime_id === runtime);
  // A new entry starts on a model the framework lists and this agent does not
  // use yet, so it is ready as added.
  const add = () => {
    const used = new Set(own.map((item) => item.profile.model ?? ""));
    const model = catalog.models.find((item) => item !== catalog.defaults.model && !used.has(item)) ?? "";
    onChange(addProfile(draft, runtime, { model }));
  };
  const uses: WorkerUse[] = ["any", "deep", "fast"];
  return (
    <div className="super-agent-card agent-setup-worker" data-runtime={runtime}>
      <strong><RuntimeBadge runtime={runtime} /></strong>
      <div className="agent-setup-worker-model">
        <span className="agent-setup-worker-default">{t("superAgents.modelDefaultShort")}{catalog.defaults.model ? ` · ${catalog.modelLabel(catalog.defaults.model)}` : ""}</span>
        <small>{t("agentSetup.workers.defaultHelp")}</small>
      </div>
      {own.map(({ profile, index }) => {
        const labelID = `agent-setup-worker-model-${index}`;
        const use = workerUse(profile, t);
        const problem = profileProblem(profile, profiles);
        return (
          <div className="agent-setup-worker-model" key={index}>
            <span id={labelID} className="sr-only">{t("agentSetup.workers.modelOf", { name })}</span>
            <ModelPicker runtime={runtime} labelledBy={labelID}
              value={{ model: profile.model ?? "", reasoning_effort: profile.reasoning_effort ?? "", service_tier: profile.service_tier ?? "" }}
              onChange={(choice) => onChange(withProfile(draft, index, choice))} />
            <select aria-label={t("agentSetup.workers.use")} value={use}
              onChange={(event) => onChange(withProfile(draft, index, withWorkerUse(profile, event.target.value as WorkerUse, t)))}>
              {uses.map((item) => <option key={item} value={item}>{t(`agentSetup.workers.use.${item}`)}</option>)}
              {use === "custom" && <option value="custom">{profile.use}</option>}
            </select>
            <button className="ghost-action icon-action" type="button" title={t("superAgents.remove")} aria-label={t("superAgents.remove")}
              onClick={() => onChange(removeProfile(draft, index))}><Trash2 size={14} /></button>
            {problem === "superAgents.problem.profileEmpty" && <small className="directory-notice" role="status">{t("agentSetup.workers.pickModel")}</small>}
          </div>
        );
      })}
      <button className="ghost-action super-agent-template-action" type="button" onClick={add}><Plus size={14} /> {t("agentSetup.workers.addModel")}</button>
    </div>
  );
}

// PlacesStep says where workers work: a new folder for each task always, and
// any folders of the person's own, on this machine or another.
function PlacesStep({ draft, machine, local: onThisMachine, hosts, onChange }: {
  draft: SuperAgent;
  // The machine the agent lives on, by name, and whether it is this one.
  machine: string;
  local: boolean;
  hosts: { id: string; name: string }[];
  onChange: (next: SuperAgent) => void;
}) {
  const { t } = useI18n();
  const folders = workFolders(draft);
  const setFolders = (list: SuperAgentMachine[]) => onChange(withWorkFolders(draft, list));
  const update = (index: number, patch: Partial<SuperAgentMachine>) => setFolders(folders.map((folder, position) => position === index ? { ...folder, ...patch } : folder));
  const [picking, setPicking] = useState<{ index: number; target: string } | null>(null);
  const [folderNotice, setFolderNotice] = useState<{ index: number; text: string } | null>(null);
  // The system's folder dialog shows this Mac, which is the agent's machine
  // only when AgentMux runs here; otherwise the machine's folders are browsed.
  const choose = async (index: number) => {
    const folder = folders[index];
    const target = folder.host_id || "local";
    setFolderNotice(null);
    if (target !== "local" || !isDesktopApp() || isHostedDesktop()) {
      setPicking({ index, target });
      return;
    }
    try {
      const selected = await api.selectDirectory(folder.dir ?? "");
      if (selected.path) update(index, { dir: selected.path });
    } catch (error) {
      setFolderNotice({ index, text: workDirErrorMessage(error, t) });
    }
  };
  return (
    <section className="agent-setup-step" aria-labelledby="agent-setup-places">
      <header><h3 id="agent-setup-places">{t("agentSetup.places.title")}</h3><p>{t("agentSetup.places.help")}</p></header>
      <div className="super-agent-card agent-setup-place">
        <strong><FolderPlus size={15} aria-hidden="true" /> {t("agentSetup.places.auto")}</strong>
        <small>{onThisMachine ? t("agentSetup.places.autoHelpLocal") : t("agentSetup.places.autoHelp", { machine })}</small>
      </div>
      {folders.map((folder, index) => {
        const local = !folder.host_id;
        return (
          <div className="super-agent-card agent-setup-place" key={folder.id || `folder-${index}`}>
            <div className="field-grid super-agent-path-grid">
              <label className="field"><span>{local ? <HardDrive size={13} aria-hidden="true" /> : <Server size={13} aria-hidden="true" />} {t("superAgents.machine")}</span>
                <select value={folder.host_id} onChange={(event) => update(index, { host_id: event.target.value, id: undefined })}>
                  <option value="">{machine}</option>
                  {folder.host_id && !hosts.some((host) => host.id === folder.host_id) && <option value={folder.host_id}>{folder.host_id}</option>}
                  {hosts.map((host) => <option key={host.id} value={host.id}>{host.name}</option>)}
                </select>
              </label>
              <label className="field"><span>{t("agentSetup.places.folder")}</span>
                <div className="directory-input-row">
                  <input placeholder={local ? t("superAgentForm.localPathPlaceholder") : t("superAgents.machineDirPlaceholder")} value={folder.dir ?? ""}
                    onChange={(event) => update(index, { dir: event.target.value })} />
                  <button className="ghost-action icon-action" type="button" title={t("superAgentForm.chooseDir")} aria-label={t("superAgentForm.chooseDir")}
                    onClick={() => void choose(index)}><FolderOpen size={15} /></button>
                </div>
                {folderNotice?.index === index ? <small className="directory-notice" role="status">{folderNotice.text}</small>
                  : <small>{local ? t("agentSetup.places.folderHelp") : t("superAgentForm.remotePathHelp")}</small>}
              </label>
            </div>
            {folders.length > 1 && (
              <label className="field"><span>{t("superAgents.machineCapabilities")}</span>
                <input placeholder={t("agentSetup.places.purposePlaceholder")} value={folder.capabilities ?? ""} onChange={(event) => update(index, { capabilities: event.target.value })} />
              </label>
            )}
            <button className="ghost-action danger-action" type="button" onClick={() => setFolders(folders.filter((_, position) => position !== index))}><Trash2 size={13} /> {t("superAgents.remove")}</button>
          </div>
        );
      })}
      <button className="ghost-action super-agent-template-action" type="button" onClick={() => setFolders([...folders, { host_id: "" }])}><Plus size={14} /> {t("agentSetup.places.add")}</button>
      {picking && (
        <RemoteDirectoryPicker
          initialPath={folders[picking.index]?.dir ?? ""}
          targetID={picking.target}
          onClose={() => setPicking(null)}
          onSelect={(dir) => { update(picking.index, { dir }); setPicking(null); }}
          t={t}
        />
      )}
    </section>
  );
}

// TriggersBlock connects the places requests come from. None is needed: the
// agent's own chat always works.
function TriggersBlock({ draft, channels, reloadChannels, onChange }: {
  draft: SuperAgent;
  channels: Channel[];
  reloadChannels: () => Promise<void>;
  onChange: (next: SuperAgent) => void;
}) {
  const { t } = useI18n();
  const feishuChannels = channels.filter((channel) => channel.type === "feishu" || channel.type === "lark");
  const slackChannels = channels.filter((channel) => channel.type === "slack");
  const updateSource = (index: number, patch: Partial<SuperAgentSource>) =>
    onChange({ ...draft, sources: draft.sources.map((source, position) => position === index ? { ...source, ...patch } : source) });
  const add = (kind: SuperAgentSourceKind) =>
    onChange({ ...draft, sources: [...draft.sources, newSource(kind, isReachableOrigin(window.location.origin))] });
  return (
    <div className="agent-setup-block">
      <div className="agent-setup-block-head">
        <h4><MessageCircle size={15} aria-hidden="true" /> {t("agentSetup.triggers.title")}</h4>
        <p>{t("agentSetup.triggers.help")}</p>
      </div>
      {draft.sources.map((source, index) => isChannelSource(source) ? null : (
        <SourceEditor
          key={source.id || `new-${index}`}
          source={source}
          superAgentID={draft.id}
          feishuChannels={feishuChannels}
          slackChannels={slackChannels}
          onFeishuChannelCreated={reloadChannels}
          onChange={(patch) => updateSource(index, patch)}
          onRemove={() => onChange({ ...draft, sources: draft.sources.filter((_, position) => position !== index) })}
        />
      ))}
      <div className="super-agent-chips" role="group" aria-label={t("superAgents.addSource")}>
        {SOURCE_KINDS.map((kind) => (
          <button key={kind} type="button" className="super-agent-chip agent-setup-add-trigger" onClick={() => add(kind)}>
            <Plus size={13} aria-hidden="true" /> {t(`superAgents.kind.${kind}`)}
          </button>
        ))}
      </div>
    </div>
  );
}

// SetupSummary says in a few lines what Create will make.
function SetupSummary({ draft, router, template, display }: {
  draft: SuperAgent;
  router: SuperAgentRouter | null;
  template: AgentTemplateID;
  display: (kind: string) => string;
}) {
  const { t } = useI18n();
  const profiles = draft.worker_profiles ?? [];
  const workers = (draft.worker_runtimes ?? []).map((kind) => {
    const extra = profiles.filter((profile) => profile.runtime_id === kind).length;
    return extra > 0 ? t("agentSetup.summary.workerModels", { name: display(kind), count: extra + 1 }) : display(kind);
  });
  const folders = workFolders(draft).filter((folder) => folder.dir?.trim());
  const triggers = draft.sources.filter((source) => !isChannelSource(source));
  const rows: [string, ReactNode][] = [
    [t("agentSetup.summary.agent"), `${draft.name.trim() || "—"} · ${t(`agentSetup.template.${template}.title`)}`],
    [t("agentSetup.router.title"), router?.runtime_id ? `${display(router.runtime_id)} · ${describeModelChoice(t, modelChoice(router))}` : "—"],
    [t("agentSetup.workers.title"), workers.join(", ") || "—"],
    [t("agentSetup.step.places"), folders.length > 0 ? t("agentSetup.summary.folders", { count: folders.length }) : t("agentSetup.places.auto")],
    [t("agentSetup.triggers.title"), triggers.length > 0 ? triggers.map((source) => t(`superAgents.kind.${source.kind}`)).join(", ") : t("agentSetup.summary.chatOnly")],
  ];
  return (
    <dl className="agent-setup-summary" aria-label={t("agentSetup.summary.title")}>
      {rows.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}
    </dl>
  );
}
