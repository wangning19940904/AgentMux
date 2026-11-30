import { CalendarClock, Cable, Video, Zap } from "lucide-react";
import { lazy, Suspense, useMemo } from "react";
import type { AgentInstance, Channel, SuperAgent, Trigger } from "../../api";
import { useI18n } from "../../i18n";
import { usePolling } from "../../hooks/usePolling";
import { SlidingSelection } from "../../components/SlidingSelection";
import { targetKey } from "../../components/TargetBadge";
import { AgentTriggerRow } from "../connect/AgentTriggerRow";
import { ChannelsSection } from "../connect/ChannelsSection";
import { TriggerList } from "../connect/TriggerList";
import { CONNECTION_SECTIONS, type ConnectionSection } from "./connectionsModel";
import { resourceTargetID } from "./agentUtils";

const MeetingsPanel = lazy(() => import("../MeetingsPanel").then((module) => ({ default: module.MeetingsPanel })));

const SECTION_ICONS = { channels: Cable, schedules: CalendarClock, triggers: Zap, meetings: Video } as const;
const SECTION_LABELS = { channels: "nav.channels", schedules: "nav.schedules", triggers: "nav.triggers", meetings: "nav.meetings" } as const;

// AgentConnections is one agent's channels, scheduled tasks, webhooks and
// triggers, and meetings, opened from its row on the Agents page. The page
// gives it what belongs to the agent; new channels and triggers start with
// the agent and its machine (binding). Without binding it lists what belongs
// to no agent, to be given one, and makes nothing new.
export function AgentConnections({
  section,
  onSectionChange,
  channels,
  triggers,
  loading,
  machineChannels,
  agentOptions,
  binding,
  superAgent,
  onEditAgent,
  onChanged,
}: {
  section: ConnectionSection;
  onSectionChange: (section: ConnectionSection) => void;
  channels: Channel[];
  triggers: Trigger[];
  loading: boolean;
  // Every channel on the agent's machine, for a trigger's output channel.
  machineChannels: Channel[];
  // The agents a channel or trigger may be given.
  agentOptions: AgentInstance[];
  binding?: { agentID: string; targetID: string };
  // The agent whose own triggers are listed with its webhooks.
  superAgent?: SuperAgent;
  onEditAgent?: () => void;
  onChanged: () => Promise<unknown>;
}) {
  const { t } = useI18n();
  // Channel states change on their own; the list follows them while open.
  usePolling(onChanged, 15_000);
  const sections: ReadonlyArray<ConnectionSection> = binding ? CONNECTION_SECTIONS : CONNECTION_SECTIONS.filter((item) => item !== "meetings");
  const active = sections.includes(section) ? section : sections[0];
  const options = agentOptions.map((agent) => ({ id: agent.id, name: agent.name, runtime_id: agent.runtime_id }));
  const newItem = binding ? { agent_id: binding.agentID, target_id: binding.targetID } : null;
  const meetingChannelKeys = useMemo(
    () => channels.map((channel) => `${resourceTargetID(channel)}::${channel.id}`),
    [channels],
  );
  const sources = superAgent?.sources ?? [];

  return (
    <div className="page-stack agent-connections">
      <SlidingSelection className="segmented agent-connections-tabs" selected={active} role="tablist" aria-label={t("agents.connections.sections")}>
        {sections.map((item) => {
          const Icon = SECTION_ICONS[item];
          return (
            <button key={item} type="button" role="tab" aria-selected={active === item} className={active === item ? "active" : ""} onClick={() => onSectionChange(item)}>
              <Icon size={14} aria-hidden="true" /><span>{t(SECTION_LABELS[item])}</span>
            </button>
          );
        })}
      </SlidingSelection>

      {active === "channels" && (
        <ChannelsSection
          channels={channels}
          loading={loading}
          agents={options}
          newChannel={newItem ?? undefined}
          emptyLabel={binding ? t("agents.connections.noChannels") : t("connect.noChannels")}
          onChanged={onChanged}
        />
      )}

      {active === "schedules" && (
        <TriggerList
          triggers={triggers}
          loading={loading}
          channels={machineChannels}
          agents={options}
          kinds={["cron"]}
          title={t("connect.schedulesList")}
          help={t("connect.schedulesHelp")}
          newLabel={t("connect.newSchedule")}
          emptyLabel={t("connect.noSchedules")}
          newTrigger={newItem}
          onChanged={onChanged}
        />
      )}

      {active === "triggers" && (
        <TriggerList
          triggers={triggers}
          loading={loading}
          channels={machineChannels}
          agents={options}
          kinds={["webhook"]}
          title={t("agents.connections.webhooks")}
          help={t("agents.connections.webhooksHelp")}
          newLabel={t("triggers.newWebhook")}
          emptyLabel={t("agents.connections.noTriggers")}
          newTrigger={newItem}
          onChanged={onChanged}
        >
          {superAgent && sources.length > 0 && (
            <>
              <h3 className="trigger-subheading">{t("agents.connections.agentTriggers")}</h3>
              {sources.map((source) => (
                <AgentTriggerRow
                  key={`${targetKey(superAgent.target_id, superAgent.id)}/${source.id}`}
                  agent={superAgent}
                  source={source}
                  onEdit={onEditAgent}
                />
              ))}
            </>
          )}
        </TriggerList>
      )}

      {active === "meetings" && (
        <Suspense fallback={<div className="empty-state">{t("common.loading")}</div>}>
          <MeetingsPanel channelKeys={meetingChannelKeys} help={t("agents.connections.meetingsHelp")} />
        </Suspense>
      )}
    </div>
  );
}
