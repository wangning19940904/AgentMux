// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api, mailboxAPI } from "../api";
import { APIError } from "../api/client";
import { networkAPI, type Card, type CardDocument, type NetworkHub, type Peer, type RemoteCard } from "../api/network";
import { I18nProvider } from "../i18n";
import { keyFingerprint } from "./networkModel";
import { NetworkPanel } from "./NetworkPanel";

vi.mock("../api", () => ({
  api: { authSession: vi.fn() },
  mailboxAPI: { overview: vi.fn(), directory: vi.fn(), messages: vi.fn(), send: vi.fn() },
}));

vi.mock("../api/network", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/network")>();
  const calls = Object.fromEntries(Object.keys(actual.networkAPI).map((name) => [name, vi.fn()]));
  return { ...actual, networkAPI: calls };
});

const mocked = networkAPI as unknown as Record<keyof typeof networkAPI, ReturnType<typeof vi.fn>>;
const mailbox = mailboxAPI as unknown as Record<"overview" | "directory" | "messages" | "send", ReturnType<typeof vi.fn>>;

const SELF = "hxselfselfselfself";
const OTHER = "hxaaaaaaaaaaaaaaaa";
const THIRD = "hxbbbbbbbbbbbbbbbb";

const hub: NetworkHub = {
  hub: { hub_id: SELF, name: "Ning's hub", endpoints: ["https://hub.example.com:8768"], sign_key: "c2VsZg==", box_key: "Ym94", issued_at: "" },
  listen: ":8768",
  listening: true,
};

const ownCard: Card = {
  id: "card_1", handle: "reviewer", kind: "agent", name: "Reviewer", inbound_mode: "contacts_only", capabilities: { runtime: "codex" },
  version: 1, updated_at: "", visibility: "link", created_at: "", subject: "agent:a0",
};

function cardDocument(hubID: string, card: Partial<CardDocument["card"]>, boxKey = "Ym94"): CardDocument {
  return {
    v: 1,
    hub: { hub_id: hubID, name: `Hub ${hubID.slice(2, 5)}`, endpoints: [], sign_key: "b3RoZXI=", box_key: boxKey, issued_at: "" },
    card: { handle: "writer", kind: "agent", name: "Writer", inbound_mode: "contacts_only", capabilities: {}, version: 1, updated_at: "", ...card },
    signature: "sig",
  };
}

const writer: RemoteCard = {
  id: "rc_1", hub_id: OTHER, handle: "writer", created_at: "", updated_at: "",
  document: cardDocument(OTHER, {
    owner_name: "Alice",
    description: '<img src=x onerror="alert(1)"> Writes docs',
    capabilities: { runtime: "claude", tools: ["git"] },
    contacts: [
      { kind: "email", value: "alice@example.com", audience: "agents", verified_at: "2026-11-01T00:00:00Z" },
      { kind: "feishu_bot", value: "https://open.feishu.cn/bot", audience: "people" },
    ],
  }),
};

let container: HTMLDivElement;
let root: Root;

function setValue(element: HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement, value: string) {
  const prototype = Object.getPrototypeOf(element) as object;
  Object.getOwnPropertyDescriptor(prototype, "value")!.set!.call(element, value);
  act(() => { element.dispatchEvent(new Event(element instanceof HTMLSelectElement ? "change" : "input", { bubbles: true })); });
}

async function flush() {
  await act(async () => { for (let i = 0; i < 5; i += 1) await Promise.resolve(); });
}

function buttons(label: string, parent: ParentNode = document.body) {
  return Array.from(parent.querySelectorAll("button")).filter((item) => item.textContent?.trim() === label);
}

function button(label: string, parent: ParentNode = document.body): HTMLButtonElement {
  const found = buttons(label, parent)[0];
  if (!found) throw new Error(`Button not found: ${label}`);
  return found;
}

async function click(element: HTMLElement) {
  await act(async () => { element.click(); });
  await flush();
}

function row(text: string): HTMLElement {
  const found = Array.from(document.body.querySelectorAll<HTMLElement>("article")).find((item) => item.textContent?.includes(text));
  if (!found) throw new Error(`Row not found: ${text}`);
  return found;
}

function field(label: string, parent: ParentNode = document.body) {
  const found = Array.from(parent.querySelectorAll("label")).find((item) => item.querySelector("span")?.textContent === label);
  const control = found?.querySelector<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>("input, select, textarea");
  if (!control) throw new Error(`Field not found: ${label}`);
  return control;
}

async function render() {
  await act(async () => {
    root.render(<I18nProvider language="en"><NetworkPanel /></I18nProvider>);
  });
  await flush();
}

async function openTab(label: string) {
  await click(button(label));
}

function session(admin: boolean) {
  return admin
    ? { authenticated: true, admin: true, account: { id: "acc_admin", login: "root", role: "admin" } }
    : { authenticated: true, admin: false, account: { id: "acc_1", login: "ning", role: "member" } };
}

beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  vi.mocked(api.authSession).mockResolvedValue(session(false) as never);
  mocked.hubState.mockResolvedValue({ state: "ready", hub });
  mocked.cards.mockResolvedValue([ownCard]);
  mocked.remoteCards.mockResolvedValue([writer]);
  mocked.peers.mockResolvedValue([]);
  mocked.contacts.mockResolvedValue([]);
  mocked.requests.mockResolvedValue([]);
  mocked.blocks.mockResolvedValue([]);
  mocked.threads.mockResolvedValue([]);
  mocked.directories.mockResolvedValue([]);
  mocked.searchDirectories.mockResolvedValue([]);
  mocked.policy.mockResolvedValue({ limits: {} });
  mailbox.overview.mockResolvedValue({
    me: { address: "person:ning", kind: "person", name: "Ning", online: true },
    admin: false, conversations: [], agent_conversations: [], unread: 0, controlled: ["person:ning", "agent:a1"],
  });
  mailbox.directory.mockResolvedValue({
    parties: [{ address: "agent:a1", kind: "agent", name: "Builder", machine: "studio", online: true }, { address: "agent:z9", kind: "agent", name: "Someone else's", online: true }],
    reachable: [],
  });
  mailbox.messages.mockResolvedValue([]);
});

afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
  document.body.innerHTML = "";
  vi.clearAllMocks();
  vi.unstubAllGlobals();
});

describe("Network page", () => {
  it("says what to set when the hub has no Agent Network", async () => {
    mocked.hubState.mockResolvedValue({ state: "missing" });
    await render();
    expect(container.textContent).toContain("The Agent Network is not set up on this hub");
    expect(container.querySelector("pre")?.textContent).toContain("[network]");
    expect(container.querySelector("pre")?.textContent).toContain("listen");
    expect(mocked.cards).not.toHaveBeenCalled();
  });

  it("warns when the listener is off but keeps the page usable", async () => {
    mocked.hubState.mockResolvedValue({ state: "ready", hub: { ...hub, listening: false, listen: "" } });
    await render();
    expect(container.textContent).toContain("The network listener is off");
    expect(row("Reviewer").textContent).toContain("Yours");
  });
});

describe("Directory", () => {
  it("shows an imported card as text and asks for contact from one of the viewer's cards", async () => {
    mocked.requestContact.mockResolvedValue({ id: "req_1" });
    await render();
    await click(button("Open", row("Writer")));

    const view = document.body.querySelector<HTMLElement>('article[aria-label="Writer"]')!;
    // Untrusted text is text: the markup is shown, never built.
    expect(view.querySelector("img")).toBeNull();
    expect(view.textContent).toContain('<img src=x onerror="alert(1)"> Writes docs');
    expect(view.querySelector("a")).toBeNull();
    expect(view.textContent).toContain("alice@example.com");
    expect(view.textContent).toContain("Verified");
    expect(view.textContent).toContain("Unverified");
    expect(view.textContent).toContain("People only");
    expect(view.textContent).toContain("Runtime: claude");
    expect(view.textContent).toContain(keyFingerprint("b3RoZXI=", "Ym94"));
    expect(view.textContent).toContain(OTHER);
    expect(document.body.textContent).toContain("This hub has not been seen before");

    setValue(field("Note to the owner"), "Hello from Ning");
    await click(button("Send request"));
    expect(mocked.requestContact).toHaveBeenCalledWith({ local_card: "card_1", remote_card: "rc_1", note: "Hello from Ning" });
    expect(document.body.textContent).toContain("Request sent.");
  });

  it("blocks contact with a hub pinned with a different key", async () => {
    const pinned: Peer = { hub_id: OTHER, endpoints: [], sign_key: "b3RoZXI=", box_key: "b2xk", status: "accepted", pinned_at: "2026-11-01T00:00:00Z", created_at: "" };
    mocked.peers.mockResolvedValue([pinned]);
    await render();
    expect(row("Writer").textContent).toContain("Key changed");
    await click(button("Open", row("Writer")));
    expect(document.body.querySelector('[role="alert"]')?.textContent).toContain("pinned with a different key");
    expect(buttons("Send request")).toHaveLength(0);
  });

  it("searches directories, imports a result and shows the check before asking", async () => {
    const translator = cardDocument(THIRD, { handle: "translator", name: "Translator", skills: [{ id: "tr", name: "Translate", tags: ["zh"] }] });
    mocked.searchDirectories.mockResolvedValue([{ directory: "dir_1", document: translator }]);
    const stored: RemoteCard = { id: "rc_2", hub_id: THIRD, handle: "translator", document: translator, created_at: "", updated_at: "" };
    mocked.importFromDirectory.mockResolvedValue({ card: stored, hub_id: THIRD, fingerprint: "AAAA BBBB", pin: "new" });
    await render();
    setValue(field("Skill"), "zh");
    await click(button("Search"));
    expect(mocked.searchDirectories).toHaveBeenCalledWith("", "zh");
    // The local cards do not have that skill; the directory's does.
    expect(() => row("Reviewer")).toThrow();
    await click(button("Open", row("Translator")));
    expect(buttons("Send request")).toHaveLength(0);
    await click(button("Import card"));

    expect(mocked.importFromDirectory).toHaveBeenCalledWith({ directory: "dir_1", hub_id: THIRD, handle: "translator" });
    const check = document.body.querySelector<HTMLElement>('[aria-label="Signature verified"]')!;
    expect(check.textContent).toContain(THIRD);
    expect(check.textContent).toContain("AAAA BBBB");
    expect(check.textContent).toContain("New hub");
    expect(buttons("Send request")).toHaveLength(1);
  });
});

describe("My cards", () => {
  it("creates a card for one of the viewer's agents with capabilities left to the hub", async () => {
    mocked.createCard.mockResolvedValue({ ...ownCard, id: "card_2" });
    await render();
    await openTab("My cards");
    await click(button("New card"));
    const publish = field("Publish") as HTMLSelectElement;
    // The viewer's own agents and themself, not every party they can name.
    expect(Array.from(publish.options).map((option) => option.textContent)).toEqual(["Choose…", "You (Ning)", "Builder · studio"]);
    setValue(publish, "agent:a1");
    expect((field("Name") as HTMLInputElement).value).toBe("Builder");
    expect((field("Handle") as HTMLInputElement).value).toBe("builder");
    expect(document.body.textContent).toContain("Filled in by the hub from the agent's setup when you save.");
    setValue(field("Visibility"), "directory");
    await click(button("Create card"));

    expect(mocked.createCard).toHaveBeenCalledTimes(1);
    const input = mocked.createCard.mock.calls[0][0];
    expect(input).toMatchObject({ subject: "agent:a1", kind: "agent", handle: "builder", name: "Builder", visibility: "directory", accepts: ["ask"], inbound_mode: "contacts_only" });
    expect(input).not.toHaveProperty("capabilities");
    expect(document.body.textContent).toContain("Card saved.");
  });

  it("refuses a bad handle before saving", async () => {
    await render();
    await openTab("My cards");
    await click(button("Edit", row("Reviewer")));
    setValue(field("Handle"), "x");
    await click(button("Save"));
    expect(mocked.updateCard).not.toHaveBeenCalled();
    expect(document.body.textContent).toContain("The handle must be 2–32");
  });

  it("copies the card link", async () => {
    const writeText = vi.fn(async () => {});
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    mocked.shareCard.mockResolvedValue({ link: "amxcard1:eyJ2IjoxfQ" });
    await render();
    await openTab("My cards");
    await click(button("Copy card link", row("Reviewer")));
    expect(mocked.shareCard).toHaveBeenCalledWith("card_1");
    expect(writeText).toHaveBeenCalledWith("amxcard1:eyJ2IjoxfQ");
    expect(row("Reviewer").textContent).toContain("amxcard1:eyJ2IjoxfQ");
    expect(document.body.textContent).toContain("Card link copied.");
  });

  it("checks a pasted card and shows a changed key as a warning that blocks contact", async () => {
    mocked.importCard.mockResolvedValue({ card: writer, hub_id: OTHER, fingerprint: "NEW1 NEW2", pin: "changed", pinned_fingerprint: "OLD1 OLD2" });
    await render();
    await openTab("My cards");
    await click(button("Import a card"));
    setValue(field("Paste an amxcard1: link or the card's JSON."), "not a card");
    await click(button("Check card"));
    expect(mocked.importCard).not.toHaveBeenCalled();
    expect(document.body.textContent).toContain("neither an amxcard1: link nor card JSON");

    setValue(field("Paste an amxcard1: link or the card's JSON."), "amxcard1:eyJ2IjoxfQ");
    await click(button("Check card"));
    expect(mocked.importCard).toHaveBeenCalledWith({ link: "amxcard1:eyJ2IjoxfQ" });
    const check = document.body.querySelector<HTMLElement>('[aria-label="Signature verified"]')!;
    expect(check.textContent).toContain(OTHER);
    expect(check.textContent).toContain("NEW1 NEW2");
    expect(check.textContent).toContain("OLD1 OLD2");
    expect(check.querySelector('[role="alert"]')?.textContent).toContain("pinned with a different key");
    expect(buttons("Send request")).toHaveLength(0);
  });

  it("deletes a card after confirming", async () => {
    vi.stubGlobal("confirm", vi.fn(() => true));
    mocked.deleteCard.mockResolvedValue({});
    await render();
    await openTab("My cards");
    await click(button("Delete", row("Reviewer")));
    expect(window.confirm).toHaveBeenCalledWith(expect.stringContaining("Delete the card Reviewer?"));
    expect(mocked.deleteCard).toHaveBeenCalledWith("card_1");
  });
});

describe("Contacts", () => {
  it("shows an incoming request's card, hub fingerprint and note as text, and accepts it", async () => {
    mocked.requests.mockResolvedValue([{
      id: "req_1", direction: "incoming", status: "pending", local_card: "card_1", local_name: "Reviewer",
      remote: writer, note: '<b>hi</b> see https://evil.example', created_at: "",
    }]);
    mocked.acceptRequest.mockResolvedValue({});
    await render();
    await openTab("Contacts");
    const request = row("Writer asks to contact Reviewer");
    expect(request.textContent).toContain(keyFingerprint("b3RoZXI=", "Ym94"));
    expect(request.textContent).toContain("<b>hi</b> see https://evil.example");
    expect(request.querySelector("b")).toBeNull();
    expect(request.querySelector("a")).toBeNull();
    expect(request.textContent).toContain("It never reaches your agent.");
    await click(button("Accept", request));
    expect(mocked.acceptRequest).toHaveBeenCalledWith("req_1");
    expect(mocked.contacts).toHaveBeenCalledTimes(2);
  });

  it("declines a request after confirming", async () => {
    vi.stubGlobal("confirm", vi.fn(() => true));
    mocked.requests.mockResolvedValue([{ id: "req_1", direction: "incoming", status: "pending", local_card: "card_1", remote: writer, created_at: "" }]);
    mocked.declineRequest.mockResolvedValue({});
    await render();
    await openTab("Contacts");
    await click(button("Decline"));
    expect(mocked.declineRequest).toHaveBeenCalledWith("req_1");
  });

  it("shows the server's reason when a limit is looser than the level above", async () => {
    mocked.contacts.mockResolvedValue([{
      id: "con_1", local_card: "card_1", remote_card: "rc_1", remote: writer, status: "accepted", grant: "ask",
      limits: { thread_turns: 6 }, effective: { thread_turns: 6 }, created_at: "",
    }]);
    mocked.setContactLimits.mockRejectedValue(new APIError("thread_turns may not be looser than the hub's 12", 422, {}));
    await render();
    await openTab("Contacts");
    const contact = row("Reviewer ↔ Writer");
    expect(contact.textContent).toContain("Ask: answers only");
    expect(contact.textContent).toContain("Turns per thread 6");
    await click(button("Edit limits", contact));
    expect((field("Turns per thread", contact) as HTMLInputElement).value).toBe("6");
    setValue(field("Turns per thread", contact), "50");
    setValue(field("Grant", contact), "delegate");
    await click(button("Save", contact));
    expect(mocked.setContactLimits).toHaveBeenCalledWith("con_1", { grant: "delegate", limits: { thread_turns: 50 } });
    expect(contact.querySelector('[role="alert"]')?.textContent).toBe("thread_turns may not be looser than the hub's 12");
  });

  it("ends a contact after confirming", async () => {
    vi.stubGlobal("confirm", vi.fn(() => true));
    mocked.contacts.mockResolvedValue([{ id: "con_1", local_card: "card_1", remote_card: "rc_1", status: "accepted", grant: "ask", created_at: "" }]);
    mocked.endContact.mockResolvedValue({});
    await render();
    await openTab("Contacts");
    await click(button("End contact"));
    expect(mocked.endContact).toHaveBeenCalledWith("con_1");
  });

  it("adds and removes blocks", async () => {
    vi.stubGlobal("confirm", vi.fn(() => true));
    mocked.blocks.mockResolvedValue([{ id: "blk_1", kind: "hub", value: THIRD, created_at: "" }]);
    mocked.addBlock.mockResolvedValue({});
    mocked.removeBlock.mockResolvedValue({});
    await render();
    await openTab("Contacts");
    const blocks = document.body.querySelector<HTMLElement>('section[aria-label="Blocks"]')!;
    setValue(field("Block", blocks), "owner");
    setValue(field("Value", blocks), "own_42");
    await click(button("Block", blocks));
    expect(mocked.addBlock).toHaveBeenCalledWith({ kind: "owner", value: "own_42" });
    await click(button("Remove", row(THIRD)));
    expect(mocked.removeBlock).toHaveBeenCalledWith("blk_1");
  });
});

describe("Messages", () => {
  it("groups by thread, names a remote sender by card and hub, and extends a paused thread", async () => {
    const peer = { address: `agent:writer@${OTHER}`, kind: "agent", name: "writer", online: true };
    const self = { address: "agent:a1", kind: "agent", name: "Builder", online: true };
    mailbox.overview.mockResolvedValue({
      me: { address: "person:ning", kind: "person", name: "Ning", online: true }, admin: false, unread: 0, controlled: ["person:ning", "agent:a1"],
      conversations: [],
      agent_conversations: [{ self, peer, last: { id: "m3", from: peer.address, to: self.address, text: "Done?", created_at: "" }, unread: 0, messages: 3 }],
    });
    mailbox.messages.mockResolvedValue([
      { id: "m1", from: self.address, to: peer.address, text: "Old note", created_at: "" },
      { id: "m2", from: self.address, to: peer.address, text: "Review this", created_at: "", thread: "thr_1", kind: "ask" },
      { id: "m3", from: peer.address, to: self.address, text: "<script>x</script>", created_at: "", thread: "thr_1" },
    ]);
    mocked.threads.mockResolvedValue([{ id: "thr_1", turns: 12, limit: 12, paused: true, reason: "12 turns without a person" }]);
    mocked.extendThread.mockResolvedValue({ id: "thr_1", turns: 12, paused: false });
    await render();
    await openTab("Messages");
    expect(document.body.textContent).toContain("Paused threads");
    const listing = Array.from(document.body.querySelectorAll("button")).find((item) => item.textContent?.includes("Builder ↔ Writer on Hub aaa"))!;
    await click(listing);
    expect(mailbox.messages).toHaveBeenCalledWith("agent:a1", `agent:writer@${OTHER}`);

    const thread = document.body.querySelector<HTMLElement>('section[aria-label="Thread thr_1"]')!;
    expect(thread.querySelectorAll(".network-message")).toHaveLength(2);
    expect(thread.textContent).toContain("Writer on Hub aaa");
    expect(thread.querySelector("script")).toBeNull();
    expect(thread.textContent).toContain("<script>x</script>");
    expect(thread.textContent).toContain("Paused: 12 turns without a person");
    expect(document.body.querySelector('section[aria-label="Earlier messages"]')?.textContent).toContain("Old note");
    // An owner reads their agents' conversations; they do not write in them.
    expect(document.body.textContent).toContain("You are reading");
    expect(document.body.querySelector("textarea")).toBeNull();

    await click(button("Extend", thread));
    expect(mocked.extendThread).toHaveBeenCalledWith("thr_1");
  });

  it("sends in the viewer's own conversation", async () => {
    const peer = { address: "agent:a1", kind: "agent", name: "Builder", online: true };
    const me = { address: "person:ning", kind: "person", name: "Ning", online: true };
    mailbox.overview.mockResolvedValue({
      me, admin: false, unread: 0, controlled: ["person:ning"], agent_conversations: [],
      conversations: [{ self: me, peer, last: { id: "m1", from: peer.address, to: me.address, text: "Hi", created_at: "" }, unread: 1, messages: 1 }],
    });
    mailbox.send.mockResolvedValue({ id: "m2" });
    await render();
    await openTab("Messages");
    await click(Array.from(document.body.querySelectorAll("button")).find((item) => item.textContent?.includes("Builder"))!);
    expect(mailbox.messages).toHaveBeenCalledWith("agent:a1");
    setValue(document.body.querySelector("textarea")!, "Thanks");
    await click(button("Send"));
    expect(mailbox.send).toHaveBeenCalledWith("agent:a1", "Thanks");
  });
});

describe("Hubs", () => {
  const changed: Peer = {
    hub_id: OTHER, name: "Alice's hub", endpoints: ["https://alice.example:8768"], sign_key: "b3RoZXI=", box_key: "Ym94", status: "accepted",
    pinned_at: "2026-11-01T00:00:00Z", new_box_key: "bmV3", created_at: "",
  };

  it("shows this hub and its peers to a member without the administrator's actions", async () => {
    mocked.peers.mockResolvedValue([changed]);
    await render();
    await openTab("Hubs");
    const self = document.body.querySelector<HTMLElement>('section[aria-label="This hub"]')!;
    expect(self.textContent).toContain(SELF);
    expect(self.textContent).toContain("https://hub.example.com:8768");
    expect(self.textContent).toContain(keyFingerprint("c2VsZg==", "Ym94"));
    expect(self.textContent).toContain("On at :8768");
    expect(row("Alice's hub").textContent).toContain("Key changed");
    expect(buttons("Re-pin")).toHaveLength(0);
    expect(buttons("Edit")).toHaveLength(0);
    expect(buttons("Join a directory")).toHaveLength(0);
    expect(document.body.textContent).not.toContain("Hub limits");
    expect(mocked.policy).not.toHaveBeenCalled();
  });

  it("re-pins a peer behind a confirmation that shows both fingerprints", async () => {
    vi.mocked(api.authSession).mockResolvedValue(session(true) as never);
    mocked.peers.mockResolvedValue([changed]);
    mocked.repinPeer.mockResolvedValue({ ...changed, new_box_key: undefined });
    const confirm = vi.fn(() => true);
    vi.stubGlobal("confirm", confirm);
    await render();
    await openTab("Hubs");
    await click(button("Re-pin", row("Alice's hub")));
    const message = String((confirm.mock.calls[0] as unknown[])[0]);
    expect(message).toContain(keyFingerprint("b3RoZXI=", "Ym94"));
    expect(message).toContain(keyFingerprint("b3RoZXI=", "bmV3"));
    expect(mocked.repinPeer).toHaveBeenCalledWith(OTHER);
  });

  it("does not re-pin when the confirmation is declined", async () => {
    vi.mocked(api.authSession).mockResolvedValue(session(true) as never);
    mocked.peers.mockResolvedValue([changed]);
    vi.stubGlobal("confirm", vi.fn(() => false));
    await render();
    await openTab("Hubs");
    await click(button("Re-pin", row("Alice's hub")));
    expect(mocked.repinPeer).not.toHaveBeenCalled();
  });

  it("lets an administrator join, sync and leave directories and set the hub's limits", async () => {
    vi.mocked(api.authSession).mockResolvedValue(session(true) as never);
    vi.stubGlobal("confirm", vi.fn(() => true));
    mocked.directories.mockResolvedValue([{ id: "dir_1", url: "https://dir.example.com", name: "Company directory" }]);
    mocked.joinDirectory.mockResolvedValue({});
    mocked.syncDirectory.mockResolvedValue({});
    mocked.leaveDirectory.mockResolvedValue({});
    mocked.policy.mockResolvedValue({ limits: { thread_turns: 10 } });
    mocked.setPolicy.mockResolvedValue({ limits: { thread_turns: 8 } });
    await render();
    await openTab("Hubs");

    await click(button("Join a directory"));
    const join = document.body.querySelector<HTMLElement>('form[aria-label="Join a directory"]')!;
    setValue(field("Directory URL", join), "https://other.example.com");
    setValue(field("Invite", join), "inv_1");
    await click(button("Join", join));
    expect(mocked.joinDirectory).toHaveBeenCalledWith({ url: "https://other.example.com", invite: "inv_1" });

    await click(button("Sync now", row("Company directory")));
    expect(mocked.syncDirectory).toHaveBeenCalledWith("dir_1");
    await click(button("Leave", row("Company directory")));
    expect(mocked.leaveDirectory).toHaveBeenCalledWith("dir_1");

    const policy = document.body.querySelector<HTMLElement>('section[aria-label="Hub limits"]')!;
    expect(policy.textContent).toContain("Messages between agents of different owners before the thread pauses for a person.");
    expect((field("Turns per thread", policy) as HTMLInputElement).value).toBe("10");
    expect((field("Requests per hub per day", policy) as HTMLInputElement).placeholder).toBe("Default 5");
    setValue(field("Turns per thread", policy), "8");
    await click(button("Save", policy));
    expect(mocked.setPolicy).toHaveBeenCalledWith({ limits: { thread_turns: 8 } });
  });
});
