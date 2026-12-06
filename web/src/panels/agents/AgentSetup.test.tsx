// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { activeMachineScope, api, libraryAPI, type MachineTarget, type SuperAgent } from "../../api";
import { resetFleetWarnings } from "../../api/fleetWarnings";
import { I18nProvider } from "../../i18n";
import { clearResourceCache } from "../../resourceCache";
import { AgentsPanel } from "./AgentsPanel";

// The new agent's chat opens after Standard Setup; its own requests are not
// what these tests are about.
vi.mock("../SuperAgentsPanel", () => ({ SuperAgentsPanel: ({ agentID }: { agentID?: string }) => <output data-chat>{agentID}</output> }));

let root: Root | undefined;
let container: HTMLElement;

afterEach(async () => {
  if (root) await act(async () => root!.unmount());
  root = undefined;
  container?.remove();
  clearResourceCache();
  resetFleetWarnings();
  localStorage.clear();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const localMachine: MachineTarget = { id: "local", name: "Local machine", kind: "local", trusted: true, online: true };

const framework = (kind: string, display: string) => ({
  spec: { kind, display, kind_type: "cli", install_supported: true, install_requires_npm: false, update_supported: true, supported: true },
  installed: true, registered: true,
});

// open renders the Agents page with its new-agent form open, on a machine
// with the given frameworks installed.
async function open(frameworks = [framework("codex", "Codex"), framework("claude", "Claude Code")], machines: MachineTarget[] = [localMachine]) {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  localStorage.setItem("agentmux:active-remote", machines.length > 1 ? "all" : "local");
  const saved: SuperAgent[] = [];
  for (const key of ["agentInstances", "channels", "triggers", "mcp", "skills", "remoteHosts", "superAgentPrompts"] as const) vi.spyOn(api, key).mockResolvedValue([]);
  vi.spyOn(api, "agents").mockResolvedValue(frameworks.map((item) => item.spec.kind));
  vi.spyOn(api, "superAgents").mockImplementation(async () => saved);
  vi.spyOn(api, "fleetTargets").mockResolvedValue(machines);
  vi.spyOn(api, "tools").mockResolvedValue({ cli: [], bundles: [], frameworks: [], skills: [], mcp: [], marketplace: [], warnings: [] });
  vi.spyOn(api, "frameworks").mockResolvedValue({ prereqs: { node: true, npm: true }, warnings: [], frameworks } as never);
  vi.spyOn(api, "superAgentRouters").mockResolvedValue({
    routers: [], mcp_servers: [],
    frameworks: frameworks.map((item) => ({ runtime_id: item.spec.kind, can_route: true, mcp_servers: false, default_approval_mode: "auto" })),
  });
  vi.spyOn(api, "frameworkRuntimeSettings").mockImplementation(async (kind) => ({
    kind, defaults: { model: `${kind}-default` }, capabilities: { models: [{ value: `${kind}-default` }, { value: `${kind}-mini` }] },
  }) as never);
  vi.spyOn(libraryAPI, "get").mockResolvedValue({ dir: "", instructions_path: "", instructions: "", memory: [{ file: "a.md", title: "A", bytes: 1 }, { file: "b.md", title: "B", bytes: 1 }], frameworks: [], following: false });
  const saveRouter = vi.spyOn(api, "saveSuperAgentRouter").mockImplementation(async (router) => ({ ...router, id: "sar_new", used_by: [] }));
  const save = vi.spyOn(api, "saveSuperAgent").mockImplementation(async (agent) => {
    const made = { ...agent, id: "sa_new" };
    saved.push(made);
    return made;
  });
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  await act(async () => root!.render(<I18nProvider language="en"><AgentsPanel createRequested /></I18nProvider>));
  return { save, saveRouter };
}

const dialog = () => container.querySelector<HTMLElement>('[role="dialog"]')!;
const button = (text: string) => [...dialog().querySelectorAll<HTMLButtonElement>("button")].find((item) => item.textContent?.trim() === text)!;
const click = (element: HTMLElement) => act(async () => element.click());
const type = (element: HTMLInputElement | HTMLTextAreaElement, value: string) => act(async () => {
  Object.getOwnPropertyDescriptor(Object.getPrototypeOf(element), "value")!.set!.call(element, value);
  element.dispatchEvent(new Event("input", { bubbles: true }));
});
const nameInput = () => dialog().querySelector<HTMLInputElement>('input[placeholder="e.g. Frontend on-call"]')!;

it("creates an agent from the default template in one click, and opens its chat", async () => {
  const { save, saveRouter } = await open();
  expect(dialog().getAttribute("aria-labelledby")).toBe("agent-setup-title");
  expect(dialog().querySelector('[role="radio"][aria-checked="true"]')?.textContent).toContain("General assistant");
  expect(nameInput().value).toBe("Assistant");
  await vi.waitFor(() => expect(button("Create now").disabled).toBe(false));
  await click(button("Create now"));
  await vi.waitFor(() => expect(save).toHaveBeenCalled());
  expect(saveRouter.mock.calls[0][0]).toMatchObject({ runtime_id: "codex", name: "Assistant router", approval_mode: "auto", model: "" });
  expect(save.mock.calls[0][0]).toMatchObject({
    name: "Assistant", router_agent_id: "sar_new", auto_workers: true, worker_runtimes: ["codex"],
    auto_worker_approval_mode: "", max_concurrency: 2, sources: [], enabled: true,
  });
  expect(save.mock.calls[0][0].router_prompt).toContain("Answer simple questions yourself.");
  expect(save.mock.calls[0][0]).not.toHaveProperty("shared_memory", "off");
  // The form gives way to the new agent's chat.
  await vi.waitFor(() => expect(container.querySelector("[data-chat]")?.textContent).toBe("sa_new"));
  expect(container.querySelector("#agent-setup-title")).toBeNull();
  expect(container.querySelector("#agent-work-title")?.textContent).toBe("Assistant");
});

it("walks through the steps: template, models, folders, rules", async () => {
  const { save, saveRouter } = await open();
  await vi.waitFor(() => expect(button("Create now").disabled).toBe(false));

  // A template renames an agent the person has not named, and brings rules.
  await click([...dialog().querySelectorAll<HTMLButtonElement>('[role="radio"]')].find((item) => item.textContent?.includes("Software team"))!);
  expect(nameInput().value).toBe("Dev team");
  await type(nameInput(), "Web crew");
  await click(button("Next"));

  // Models: the main agent moves to Claude Code, and workers follow it until
  // they are chosen by hand.
  expect(dialog().querySelector("h3")?.textContent).toBe("Which AI models should it use?");
  const routerChoices = () => [...dialog().querySelectorAll<HTMLButtonElement>('.agent-setup-frameworks [role="radio"]')];
  expect(routerChoices().map((item) => item.getAttribute("aria-checked"))).toEqual(["true", "false"]);
  await click(routerChoices()[1]);
  const workerToggle = (kind: number) => dialog().querySelectorAll<HTMLInputElement>(".agent-setup-worker-toggle input")[kind];
  expect([workerToggle(0).checked, workerToggle(1).checked]).toEqual([false, true]);
  await click(workerToggle(0));
  expect(dialog().querySelectorAll(".agent-setup-worker")).toHaveLength(2);
  // A model added to a framework is one it lists and is ready to use.
  const codex = dialog().querySelector<HTMLElement>('.agent-setup-worker[data-runtime="codex"]')!;
  await vi.waitFor(() => expect(codex.textContent).toContain("codex-default"));
  await click([...codex.querySelectorAll<HTMLButtonElement>("button")].find((item) => item.textContent?.trim() === "Add a model")!);
  const use = dialog().querySelector<HTMLSelectElement>('select[aria-label="Use it for"]')!;
  await act(async () => {
    use.value = "fast";
    use.dispatchEvent(new Event("change", { bubbles: true }));
  });
  expect(dialog().textContent).toContain("The main agent can use every model listed here");
  await click(button("Next"));

  // Folders: the automatic one is there; a folder of the person's own must be
  // named before the agent can be created.
  expect(dialog().textContent).toContain("A new folder for each task");
  await click(button("Add a folder"));
  expect(button("Create now").disabled).toBe(true);
  expect(dialog().querySelector(".agent-setup-needed")?.textContent).toBe("Choose a folder for each one you added, or remove it.");
  await type([...dialog().querySelectorAll("input")].find((item) => item.placeholder.includes("my-repo"))!, "~/code/web");
  await click(button("Next"));

  // Rules and extras: shared memory off, three tasks at once from the template.
  expect(dialog().querySelector<HTMLTextAreaElement>('textarea[aria-label="Routing rules"]')!.value).toContain("Never push, merge or deploy");
  expect(dialog().textContent).toContain("2 topics in the shared library now.");
  const shared = [...dialog().querySelectorAll<HTMLLabelElement>(".agent-setup-switch")].find((item) => item.textContent?.includes("Use the shared memory"))!;
  await click(shared.querySelector("input")!);
  expect(dialog().querySelector(".agent-setup-summary")?.textContent).toContain("Codex (2 models)");
  await click(button("Create agent"));
  await vi.waitFor(() => expect(save).toHaveBeenCalled());
  expect(saveRouter.mock.calls[0][0]).toMatchObject({ runtime_id: "claude", name: "Web crew router" });
  expect(save.mock.calls[0][0]).toMatchObject({
    name: "Web crew", max_concurrency: 3, shared_memory: "off", worker_runtimes: ["claude", "codex"],
    worker_profiles: [{ id: "codex-mini", runtime_id: "codex", model: "codex-mini", use: "Simple, well-defined work: translation, lookups, small edits, routine operations" }],
    worker_machines: [{ host_id: "", dir: "~/code/web" }],
  });
});

it("keeps what was chosen when moving to Advanced Setup, and opens there next time", async () => {
  const { save } = await open();
  await vi.waitFor(() => expect(button("Create now").disabled).toBe(false));
  await type(nameInput(), "Ops");
  await click(button("Advanced"));
  expect(dialog().getAttribute("aria-labelledby")).toBe("super-agent-drawer-title");
  expect(localStorage.getItem("agentmux:agent-setup-mode")).toBe("advanced");
  expect(nameInput().value).toBe("Ops");
  expect(dialog().querySelector<HTMLTextAreaElement>("textarea")!.value).toContain("Answer simple questions yourself.");
  await vi.waitFor(() => expect(button("Save").disabled).toBe(false));
  await click(button("Save"));
  await vi.waitFor(() => expect(save).toHaveBeenCalled());
  expect(save.mock.calls[0][0]).toMatchObject({ name: "Ops", router_agent_id: "sar_new", worker_runtimes: ["codex"] });
  // The full form leaves the agent's chat closed, as before.
  await vi.waitFor(() => expect(container.querySelector('[role="dialog"]')).toBeNull());
});

it("says what is missing when no framework is installed", async () => {
  await open([]);
  await vi.waitFor(() => expect(dialog().textContent).toContain("This machine has no AI framework yet"));
  expect(button("Create now").disabled).toBe(true);
  await click(button("Install a framework"));
  expect(window.location.hash).toBe("#frameworks");
  expect(container.querySelector('[role="dialog"]')).toBeNull();
});

it("moves the new agent to another machine and keeps what was written", async () => {
  await open(undefined, [localMachine, { id: "dev_1", name: "mini", kind: "link", trusted: true, online: true }]);
  await vi.waitFor(() => expect(button("Create now").disabled).toBe(false));
  await click([...dialog().querySelectorAll<HTMLButtonElement>('[role="radio"]')].find((item) => item.textContent?.includes("Research & writing"))!);
  await type(nameInput(), "Scout");
  const machine = () => dialog().querySelector<HTMLSelectElement>('select[aria-label="Machine"]')!;
  expect([...machine().options].map((option) => option.value)).toEqual(["local", "dev_1"]);
  await act(async () => {
    machine().value = "dev_1";
    machine().dispatchEvent(new Event("change", { bubbles: true }));
  });
  // The form asks that machine for its frameworks, and starts again on them.
  await vi.waitFor(() => expect(vi.mocked(api.superAgentRouters).mock.calls.length).toBeGreaterThan(1));
  expect(activeMachineScope()).toBe("dev_1");
  expect(machine().value).toBe("dev_1");
  expect(nameInput().value).toBe("Scout");
  expect(dialog().querySelector('[role="radio"][aria-checked="true"]')?.textContent).toContain("Research & writing");
  await vi.waitFor(() => expect(button("Create now").disabled).toBe(false));
  await click([...dialog().querySelectorAll<HTMLButtonElement>(".agent-setup-steps button")].find((item) => item.textContent?.includes("Rules & extras"))!);
  expect(dialog().querySelector<HTMLTextAreaElement>('textarea[aria-label="Routing rules"]')!.value).toContain("Give a source for every fact");
  // The shared memory is listed for this machine only.
  expect(dialog().textContent).toContain("Notes kept in the shared library.");
});
