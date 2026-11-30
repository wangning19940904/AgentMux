import { describe, expect, it } from "vitest";
import type { Card, CardDocument, DirectoryResult, Peer, RemoteCard } from "../api/network";
import {
  a2aAddress,
  cardFormFrom,
  cardFormProblem,
  cardInputFrom,
  cardMatches,
  contactAllowed,
  directoryEntries,
  directoryImportResult,
  emptyCardForm,
  entryFromImport,
  groupByThread,
  keyFingerprint,
  keyPairFingerprint,
  limitDrafts,
  limitsFromDrafts,
  parseCardPaste,
  peerKeyChanged,
  pinStateFor,
  remoteAddress,
  remoteParty,
  sha256,
  suggestHandle,
  unusedSuggestions,
  withKind,
  withSuggestions,
} from "./networkModel";
import { networkEn, networkZh, translateNetwork } from "./networkText";

const hex = (bytes: Uint8Array) => Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("");

function card(overrides: Partial<Card> = {}): Card {
  return {
    id: "card_1", handle: "reviewer", kind: "agent", name: "Reviewer", inbound_mode: "contacts_only",
    capabilities: { runtime: "codex" }, version: 1, updated_at: "2026-11-28T10:00:00Z", visibility: "link",
    created_at: "2026-11-28T10:00:00Z", skills: [{ id: "review", name: "Code review", tags: ["go"] }],
    address: "agent:reviewer@hxselfselfselfself", mine: true, ...overrides,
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

  // The values are what the server's network.Fingerprint gives for these
  // keys: base32 of the first 15 bytes of SHA-256(signing key).
  it("computes a hub's fingerprint as the server does", () => {
    expect(keyFingerprint("c2lnbg==")).toBe("bnxt-sxfb-jlba-en2n-lt7w-pc3r");
    expect(keyFingerprint("b3RoZXI=")).toBe("3euy-uegr-wbzv-qn64-jpmf-3lde");
    expect(keyFingerprint("")).toBe("");
  });

  it("tells two key pairs of one hub apart by the box key", () => {
    expect(keyPairFingerprint("c2lnbg==", "Ym94")).toBe("bnxt-sxfb-jlba-en2n-lt7w-pc3r / e34f-m7zf");
    expect(keyPairFingerprint("c2lnbg==", "bmV3")).toBe("bnxt-sxfb-jlba-en2n-lt7w-pc3r / cfih-udrp");
    expect(keyPairFingerprint("c2lnbg==", "")).toBe(keyFingerprint("c2lnbg=="));
  });
});

describe("pin state", () => {
  const hub = document("hxaaaaaaaaaaaaaaaa").hub;
  it("is new for a hub never seen and known for one seen but not pinned", () => {
    expect(pinStateFor(hub, [])).toBe("new");
    expect(pinStateFor(hub, [peer({ pinned_at: undefined, status: "pending_out" })])).toBe("known");
  });
  it("is pinned when the keys match", () => {
    expect(pinStateFor(hub, [peer({ pinned_at: "2026-11-01T00:00:00Z" })])).toBe("pinned");
  });
  it("is key_changed when the pinned keys differ or the peer presents new ones", () => {
    expect(pinStateFor(hub, [peer({ pinned_at: "2026-11-01T00:00:00Z", box_key: "b2xk" })])).toBe("key_changed");
    const presenting = peer({ pinned_at: "2026-11-01T00:00:00Z", new_sign_key: "c2lnbg==", new_box_key: "bmV3", key_changed_at: "2026-11-20T00:00:00Z" });
    expect(pinStateFor(hub, [presenting])).toBe("key_changed");
    expect(peerKeyChanged(presenting)).toBe(true);
    expect(peerKeyChanged(peer({ pinned_at: "2026-11-01T00:00:00Z" }))).toBe(false);
  });
  it("blocks the contact action only for a changed key or a card not imported", () => {
    expect(contactAllowed({ source: "imported", pin: "new" })).toBe(true);
    expect(contactAllowed({ source: "imported", pin: "known" })).toBe(true);
    expect(contactAllowed({ source: "imported", pin: "key_changed" })).toBe(false);
    expect(contactAllowed({ source: "directory", pin: "new" })).toBe(false);
  });
});

describe("parseCardPaste", () => {
  it("reads a card link, ignoring wrapped whitespace", () => {
    expect(parseCardPaste("  amxcard1:abc\n def ")).toEqual({ card: "amxcard1:abcdef" });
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
  function listing(doc: CardDocument): DirectoryResult {
    return {
      directory_id: "dir_1", directory_name: "Company directory", hub_id: doc.hub.hub_id, handle: doc.card.handle,
      address: `agent:${doc.card.handle}@${doc.hub.hub_id}`, fingerprint: "from-the-directory-search", document: doc, updated_at: "2026-11-28T10:00:00Z",
    };
  }
  const results: DirectoryResult[] = [
    listing(document("hxaaaaaaaaaaaaaaaa")),
    listing(document("hxbbbbbbbbbbbbbbbb", { handle: "translator", name: "Translator", skills: [{ id: "tr", name: "Translate", tags: ["zh"] }] })),
    listing(document("hxselfselfselfself", { handle: "reviewer" })),
  ];

  it("lists own, imported and directory cards once each", () => {
    const entries = directoryEntries({ own: [card()], remote: [imported], results, self, peers: [], query: "", skill: "" });
    expect(entries.map((entry) => [entry.source, entry.card.handle, entry.hubID])).toEqual([
      ["mine", "reviewer", "hxselfselfselfself"],
      ["imported", "writer", "hxaaaaaaaaaaaaaaaa"],
      ["directory", "translator", "hxbbbbbbbbbbbbbbbb"],
    ]);
    expect(entries[0].pin).toBe("self");
    // A stored remote card carries no fingerprint: computed from its key.
    expect(entries[1].fingerprint).toBe(keyFingerprint("c2lnbg=="));
    // A search result carries the server's.
    expect(entries[2].fingerprint).toBe("from-the-directory-search");
    expect(entries[2].key).toBe("directory:dir_1:translator@hxbbbbbbbbbbbbbbbb");
  });

  it("sets another owner's card that the hub lists apart from the viewer's", () => {
    const entries = directoryEntries({ own: [card(), card({ id: "card_2", handle: "planner", name: "Planner", mine: false, subject: undefined })], remote: [], results: [], self, peers: [], query: "", skill: "" });
    expect(entries.map((entry) => [entry.source, entry.card.handle])).toEqual([["mine", "reviewer"], ["hub", "planner"]]);
  });

  it("describes a card imported from a directory as an import result", () => {
    const doc = results[1].document;
    const stored = { ...remote("rcard_2", doc), source: "directory:dir_1" };
    const pinned = peer({ hub_id: "hxbbbbbbbbbbbbbbbb", pinned_at: "2026-11-01T00:00:00Z" });
    const result = directoryImportResult(stored, results[1], [pinned]);
    expect(result).toEqual({
      card: stored, address: "agent:translator@hxbbbbbbbbbbbbbbbb", hub_id: "hxbbbbbbbbbbbbbbbb", hub_name: "Hub hxbbbbbbbbbbbbbbbb",
      fingerprint: "from-the-directory-search", pin: "pinned", verified: true,
    });
    expect(directoryImportResult(stored, undefined, []).fingerprint).toBe(keyFingerprint("c2lnbg=="));
    expect(directoryImportResult(stored, undefined, []).pin).toBe("new");
    expect(entryFromImport({ ...result, hub_name: "Renamed hub" })).toMatchObject({ key: "imported:rcard_2", source: "imported", hubName: "Renamed hub", pin: "pinned" });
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
      // An empty description is sent, so an update clears it.
      subject: "agent:a1", kind: "agent", handle: "reviewer", name: "Reviewer", description: "",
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

  it("leaves the hub's A2A address out of the form but keeps one the owner typed", () => {
    const existing = card({
      contacts: [
        { kind: "agentmux", value: "agent:reviewer@hx", audience: "agents" },
        { kind: "a2a", value: "http://192.168.1.20:8768/a2a/reviewer", audience: "agents" },
        { kind: "a2a", value: "https://other.example/agents/reviewer", audience: "agents" },
      ],
    });
    expect(cardFormFrom(existing).contacts).toEqual([{ kind: "a2a", value: "https://other.example/agents/reviewer", audience: "agents" }]);
    expect(a2aAddress("http://192.168.1.20:8768/", "reviewer")).toBe("http://192.168.1.20:8768/a2a/reviewer");
    expect(a2aAddress("", "reviewer")).toBe("");
  });

  it("fills contact methods in from the agent's channels", () => {
    const suggestions = [
      { kind: "email", value: "bot@example.com", audience: "agents" },
      { kind: "feishu_bot", value: "https://applink.feishu.cn/client/bot/open?appId=cli_1", audience: "people" },
    ];
    const typed = [{ kind: "email", value: "BOT@example.com", audience: "people" }];
    expect(withSuggestions(typed, suggestions)).toEqual([typed[0], { kind: "feishu_bot", value: suggestions[1].value, audience: "people" }]);
    expect(unusedSuggestions(typed, suggestions)).toEqual([suggestions[1]]);
    // Picking a kind fills an empty address, and never one already typed.
    const rows = [{ kind: "a2a", value: "", audience: "agents" }, { kind: "email", value: "x@y.z", audience: "people" }];
    expect(withKind(rows, 0, "feishu_bot", suggestions)[0]).toEqual({ kind: "feishu_bot", value: suggestions[1].value, audience: "people" });
    expect(withKind(rows, 1, "feishu_bot", suggestions)[1]).toEqual({ kind: "feishu_bot", value: "x@y.z", audience: "people" });
    expect(withKind(typed.concat([{ kind: "a2a", value: "", audience: "agents" }]), 1, "email", suggestions)[1].value).toBe("");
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
