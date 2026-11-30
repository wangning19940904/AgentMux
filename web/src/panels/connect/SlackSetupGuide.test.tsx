// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import type { Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "../../api";
import { I18nProvider } from "../../i18n";
import { SlackSetupGuide } from "./SlackSetupGuide";
import { SLACK_BOT_EVENTS, SLACK_BOT_SCOPES, buildSlackAppManifest, slackCreateAppURL } from "./slackManifest";

let container: HTMLDivElement;
let root: Root | null;

beforeEach(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  container = document.createElement("div");
  document.body.appendChild(container);
  root = createRoot(container);
});

afterEach(() => {
  act(() => root?.unmount());
  root = null;
  container.remove();
  vi.restoreAllMocks();
});

describe("Slack App Manifest builder", () => {
  it("includes Socket Mode, Interactivity, Events, Messages Tab, scopes, and /amux by default", () => {
    const manifest = buildSlackAppManifest({ name: "My Coder Bot" });
    expect(manifest.display_information.name).toBe("My Coder Bot");
    expect(manifest.settings.socket_mode_enabled).toBe(true);
    expect(manifest.settings.interactivity.is_enabled).toBe(true);
    expect(manifest.features.app_home.messages_tab_enabled).toBe(true);
    expect(manifest.features.app_home.messages_tab_read_only_enabled).toBe(false);
    expect(manifest.settings.event_subscriptions.bot_events).toEqual([...SLACK_BOT_EVENTS]);
    expect(manifest.oauth_config.scopes.bot).toEqual([...SLACK_BOT_SCOPES, "commands"]);
    expect(manifest.features.slash_commands?.[0].command).toBe("/amux");

    const url = slackCreateAppURL({ name: "AgentMux", includeSlashCommand: false });
    expect(url.startsWith("https://api.slack.com/apps?new_app=1&manifest_json=")).toBe(true);
    const decoded = JSON.parse(decodeURIComponent(url.split("manifest_json=")[1]));
    expect(decoded.features.slash_commands).toBeUndefined();
    expect(decoded.oauth_config.scopes.bot).not.toContain("commands");
  });
});

describe("SlackSetupGuide", () => {
  it("verifies tokens, auto-fills empty channel name, and surfaces missing scopes", async () => {
    vi.spyOn(api, "verifySlackSetup").mockResolvedValue({
      ok: true,
      bot_ok: true,
      socket_ok: true,
      bot_name: "AgentMux",
      team: "AniChikage",
      missing_scopes: ["files:read"],
    });
    const onFillName = vi.fn();
    await act(async () => {
      root!.render(
        <I18nProvider language="en">
          <SlackSetupGuide
            draft={{ type: "slack", name: "", config: { bot_token: "xoxb-123", app_token: "xapp-123" } }}
            onFillName={onFillName}
          />
        </I18nProvider>,
      );
    });
    const verifyBtn = Array.from(container.querySelectorAll("button")).find((btn) =>
      btn.textContent?.includes("Verify connection"),
    );
    expect(verifyBtn).toBeDefined();
    await act(async () => {
      verifyBtn!.click();
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(api.verifySlackSetup).toHaveBeenCalledWith(
      {
        channel_id: undefined,
        bot_token: "xoxb-123",
        app_token: "xapp-123",
      },
      undefined,
    );
    expect(onFillName).toHaveBeenCalledWith("AgentMux (AniChikage)");
    expect(container.textContent).toContain("Connected · AgentMux (AniChikage) · Socket Mode ready");
    expect(container.textContent).toContain("files:read");
  });

  it("forwards draft.target_id when verifying a saved remote channel", async () => {
    vi.spyOn(api, "verifySlackSetup").mockResolvedValue({
      ok: true,
      bot_ok: true,
      socket_ok: true,
      bot_name: "RemoteBot",
      team: "Acme",
    });
    await act(async () => {
      root!.render(
        <I18nProvider language="en">
          <SlackSetupGuide
            draft={{
              id: "ch-remote",
              target_id: "ssh-1",
              type: "slack",
              name: "Remote Slack",
              config: { bot_token: "<redacted>", app_token: "<redacted>" },
            }}
          />
        </I18nProvider>,
      );
    });
    const verifyBtn = Array.from(container.querySelectorAll("button")).find((btn) =>
      btn.textContent?.includes("Verify connection"),
    );
    expect(verifyBtn).toBeDefined();
    await act(async () => {
      verifyBtn!.click();
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(api.verifySlackSetup).toHaveBeenCalledWith(
      {
        channel_id: "ch-remote",
        bot_token: "<redacted>",
        app_token: "<redacted>",
      },
      "ssh-1",
    );
  });
});
