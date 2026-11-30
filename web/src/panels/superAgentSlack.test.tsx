// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import type { Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "../api";
import type { Channel, SuperAgentSource } from "../api";
import { I18nProvider } from "../i18n";
import { SourceEditor } from "./superAgentSetup";

let container: HTMLDivElement;
let root: Root | null;

const flush = async (turns = 4) => {
  for (let i = 0; i < turns; i++) await act(async () => { await Promise.resolve(); });
};

beforeEach(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  container = document.createElement("div");
  document.body.appendChild(container);
  root = createRoot(container);
  vi.spyOn(api, "slackChats").mockResolvedValue({
    items: [
      { chat_id: "C_ENG", name: "engineering", bot_in: true },
      { chat_id: "C_OPS", name: "ops", is_private: true, bot_in: false },
    ],
  });
  vi.spyOn(api, "slackMembers").mockResolvedValue({
    items: [{ user_id: "U01ALICE", display_name: "Alice Chen", email: "alice@acme.com", chat_ids: ["C_ENG"] }],
  });
  vi.spyOn(api, "slackUsers").mockResolvedValue([
    { user_id: "U02BOB", display_name: "Bob Wu", email: "bob@acme.com" },
  ]);
  vi.spyOn(api, "slackScopeStatus").mockResolvedValue({
    granted: ["chat:write", "app_mentions:read"],
    missing: ["channels:history"],
    bot_name: "agentmux",
    team: "AniChikage",
  });
});

afterEach(() => {
  act(() => root?.unmount());
  root = null;
  container.remove();
  vi.restoreAllMocks();
});

describe("Slack Super Agent source setup", () => {
  it("loads Slack channels, reports missing scopes, and warns when bot is not in a chosen channel", async () => {
    const slackChannels = [{ id: "sl1", name: "AgentMux Slack", type: "slack", enabled: true }] as Channel[];
    const source: SuperAgentSource = {
      id: "src_slack",
      kind: "slack_message",
      enabled: true,
      allowed_actors: ["U02BOB"],
      config: { channel_id: "sl1", chat_ids: "C_OPS" },
    };
    await act(async () => {
      root!.render(
        <I18nProvider language="en">
          <SourceEditor
            source={source}
            superAgentID="sa_1"
            feishuChannels={[]}
            slackChannels={slackChannels}
            onFeishuChannelCreated={async () => undefined}
            onChange={() => undefined}
            onRemove={() => undefined}
          />
        </I18nProvider>,
      );
    });
    await flush();

    expect(api.slackChats).toHaveBeenCalledWith("sl1");
    expect(api.slackScopeStatus).toHaveBeenCalledWith("sl1");
    expect(api.slackUsers).toHaveBeenCalledWith("sl1", { user_ids: ["U02BOB"] });
    expect(container.textContent).toContain("channels:history");
    expect(container.textContent).toContain("#ops");
    expect(container.textContent).toContain("/invite @AgentMux Slack");
    expect(container.textContent).toContain("Bob Wu");
  });
});
