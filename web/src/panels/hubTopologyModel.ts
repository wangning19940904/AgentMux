import type { FleetView, HubBackupView, HubFrontBackend, HubFrontView, HubReplicationInfo, RemoteHost } from "../api";
import { fleetOnlyMachines, linkPresence } from "./remoteHostModel";

// How the hubs this machine knows about are arranged:
// - "single": one hub, nothing keeps a copy of it.
// - "relay": two hubs behind a relay that holds the lease ([hub] lease_secret;
//   `amux hub standby <device-id>` lets one follow).
// - "pair": a backup Hub pair set up from the Devices page: an SSH server
//   leads, this computer follows (server/hub_backup.go).
// - "node": this machine is not a hub; it reports to one.
// - "front": the server stays the address everyone uses and passes the
//   traffic on to the primary, one of its machines or itself
//   (server/hub_front.go).
export type HubTopologyMode = "single" | "relay" | "pair" | "node" | "front";

// The state of one hub in the picture:
// - "ok": serving (primary) or caught up (standby);
// - "syncing": a standby still loading or behind;
// - "fenced": a primary whose lease lapsed, refusing writes;
// - "isolated": a follower serving on its own while the lead is out of reach;
// - "offline": known but not heard from lately;
// - "unknown": named, but this machine cannot see its state.
export type HubState = "ok" | "syncing" | "fenced" | "isolated" | "offline" | "unknown";

export interface HubTopologyHub {
  // A machine's device id, or "server" for the front door server's own hub.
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
  // The front door, in mode "front".
  front?: { publicURL?: string; switching?: string; switchError?: string; returnPaused?: boolean; failovers: number };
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
  // The server's front door, where this Console can read it.
  front?: HubFrontView | null;
  // What the front door server is called on the Devices page.
  serverName?: string;
}

function lagOf(head: number | undefined, applied: number | undefined): number | undefined {
  if (typeof head !== "number" || typeof applied !== "number" || head <= 0) return undefined;
  return Math.max(0, head - applied);
}

// buildHubTopology works out, from what the Devices page already loads, which
// hub is the primary, which keep a copy of it, and which machines report to it.
export function buildHubTopology(input: HubTopologyInput): HubTopology {
  const { replication, backup, localName, hosts, fleet, hubName } = input;
  if (input.front?.configured && input.front.door) return buildFrontTopology(input, input.front);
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

function frontHub(id: string, name: string, backend: HubFrontBackend | undefined, primary: HubFrontBackend | undefined, active: boolean): HubTopologyHub {
  const lease = backend?.lease;
  let state: HubState = "unknown";
  if (!backend?.ok) state = "offline";
  else if (lease?.role === "fenced") state = "fenced";
  else if (active) state = "ok";
  else if (lease?.role === "standby") state = backend.caught_up ? "ok" : "syncing";
  const head = primary?.lease?.head_seq;
  return {
    id, name, here: false, state,
    appliedSeq: active ? undefined : lease?.applied_seq,
    lag: active ? undefined : lagOf(head, lease?.applied_seq),
    lastSync: active ? undefined : backend?.last_success,
    error: backend?.last_error,
  };
}

// buildFrontTopology draws a front door pair from the server's own view of
// it, which the server answers whichever hub is the primary.
function buildFrontTopology(input: HubTopologyInput, front: HubFrontView): HubTopology {
  const door = front.door!;
  const backend = (name: string) => door.backends.find((item) => item.name === name);
  const active = door.active || "server";
  const primaryBackend = backend(active);
  const machineID = front.machine_id ?? "machine";
  const server = frontHub("server", input.serverName || input.hubName, backend("server"), primaryBackend, active === "server");
  const machine = frontHub(machineID, front.machine_name || machineID, backend("machine"), primaryBackend, active === "machine");
  const [primary, standby] = active === "machine" ? [machine, server] : [server, machine];
  const hidden = new Set([machineID]);
  const nodes: HubTopologyNode[] = [
    ...input.hosts.filter((host) => !hidden.has(host.id)).map((host) => ({
      id: host.id, name: host.name, here: false,
      online: linkPresence(host, input.fleet)?.online ?? host.online,
      via: (host.kind === "link" ? (host.link_mode === "passive" ? "passive" : "link") : "ssh") as HubTopologyNode["via"],
    })),
    ...fleetOnlyMachines(input.hosts, input.fleet).filter((machine) => !hidden.has(machine.id)).map((machine) => ({
      id: machine.id, name: machine.name, here: false, online: machine.online, via: "link" as const,
    })),
  ];
  return {
    mode: "front",
    epoch: door.epoch,
    headSeq: primaryBackend?.lease?.head_seq,
    primary,
    standbys: [standby],
    nodes,
    front: {
      publicURL: front.public_url, switching: door.switching, switchError: door.last_switch_error,
      returnPaused: door.return_paused, failovers: door.failovers?.length ?? 0,
    },
  };
}

export type HubVerdictTone = "success" | "warning" | "danger" | "neutral";

// HubVerdict is the one line that heads the diagram: whether the Hub would
// survive losing its primary right now, or what stands in the way. key is an
// i18n key under hubTopology.verdict.
export interface HubVerdict {
  tone: HubVerdictTone;
  key: string;
  params: Record<string, string | number>;
}

// hubVerdict reads the worst thing first: a switch under way, a primary that
// cannot serve, then whether any standby could take over.
export function hubVerdict(topology: HubTopology): HubVerdict {
  const { mode, primary, standbys, front } = topology;
  const hub = primary.name;
  if (front?.switching) return { tone: "warning", key: "switching", params: {} };
  if (mode === "node") {
    return primary.state === "offline"
      ? { tone: "warning", key: "nodeHubOffline", params: { hub } }
      : { tone: "neutral", key: "node", params: { hub } };
  }
  const isolated = standbys.find((standby) => standby.state === "isolated");
  if (isolated) return { tone: "warning", key: "isolated", params: { hub, standby: isolated.name } };
  if (primary.state === "fenced") return { tone: "danger", key: "fenced", params: { hub } };
  if (primary.state === "offline") return { tone: "danger", key: "primaryDown", params: { hub } };
  if (standbys.length === 0) return { tone: "warning", key: "unprotected", params: { hub } };
  // Copies stream continuously, so a following standby is often a few
  // changes behind: that still counts as ready. Only one still loading or
  // catching up is not.
  const ready = standbys.find((standby) => standby.state === "ok");
  if (ready) return { tone: "success", key: "protected", params: { hub, standby: ready.name } };
  const catching = standbys.find((standby) => standby.state === "syncing");
  if (catching) {
    return typeof catching.lag === "number" && catching.lag > 0
      ? { tone: "warning", key: "behind", params: { hub, standby: catching.name, count: catching.lag } }
      : { tone: "warning", key: "syncing", params: { hub, standby: catching.name } };
  }
  return { tone: "warning", key: "standbyDown", params: { hub, standby: standbys[0].name } };
}
