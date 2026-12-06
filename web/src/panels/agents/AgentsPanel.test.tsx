// @vitest-environment jsdom
import { clearResourceCache } from "../../resourceCache";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { activeMachineScope, api } from "../../api";
import { currentFleetWarnings, resetFleetWarnings } from "../../api/fleetWarnings";
import { I18nProvider } from "../../i18n";
import { AgentsPanel } from "./AgentsPanel";
import { newAgent } from "./agentUtils";

vi.mock("./AgentForm", () => ({
  AgentForm: ({ selectedChannelIDs, onSave, canSave }: { selectedChannelIDs: string[]; onSave: () => void; canSave: boolean }) =>
    <><output data-selection>{selectedChannelIDs.join(",")}</output><button data-save disabled={!canSave} onClick={onSave}>save draft</button></>,
}));

afterEach(() => {
  clearResourceCache();
  resetFleetWarnings();
  localStorage.clear();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it("waits for binding data before editing and preserves a late-arriving binding on save", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  localStorage.setItem("agentmux:active-remote", "local");
  const agent = { ...newAgent(["cursor"]), id: "ning", name: "宁宝", default_model: "grok-4.7", default_reasoning_effort: "xhigh", default_service_tier: "priority" };
  vi.spyOn(api, "agentInstances").mockResolvedValue([agent]);
  vi.spyOn(api, "agents").mockResolvedValue(["cursor"]);
  for (const key of ["triggers", "mcp", "skills"] as const) vi.spyOn(api, key).mockResolvedValue([]);
  vi.spyOn(api, "tools").mockResolvedValue({ cli: [], bundles: [], frameworks: [], skills: [], mcp: [], marketplace: [], warnings: [] });
  const channel = { id: "ning-bot", name: "宁宝渠道", type: "feishu", enabled: true, agent_id: "ning" };
  let finishChannels!: (value: typeof channel[]) => void;
  vi.spyOn(api, "channels").mockImplementationOnce(() => new Promise((resolve) => { finishChannels = resolve; })).mockResolvedValue([channel]);
  vi.spyOn(api, "upsertAgentInstance").mockResolvedValue(agent);
  const saveChannel = vi.spyOn(api, "upsertChannel");
  const container = document.createElement("div");
  const root = createRoot(container);
  try {
    await act(async () => root.render(<I18nProvider language="zh"><AgentsPanel /></I18nProvider>));
    const edit = () => [...container.querySelectorAll<HTMLButtonElement>("button")].find((button) => button.textContent === "编辑")!;
    const details = container.querySelector<HTMLButtonElement>(".disclosure-toggle")!;
    const panel = container.querySelector<HTMLDivElement>(".disclosure-body")!;
    expect(panel.id).toBe(details.getAttribute("aria-controls"));
    expect(details.getAttribute("aria-expanded")).toBe("false");
    expect(panel.inert).toBe(true);
    await act(async () => details.click());
    expect(details.getAttribute("aria-expanded")).toBe("true");
    expect(panel.inert).toBe(false);
    expect(container.textContent).toContain("grok-4.7 · xhigh · 快速");
    expect(container.textContent).toContain("渠道加载中");
    expect(container.textContent).not.toContain("未绑定渠道");
    expect(edit().disabled).toBe(true);
    await act(async () => container.querySelector("article")!.dispatchEvent(new MouseEvent("dblclick", { bubbles: true })));
    expect(container.querySelector('[role="dialog"]')).toBeNull();
    await act(async () => finishChannels([channel]));
    expect(edit().disabled).toBe(false);
    await act(async () => edit().click());
    expect(container.querySelector("[data-selection]")!.textContent).toBe("ning-bot");
    await act(async () => container.querySelector<HTMLButtonElement>("[data-save]")!.click());
    expect(api.upsertAgentInstance).toHaveBeenCalled();
    expect(saveChannel).not.toHaveBeenCalled();
    expect(container.textContent).toContain("宁宝渠道");
    vi.mocked(api.channels).mockRejectedValueOnce(new Error("offline"));
    await act(async () => container.querySelector<HTMLButtonElement>('button[title="刷新"]')!.click());
    expect(container.textContent).toContain("宁宝渠道");
    expect(container.textContent).toContain("渠道或触发器加载失败");
    expect(edit().disabled).toBe(true);
  } finally { await act(async () => root.unmount()); }
});

it("refreshes a partially failed channel load even when the Agent list succeeded", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  for (const key of ["agentInstances", "agents", "triggers", "mcp", "skills"] as const) {
    vi.spyOn(api, key).mockResolvedValue([]);
  }
  vi.spyOn(api, "tools").mockResolvedValue({ cli: [], bundles: [], frameworks: [], skills: [], mcp: [], marketplace: [], warnings: [] });
  let failing = true;
  let finishRefresh!: () => void;
  const pendingRefresh = new Promise<void>((resolve) => { finishRefresh = resolve; });
  vi.stubGlobal("fetch", vi.fn(async () => {
    if (!failing) await pendingRefresh;
    return new Response(JSON.stringify({
      targets: [
        { target: { id: "local", name: "Local" }, responses: [{ key: "data", ok: true, status: 200, data: [] }] },
        { target: { id: "ssh", name: "aliyun-swas-sg" }, responses: [failing
          ? { key: "data", ok: false, status: 0, error: "EOF" }
          : { key: "data", ok: true, status: 200, data: [] }] },
      ],
    }), { status: 200 });
  }));
  const container = document.createElement("div");
  document.body.append(container);
  const root = createRoot(container);
  try {
    await act(async () => { root.render(<I18nProvider language="zh"><AgentsPanel /></I18nProvider>); });
    expect(currentFleetWarnings()).toEqual([expect.stringContaining("aliyun-swas-sg: EOF · GET /api/v1/channels")]);
    const refresh = container.querySelector<HTMLButtonElement>('button[title="刷新"]')!;
    expect(refresh.disabled).toBe(false);
    failing = false;
    await act(async () => { refresh.click(); });
    expect(refresh.disabled).toBe(true);
    // Loading other data must not conceal this failure before it recovers.
    expect(currentFleetWarnings()).toHaveLength(1);
    await act(async () => { finishRefresh(); });
    expect(refresh.disabled).toBe(false);
    expect(currentFleetWarnings()).toEqual([]);
    expect(api.agentInstances).toHaveBeenCalledTimes(2);
  } finally {
    finishRefresh();
    await act(async () => { root.unmount(); });
    container.remove();
  }
});

it("shows every kind of agent on one page, with its workers and activity", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  localStorage.setItem("agentmux:active-remote", "local");
  const chat = { ...newAgent(["codex"]), id: "ning", name: "宁宝" };
  const router = { ...newAgent(["codex"]), id: "sar_ops", name: "Ops router", source: "super_agent_router" };
  const worker = { ...newAgent(["codex"]), id: "saw_sa_ops_codex", name: "worker", source: "super_agent" };
  vi.spyOn(api, "agentInstances").mockResolvedValue([chat, router, worker]);
  vi.spyOn(api, "agents").mockResolvedValue(["codex"]);
  for (const key of ["channels", "triggers", "mcp", "skills"] as const) vi.spyOn(api, key).mockResolvedValue([]);
  vi.spyOn(api, "tools").mockResolvedValue({ cli: [], bundles: [], frameworks: [], skills: [], mcp: [], marketplace: [], warnings: [] });
  vi.spyOn(api, "superAgents").mockResolvedValue([
    { id: "ning", name: "宁宝", router_agent_id: "ning", max_concurrency: 2, workers: [], sources: [], enabled: true },
    { id: "sa_ops", name: "Ops", router_agent_id: "sar_ops", max_concurrency: 2, workers: [], auto_workers: true, worker_runtimes: ["codex"], sources: [], enabled: true },
  ]);
  vi.spyOn(api, "superAgentActivity").mockResolvedValue({ tickets: [], triggers: [], workers: [], sources: {} });
  const container = document.createElement("div");
  const root = createRoot(container);
  try {
    await act(async () => root.render(<I18nProvider language="en"><AgentsPanel /></I18nProvider>));
    const rows = [...container.querySelectorAll("article")];
    expect(rows.map((row) => row.querySelector("strong")?.textContent)).toEqual(["宁宝", "Ops"]);
    expect(rows[0].textContent).toContain("Chat only");
    expect(rows[1].textContent).toContain("Workers: codex");
    expect(rows[1].textContent).toContain("Answers with Ops router");
    expect(container.textContent).toContain("2 Agents");
    expect(container.textContent).not.toContain("worker");
    await act(async () => rows[0].querySelector<HTMLButtonElement>(".disclosure-toggle")!.click());
    const open = [...rows[0].querySelectorAll("button")].find((button) => button.textContent === "Workers & activity")!;
    await act(async () => open.click());
    const drawer = container.querySelector('[aria-labelledby="agent-work-title"]')!;
    expect(drawer.textContent).toContain("Workers and activity");
    // It opens on the agent's chats; the form is one click away.
    await vi.waitFor(async () => {
      await act(async () => { await new Promise((resolve) => setTimeout(resolve, 10)); });
      expect(drawer.querySelector(".super-agent-chat")?.textContent).toContain("Console");
    }, { timeout: 5000 });
    const form = [...drawer.querySelectorAll("button")].find((button) => button.textContent === "Form")!;
    await act(async () => form.click());
    localStorage.removeItem("agentmux.agentWork.view");
    await vi.waitFor(async () => {
      await act(async () => { await new Promise((resolve) => setTimeout(resolve, 10)); });
      expect(drawer.textContent).toContain("Chats only: it starts no workers.");
    }, { timeout: 5000 });
    expect(drawer.textContent).toContain("Edit workers and triggers");
    expect(drawer.textContent).not.toContain("Create Super Agent");
  } finally { await act(async () => root.unmount()); }
});

it("creates every new agent as a Super Agent, and keeps the old form for agents made before", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  localStorage.setItem("agentmux:active-remote", "local");
  localStorage.setItem("agentmux:agent-setup-mode", "advanced");
  for (const key of ["agentInstances", "channels", "triggers", "mcp", "skills", "remoteHosts"] as const) vi.spyOn(api, key).mockResolvedValue([]);
  vi.spyOn(api, "agents").mockResolvedValue(["codex"]);
  vi.spyOn(api, "superAgents").mockResolvedValue([]);
  vi.spyOn(api, "tools").mockResolvedValue({ cli: [], bundles: [], frameworks: [], skills: [], mcp: [], marketplace: [], warnings: [] });
  vi.spyOn(api, "frameworks").mockResolvedValue({ prereqs: { node: true, npm: true }, warnings: [], frameworks: [
    { spec: { kind: "codex", display: "Codex", kind_type: "cli", install_supported: true, install_requires_npm: false, update_supported: true, supported: true }, installed: true, registered: true },
  ] } as never);
  vi.spyOn(api, "superAgentRouters").mockResolvedValue({ routers: [], mcp_servers: [], frameworks: [{ runtime_id: "codex", can_route: true, mcp_servers: false }] });
  vi.spyOn(api, "frameworkRuntimeSettings").mockResolvedValue({ kind: "codex", defaults: {}, capabilities: {} } as never);
  vi.spyOn(api, "saveSuperAgentRouter").mockImplementation(async (router) => ({ ...router, id: "sar_new", used_by: [] }));
  const save = vi.spyOn(api, "saveSuperAgent").mockImplementation(async (agent) => ({ ...agent, id: "sa_new" }));
  const upsert = vi.spyOn(api, "upsertAgentInstance");
  const handled = vi.fn();
  const container = document.createElement("div");
  const root = createRoot(container);
  try {
    await act(async () => root.render(<I18nProvider language="en"><AgentsPanel createRequested onCreateRequestHandled={handled} /></I18nProvider>));
    expect(handled).toHaveBeenCalledTimes(1);
    const dialog = () => container.querySelector('[aria-labelledby="super-agent-drawer-title"]');
    expect(dialog()?.textContent).toContain("New agent");
    expect(container.querySelector("[data-save]")).toBeNull();
    const name = container.querySelector<HTMLInputElement>('input[placeholder="e.g. Frontend on-call"]')!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(name, "Ops");
      name.dispatchEvent(new Event("input", { bubbles: true }));
    });
    const saveButton = () => [...container.querySelectorAll<HTMLButtonElement>("button")].find((button) => button.textContent?.trim() === "Save")!;
    await vi.waitFor(() => expect(saveButton().disabled).toBe(false));
    await act(async () => saveButton().click());
    await vi.waitFor(() => expect(save).toHaveBeenCalled());
    expect(save.mock.calls[0][0]).toMatchObject({ name: "Ops", router_agent_id: "sar_new", worker_runtimes: ["codex"] });
    expect(upsert).not.toHaveBeenCalled();
    await vi.waitFor(() => expect(dialog()).toBeNull());
  } finally { await act(async () => root.unmount()); }
});

it("lists an agent that lives on another machine and opens it there", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  localStorage.setItem("agentmux:active-remote", "all");
  const ops = { id: "sa_ops", name: "Ops", router_agent_id: "sar_ops", max_concurrency: 2, workers: [], auto_workers: true, worker_runtimes: ["codex"], sources: [], enabled: true };
  const router = { ...newAgent(["codex"]), id: "sar_ops", name: "Ops router", source: "super_agent_router" };
  const onMini = { target_id: "dev_1", target_name: "mini" };
  vi.spyOn(api, "agentInstances").mockImplementation(async () => activeMachineScope() === "all" ? [{ ...router, ...onMini }] : [router]);
  vi.spyOn(api, "superAgents").mockImplementation(async () => activeMachineScope() === "all" ? [{ ...ops, ...onMini }] : [ops]);
  vi.spyOn(api, "fleetTargets").mockResolvedValue([
    { id: "local", name: "Local machine", kind: "local", trusted: true, online: true },
    { id: "dev_1", name: "mini", kind: "link", trusted: true, online: true },
  ]);
  vi.spyOn(api, "agents").mockResolvedValue(["codex"]);
  for (const key of ["channels", "triggers", "mcp", "skills", "remoteHosts", "superAgentPrompts"] as const) vi.spyOn(api, key).mockResolvedValue([]);
  vi.spyOn(api, "tools").mockResolvedValue({ cli: [], bundles: [], frameworks: [], skills: [], mcp: [], marketplace: [], warnings: [] });
  vi.spyOn(api, "frameworks").mockResolvedValue({ prereqs: { node: true, npm: true }, warnings: [], frameworks: [] } as never);
  // The form asks the agent's own machine for its routers.
  const routerScopes: string[] = [];
  vi.spyOn(api, "superAgentRouters").mockImplementation(async () => {
    routerScopes.push(activeMachineScope());
    return { routers: [], mcp_servers: [], frameworks: [] };
  });
  const remove = vi.spyOn(api, "deleteSuperAgent").mockResolvedValue({ ok: true });
  const container = document.createElement("div");
  document.body.append(container);
  const root = createRoot(container);
  const button = (label: string) => [...container.querySelectorAll<HTMLButtonElement>("article button")].find((item) => item.textContent?.trim() === label)!;
  try {
    await act(async () => root.render(<I18nProvider language="en"><AgentsPanel /></I18nProvider>));
    const row = container.querySelector("article")!;
    expect(row.querySelector("strong")?.textContent).toBe("Ops");
    expect(row.querySelector(".target-badge")?.textContent).toBe("mini");
    expect(row.textContent).toContain("Answers with Ops router");
    expect(container.textContent).toContain("1 Agents");
    expect(container.textContent).toContain("1 machines");

    // Editing opens the agent in place, talking to its machine; the list
    // keeps showing every machine.
    await act(async () => row.querySelector<HTMLButtonElement>(".disclosure-toggle")!.click());
    await act(async () => button("Edit").click());
    await vi.waitFor(() => expect(container.querySelector("#super-agent-drawer-title")?.textContent).toBe("Ops"));
    expect(routerScopes).toEqual(["dev_1"]);
    expect(container.querySelector(".super-agent-form .target-badge")?.textContent).toContain("mini");
    expect(container.querySelector('.super-agent-form select[aria-label="Machine"]')).toBeNull();
    expect(container.querySelector("article strong")?.textContent).toBe("Ops");

    const close = container.querySelector<HTMLButtonElement>(".provider-drawer .drawer-close")!;
    await act(async () => close.click());
    expect(container.querySelector("#super-agent-drawer-title")).toBeNull();
    expect(activeMachineScope()).toBe("all");

    // A delete goes to the machine that owns the agent.
    vi.spyOn(window, "confirm").mockReturnValue(true);
    await act(async () => button("Delete").click());
    await vi.waitFor(() => expect(remove).toHaveBeenCalledWith("sa_ops", "dev_1"));
  } finally {
    await act(async () => root.unmount());
    container.remove();
  }
});

it("makes a new agent on the machine picked in its form", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  localStorage.setItem("agentmux:active-remote", "all");
  localStorage.setItem("agentmux:agent-setup-mode", "advanced");
  vi.spyOn(api, "agentInstances").mockResolvedValue([]);
  vi.spyOn(api, "superAgents").mockResolvedValue([]);
  vi.spyOn(api, "fleetTargets").mockResolvedValue([
    { id: "local", name: "Local machine", kind: "local", trusted: true, online: true },
    { id: "dev_1", name: "mini", kind: "link", trusted: true, online: true },
    { id: "dev_2", name: "away", kind: "link", trusted: true, online: false },
  ]);
  vi.spyOn(api, "agents").mockResolvedValue(["codex"]);
  for (const key of ["channels", "triggers", "mcp", "skills", "remoteHosts", "superAgentPrompts"] as const) vi.spyOn(api, key).mockResolvedValue([]);
  vi.spyOn(api, "tools").mockResolvedValue({ cli: [], bundles: [], frameworks: [], skills: [], mcp: [], marketplace: [], warnings: [] });
  vi.spyOn(api, "frameworks").mockResolvedValue({ prereqs: { node: true, npm: true }, warnings: [], frameworks: [] } as never);
  const routerScopes: string[] = [];
  vi.spyOn(api, "superAgentRouters").mockImplementation(async () => {
    routerScopes.push(activeMachineScope());
    return { routers: [], mcp_servers: [], frameworks: [] };
  });
  const container = document.createElement("div");
  document.body.append(container);
  const root = createRoot(container);
  try {
    await act(async () => root.render(<I18nProvider language="en"><AgentsPanel createRequested /></I18nProvider>));
    const select = () => container.querySelector<HTMLSelectElement>('.super-agent-form select[aria-label="Machine"]')!;
    await vi.waitFor(() => expect(select()).not.toBeNull());
    expect(select().value).toBe("local");
    expect([...select().options].map((option) => [option.value, option.disabled])).toEqual([["local", false], ["dev_1", false], ["dev_2", true]]);
    expect(routerScopes).toEqual(["local"]);

    const name = container.querySelector<HTMLInputElement>(".super-agent-form input")!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(name, "Ops");
      name.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await act(async () => {
      select().value = "dev_1";
      select().dispatchEvent(new Event("change", { bubbles: true }));
    });
    await vi.waitFor(() => expect(routerScopes).toEqual(["local", "dev_1"]));
    expect(select().value).toBe("dev_1");
    expect(container.querySelector<HTMLInputElement>(".super-agent-form input")!.value).toBe("Ops");
  } finally {
    await act(async () => root.unmount());
    container.remove();
  }
  expect(activeMachineScope()).toBe("all");
});

it("opens an agent's channels, scheduled tasks and webhooks from its row, and lists what no agent owns", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  localStorage.setItem("agentmux:active-remote", "local");
  const chat = { ...newAgent(["codex"]), id: "ning", name: "Ning" };
  vi.spyOn(api, "agentInstances").mockResolvedValue([chat]);
  vi.spyOn(api, "agents").mockResolvedValue(["codex"]);
  for (const key of ["mcp", "skills"] as const) vi.spyOn(api, key).mockResolvedValue([]);
  vi.spyOn(api, "platforms").mockResolvedValue(["feishu"]);
  vi.spyOn(api, "tools").mockResolvedValue({ cli: [], bundles: [], frameworks: [], skills: [], mcp: [], marketplace: [], warnings: [] });
  vi.spyOn(api, "superAgents").mockResolvedValue([]);
  vi.spyOn(api, "channels").mockResolvedValue([
    { id: "ning-bot", name: "Ning bot", type: "feishu", enabled: true, agent_id: "ning" },
    { id: "loose-bot", name: "Loose bot", type: "feishu", enabled: true, agent_id: "" },
  ]);
  vi.spyOn(api, "triggers").mockResolvedValue([
    { id: "nightly", name: "Nightly digest", kind: "cron", enabled: true, agent_id: "ning", cron_expr: "0 3 * * *" },
    { id: "hook", name: "Deploy hook", kind: "webhook", enabled: true, channel_id: "ning-bot", hook_path: "/hooks/deploy" },
    { id: "notify", name: "Notify on done", kind: "event", enabled: true, event: "task.completed" },
  ]);
  const saveTrigger = vi.spyOn(api, "upsertTrigger").mockResolvedValue({ id: "new", name: "", kind: "cron", enabled: true });
  const container = document.createElement("div");
  const root = createRoot(container);
  const button = (scope: ParentNode, text: string) => [...scope.querySelectorAll<HTMLButtonElement>("button")].find((item) => item.textContent === text)!;
  try {
    await act(async () => root.render(<I18nProvider language="en"><AgentsPanel /></I18nProvider>));
    expect(container.textContent).toContain("1 channels, scheduled tasks or webhooks are not linked to any agent.");

    await act(async () => button(container.querySelector("article")!, "Channels & automation").click());
    const drawer = () => container.querySelector('[aria-labelledby="agent-connections-title"]')!;
    expect(drawer().querySelector("h2")?.textContent).toBe("Ning");
    expect(drawer().textContent).toContain("Ning bot");
    expect(drawer().textContent).not.toContain("Loose bot");

    await act(async () => button(drawer(), "Scheduled Tasks").click());
    expect(drawer().textContent).toContain("Nightly digest");
    expect(drawer().textContent).not.toContain("Deploy hook");
    // A new scheduled task starts with this agent on its machine.
    await act(async () => button(drawer(), "New scheduled task").click());
    const agentSelect = [...drawer().querySelectorAll<HTMLSelectElement>("select")].find((select) => [...select.options].some((option) => option.value === "ning"))!;
    expect(agentSelect.value).toBe("ning");

    await act(async () => button(drawer(), "Triggers").click());
    expect(drawer().textContent).toContain("Deploy hook");
    expect(drawer().textContent).not.toContain("Notify on done");
    expect(saveTrigger).not.toHaveBeenCalled();

    await act(async () => button(drawer(), "Close").click());
    await act(async () => button(container, "Review").click());
    expect(drawer().querySelector("h2")?.textContent).toBe("Not linked to an agent");
    expect(drawer().textContent).toContain("Loose bot");
    expect(button(drawer(), "New channel")).toBeUndefined();
    expect(button(drawer(), "Meetings")).toBeUndefined();
  } finally { await act(async () => root.unmount()); }
});
