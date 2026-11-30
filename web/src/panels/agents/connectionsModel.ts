import type { AgentInstance, Channel, SuperAgent, Trigger } from "../../api";
import { agentChannels, boundChannelsForAgent, resourceTargetID } from "./agentUtils";

// An agent's channels, scheduled tasks, webhooks and meetings open from its
// row on the Agents page. Event actions and event subscriptions belong to no
// agent; they have the Events page.

export const CONNECTION_SECTIONS = ["channels", "schedules", "triggers", "meetings"] as const;
export type ConnectionSection = typeof CONNECTION_SECTIONS[number];

export function isConnectionSection(value: string): value is ConnectionSection {
  return (CONNECTION_SECTIONS as ReadonlyArray<string>).includes(value);
}

// AgentSubject is one row of the Agents page: an Agent row, its agent, or
// both. A routed agent has no row of its own and answers with its router.
export type AgentSubject = { row?: AgentInstance; agent?: SuperAgent };

export function subjectTargetID(subject: AgentSubject): string {
  return resourceTargetID(subject.row ?? subject.agent ?? {});
}

export function subjectName(subject: AgentSubject): string {
  return subject.row?.name ?? subject.agent?.name ?? "";
}

// subjectAgentIDs are the Agent ids channels and triggers name when they
// belong to this row: the row's own id and its agent's router.
export function subjectAgentIDs(subject: AgentSubject): string[] {
  return [...new Set([subject.row?.id, subject.agent?.router_agent_id].filter((id): id is string => Boolean(id)))];
}

// subjectBindingID is the Agent id a new channel or trigger made from this
// row is given.
export function subjectBindingID(subject: AgentSubject): string {
  return subject.row?.id || subject.agent?.router_agent_id || "";
}

export function subjectChannels(subject: AgentSubject, channels: Channel[]): Channel[] {
  return agentChannels(subject.agent, channels, subject.row ? boundChannelsForAgent(subject.row, channels) : []);
}

// triggerAgentID is the Agent a trigger runs: its own, or else its output
// channel's ("Use the channel's agent").
function triggerAgentID(trigger: Trigger, channels: Channel[]): string {
  if (trigger.agent_id) return trigger.agent_id;
  if (!trigger.channel_id) return "";
  const targetID = resourceTargetID(trigger);
  return channels.find((channel) => channel.id === trigger.channel_id && resourceTargetID(channel) === targetID)?.agent_id ?? "";
}

// subjectTriggers are the scheduled tasks and webhooks that run this row's
// agent. Event actions run no agent.
export function subjectTriggers(subject: AgentSubject, triggers: Trigger[], channels: Channel[]): Trigger[] {
  const targetID = subjectTargetID(subject);
  const ids = new Set(subjectAgentIDs(subject));
  return triggers.filter((trigger) => trigger.kind !== "event"
    && resourceTargetID(trigger) === targetID
    && ids.has(triggerAgentID(trigger, channels)));
}

const itemKey = (item: { id: string; target_id?: string }) => `${resourceTargetID(item)}::${item.id}`;

// unassignedConnections are the channels and agent triggers that no row of
// the Agents page owns, such as a channel saved without an agent or bound to
// an agent since deleted. They are listed apart so they can be given one.
export function unassignedConnections(
  subjects: AgentSubject[],
  channels: Channel[],
  triggers: Trigger[],
): { channels: Channel[]; triggers: Trigger[] } {
  const ownedChannels = new Set(subjects.flatMap((subject) => subjectChannels(subject, channels)).map(itemKey));
  const ownedTriggers = new Set(subjects.flatMap((subject) => subjectTriggers(subject, triggers, channels)).map(itemKey));
  return {
    channels: channels.filter((channel) => !ownedChannels.has(itemKey(channel))),
    triggers: triggers.filter((trigger) => trigger.kind !== "event" && !ownedTriggers.has(itemKey(trigger))),
  };
}
