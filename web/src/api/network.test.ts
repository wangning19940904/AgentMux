import { afterEach, describe, expect, it, vi } from "vitest";
import { networkAPI, networkMissing } from "./network";
import { APIError } from "./client";

// Every body here is what the Go handlers write (server/network_*.go).

function respond(status: number, body: unknown) {
  return vi.fn(async () => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }));
}

const HUB = "hxaaaaaaaaaaaaaaaa";

const contact = {
  id: "nct_1", request_id: "req_1", direction: "in", status: "pending",
  local_card_id: "card_1", local_handle: "reviewer", local_address: "agent:a0",
  remote_hub_id: HUB, remote_handle: "writer", remote_card_id: "rcard_1", remote_address: `agent:writer@${HUB}`,
  remote_name: "Writer", remote_hub_name: "Alice's hub", note: "hi",
  requested_at: "2026-11-28T10:00:00Z", created_at: "2026-11-28T10:00:00Z",
};

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("network API", () => {
  it("reports a hub without the network as missing, not as an error", async () => {
    for (const status of [404, 501, 503]) {
      vi.stubGlobal("fetch", respond(status, { error: "the Agent Network unavailable" }));
      await expect(networkAPI.hubState()).resolves.toEqual({ state: "missing" });
    }
    vi.stubGlobal("fetch", respond(500, { error: "database is locked" }));
    await expect(networkAPI.hubState()).rejects.toThrow("database is locked");
  });

  it("reads this hub as the server writes it and fills empty address lists", async () => {
    vi.stubGlobal("fetch", respond(200, {
      hub_id: "hx1", name: "Ning's hub", endpoints: null, fingerprint: "abcd-efgh-ijkl-mnop-qrst-uvwx",
      stored_endpoints: [], configured_endpoints: [], listening: false, directory: false,
    }));
    await expect(networkAPI.hubState()).resolves.toEqual({
      state: "ready",
      hub: {
        hub_id: "hx1", name: "Ning's hub", endpoints: [], fingerprint: "abcd-efgh-ijkl-mnop-qrst-uvwx",
        stored_endpoints: [], configured_endpoints: [], listening: false, directory: false,
        // A server from before the Console could set the listener has no
        // listen fields.
        stored_listen: "", configured_listen: "",
      },
    });
  });

  it("replaces the hub's name and addresses", async () => {
    const fetch = respond(200, {
      hub_id: "hx1", name: "Mine", endpoints: ["https://hub.example.com:8768"], fingerprint: "f",
      stored_endpoints: ["https://hub.example.com:8768"], configured_endpoints: [], listening: true, listen_address: ":8768", directory: false,
    });
    vi.stubGlobal("fetch", fetch);
    const hub = await networkAPI.updateHub({ name: "Mine", endpoints: ["https://hub.example.com:8768"] });
    expect(hub.listen_address).toBe(":8768");
    expect(fetch).toHaveBeenCalledWith("/api/v1/network/hub", expect.objectContaining({
      method: "PUT", body: JSON.stringify({ name: "Mine", endpoints: ["https://hub.example.com:8768"] }),
    }));
  });

  it("sends a contact request with the design's body and reads the contact back", async () => {
    const fetch = respond(200, { ...contact, direction: "out" });
    vi.stubGlobal("fetch", fetch);
    const made = await networkAPI.requestContact({ local_card: "card_1", remote_card: "rcard_1", note: "hi" });
    expect(made.id).toBe("nct_1");
    expect(fetch).toHaveBeenCalledWith("/api/v1/network/contacts", expect.objectContaining({
      method: "POST",
      body: JSON.stringify({ local_card: "card_1", remote_card: "rcard_1", note: "hi" }),
      headers: expect.objectContaining({ "X-AgentMux-Console": "1" }),
    }));
  });

  it("reads lists as the bare arrays the server writes", async () => {
    vi.stubGlobal("fetch", respond(200, [contact]));
    await expect(networkAPI.requests()).resolves.toEqual([contact]);
    await expect(networkAPI.contacts()).resolves.toEqual([contact]);
    const peer = { hub_id: HUB, endpoints: [], sign_key: "k", box_key: "b", status: "accepted", created_at: "", new_box_key: "n", key_changed_at: "2026-11-28T10:00:00Z" };
    vi.stubGlobal("fetch", respond(200, [peer]));
    await expect(networkAPI.peers()).resolves.toEqual([peer]);
    for (const read of [networkAPI.cards, networkAPI.remoteCards, networkAPI.blocks, networkAPI.threads]) {
      vi.stubGlobal("fetch", respond(200, []));
      await expect(read()).resolves.toEqual([]);
      vi.stubGlobal("fetch", respond(200, null));
      await expect(read()).resolves.toEqual([]);
    }
  });

  it("reads the joined directories from under their key", async () => {
    const directory = {
      id: "dir_1", url: "https://dir.example.com", hub_id: HUB, name: "Company directory", endpoints: [],
      sign_key: "k", box_key: "b", joined_at: "2026-11-28T10:00:00Z", fingerprint: "abcd-efgh-ijkl-mnop-qrst-uvwx",
    };
    vi.stubGlobal("fetch", respond(200, { directories: [directory], serving: false }));
    await expect(networkAPI.directories()).resolves.toEqual([directory]);
  });

  it("imports a pasted card as `card`, and parsed JSON as `document`", async () => {
    const answer = { card: { id: "rcard_1" }, address: `agent:writer@${HUB}`, hub_id: HUB, hub_name: "Alice's hub", fingerprint: "f", pin: "known", verified: true };
    const fetch = respond(200, answer);
    vi.stubGlobal("fetch", fetch);
    await expect(networkAPI.importCard({ card: "amxcard1:eyJ2IjoxfQ" })).resolves.toEqual(answer);
    expect(fetch).toHaveBeenCalledWith("/api/v1/network/cards/import", expect.objectContaining({
      method: "POST", body: JSON.stringify({ card: "amxcard1:eyJ2IjoxfQ" }),
    }));
    await networkAPI.importCard({ document: { v: 1 } });
    expect(fetch).toHaveBeenLastCalledWith("/api/v1/network/cards/import", expect.objectContaining({ body: JSON.stringify({ document: { v: 1 } }) }));
  });

  it("reads and sets a contact's limits by its id, and carries the server's refusal", async () => {
    const policy = {
      local: "agent:a0", remote: `agent:writer@${HUB}`, limits: { thread_turns: 6 }, grant: "ask", updated_at: "2026-11-28T10:00:00Z",
      above: { thread_turns: 12, pair_per_hour: 40 }, effective: { thread_turns: 6, pair_per_hour: 40 }, notes: [],
    };
    const read = respond(200, policy);
    vi.stubGlobal("fetch", read);
    await expect(networkAPI.contactLimits("nct_1")).resolves.toEqual(policy);
    expect(read).toHaveBeenCalledWith("/api/v1/network/contacts/nct_1/limits", expect.objectContaining({ method: "GET" }));

    const refusal = "a level can only tighten the one above it: thread_turns 50 is looser than the card's and hub's 12";
    const fetch = respond(422, { error: refusal });
    vi.stubGlobal("fetch", fetch);
    const failure = networkAPI.setContactLimits("c/1", { grant: "ask", limits: { thread_turns: 50 } });
    await expect(failure).rejects.toThrow(refusal);
    expect(fetch).toHaveBeenCalledWith("/api/v1/network/contacts/c%2F1/limits", expect.objectContaining({
      method: "PUT", body: JSON.stringify({ grant: "ask", limits: { thread_turns: 50 } }),
    }));
    expect(networkMissing(new APIError("x", 404, {}))).toBe(true);
    expect(networkMissing(new Error("x"))).toBe(false);
  });

  it("adds a block by scope and removes it by id in the path", async () => {
    const block = { id: "blk_1", scope: "owner", value: `${HUB}/own_42`, created_by: "person:ning", created_at: "2026-11-28T10:00:00Z" };
    const fetch = respond(200, block);
    vi.stubGlobal("fetch", fetch);
    await expect(networkAPI.addBlock({ scope: "owner", value: `${HUB}/own_42` })).resolves.toEqual(block);
    expect(fetch).toHaveBeenCalledWith("/api/v1/network/blocks", expect.objectContaining({
      method: "POST", body: JSON.stringify({ scope: "owner", value: `${HUB}/own_42` }),
    }));
    const removed = respond(200, { ok: true });
    vi.stubGlobal("fetch", removed);
    await networkAPI.removeBlock("blk_1");
    expect(removed).toHaveBeenCalledWith("/api/v1/network/blocks/blk_1", expect.objectContaining({ method: "DELETE" }));
  });

  it("searches directories with both parameters and reads the results and failures", async () => {
    const result = {
      directory_id: "dir_1", directory_name: "Company directory", hub_id: HUB, handle: "writer", address: `agent:writer@${HUB}`,
      fingerprint: "abcd-efgh-ijkl-mnop-qrst-uvwx", document: { v: 1 }, updated_at: "2026-11-28T10:00:00Z",
    };
    const fetch = respond(200, { results: [result], dropped: 1, errors: [{ directory_id: "dir_2", error: "dial tcp: timeout" }] });
    vi.stubGlobal("fetch", fetch);
    await expect(networkAPI.searchDirectories("code review", "go")).resolves.toEqual({
      results: [result], dropped: 1, errors: [{ directory_id: "dir_2", error: "dial tcp: timeout" }],
    });
    expect(fetch).toHaveBeenCalledWith("/api/v1/network/directory/search?q=code%20review&skill=go", expect.anything());
    // No directory joined: no results, and no errors key at all.
    vi.stubGlobal("fetch", respond(200, { results: [], dropped: 0 }));
    await expect(networkAPI.searchDirectories("", "")).resolves.toEqual({ results: [], dropped: 0, errors: [] });
  });

  it("imports a directory's card and reads the stored card alone", async () => {
    const stored = { id: "rcard_2", hub_id: HUB, handle: "writer", document: { v: 1 }, source: "directory:dir_1", created_at: "", updated_at: "" };
    const fetch = respond(201, stored);
    vi.stubGlobal("fetch", fetch);
    await expect(networkAPI.importFromDirectory({ directory: "dir_1", hub_id: HUB, handle: "writer" })).resolves.toEqual(stored);
    expect(fetch).toHaveBeenCalledWith("/api/v1/network/directory/import", expect.objectContaining({
      method: "POST", body: JSON.stringify({ directory: "dir_1", hub_id: HUB, handle: "writer" }),
    }));
  });

  it("sets the hub's limits as `limits` and reads them back as `hub`", async () => {
    const view = { defaults: { thread_turns: 12 }, hub: { thread_turns: 8 }, effective: { thread_turns: 8 }, cards: {}, notes: [] };
    const fetch = respond(200, view);
    vi.stubGlobal("fetch", fetch);
    await expect(networkAPI.setPolicy({ limits: { thread_turns: 8 } })).resolves.toEqual(view);
    expect(fetch).toHaveBeenCalledWith("/api/v1/network/policy", expect.objectContaining({
      method: "PUT", body: JSON.stringify({ limits: { thread_turns: 8 } }),
    }));
  });
});
