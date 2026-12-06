import type { SuperAgent, SuperAgentMachine, SuperAgentRouter, SuperAgentWorkerProfile } from "../../api";
import { PROFILE_ID, newSuperAgent, superAgentProblems, withWorkerRuntimes } from "../superAgentModel";

// Standard Setup makes the same agent the full form does, from a template and
// a few choices. Everything here works on the SuperAgent draft itself, so a
// person can move to Advanced Setup at any step and find what they chose.

type Translate = (key: string, values?: Record<string, string | number>) => string;

export type SetupMode = "standard" | "advanced";

const MODE_KEY = "agentmux:agent-setup-mode";

// The setup a new agent opens in: the one used last, Standard at first.
export function savedSetupMode(): SetupMode {
  try {
    return localStorage.getItem(MODE_KEY) === "advanced" ? "advanced" : "standard";
  } catch {
    return "standard";
  }
}

export function saveSetupMode(mode: SetupMode) {
  try {
    localStorage.setItem(MODE_KEY, mode);
  } catch {
    // Private browsing: the choice lasts for this form only.
  }
}

export type AgentTemplateID = "assistant" | "coding" | "research" | "helpdesk" | "blank";

// What a template decides besides its texts. Models, frameworks and folders
// are the machine's, so no template names them.
type TemplateSettings = Pick<SuperAgent, "max_concurrency" | "supervision" | "plan_approval" | "daily_report">;

export type AgentTemplate = {
  id: AgentTemplateID;
  // Whether it brings routing rules (agentSetup.template.<id>.rules).
  rules: boolean;
  settings: TemplateSettings;
};

export const AGENT_TEMPLATES: AgentTemplate[] = [
  { id: "assistant", rules: true, settings: { max_concurrency: 2 } },
  { id: "coding", rules: true, settings: { max_concurrency: 3 } },
  { id: "research", rules: true, settings: { max_concurrency: 3 } },
  { id: "helpdesk", rules: true, settings: { max_concurrency: 2, supervision: "act", daily_report: { enabled: true } } },
  { id: "blank", rules: false, settings: { max_concurrency: 2 } },
];

export const DEFAULT_TEMPLATE: AgentTemplateID = "assistant";

export function agentTemplate(id: AgentTemplateID): AgentTemplate {
  return AGENT_TEMPLATES.find((template) => template.id === id) ?? AGENT_TEMPLATES[0];
}

function templateTexts(template: AgentTemplate, t: Translate) {
  return {
    name: template.id === "blank" ? "" : t(`agentSetup.template.${template.id}.agentName`),
    description: template.id === "blank" ? "" : t(`agentSetup.template.${template.id}.summary`),
    router_prompt: template.rules ? t(`agentSetup.template.${template.id}.rules`) : "",
  };
}

// applyTemplate fills a draft from a template. A name, purpose or rule the
// person wrote themselves is kept: only text that is empty, or that the
// template chosen before put there, is replaced.
export function applyTemplate(draft: SuperAgent, id: AgentTemplateID, t: Translate, previous?: AgentTemplateID): SuperAgent {
  const template = agentTemplate(id);
  const next = templateTexts(template, t);
  const before = previous ? templateTexts(agentTemplate(previous), t) : undefined;
  const text = (current: string | undefined, key: keyof typeof next) => {
    const value = current ?? "";
    return !value.trim() || value === before?.[key] ? next[key] : value;
  };
  const defaults = newSuperAgent();
  return {
    ...draft,
    name: text(draft.name, "name"),
    description: text(draft.description, "description") || undefined,
    router_prompt: text(draft.router_prompt, "router_prompt") || undefined,
    max_concurrency: template.settings.max_concurrency ?? defaults.max_concurrency,
    supervision: template.settings.supervision,
    plan_approval: template.settings.plan_approval,
    daily_report: template.settings.daily_report,
  };
}

// startStandard readies a draft for Standard Setup: a template's texts and
// settings, and for workers each framework's own unattended mode in place of
// the form's "auto". That mode is the careful one where a framework has it,
// and no framework refuses it.
export function startStandard(draft: SuperAgent, t: Translate, id: AgentTemplateID = DEFAULT_TEMPLATE): SuperAgent {
  const next = applyTemplate(draft, id, t);
  return next.auto_worker_approval_mode === "auto" ? { ...next, auto_worker_approval_mode: "" } : next;
}

// newStandardAgent is the draft Standard Setup starts a new agent from.
export function newStandardAgent(t: Translate, id: AgentTemplateID = DEFAULT_TEMPLATE): SuperAgent {
  return startStandard(newSuperAgent(), t, id);
}

// forMachine is a new agent's draft moved to another machine: what the person
// wrote stays, and what belongs to the machine it left (frameworks, models,
// folders and the channels its triggers use) starts again.
export function forMachine(draft: SuperAgent): SuperAgent {
  const { worker_profiles: _profiles, worker_machines: _machines, auto_worker_dir: _dir, review_runtime: _review, router_runtime: _runtime, ...rest } = draft;
  return { ...rest, router_agent_id: "", workers: [], auto_workers: false, worker_runtimes: [], sources: [] };
}

// --- Worker models ---------------------------------------------------------

// What a worker model is for, as the router is told it. "any" says nothing.
export type WorkerUse = "any" | "deep" | "fast" | "custom";

const USE_KEYS: Record<"deep" | "fast", string> = {
  deep: "superAgentForm.profileStarter.deep",
  fast: "superAgentForm.profileStarter.fast",
};

export function workerUse(profile: SuperAgentWorkerProfile, t: Translate): WorkerUse {
  const use = profile.use?.trim() ?? "";
  if (!use) return "any";
  if (use === t(USE_KEYS.deep)) return "deep";
  if (use === t(USE_KEYS.fast)) return "fast";
  return "custom";
}

export function withWorkerUse(profile: SuperAgentWorkerProfile, use: WorkerUse, t: Translate): SuperAgentWorkerProfile {
  if (use === "custom") return profile;
  return { ...profile, use: use === "any" ? undefined : t(USE_KEYS[use]) };
}

// profileID names a worker model on the router's roster, after its model:
// "gpt-5.5" at high effort becomes gpt-5-5-high. taken are the ids its
// framework's other models already use.
export function profileID(profile: Pick<SuperAgentWorkerProfile, "model" | "reasoning_effort">, taken: string[]): string {
  const base = [profile.model, profile.reasoning_effort].map((part) => part?.trim() ?? "").filter(Boolean).join("-")
    .toLowerCase().replace(/[^a-z0-9_-]+/g, "-").replace(/^[-_]+|-+$/g, "").slice(0, 28) || "model";
  for (let index = 1; ; index += 1) {
    const id = index === 1 ? base : `${base}-${index}`;
    if (!taken.includes(id) && PROFILE_ID.test(id)) return id;
  }
}

// withProfile puts a changed worker model back among the agent's, renaming it
// after what it now is. Only an unsaved agent's models are renamed: a saved
// one's name may be in its router's memory.
export function withProfile(agent: SuperAgent, index: number, patch: Partial<SuperAgentWorkerProfile>): SuperAgent {
  const profiles = [...(agent.worker_profiles ?? [])];
  const changed = { ...profiles[index], ...patch };
  const taken = profiles.filter((profile, position) => position !== index && profile.runtime_id === changed.runtime_id).map((profile) => profile.id);
  profiles[index] = agent.id ? changed : { ...changed, id: profileID(changed, taken) };
  return { ...agent, worker_profiles: profiles };
}

export function addProfile(agent: SuperAgent, runtime: string, choice: Pick<SuperAgentWorkerProfile, "model" | "reasoning_effort">): SuperAgent {
  const profiles = agent.worker_profiles ?? [];
  const taken = profiles.filter((profile) => profile.runtime_id === runtime).map((profile) => profile.id);
  return { ...agent, worker_profiles: [...profiles, { runtime_id: runtime, ...choice, id: profileID(choice, taken) }] };
}

export function removeProfile(agent: SuperAgent, index: number): SuperAgent {
  const profiles = (agent.worker_profiles ?? []).filter((_, position) => position !== index);
  return { ...agent, worker_profiles: profiles.length > 0 ? profiles : undefined };
}

export function toggleWorkerFramework(agent: SuperAgent, runtime: string, on: boolean): SuperAgent {
  const current = agent.worker_runtimes ?? [];
  return withWorkerRuntimes(agent, on ? [...new Set([...current, runtime])] : current.filter((item) => item !== runtime));
}

// --- Working folders --------------------------------------------------------

// The folders an agent's workers may work in besides the one made for each
// task. A folder chosen before there could be several is the first.
export function workFolders(agent: SuperAgent): SuperAgentMachine[] {
  return [...(agent.auto_worker_dir ? [{ host_id: "", dir: agent.auto_worker_dir }] : []), ...(agent.worker_machines ?? [])];
}

export function withWorkFolders(agent: SuperAgent, folders: SuperAgentMachine[]): SuperAgent {
  return { ...agent, auto_worker_dir: "", worker_machines: folders };
}

// --- Steps -----------------------------------------------------------------

export const SETUP_STEPS = ["start", "models", "places", "rules"] as const;
export type SetupStep = typeof SETUP_STEPS[number];

// What each problem of a draft belongs to, so the wizard can say which step
// still needs something.
const PROBLEM_STEP: Record<string, SetupStep> = {
  "superAgentForm.problem.name": "start",
  "superAgents.problem.routerFramework": "models",
  "superAgents.problem.router": "models",
  "superAgents.problem.noWorkers": "models",
  "superAgents.problem.worker": "models",
  "superAgents.problem.profileID": "models",
  "superAgents.problem.profileDuplicate": "models",
  "superAgents.problem.profileEmpty": "models",
  "superAgents.problem.localPath": "places",
  "superAgents.problem.actors": "rules",
  "superAgents.problem.wildcard": "rules",
  "superAgents.problem.sourceField": "rules",
};

export type SetupProblem = { key: string; step: SetupStep };

// setupProblems lists what keeps a draft from being created, each with the
// step that fixes it, in step order.
export function setupProblems(agent: SuperAgent, router: SuperAgentRouter | null): SetupProblem[] {
  const keys = superAgentProblems(agent, router);
  if (!agent.name.trim()) keys.unshift("superAgentForm.problem.name");
  return keys
    .map((key) => ({ key, step: PROBLEM_STEP[key] ?? "rules" }))
    .sort((a, b) => SETUP_STEPS.indexOf(a.step) - SETUP_STEPS.indexOf(b.step));
}
