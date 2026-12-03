// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api, mailboxAPI } from "../api";
import { APIError } from "../api/client";
import {
  networkAPI,
  type Card,
  type CardDocument,
  type CardImportResult,
  type ContactPolicy,
  type DirectoryResult,
  type NetworkContact,
  type NetworkDirectory,
  type NetworkHub,
  type NetworkPolicy,
  type NetworkThread,
  type Peer,
  type RemoteCard,
} from "../api/network";
import { I18nProvider } from "../i18n";
import { keyFingerprint, keyPairFingerprint } from "./networkModel";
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

// The fixtures are shaped as the Go handlers write them (server/network_*.go).

const SELF_FINGERPRINT = "a3da-jmzs-wodl-nthi-gvom-6j77";

const hub: NetworkHub = {
  hub_id: SELF, name: "Ning's hub", endpoints: ["https://hub.example.com:8768"], fingerprint: SELF_FINGERPRINT,
  stored_endpoints: ["https://hub.example.com:8768"], configured_endpoints: [],
  listening: true, listen_address: ":8768", stored_listen: ":8768", configured_listen: "", directory: false,
};

const ownCard: Card = {
  id: "card_1", handle: "reviewer", kind: "agent", name: "Reviewer", inbound_mode: "contacts_only", capabilities: { runtime: "codex" },
  version: 1, updated_at: "", visibility: "link", created_at: "", subject: "agent:a0", owner_name: "Ning",
  address: `agent:reviewer@${SELF}`, mine: true,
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
  id: "rcard_1", hub_id: OTHER, handle: "writer", source: "link", created_at: "", updated_at: "",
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

// A contact or a request between Reviewer and Writer (core.NetworkContact).
function networkContact(overrides: Partial<NetworkContact> = {}): NetworkContact {
  return {
    id: "nct_1", request_id: "req_1", direction: "in", status: "pending",
    local_card_id: "card_1", local_handle: "reviewer", local_address: "agent:a0",
    remote_hub_id: OTHER, remote_handle: "writer", remote_card_id: "rcard_1", remote_address: `agent:writer@${OTHER}`,
    remote_name: "Writer", remote_owner_name: "Alice", remote_hub_name: "Hub aaa",
    requested_at: "2026-11-20T10:00:00Z", created_at: "2026-11-20T10:00:00Z", ...overrides,
  };
}

function contactPolicy(overrides: Partial<ContactPolicy> = {}): ContactPolicy {
  return {
    local: "agent:a0", remote: `agent:writer@${OTHER}`, limits: {}, grant: "ask", updated_at: "0001-01-01T00:00:00Z",
    above: { thread_turns: 12, pair_per_hour: 40, quiet_burst: 20, contact_turns_per_day: 100, requests_per_hub_per_day: 5, requests_per_card_per_day: 20, stranger_messages_per_day: 3 },
    effective: { thread_turns: 12, pair_per_hour: 40, quiet_burst: 20, contact_turns_per_day: 100, requests_per_hub_per_day: 5, requests_per_card_per_day: 20, stranger_messages_per_day: 3 },
    notes: ["contact_tokens_per_day is stored but not enforced yet: wave 1 counts turns, and tokens follow"], ...overrides,
  };
}

function hubPolicy(set: NetworkPolicy["hub"]): NetworkPolicy {
  const defaults = { thread_turns: 12, pair_per_hour: 40, quiet_burst: 20, contact_turns_per_day: 100, requests_per_hub_per_day: 5, requests_per_card_per_day: 20, stranger_messages_per_day: 3 };
  return { defaults, hub: set, effective: { ...defaults, ...set }, cards: {}, notes: [] };
}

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
  mocked.searchDirectories.mockResolvedValue({ results: [], dropped: 0, errors: [] });
  mocked.policy.mockResolvedValue(hubPolicy({}));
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
    expect(container.textContent).toContain("Connections are not set up on this hub");
    expect(container.querySelector("pre")?.textContent).toContain("[network]");
    expect(container.querySelector("pre")?.textContent).toContain("listen");
    expect(mocked.cards).not.toHaveBeenCalled();
  });

  it("warns when the listener is off but keeps the page usable", async () => {
    mocked.hubState.mockResolvedValue({ state: "ready", hub: { ...hub, listening: false, listen_address: undefined, stored_listen: "" } });
    await render();
    expect(container.textContent).toContain("The network listener is off");
    expect(container.textContent).toContain("An administrator can turn it on under Hub.");
    expect(buttons("Turn on")).toHaveLength(0);
    expect(row("Reviewer").textContent).toContain("Yours");
  });

  it("lets an administrator turn the listener on from the warning", async () => {
    vi.mocked(api.authSession).mockResolvedValue(session(true) as never);
    const off = { ...hub, listening: false, listen_address: undefined, stored_listen: "" };
    const on = { ...hub, listening: true, listen_address: "[::]:9000", stored_listen: ":9000" };
    mocked.hubState.mockResolvedValueOnce({ state: "ready", hub: off }).mockResolvedValue({ state: "ready", hub: on });
    mocked.updateHub.mockResolvedValue(on);
    await render();
    await click(button("Turn on"));
    const form = document.body.querySelector<HTMLElement>('form[aria-label="Network listener"]')!;
    expect((field("Listen address", form) as HTMLInputElement).value).toBe(":8768");
    setValue(field("Listen address", form), ":9000");
    await click(button("Turn on", form));
    expect(mocked.updateHub).toHaveBeenCalledWith({ listen: ":9000" });
    expect(container.textContent).toContain("Network listener on at :9000.");
    expect(container.textContent).not.toContain("The network listener is off");
    await click(button("Turn off", document.body.querySelector<HTMLElement>('form[aria-label="Network listener"]')!));
    expect(mocked.updateHub).toHaveBeenLastCalledWith({ listen: "" });
  });

  it("says why the address set earlier could not be opened", async () => {
    vi.mocked(api.authSession).mockResolvedValue(session(true) as never);
    mocked.hubState.mockResolvedValue({ state: "ready", hub: { ...hub, listening: false, listen_address: undefined, listen_error: "address already in use" } });
    await render();
    expect(container.textContent).toContain("The network listener could not be opened at :8768: address already in use");
  });

  it("leaves a listener set in config.toml to the config", async () => {
    vi.mocked(api.authSession).mockResolvedValue(session(true) as never);
    mocked.hubState.mockResolvedValue({ state: "ready", hub: { ...hub, stored_listen: "", configured_listen: ":8768" } });
    await render();
    await openTab("Hubs");
    expect(container.textContent).toContain("Set by [network] listen in config.toml.");
    expect(document.body.querySelector('form[aria-label="Network listener"]')).toBeNull();
  });
});

describe("Directory", () => {
  it("shows an imported card as text and asks for contact from one of the viewer's cards", async () => {
    mocked.requestContact.mockResolvedValue(networkContact({ direction: "out" }));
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
    // A stored remote card carries no fingerprint: the page computes the
    // server's from the signing key.
    expect(view.textContent).toContain(keyFingerprint("b3RoZXI="));
    expect(view.textContent).toContain("3euy-uegr-wbzv-qn64-jpmf-3lde");
    expect(view.textContent).toContain(OTHER);
    expect(document.body.textContent).toContain("This hub has not been seen before");

    setValue(field("Note to the owner"), "Hello from Ning");
    await click(button("Send request"));
    expect(mocked.requestContact).toHaveBeenCalledWith({ local_card: "card_1", remote_card: "rcard_1", note: "Hello from Ning" });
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

  it("lists another owner's card that is visible on the hub, but not as the viewer's", async () => {
    const planner: Card = { ...ownCard, id: "card_9", handle: "planner", name: "Planner", owner_name: "Bo", visibility: "hub", subject: undefined, address: `agent:planner@${SELF}`, mine: false };
    mocked.cards.mockResolvedValue([ownCard, planner]);
    await render();
    expect(row("Reviewer").textContent).toContain("Yours");
    expect(row("Planner").textContent).toContain("This hub");
    expect(row("Planner").textContent).not.toContain("Yours");
    // Asking for contact offers only the viewer's own cards.
    await click(button("Open", row("Writer")));
    expect(Array.from((field("Ask as") as HTMLSelectElement).options).map((option) => option.value)).toEqual(["card_1"]);
    await openTab("My cards");
    expect(row("Reviewer").textContent).toContain("reviewer");
    expect(() => row("Planner")).toThrow();
  });

  it("searches directories, imports a result and shows the check before asking", async () => {
    const translator = cardDocument(THIRD, { handle: "translator", name: "Translator", skills: [{ id: "tr", name: "Translate", tags: ["zh"] }] });
    const found: DirectoryResult = {
      directory_id: "dir_1", directory_name: "Company directory", hub_id: THIRD, handle: "translator", address: `agent:translator@${THIRD}`,
      fingerprint: "aaaa-bbbb-cccc-dddd-eeee-ffff", document: translator, updated_at: "2026-11-20T10:00:00Z",
    };
    mocked.searchDirectories.mockResolvedValue({ results: [found], dropped: 0, errors: [] });
    // POST /directory/import answers with the stored card alone.
    const stored: RemoteCard = { id: "rcard_2", hub_id: THIRD, handle: "translator", document: translator, source: "directory:dir_1", created_at: "", updated_at: "" };
    mocked.importFromDirectory.mockResolvedValue(stored);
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
    expect(check.textContent).toContain("aaaa-bbbb-cccc-dddd-eeee-ffff");
    expect(check.textContent).toContain("New hub");
    expect(buttons("Send request")).toHaveLength(1);
  });

  it("keeps the results of the directories that answered and names the one that failed", async () => {
    const translator = cardDocument(THIRD, { handle: "translator", name: "Translator" });
    mocked.searchDirectories.mockResolvedValue({
      results: [{ directory_id: "dir_1", hub_id: THIRD, handle: "translator", address: `agent:translator@${THIRD}`, fingerprint: "aaaa-bbbb-cccc-dddd-eeee-ffff", document: translator, updated_at: "" }],
      dropped: 0, errors: [{ directory_id: "dir_2", error: "<i>dial tcp</i>: timeout" }],
    });
    await render();
    await click(button("Search"));
    const alert = document.body.querySelector<HTMLElement>('[role="alert"]')!;
    expect(alert.textContent).toContain("Directories could not be searched: <i>dial tcp</i>: timeout");
    expect(alert.querySelector("i")).toBeNull();
    expect(row("Translator").textContent).toContain("Directory");
  });
});

describe("My cards", () => {
  it("creates a card for one of the viewer's agents with capabilities left to the hub", async () => {
    mocked.createCard.mockResolvedValue({ ...ownCard, id: "card_2", handle: "builder", name: "Builder", subject: "agent:a1", address: `agent:builder@${SELF}` });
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
    expect(input).toMatchObject({ subject: "agent:a1", kind: "agent", handle: "builder", name: "Builder", description: "", visibility: "directory", accepts: ["ask"], inbound_mode: "contacts_only" });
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
    mocked.shareCard.mockResolvedValue({ link: "amxcard1:eyJ2IjoxfQ", document: cardDocument(SELF, { handle: "reviewer", name: "Reviewer" }) });
    await render();
    await openTab("My cards");
    await click(button("Copy card link", row("Reviewer")));
    expect(mocked.shareCard).toHaveBeenCalledWith("card_1");
    expect(writeText).toHaveBeenCalledWith("amxcard1:eyJ2IjoxfQ");
    expect(row("Reviewer").textContent).toContain("amxcard1:eyJ2IjoxfQ");
    expect(document.body.textContent).toContain("Card link copied.");
  });

  it("checks a pasted card and shows a changed key as a warning that blocks contact", async () => {
    const checked: CardImportResult = {
      card: writer, address: `agent:writer@${OTHER}`, hub_id: OTHER, hub_name: "Hub aaa",
      fingerprint: "3euy-uegr-wbzv-qn64-jpmf-3lde", pin: "key_changed", verified: true,
    };
    mocked.importCard.mockResolvedValue(checked);
    await render();
    await openTab("My cards");
    await click(button("Import a card"));
    setValue(field("Paste an amxcard1: link or the card's JSON."), "not a card");
    await click(button("Check card"));
    expect(mocked.importCard).not.toHaveBeenCalled();
    expect(document.body.textContent).toContain("neither an amxcard1: link nor card JSON");

    setValue(field("Paste an amxcard1: link or the card's JSON."), "amxcard1:eyJ2IjoxfQ");
    await click(button("Check card"));
    expect(mocked.importCard).toHaveBeenCalledWith({ card: "amxcard1:eyJ2IjoxfQ" });
    const check = document.body.querySelector<HTMLElement>('[aria-label="Signature verified"]')!;
    expect(check.textContent).toContain(OTHER);
    expect(check.textContent).toContain("3euy-uegr-wbzv-qn64-jpmf-3lde");
    expect(check.textContent).toContain("Key changed");
    expect(check.querySelector('[role="alert"]')?.textContent).toContain("pinned with a different key");
    expect(buttons("Send request")).toHaveLength(0);
  });

  it("says a hub seen before but not pinned is not pinned, and lets the viewer ask", async () => {
    mocked.importCard.mockResolvedValue({
      card: writer, address: `agent:writer@${OTHER}`, hub_id: OTHER, hub_name: "Hub aaa",
      fingerprint: "3euy-uegr-wbzv-qn64-jpmf-3lde", pin: "known", verified: true,
    } satisfies CardImportResult);
    await render();
    await openTab("My cards");
    await click(button("Import a card"));
    setValue(field("Paste an amxcard1: link or the card's JSON."), '{"v":1,"hub":{},"card":{},"signature":"sig"}');
    await click(button("Check card"));
    expect(mocked.importCard).toHaveBeenCalledWith({ document: { v: 1, hub: {}, card: {}, signature: "sig" } });
    const check = document.body.querySelector<HTMLElement>('[aria-label="Signature verified"]')!;
    expect(check.textContent).toContain("Not pinned");
    expect(check.textContent).toContain("its key is not pinned yet");
    expect(buttons("Send request")).toHaveLength(1);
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
    // GET /requests lists pending requests both ways and this hub's
    // declined ones; the remote card is on file under remote_card_id.
    mocked.requests.mockResolvedValue([
      networkContact({ note: '<b>hi</b> see https://evil.example' }),
      networkContact({ id: "nct_2", request_id: "req_2", direction: "out", status: "declined", remote_hub_id: THIRD, remote_handle: "translator", remote_card_id: undefined, remote_address: `agent:translator@${THIRD}`, remote_name: undefined, remote_owner_name: undefined, remote_hub_name: "Hub bbb", problem: "the card does not take requests" }),
    ]);
    mocked.acceptRequest.mockResolvedValue(networkContact({ status: "accepted" }));
    await render();
    await openTab("Contacts");
    const sent = row("Reviewer asked translator");
    expect(sent.textContent).toContain("Hub bbb");
    expect(sent.textContent).toContain("Declined");
    expect(buttons("Accept")).toHaveLength(1);
    const request = row("Writer asks to contact Reviewer");
    expect(request.textContent).toContain("Alice");
    expect(request.textContent).toContain("Hub aaa");
    expect(request.textContent).toContain(keyFingerprint("b3RoZXI="));
    expect(request.textContent).toContain("New hub");
    expect(request.textContent).toContain("<b>hi</b> see https://evil.example");
    expect(request.querySelector("b")).toBeNull();
    expect(request.querySelector("a")).toBeNull();
    expect(request.textContent).toContain("It never reaches your agent.");
    await click(button("Accept", request));
    expect(mocked.acceptRequest).toHaveBeenCalledWith("nct_1");
    expect(mocked.contacts).toHaveBeenCalledTimes(2);
  });

  it("declines a request after confirming", async () => {
    vi.stubGlobal("confirm", vi.fn(() => true));
    mocked.requests.mockResolvedValue([networkContact()]);
    mocked.declineRequest.mockResolvedValue(networkContact({ status: "declined" }));
    await render();
    await openTab("Contacts");
    await click(button("Decline"));
    expect(window.confirm).toHaveBeenCalledWith(expect.stringContaining("Decline the request from Writer?"));
    expect(mocked.declineRequest).toHaveBeenCalledWith("nct_1");
  });

  it("shows the server's reason when a limit is looser than the level above", async () => {
    // The contact list carries no grant or limits; each contact's are at
    // /contacts/{id}/limits.
    mocked.contacts.mockResolvedValue([networkContact({ status: "accepted", decided_at: "2026-11-21T10:00:00Z", mail_contact_id: "mc_1" })]);
    mocked.contactLimits.mockResolvedValue(contactPolicy({
      limits: { thread_turns: 6 }, updated_by: "person:ning", updated_at: "2026-11-22T10:00:00Z",
      above: { thread_turns: 10, pair_per_hour: 40, quiet_burst: 20, contact_turns_per_day: 100 },
      effective: { thread_turns: 6, pair_per_hour: 40, quiet_burst: 20, contact_turns_per_day: 100 },
    }));
    const refusal = "a level can only tighten the one above it: thread_turns 50 is looser than the card's and hub's 10";
    mocked.setContactLimits.mockRejectedValue(new APIError(refusal, 422, {}));
    await render();
    await openTab("Contacts");
    expect(mocked.contactLimits).toHaveBeenCalledWith("nct_1");
    const contact = row("Reviewer ↔ Writer");
    expect(contact.textContent).toContain("Hub aaa");
    expect(contact.textContent).toContain("Ask: answers only");
    expect(contact.textContent).toContain("Turns per thread 6");
    expect(contact.textContent).toContain("Messages per pair per hour 40");
    await click(button("Edit limits", contact));
    expect((field("Turns per thread", contact) as HTMLInputElement).value).toBe("6");
    // An empty field uses the levels above the contact, as the server gave them.
    expect((field("Turns per thread", contact) as HTMLInputElement).placeholder).toBe("Hub: 10");
    expect((field("Messages per pair per hour", contact) as HTMLInputElement).value).toBe("");
    setValue(field("Turns per thread", contact), "50");
    setValue(field("Grant", contact), "delegate");
    await click(button("Save", contact));
    expect(mocked.setContactLimits).toHaveBeenCalledWith("nct_1", { grant: "delegate", limits: { thread_turns: 50 } });
    expect(contact.querySelector('[role="alert"]')?.textContent).toBe(refusal);
  });

  it("lists a contact whose limits could not be read, without offering to edit them", async () => {
    mocked.contacts.mockResolvedValue([networkContact({ status: "accepted", remote_card_id: undefined, remote_name: undefined })]);
    mocked.contactLimits.mockRejectedValue(new APIError("there is no agent:a0 here", 422, {}));
    await render();
    await openTab("Contacts");
    // Named from the stored remote card of that hub and handle.
    const contact = row("Reviewer ↔ Writer");
    expect(contact.textContent).not.toContain("Turns per thread");
    expect(button("Edit limits", contact).disabled).toBe(true);
    expect(button("End contact", contact).disabled).toBe(false);
  });

  it("ends a contact after confirming", async () => {
    vi.stubGlobal("confirm", vi.fn(() => true));
    mocked.contacts.mockResolvedValue([networkContact({ status: "accepted" })]);
    mocked.contactLimits.mockResolvedValue(contactPolicy());
    mocked.endContact.mockResolvedValue(networkContact({ status: "ended" }));
    await render();
    await openTab("Contacts");
    await click(button("End contact"));
    expect(window.confirm).toHaveBeenCalledWith(expect.stringContaining("End the contact between Reviewer and Writer?"));
    expect(mocked.endContact).toHaveBeenCalledWith("nct_1");
  });

  it("adds and removes blocks", async () => {
    vi.stubGlobal("confirm", vi.fn(() => true));
    mocked.blocks.mockResolvedValue([{ id: "blk_1", scope: "hub", value: THIRD, note: "<u>spam</u>", created_by: "person:ning", created_at: "2026-11-20T10:00:00Z" }]);
    mocked.addBlock.mockResolvedValue({ id: "blk_2", scope: "owner", value: `${OTHER}/own_42`, created_by: "person:ning", created_at: "2026-11-28T10:00:00Z" });
    mocked.removeBlock.mockResolvedValue({ ok: true });
    await render();
    await openTab("Contacts");
    const blocks = document.body.querySelector<HTMLElement>('section[aria-label="Blocks"]')!;
    expect(row(THIRD).textContent).toContain("A hub");
    expect(row(THIRD).textContent).toContain("<u>spam</u>");
    expect(row(THIRD).querySelector("u")).toBeNull();
    setValue(field("Block", blocks), "owner");
    // An owner is named by their hub and the owner reference on their cards.
    setValue(field("Value", blocks), `${OTHER}/own_42`);
    await click(button("Block", blocks));
    expect(mocked.addBlock).toHaveBeenCalledWith({ scope: "owner", value: `${OTHER}/own_42` });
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
    const pausedThread: NetworkThread = {
      id: "thr_1", a: "agent:a1", b: `agent:writer@${OTHER}`, a_name: "Builder", b_name: "Writer", turns: 12, extra_turns: 0, limit: 12,
      paused: true, can_extend: true, paused_at: "2026-11-20T10:00:00Z", last_at: "2026-11-20T10:00:00Z", created_at: "2026-11-20T09:00:00Z",
    };
    // An administrator's list also has threads they own no side of.
    const watchedThread: NetworkThread = { ...pausedThread, id: "thr_9", a: "agent:z9", a_name: "Someone else's", can_extend: false };
    mocked.threads.mockResolvedValue([pausedThread, watchedThread]);
    mocked.extendThread.mockResolvedValue({ ...pausedThread, extra_turns: 12, limit: 24, paused: false, paused_at: undefined });
    await render();
    await openTab("Messages");
    expect(document.body.textContent).toContain("Paused threads");
    expect(row("Builder ↔ Writer").textContent).toContain("12 of 12 turns");
    expect(buttons("Extend", row("Builder ↔ Writer"))).toHaveLength(1);
    expect(buttons("Extend", row("Someone else's ↔ Writer"))).toHaveLength(0);
    const listing = Array.from(document.body.querySelectorAll("button")).find((item) => item.textContent?.includes("Builder ↔ Writer on Hub aaa"))!;
    await click(listing);
    expect(mailbox.messages).toHaveBeenCalledWith("agent:a1", `agent:writer@${OTHER}`);

    const thread = document.body.querySelector<HTMLElement>('section[aria-label="Thread thr_1"]')!;
    expect(thread.querySelectorAll(".network-message")).toHaveLength(2);
    expect(thread.textContent).toContain("Writer on Hub aaa");
    expect(thread.querySelector("script")).toBeNull();
    expect(thread.textContent).toContain("<script>x</script>");
    expect(thread.textContent).toContain("Paused: the turn limit was reached");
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
  // A peer that presented other keys carries both of them (core.Peer). Its
  // hub id is derived from the signing key, so it is the box key that differs.
  const changed: Peer = {
    hub_id: OTHER, name: "Alice's hub", endpoints: ["https://alice.example:8768"], sign_key: "b3RoZXI=", box_key: "Ym94", status: "accepted",
    source: "card", pinned_at: "2026-11-01T00:00:00Z", last_error: "this hub presented keys other than the pinned ones",
    new_sign_key: "b3RoZXI=", new_box_key: "bmV3", key_changed_at: "2026-11-20T00:00:00Z", created_at: "",
  };

  const directory: NetworkDirectory = {
    id: "dir_1", url: "https://dir.example.com", hub_id: THIRD, name: "Company directory", endpoints: ["https://dir.example.com"],
    sign_key: "ZGly", box_key: "Ym94", fingerprint: "dddd-dddd-dddd-dddd-dddd-dddd", joined_at: "2026-11-01T00:00:00Z",
  };

  it("shows this hub and its peers to a member without the administrator's actions", async () => {
    mocked.peers.mockResolvedValue([changed]);
    await render();
    await openTab("Hubs");
    const self = document.body.querySelector<HTMLElement>('section[aria-label="This hub"]')!;
    expect(self.textContent).toContain(SELF);
    expect(self.textContent).toContain("https://hub.example.com:8768");
    // The hub's own fingerprint is the server's; a peer's is computed here.
    expect(self.textContent).toContain(SELF_FINGERPRINT);
    expect(self.textContent).toContain("On at :8768");
    expect(row("Alice's hub").textContent).toContain(keyFingerprint("b3RoZXI="));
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
    mocked.repinPeer.mockResolvedValue({ ...changed, box_key: "bmV3", last_error: undefined, new_sign_key: undefined, new_box_key: undefined, key_changed_at: undefined });
    const confirm = vi.fn(() => true);
    vi.stubGlobal("confirm", confirm);
    await render();
    await openTab("Hubs");
    await click(button("Re-pin", row("Alice's hub")));
    const message = String((confirm.mock.calls[0] as unknown[])[0]);
    // Both pairs share the hub's fingerprint and differ in the box key.
    expect(message).toContain(`Old fingerprint: ${keyPairFingerprint("b3RoZXI=", "Ym94")}.`);
    expect(message).toContain(`New fingerprint: ${keyPairFingerprint("b3RoZXI=", "bmV3")}.`);
    expect(keyPairFingerprint("b3RoZXI=", "Ym94")).not.toBe(keyPairFingerprint("b3RoZXI=", "bmV3"));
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
    const synced = { directory_id: "dir_1", published: ["reviewer"], withdrawn: [], unchanged: 0 };
    mocked.directories.mockResolvedValue([directory]);
    mocked.joinDirectory.mockResolvedValue({ directory: { ...directory, id: "dir_2", url: "https://other.example.com" }, sync: { ...synced, directory_id: "dir_2" } });
    mocked.syncDirectory.mockResolvedValue(synced);
    mocked.leaveDirectory.mockResolvedValue({ ok: true });
    // `hub` is what the administrators set; `defaults` what an empty field uses.
    mocked.policy.mockResolvedValue(hubPolicy({ thread_turns: 10 }));
    mocked.setPolicy.mockResolvedValue(hubPolicy({ thread_turns: 8 }));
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

    // A hub nobody can reach receives through one directory's relay.
    mocked.setDirectoryRelay.mockResolvedValue({ ...directory, relay: { directory_id: "dir_1", connected: false } });
    await click(button("Receive through relay", row("Company directory")));
    expect(mocked.setDirectoryRelay).toHaveBeenCalledWith("dir_1", true);

    const policy = document.body.querySelector<HTMLElement>('section[aria-label="Hub limits"]')!;
    expect(policy.textContent).toContain("Messages between agents of different owners before the thread pauses for a person.");
    expect((field("Turns per thread", policy) as HTMLInputElement).value).toBe("10");
    expect((field("Requests per hub per day", policy) as HTMLInputElement).placeholder).toBe("Default 5");
    setValue(field("Turns per thread", policy), "8");
    await click(button("Save", policy));
    expect(mocked.setPolicy).toHaveBeenCalledWith({ limits: { thread_turns: 8 } });
  });

  it("shows whether the relay a hub receives through is connected, and stops it", async () => {
    vi.mocked(api.authSession).mockResolvedValue(session(true) as never);
    mocked.directories.mockResolvedValue([{ ...directory, relay: { directory_id: "dir_1", connected: true, since: "2026-12-03T04:00:00Z" } }]);
    mocked.setDirectoryRelay.mockResolvedValue(directory);
    await render();
    await openTab("Hubs");
    expect(row("Company directory").textContent).toContain("Other hubs reach this hub through this directory's relay, connected since");
    await click(button("Stop relay", row("Company directory")));
    expect(mocked.setDirectoryRelay).toHaveBeenCalledWith("dir_1", false);
  });
});
