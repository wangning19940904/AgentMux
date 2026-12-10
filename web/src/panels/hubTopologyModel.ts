import type { FleetView, HubBackupView, HubReplicationInfo, RemoteHost } from "../api";
import { fleetOnlyMachines, linkPresence } from "./remoteHostModel";

// How the hubs this machine knows about are arranged:
// - "single": one hub, nothing keeps a copy of it.
// - "relay": two hubs behind a relay that holds the lease ([hub] lease_secret;
//   `amux hub standby <device-id>` lets one follow).
// - "pair": a backup Hub pair set up from the Devices page: an SSH server
//   leads, this computer follows (server/hub_backup.go).
// - "node": this machine is not a hub; it reports to one.
export type HubTopologyMode = "single" | "relay" | "pair" | "node";

// The state of one hub in the picture:
// - "ok": serving (primary) or caught up (standby);
// - "syncing": a standby still loading or behind;
// - "fenced": a primary whose lease lapsed, refusing writes;
// - "isolated": a follower serving on its own while the lead is out of reach;
// - "offline": known but not heard from lately;
// - "unknown": named, but this machine cannot see its state.
export type HubState = "ok" | "syncing" | "fenced" | "isolated" | "offline" | "unknown";

export interface HubTopologyHub {
  id: string;
  name: string;
  // This machine.
  here: boolean;
  state: HubState;
  appliedSeq?: number;
  // How many logged changes the standby still has to apply.
  lag?: number;
  lastSync?: string;
  error?: string;
}

export interface HubTopologyNode {
  id: string;
  name: string;
  here: boolean;
  // undefined where this machine cannot tell.
  online?: boolean;
  via: "link" | "passive" | "ssh";
}

export interface HubTopology {
  mode: HubTopologyMode;
  epoch?: number;
  headSeq?: number;
  primary: HubTopologyHub;
  standbys: HubTopologyHub[];
  nodes: HubTopologyNode[];
}

export interface HubTopologyInput {
  replication: HubReplicationInfo | null;
  backup: HubBackupView | null;
  localName: string;
  hosts: RemoteHost[];
  fleet: FleetView | null;
  // Fallback name for a primary this machine knows only as "the hub".
  hubName: string;
}

function lagOf(head: number | undefined, applied: number | undefined): number | undefined {
  if (typeof head !== "number" || typeof applied !== "number" || head <= 0) return undefined;
  return Math.max(0, head - applied);
}

// buildHubTopology works out, from what the Devices page already loads, which
// hub is the primary, which keep a copy of it, and which machines report to it.
export function buildHubTopology(input: HubTopologyInput): HubTopology {
  const { replication, backup, localName, hosts, fleet, hubName } = input;
  const status = replication?.status;
  const machines = [
    ...hosts.map((host) => ({
      id: host.id,
      name: host.name,
      hubRole: host.hub_role,
      online: linkPresence(host, fleet)?.online ?? host.online,
      via: (host.kind === "link" ? (host.link_mode === "passive" ? "passive" : "link") : "ssh") as HubTopologyNode["via"],
    })),
    ...fleetOnlyMachines(hosts, fleet).map((machine) => ({
      id: machine.id,
      name: machine.name,
      hubRole: machine.hub_role,
      online: machine.online as boolean | undefined,
      via: "link" as const,
    })),
  ];
  const used = new Set<string>();
  const nodesExcept = (extra: HubTopologyNode[] = []): HubTopologyNode[] => [
    ...extra,
    ...machines
      .filter((machine) => !used.has(machine.id))
      .map((machine) => ({ id: machine.id, name: machine.name, here: false, online: machine.online, via: machine.via })),
  ];
  const localHub = (state: HubState): HubTopologyHub => ({ id: "local", name: localName, here: true, state });

  // A backup Hub pair: the SSH server leads, this computer follows.
  if (backup?.mode === "lead") {
    const head = status?.head_seq;
    const standbys = (backup.followers ?? []).map((follower): HubTopologyHub => {
      used.add(follower.device_id);
      return {
        id: follower.device_id,
        name: follower.name || follower.device_id,
        here: false,
        state: typeof follower.applied_seq === "number" ? "ok" : "offline",
        appliedSeq: follower.applied_seq,
        lag: lagOf(head, follower.applied_seq),
        lastSync: follower.last_seen_at,
      };
    });
    return { mode: "pair", epoch: status?.epoch, headSeq: head, primary: localHub("ok"), standbys, nodes: nodesExcept() };
  }
  if (backup?.mode === "follow") {
    const follower = backup.status?.follower;
    const isolated = Boolean(backup.status?.isolated);
    const lead = machines.find((machine) => machine.id === backup.host_id || machine.name === backup.host_name);
    if (lead) used.add(lead.id);
    const synced = Boolean(backup.linked) && backup.status?.role === "standby" && Boolean(follower?.last_sync);
    return {
      mode: "pair",
      epoch: backup.status?.epoch,
      headSeq: follower?.primary_head,
      primary: {
        id: lead?.id ?? backup.host_id ?? "lead",
        name: backup.host_name || lead?.name || hubName,
        here: false,
        state: isolated ? "offline" : backup.linked ? "ok" : "unknown",
      },
      standbys: [{
        ...localHub(isolated ? "isolated" : synced ? "ok" : "syncing"),
        appliedSeq: follower?.applied_seq,
        lag: lagOf(follower?.primary_head, follower?.applied_seq),
        lastSync: follower?.last_sync,
        error: follower?.last_error,
      }],
      nodes: nodesExcept(),
    };
  }

  // Two hubs behind a relay. The lease mode reports no mode of its own.
  if (replication?.enabled && !status?.mode) {
    if (status?.role === "standby") {
      const primary = machines.find((machine) => machine.hubRole === "hub");
      if (primary) used.add(primary.id);
      const follower = status.follower;
      return {
        mode: "relay",
        epoch: status.epoch,
        headSeq: follower?.primary_head,
        primary: {
          id: primary?.id ?? "hub",
          name: primary?.name ?? hubName,
          here: false,
          state: primary?.online === false ? "offline" : primary ? "ok" : "unknown",
        },
        standbys: [{
          ...localHub(follower?.last_sync ? "ok" : "syncing"),
          appliedSeq: follower?.applied_seq ?? status.applied_seq,
          lag: lagOf(follower?.primary_head, follower?.applied_seq ?? status.applied_seq),
          lastSync: follower?.last_sync,
          error: follower?.last_error,
        }],
        nodes: nodesExcept(),
      };
    }
    const head = status?.head_seq;
    const acked = replication.standbys ?? {};
    const standbyIDs = new Set([
      ...machines.filter((machine) => machine.hubRole === "standby").map((machine) => machine.id),
      ...Object.keys(acked),
    ]);
    const standbys = [...standbyIDs].map((id): HubTopologyHub => {
      used.add(id);
      const machine = machines.find((item) => item.id === id);
      const applied = acked[id];
      return {
        id,
        name: machine?.name ?? id,
        here: false,
        // The primary lists a standby as active only while it keeps asking
        // for changes.
        state: typeof applied === "number" ? "ok" : machine?.online === false ? "offline" : "syncing",
        appliedSeq: applied,
        lag: lagOf(head, applied),
      };
    });
    return {
      mode: "relay",
      epoch: status?.epoch,
      headSeq: head,
      primary: localHub(status?.role === "fenced" ? "fenced" : "ok"),
      standbys,
      nodes: nodesExcept(),
    };
  }

  if (replication?.hub || replication?.enabled) {
    return { mode: "single", primary: localHub("ok"), standbys: [], nodes: nodesExcept() };
  }

  // This machine reports to a hub somewhere else.
  const hub = machines.find((machine) => machine.hubRole === "hub");
  if (hub) used.add(hub.id);
  const standbys = machines
    .filter((machine) => machine.hubRole === "standby")
    .map((machine): HubTopologyHub => {
      used.add(machine.id);
      return { id: machine.id, name: machine.name, here: false, state: machine.online === false ? "offline" : "unknown" };
    });
  return {
    mode: "node",
    primary: { id: hub?.id ?? "hub", name: hub?.name ?? hubName, here: false, state: hub?.online === false ? "offline" : "unknown" },
    standbys,
    nodes: nodesExcept([{ id: "local", name: localName, here: true, online: true, via: "link" }]),
  };
}
