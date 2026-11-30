export interface SlackManifestOptions {
  name?: string;
  includeSlashCommand?: boolean;
}

export const SLACK_BOT_SCOPES = [
  "app_mentions:read",
  "channels:history",
  "channels:read",
  "chat:write",
  "files:read",
  "files:write",
  "groups:history",
  "groups:read",
  "groups:write",
  "im:history",
  "im:read",
  "mpim:history",
  "reactions:read",
  "reactions:write",
  "users:read",
] as const;

export const SLACK_BOT_EVENTS = [
  "app_mention",
  "message.im",
  "message.channels",
  "message.groups",
  "message.mpim",
] as const;

export function buildSlackAppManifest(options: SlackManifestOptions = {}) {
  const includeSlashCommand = options.includeSlashCommand !== false;
  const rawName = (options.name ?? "").trim();
  const displayName = (rawName || "AgentMux").slice(0, 35);
  const scopes: string[] = [...SLACK_BOT_SCOPES];
  if (includeSlashCommand) scopes.push("commands");

  return {
    display_information: {
      name: displayName,
      description: "Chat with local and remote coding agents powered by AgentMux",
      background_color: "#1f2937",
    },
    features: {
      app_home: {
        home_tab_enabled: false,
        messages_tab_enabled: true,
        messages_tab_read_only_enabled: false,
      },
      bot_user: {
        display_name: displayName,
        always_online: true,
      },
      ...(includeSlashCommand
        ? {
            slash_commands: [
              {
                command: "/amux",
                description: "Manage AgentMux session (/amux help)",
                usage_hint: "help | model | mode | status | clear",
                should_escape: false,
              },
            ],
          }
        : {}),
    },
    oauth_config: {
      scopes: {
        bot: scopes,
      },
    },
    settings: {
      event_subscriptions: {
        bot_events: [...SLACK_BOT_EVENTS],
      },
      interactivity: {
        is_enabled: true,
      },
      org_deploy_enabled: false,
      socket_mode_enabled: true,
      token_rotation_enabled: false,
    },
  };
}

export function formatSlackManifest(options: SlackManifestOptions = {}): string {
  return JSON.stringify(buildSlackAppManifest(options), null, 2);
}

export function slackCreateAppURL(options: SlackManifestOptions = {}): string {
  const manifestJSON = JSON.stringify(buildSlackAppManifest(options));
  return `https://api.slack.com/apps?new_app=1&manifest_json=${encodeURIComponent(manifestJSON)}`;
}
