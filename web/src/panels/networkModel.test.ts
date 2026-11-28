import { describe, expect, it } from "vitest";
import type { Card, CardDocument, DirectoryResult, Peer, RemoteCard } from "../api/network";
import {
  cardFormFrom,
  cardFormProblem,
  cardInputFrom,
  cardMatches,
  contactAllowed,
  directoryEntries,
  emptyCardForm,
  groupByThread,
  keyFingerprint,
  limitDrafts,
  limitsFromDrafts,
  parseCardPaste,
  peerKeyChanged,
  pinStateFor,
  remoteAddress,
  remoteParty,
  sha256,
  suggestHandle,
} from "./networkModel";
import { networkEn, networkZh, translateNetwork } from "./networkText";

const hex = (bytes: Uint8Array) => Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("");

function card(overrides: Partial<Card> = {}): Card {
  return {
    id: "card_1", handle: "reviewer", kind: "agent", name: "Reviewer", inbound_mode: "contacts_only",
    capabilities: { runtime: "codex" }, version: 1, updated_at: "2026-11-28T10:00:00Z", visibility: "link",
    created_at: "2026-11-28T10:00:00Z", skills: [{ id: "review", name: "Code review", tags: ["go"] }], ...overrides,
  };
}

function document(hubID: string, overrides: Partial<CardDocument["card"]> = {}, signKey = "c2lnbg=="): CardDocument {
  return {
    v: 1,
    hub: { hub_id: hubID, name: `Hub ${hubID}`, endpoints: [], sign_key: signKey, box_key: "Ym94", issued_at: "2026-11-28T10:00:00Z" },
    card: { handle: "writer", kind: "agent", name: "Writer", inbound_mode: "contacts_only", capabilities: {}, version: 1, updated_at: "", ...overrides },
    signature: "sig",
  };
}

function remote(id: string, doc: CardDocument): RemoteCard {
  return { id, hub_id: doc.hub.hub_id, handle: doc.card.handle, document: doc, created_at: "", updated_at: "" };
}

function peer(overrides: Partial<Peer> = {}): Peer {
  return { hub_id: "hxaaaaaaaaaaaaaaaa", endpoints: [], sign_key: "c2lnbg==", box_key: "Ym94", status: "accepted", created_at: "", ...overrides };
}

describe("fingerprints", () => {
  it("hashes with SHA-256", () => {
    expect(hex(sha256(new TextEncoder().encode("abc")))).toBe("ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad");
    expect(hex(sha256(new Uint8Array()))).toBe("e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855");
    // Longer than one block.
    expect(hex(sha256(new TextEncoder().encode("a".repeat(100))))).toBe("2816597888e4a0d3a36b82b83316ab32680eb8f00f8cd3b904d681246d285a0e");
  });

  it("shows sixteen bytes in groups of four and changes with either key", () => {
    const print = keyFingerprint("c2lnbg==", "Ym94");
    expect(print).toMatch(/^([0-9A-F]{4} ){7}[0-9A-F]{4}$/);
    expect(keyFingerprint("c2lnbg==", "b3RoZXI=")).not.toBe(print);
    expect(keyFingerprint("")).toBe("");
  });
});

describe("pin state", () => {
  const hub = document("hxaaaaaaaaaaaaaaaa").hub;
  it("is new for a hub never pinned", () => {
    expect(pinStateFor(hub, [])).toBe("new");
    expect(pinStateFor(hub, [peer({ pinned_at: undefined, status: "pending_out" })])).toBe("new");
  });
  it("is pinned when the keys match", () => {
    expect(pinStateFor(hub, [peer({ pinned_at: "2026-11-01T00:00:00Z" })])).toBe("pinned");
  });
  it("is changed when the pinned keys differ or the peer presents new ones", () => {
    expect(pinStateFor(hub, [peer({ pinned_at: "2026-11-01T00:00:00Z", box_key: "b2xk" })])).toBe("changed");
    const presenting = peer({ pinned_at: "2026-11-01T00:00:00Z", new_box_key: "bmV3" });
    expect(pinStateFor(hub, [presenting])).toBe("changed");
    expect(peerKeyChanged(presenting)).toBe(true);
    expect(peerKeyChanged(peer({ pinned_at: "2026-11-01T00:00:00Z" }))).toBe(false);
  });
  it("blocks the contact action only for a changed key or a card not imported", () => {
    expect(contactAllowed({ source: "imported", pin: "new" })).toBe(true);
    expect(contactAllowed({ source: "imported", pin: "changed" })).toBe(false);
    expect(contactAllowed({ source: "directory", pin: "new" })).toBe(false);
  });
});

describe("parseCardPaste", () => {
  it("reads a card link, ignoring wrapped whitespace", () => {
    expect(parseCardPaste("  amxcard1:abc\n def ")).toEqual({ link: "amxcard1:abcdef" });
  });
  it("reads card JSON", () => {
    expect(parseCardPaste('{"v":1,"card":{}}')).toEqual({ document: { v: 1, card: {} } });
  });
  it("refuses anything else", () => {
    for (const text of ["", "amxcard1:", "hello", "{not json", "[1]"]) expect(parseCardPaste(text), text).toBeNull();
  });
});

describe("directory entries", () => {
  const self = { hub_id: "hxselfselfselfself", name: "Mine", fingerprint: "FP" };
  const imported = remote("rc_1", document("hxaaaaaaaaaaaaaaaa"));
  const results: DirectoryResult[] = [
    { directory: "dir_1", document: document("hxaaaaaaaaaaaaaaaa") },
    { directory: "dir_1", document: document("hxbbbbbbbbbbbbbbbb", { handle: "translator", name: "Translator", skills: [{ id: "tr", name: "Translate", tags: ["zh"] }] }) },
    { directory: "dir_1", document: document("hxselfselfselfself", { handle: "reviewer" }) },
  ];

  it("lists own, imported and directory cards once each", () => {
    const entries = directoryEntries({ own: [card()], remote: [imported], results, self, peers: [], query: "", skill: "" });
    expect(entries.map((entry) => [entry.source, entry.card.handle, entry.hubID])).toEqual([
      ["mine", "reviewer", "hxselfselfselfself"],
      ["imported", "writer", "hxaaaaaaaaaaaaaaaa"],
      ["directory", "translator", "hxbbbbbbbbbbbbbbbb"],
    ]);
    expect(entries[0].pin).toBe("self");
    expect(entries[1].fingerprint).toBe(keyFingerprint("c2lnbg==", "Ym94"));
  });

  it("filters by words and by skill", () => {
    const entries = directoryEntries({ own: [card()], remote: [imported], results, self, peers: [], query: "", skill: "zh" });
    expect(entries.map((entry) => entry.card.handle)).toEqual(["translator"]);
    expect(cardMatches(card(), "code review", "")).toBe(true);
    expect(cardMatches(card(), "review", "python")).toBe(false);
  });
});

describe("card form", () => {
  it("suggests a handle from a name", () => {
    expect(suggestHandle("Ning's Reviewer!")).toBe("ning-s-reviewer");
    expect(suggestHandle("评审")).toBe("");
  });

  it("names the first problem", () => {
    const form = emptyCardForm("agent:a1", "agent", "Reviewer");
    expect(cardFormProblem(form)).toBe("");
    expect(cardFormProblem({ ...form, name: " " })).toBe("cards.problem.name");
    expect(cardFormProblem({ ...form, handle: "A" })).toBe("cards.problem.handle");
    expect(cardFormProblem({ ...form, skills: [{ id: "", name: "", description: "", tags: "" }] })).toBe("cards.problem.skill");
    expect(cardFormProblem({ ...form, contacts: [{ kind: "email", value: "", audience: "people" }] })).toBe("cards.problem.contact");
  });

  it("round-trips a card without its capabilities or its own agentmux method", () => {
    const existing = card({
      subject: "agent:a1", accepts: ["ask"], inbound_mode: "open",
      contacts: [{ kind: "agentmux", value: "agent:reviewer@hx", audience: "agents" }, { kind: "email", value: "a@b.c", audience: "people" }],
    });
    const input = cardInputFrom(cardFormFrom(existing));
    expect(input).toEqual({
      subject: "agent:a1", kind: "agent", handle: "reviewer", name: "Reviewer", description: undefined,
      skills: [{ id: "review", name: "Code review", description: undefined, tags: ["go"] }],
      accepts: ["ask"], inbound_mode: "open", visibility: "link",
      contacts: [{ kind: "email", value: "a@b.c", audience: "people" }],
    });
    expect(input).not.toHaveProperty("capabilities");
  });

  it("gives new skills unique ids", () => {
    const form = { ...emptyCardForm("agent:a1", "agent", "R"), handle: "rr", skills: [
      { id: "", name: "Review", description: "", tags: "a, b，c" },
      { id: "", name: "Review", description: "", tags: "" },
    ] };
    const input = cardInputFrom(form);
    expect(input.skills.map((skill) => skill.id)).toEqual(["review", "review-2"]);
    expect(input.skills[0].tags).toEqual(["a", "b", "c"]);
  });
});

describe("limits", () => {
  it("leaves empty fields to the level above and refuses non-numbers", () => {
    expect(limitsFromDrafts({ thread_turns: "6", pair_per_hour: "" })).toEqual({ limits: { thread_turns: 6 }, invalid: null });
    expect(limitsFromDrafts({ thread_turns: "six" }).invalid).toBe("thread_turns");
    expect(limitDrafts({ thread_turns: 6 }, ["thread_turns", "quiet_burst"])).toEqual({ thread_turns: "6", quiet_burst: "" });
  });
});

describe("addresses and threads", () => {
  it("recognises a party on another hub", () => {
    expect(remoteAddress("agent:writer@hxaaaaaaaaaaaaaaaa")).toEqual({ kind: "agent", handle: "writer", hubID: "hxaaaaaaaaaaaaaaaa" });
    expect(remoteAddress("agent:a1@device-1")).toBeNull();
    expect(remoteAddress("person:ning")).toBeNull();
  });

  it("names a remote party by its card and hub", () => {
    const imported = remote("rc_1", document("hxaaaaaaaaaaaaaaaa"));
    expect(remoteParty("agent:writer@hxaaaaaaaaaaaaaaaa", [imported], [])).toEqual({ card: "Writer", hub: "Hub hxaaaaaaaaaaaaaaaa" });
    expect(remoteParty("agent:other@hxbbbbbbbbbbbbbbbb", [], [peer({ hub_id: "hxbbbbbbbbbbbbbbbb", name: "B" })])).toEqual({ card: "other", hub: "B" });
  });

  it("groups consecutive messages of a thread", () => {
    const message = (id: string, thread?: string) => ({ id, from: "a", to: "b", text: id, created_at: "", thread });
    const groups = groupByThread([message("1"), message("2", "t1"), message("3", "t1"), message("4", "t2")]);
    expect(groups.map((group) => [group.thread, group.messages.map((item) => item.id)])).toEqual([
      ["", ["1"]], ["t1", ["2", "3"]], ["t2", ["4"]],
    ]);
  });
});

describe("network text", () => {
  it("has the same keys in English and Chinese, none empty", () => {
    expect(Object.keys(networkZh).sort()).toEqual(Object.keys(networkEn).sort());
    for (const value of [...Object.values(networkEn), ...Object.values(networkZh)]) expect(value.trim()).not.toBe("");
  });
  it("fills parameters and falls back to English", () => {
    expect(translateNetwork("zh", "ask.sent", { name: "Writer" })).toContain("Writer");
    expect(translateNetwork("en", "missing.key")).toBe("missing.key");
  });
});
