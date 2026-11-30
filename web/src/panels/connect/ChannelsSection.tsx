import { Plus } from "lucide-react";
import { useState } from "react";
import { Channel, api } from "../../api";
import { useI18n } from "../../i18n";
import { useAsync } from "../../useAsync";
import { targetKey } from "../../components/TargetBadge";
import {
  CHANNEL_FIELDS,
  EMPTY_CHANNEL,
  defaultChannelConfig,
  preferredDefaultPlatform,
} from "./connectShared";
import { ChannelCard } from "./ChannelCard";
import { ChannelEditor } from "./ChannelEditor";

// ChannelsSection lists channels with their editor and actions. On an
// agent's page it lists that agent's channels, and a new channel starts
// bound to the agent on its machine (newChannel); without newChannel no
// channel can be made here.
export function ChannelsSection({
  channels,
  loading,
  agents,
  newChannel,
  emptyLabel,
  onChanged,
}: {
  channels: Channel[];
  loading: boolean;
  // The agents a channel may be bound to.
  agents: Array<{ id: string; name: string; runtime_id: string }>;
  newChannel?: Partial<Channel>;
  emptyLabel?: string;
  onChanged: () => Promise<unknown>;
}) {
  const { t } = useI18n();
  const platforms = useAsync(() => api.platforms(), []);
  const [notice, setNotice] = useState("");
  const [noticeError, setNoticeError] = useState(false);
  const [busy, setBusy] = useState("");
  const [draft, setDraft] = useState<Partial<Channel> | null>(null);
  const platformOptions = platforms.data ?? [];

  const unhealthy = channels.filter(
    (channel) => channel.enabled && ["reconnecting", "degraded", "error"].includes(channel.state ?? ""),
  );

  async function run(action: string, fn: () => Promise<unknown>, doneMessage: string) {
    setBusy(action);
    setNotice("");
    setNoticeError(false);
    try {
      await fn();
      if (doneMessage) setNotice(doneMessage);
      await onChanged();
    } catch (err) {
      setNotice(err instanceof Error ? err.message : String(err));
      setNoticeError(true);
    } finally {
      setBusy("");
    }
  }

  const save = (next: Partial<Channel>) =>
    run("save-channel", async () => {
      await api.upsertChannel(next);
      setDraft(null);
    }, t("connect.channelSaved"));

  return (
    <div className="page-stack connect-page">
      {notice && <div className={`session-notice${noticeError ? " error" : ""}`} role={noticeError ? "alert" : "status"}>{notice}</div>}

      {unhealthy.length > 0 && (
        <div className="session-notice error channel-health-alert" role="alert">
          <strong>{t("connect.healthAlertTitle")}</strong>
          <span>
            {unhealthy.map((channel) => channel.bot_name || channel.name).join(", ")} · {t("connect.healthAlertHint")}
          </span>
        </div>
      )}

      <div className="surface">
        <div className="surface-header">
          <div>
            <h2>{t("connect.channelsList")}</h2>
          </div>
          {newChannel && (
            <button
              className="action"
              onClick={() => {
                const type = preferredDefaultPlatform(platformOptions);
                setDraft({ ...EMPTY_CHANNEL, ...newChannel, type, config: defaultChannelConfig(type) });
              }}
            >
              <Plus size={16} />
              {t("connect.newChannel")}
            </button>
          )}
        </div>
        <div className="surface-body agent-mini-list">
          {draft && (
            <ChannelEditor
              draft={draft}
              setDraft={setDraft}
              platforms={platformOptions.length > 0 ? platformOptions : Object.keys(CHANNEL_FIELDS)}
              agents={agents}
              busy={busy === "save-channel"}
              onSave={() => draft && save(draft)}
              onAutoSave={(next) => save(next)}
              onCancel={() => setDraft(null)}
            />
          )}
          {loading && channels.length === 0 && <div className="empty-state">{t("common.loading")}</div>}
          {!loading && channels.length === 0 && !draft && (
            <div className="empty-state">{emptyLabel ?? t("connect.noChannels")}</div>
          )}
          {channels.map((ch) => (
            <ChannelCard
              key={targetKey(ch.target_id, ch.id)}
              channel={ch}
              busy={busy}
              onEdit={() => setDraft({ ...ch, config: { ...(ch.config ?? {}) } })}
              onToggle={() =>
                run(`toggle-${ch.id}`, () => api.upsertChannel({ ...ch, enabled: !ch.enabled }), "")
              }
              onRestart={() => run(`restart-${ch.id}`, () => api.restartChannel(ch.id, ch.target_id), t("connect.channelRestarted"))}
              onDelete={() => run(`delete-${ch.id}`, () => api.deleteChannel(ch.id, ch.target_id), t("connect.channelDeleted"))}
            />
          ))}
        </div>
        {!loading && channels.length > 0 && (
          <div className="surface-footer connect-list-count">
            {t("connect.channelCount", { count: channels.length })}
          </div>
        )}
      </div>
    </div>
  );
}
