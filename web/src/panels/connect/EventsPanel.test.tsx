// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { I18nProvider } from "../../i18n";
import { EventsPanel } from "./EventsPanel";

vi.mock("../../api", () => ({
  fleetMode: () => true,
  api: {
    triggers: vi.fn(async () => [
      { id: "hook", name: "Deploy hook", kind: "webhook", enabled: true, hook_path: "/hooks/deploy" },
      { id: "notify", name: "Notify on done", kind: "event", enabled: true, event: "task.completed", action_type: "shell" },
      { id: "nightly", name: "Nightly", kind: "cron", enabled: true, cron_expr: "0 3 * * *" },
    ]),
    channels: vi.fn(async () => []),
  },
}));
vi.mock("./EventSubscriptionsPanel", () => ({
  EventSubscriptionsSection: () => <section data-testid="subscriptions" />,
}));

let root: Root | undefined;
let container: HTMLDivElement;

beforeEach(async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  await act(async () => root!.render(<I18nProvider language="en"><EventsPanel /></I18nProvider>));
});

afterEach(async () => {
  if (root) await act(async () => root?.unmount());
  root = undefined;
  vi.unstubAllGlobals();
  vi.clearAllMocks();
  document.body.replaceChildren();
});

it("lists event actions and event subscriptions, which run no agent", () => {
  expect(container.textContent).toContain("Notify on done");
  expect(container.querySelector('[data-testid="subscriptions"]')).not.toBeNull();
});

it("leaves webhooks and scheduled tasks to the agents they run", () => {
  expect(container.textContent).not.toContain("Deploy hook");
  expect(container.textContent).not.toContain("Nightly");
});
