import { describe, expect, it } from "vitest";
import type { AgentInstance, Channel, SuperAgent, Trigger } from "../../api";
import { newAgent } from "./agentUtils";
import { subjectBindingID, subjectChannels, subjectTriggers, unassignedConnections, type AgentSubject } from "./connectionsModel";

const row: AgentInstance = { ...newAgent(["codex"]), id: "ning", name: "Ning", target_id: "macmini" };
const routed: SuperAgent = { id: "sa_ops", name: "Ops", router_agent_id: "sar_ops", max_concurrency: 1, workers: [], sources: [], enabled: true, target_id: "macmini" } as SuperAgent;
const channel = (id: string, agentID: string, targetID = "macmini"): Channel => ({ id, name: id, type: "feishu", enabled: true, agent_id: agentID, target_id: targetID });
const trigger = (id: string, kind: string, fields: Partial<Trigger> = {}): Trigger => ({ id, name: id, kind, enabled: true, target_id: "macmini", ...fields });

const channels = [
  channel("ning-bot", "ning"),
  channel("ops-bot", "sar_ops"),
  channel("loose-bot", ""),
  // The same id on another machine is another channel.
  channel("ning-bot", "ning", "home"),
];
const triggers = [
  trigger("nightly", "cron", { agent_id: "ning" }),
  trigger("hook", "webhook", { channel_id: "ning-bot" }),
  trigger("ops-cron", "cron", { agent_id: "sar_ops" }),
  trigger("notify", "event", { channel_id: "ning-bot" }),
  trigger("gone", "cron", { agent_id: "deleted" }),
];
const ningSubject: AgentSubject = { row };
const opsSubject: AgentSubject = { agent: routed };

describe("an agent's channels and automation", () => {
  it("are the channels bound to its row or its router, on its machine", () => {
    expect(subjectChannels(ningSubject, channels).map((item) => `${item.target_id}/${item.id}`)).toEqual(["macmini/ning-bot"]);
    expect(subjectChannels(opsSubject, channels).map((item) => item.id)).toEqual(["ops-bot"]);
  });

  it("are the scheduled tasks and webhooks that run it, by their own agent or their channel's", () => {
    expect(subjectTriggers(ningSubject, triggers, channels).map((item) => item.id)).toEqual(["nightly", "hook"]);
    expect(subjectTriggers(opsSubject, triggers, channels).map((item) => item.id)).toEqual(["ops-cron"]);
  });

  it("start new channels and triggers bound to the agent that answers", () => {
    expect(subjectBindingID(ningSubject)).toBe("ning");
    expect(subjectBindingID(opsSubject)).toBe("sar_ops");
  });

  it("leave what no agent owns to be reviewed, but not event actions", () => {
    const loose = unassignedConnections([ningSubject, opsSubject], channels, triggers);
    expect(loose.channels.map((item) => `${item.target_id}/${item.id}`)).toEqual(["macmini/loose-bot", "home/ning-bot"]);
    expect(loose.triggers.map((item) => item.id)).toEqual(["gone"]);
  });
});
