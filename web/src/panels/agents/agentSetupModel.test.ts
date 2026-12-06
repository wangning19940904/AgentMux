// @vitest-environment jsdom
import { afterEach, describe, expect, it } from "vitest";
import type { SuperAgent } from "../../api";
import { en } from "../../i18n/en";
import { newRouter, newSuperAgent, superAgentProblems } from "../superAgentModel";
import {
  AGENT_TEMPLATES, addProfile, applyTemplate, forMachine, newStandardAgent, profileID, removeProfile, saveSetupMode, savedSetupMode,
  setupProblems, toggleWorkerFramework, withProfile, withWorkFolders, withWorkerUse, workFolders, workerUse,
} from "./agentSetupModel";

const t = (key: string) => (en as Record<string, string>)[key] ?? key;

afterEach(() => localStorage.clear());

describe("setup mode", () => {
  it("opens in Standard Setup until Advanced was used last", () => {
    expect(savedSetupMode()).toBe("standard");
    saveSetupMode("advanced");
    expect(savedSetupMode()).toBe("advanced");
    saveSetupMode("standard");
    expect(savedSetupMode()).toBe("standard");
  });
});

describe("templates", () => {
  it("has a title and a summary for every template, and rules and a name where it says so", () => {
    for (const template of AGENT_TEMPLATES) {
      for (const part of ["title", "summary", ...(template.rules ? ["rules", "agentName"] : [])]) {
        expect(en, `${template.id}.${part}`).toHaveProperty(`agentSetup.template.${template.id}.${part}`);
      }
    }
  });

  it("starts a draft that needs only a framework to be created", () => {
    const draft = newStandardAgent(t);
    expect(draft).toMatchObject({ name: "Assistant", max_concurrency: 2, auto_worker_approval_mode: "", enabled: true });
    expect(draft.router_prompt).toContain("Answer simple questions yourself.");
    const ready = toggleWorkerFramework(draft, "codex", true);
    expect(setupProblems(ready, newRouter("codex"))).toEqual([]);
    expect(superAgentProblems(ready, newRouter("codex"))).toEqual([]);
  });

  it("replaces what the last template wrote and keeps what the person wrote", () => {
    const first = newStandardAgent(t);
    const coding = applyTemplate(first, "coding", t, "assistant");
    expect(coding).toMatchObject({ name: "Dev team", max_concurrency: 3 });
    expect(coding.router_prompt).toContain("Never push, merge or deploy");

    const named = applyTemplate({ ...coding, name: "Billing bot", router_prompt: "Only billing." }, "helpdesk", t, "coding");
    expect(named).toMatchObject({ name: "Billing bot", router_prompt: "Only billing.", supervision: "act", daily_report: { enabled: true } });
    expect(named.description).toBe(t("agentSetup.template.helpdesk.summary"));

    const blank = applyTemplate(applyTemplate(first, "helpdesk", t, "assistant"), "blank", t, "helpdesk");
    expect(blank).toMatchObject({ name: "", max_concurrency: 2 });
    expect(blank.router_prompt).toBeUndefined();
    expect(blank.daily_report).toBeUndefined();
    expect(blank.supervision).toBeUndefined();
  });

  it("moves a draft to another machine without what belongs to the one it left", () => {
    const draft: SuperAgent = {
      ...newStandardAgent(t, "coding"), name: "Mine", router_agent_id: "sar_1", auto_workers: true, worker_runtimes: ["codex"],
      worker_profiles: [{ id: "deep", runtime_id: "codex", reasoning_effort: "high" }], worker_machines: [{ host_id: "", dir: "~/code" }],
      review_runtime: "codex", shared_memory: "off",
    };
    const moved = forMachine(draft);
    expect(moved).toMatchObject({ name: "Mine", router_agent_id: "", auto_workers: false, worker_runtimes: [], sources: [], shared_memory: "off", max_concurrency: 3 });
    expect(moved.router_prompt).toBe(draft.router_prompt);
    for (const key of ["worker_profiles", "worker_machines", "review_runtime"]) expect(moved).not.toHaveProperty(key);
  });
});

describe("worker models", () => {
  it("names a model after itself, within what a profile id allows", () => {
    expect(profileID({ model: "gpt-5.5", reasoning_effort: "high" }, [])).toBe("gpt-5-5-high");
    expect(profileID({ model: "gpt-5.5" }, ["gpt-5-5"])).toBe("gpt-5-5-2");
    expect(profileID({ model: "", reasoning_effort: "" }, [])).toBe("model");
    expect(profileID({ model: "anthropic/Claude Opus 5.5 (1M context, extended thinking)" }, [])).toMatch(/^[a-z0-9][a-z0-9_-]{0,31}$/);
  });

  it("adds, changes and removes a framework's models", () => {
    let agent = toggleWorkerFramework(newSuperAgent(), "codex", true);
    expect(agent).toMatchObject({ auto_workers: true, worker_runtimes: ["codex"] });
    agent = addProfile(agent, "codex", { model: "gpt-5.5-mini" });
    expect(agent.worker_profiles).toEqual([{ id: "gpt-5-5-mini", runtime_id: "codex", model: "gpt-5.5-mini" }]);
    agent = withProfile(agent, 0, { reasoning_effort: "low" });
    expect(agent.worker_profiles?.[0]).toMatchObject({ id: "gpt-5-5-mini-low", reasoning_effort: "low" });
    // A saved agent's model keeps the name its router knows.
    expect(withProfile({ ...agent, id: "sa_1" }, 0, { model: "gpt-6" }).worker_profiles?.[0].id).toBe("gpt-5-5-mini-low");
    // Turning a framework off takes its models with it.
    expect(toggleWorkerFramework(agent, "codex", false)).toMatchObject({ auto_workers: false, worker_runtimes: [], worker_profiles: [] });
    expect(removeProfile(agent, 0).worker_profiles).toBeUndefined();
  });

  it("says what a model is for in the words the router is told", () => {
    const profile = { id: "a", runtime_id: "codex", model: "m" };
    const deep = withWorkerUse(profile, "deep", t);
    expect(deep.use).toBe(en["superAgentForm.profileStarter.deep"]);
    expect(workerUse(deep, t)).toBe("deep");
    expect(workerUse(withWorkerUse(deep, "fast", t), t)).toBe("fast");
    expect(withWorkerUse(deep, "any", t).use).toBeUndefined();
    expect(workerUse(profile, t)).toBe("any");
    expect(workerUse({ ...profile, use: "translations" }, t)).toBe("custom");
  });
});

describe("folders and problems", () => {
  it("lists an older single folder first and saves folders as one list", () => {
    const agent = { ...newSuperAgent(), auto_worker_dir: "~/old", worker_machines: [{ host_id: "h1", dir: "/srv" }] };
    expect(workFolders(agent)).toEqual([{ host_id: "", dir: "~/old" }, { host_id: "h1", dir: "/srv" }]);
    expect(withWorkFolders(agent, [{ host_id: "", dir: "~/new" }])).toMatchObject({ auto_worker_dir: "", worker_machines: [{ host_id: "", dir: "~/new" }] });
  });

  it("names the step that fixes each problem, in step order", () => {
    const agent = { ...toggleWorkerFramework(newSuperAgent(), "codex", true), worker_machines: [{ host_id: "" }] };
    expect(setupProblems(agent, newRouter(""))).toEqual([
      { key: "superAgentForm.problem.name", step: "start" },
      { key: "superAgents.problem.routerFramework", step: "models" },
      { key: "superAgents.problem.localPath", step: "places" },
    ]);
  });
});
