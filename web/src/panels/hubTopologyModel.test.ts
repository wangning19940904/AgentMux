import { describe, expect, it } from "vitest";
import type { RemoteHost } from "../api";
import { buildHubTopology } from "./hubTopologyModel";

const link = (id: string, name: string, extra: Partial<RemoteHost> = {}): RemoteHost => ({
  id, name, host: "", port: 0, user: "", remote_addr: "", trusted: true, kind: "link", online: true, ...extra,
});

const base = { backup: null, fleet: null, localName: "this-mac", hubName: "Hub" };

describe("buildHubTopology", () => {
  it("draws a lone hub with its machines and no standby", () => {
    const topology = buildHubTopology({
      ...base,
      replication: { enabled: false, hub: true, name: "this-mac" },
      hosts: [link("dev_a", "ecs_cn"), link("dev_b", "home", { online: false })],
    });
    expect(topology.mode).toBe("single");
    expect(topology.primary).toMatchObject({ name: "this-mac", here: true, state: "ok" });
    expect(topology.standbys).toEqual([]);
    expect(topology.nodes.map((node) => [node.name, node.online])).toEqual([["ecs_cn", true], ["home", false]]);
  });

  it("puts the relay standby beside the primary with how far it lags", () => {
    const topology = buildHubTopology({
      ...base,
      replication: {
        enabled: true, hub: true, name: "this-mac",
        status: { role: "primary", epoch: 6, head_seq: 120 },
        standbys: { dev_s: 117 },
      },
      hosts: [link("dev_s", "bytedance-macmini", { hub_role: "standby" }), link("dev_a", "ecs_cn")],
    });
    expect(topology.mode).toBe("relay");
    expect(topology.epoch).toBe(6);
    expect(topology.standbys).toEqual([
      expect.objectContaining({ id: "dev_s", name: "bytedance-macmini", state: "ok", appliedSeq: 117, lag: 3 }),
    ]);
    // The standby is not listed again as an ordinary machine.
    expect(topology.nodes.map((node) => node.name)).toEqual(["ecs_cn"]);
  });

  it("shows a fenced primary and a standby that stopped asking", () => {
    const topology = buildHubTopology({
      ...base,
      replication: { enabled: true, hub: true, status: { role: "fenced", epoch: 2 } },
      hosts: [link("dev_s", "standby", { hub_role: "standby", online: false })],
    });
    expect(topology.primary.state).toBe("fenced");
    expect(topology.standbys[0]).toMatchObject({ state: "offline", lag: undefined });
  });

  it("on a relay standby, names the primary and reports its own copy", () => {
    const topology = buildHubTopology({
      ...base,
      replication: {
        enabled: true, hub: true,
        status: { role: "standby", epoch: 4, follower: { running: true, applied_seq: 50, primary_head: 50, last_sync: "2026-12-10T08:00:00Z" } },
      },
      hosts: [link("dev_p", "laptop", { hub_role: "hub" })],
    });
    expect(topology.primary).toMatchObject({ id: "dev_p", name: "laptop", here: false, state: "ok" });
    expect(topology.standbys).toEqual([expect.objectContaining({ here: true, state: "ok", lag: 0 })]);
    expect(topology.nodes).toEqual([]);
  });

  it("in a backup pair, the server leads and this computer follows", () => {
    const topology = buildHubTopology({
      ...base,
      replication: { enabled: true, hub: true, status: { role: "standby", mode: "follow" } },
      backup: {
        available: true, mode: "follow", host_id: "ssh_1", host_name: "my-server", linked: true,
        status: { role: "standby", follower: { running: true, applied_seq: 8, primary_head: 10, last_sync: "2026-12-10T08:00:00Z" } },
      },
      hosts: [{ ...link("ssh_1", "my-server"), kind: "ssh" }],
    });
    expect(topology.mode).toBe("pair");
    expect(topology.primary).toMatchObject({ id: "ssh_1", name: "my-server", state: "ok" });
    expect(topology.standbys[0]).toMatchObject({ here: true, state: "ok", lag: 2 });
    expect(topology.nodes).toEqual([]);
  });

  it("marks a follower serving on its own while the server is out of reach", () => {
    const topology = buildHubTopology({
      ...base,
      replication: { enabled: true, hub: true, status: { role: "primary", mode: "follow" } },
      backup: { available: true, mode: "follow", host_name: "my-server", linked: false, status: { role: "primary", isolated: true } },
      hosts: [],
    });
    expect(topology.primary.state).toBe("offline");
    expect(topology.standbys[0].state).toBe("isolated");
  });

  it("on a node, draws the hub elsewhere and this machine among its machines", () => {
    const topology = buildHubTopology({
      ...base,
      replication: { enabled: false, hub: false },
      hosts: [],
      fleet: {
        source: "hub", fetched_at: "2026-12-10T08:00:00Z",
        machines: [{ id: "dev_x", name: "other", online: true }, { id: "dev_s", name: "spare", online: true, hub_role: "standby" }],
      },
    });
    expect(topology.mode).toBe("node");
    expect(topology.primary).toMatchObject({ name: "Hub", state: "unknown" });
    expect(topology.standbys.map((hub) => hub.name)).toEqual(["spare"]);
    expect(topology.nodes.map((node) => [node.name, node.here])).toEqual([["this-mac", true], ["other", false]]);
  });
});
