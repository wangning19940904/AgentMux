import { afterEach, describe, expect, it, vi } from "vitest";
import { networkAPI, networkMissing } from "./network";
import { APIError } from "./client";

function respond(status: number, body: unknown) {
  return vi.fn(async () => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }));
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("network API", () => {
  it("reports a hub without the network as missing, not as an error", async () => {
    for (const status of [404, 501, 503]) {
      vi.stubGlobal("fetch", respond(status, { error: "network is not configured" }));
      await expect(networkAPI.hubState()).resolves.toEqual({ state: "missing" });
    }
    vi.stubGlobal("fetch", respond(500, { error: "database is locked" }));
    await expect(networkAPI.hubState()).rejects.toThrow("database is locked");
  });

  it("reads this hub and fills an empty endpoint list", async () => {
    vi.stubGlobal("fetch", respond(200, { hub: { hub_id: "hx1", endpoints: null, sign_key: "k", box_key: "b", issued_at: "" }, listening: true }));
    await expect(networkAPI.hubState()).resolves.toEqual({
      state: "ready",
      hub: { hub: { hub_id: "hx1", endpoints: [], sign_key: "k", box_key: "b", issued_at: "" }, listening: true },
    });
  });

  it("sends a contact request with the design's body", async () => {
    const fetch = respond(200, { id: "req_1" });
    vi.stubGlobal("fetch", fetch);
    await networkAPI.requestContact({ local_card: "card_1", remote_card: "rc_1", note: "hi" });
    expect(fetch).toHaveBeenCalledWith("/api/v1/network/contacts", expect.objectContaining({
      method: "POST",
      body: JSON.stringify({ local_card: "card_1", remote_card: "rc_1", note: "hi" }),
      headers: expect.objectContaining({ "X-AgentMux-Console": "1" }),
    }));
  });

  it("turns a null list into an empty one", async () => {
    vi.stubGlobal("fetch", respond(200, { cards: null }));
    await expect(networkAPI.cards()).resolves.toEqual([]);
    vi.stubGlobal("fetch", respond(200, { requests: null }));
    await expect(networkAPI.requests()).resolves.toEqual([]);
  });

  it("escapes ids in paths and carries the server's refusal", async () => {
    const fetch = respond(422, { error: "thread_turns may not be looser than the hub's 12" });
    vi.stubGlobal("fetch", fetch);
    const failure = networkAPI.setContactLimits("c/1", { grant: "ask", limits: { thread_turns: 50 } });
    await expect(failure).rejects.toThrow("thread_turns may not be looser than the hub's 12");
    expect(fetch).toHaveBeenCalledWith("/api/v1/network/contacts/c%2F1/limits", expect.objectContaining({ method: "PUT" }));
    expect(networkMissing(new APIError("x", 404, {}))).toBe(true);
    expect(networkMissing(new Error("x"))).toBe(false);
  });

  it("searches directories with both parameters", async () => {
    const fetch = respond(200, { results: [] });
    vi.stubGlobal("fetch", fetch);
    await networkAPI.searchDirectories("code review", "go");
    expect(fetch).toHaveBeenCalledWith("/api/v1/network/directory/search?q=code%20review&skill=go", expect.anything());
  });
});
