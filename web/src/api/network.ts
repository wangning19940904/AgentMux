// The Agent Network's management API (docs/architecture/agent-network.md
// §11.3). Every call the Network page makes is in this file, and so is every
// response shape, so paths and fields can be adjusted in one place. Like the
// mailbox, these calls always go to the Console's own server: the network
// belongs to this hub and to the person signed in to it.
//
// The types mirror the JSON tags of core/network.go and core/mailbox.go.
// Shapes the design does not spell out are marked "assumed" below.
import { APIError } from "./client";
import type { MailMessage } from "./mailbox";

// ---------------------------------------------------------------- core types

export type CardKind = "agent" | "person" | "external";
export type CardVisibility = "private" | "link" | "hub" | "directory";
export type InboundMode = "contacts_only" | "hub_and_contacts" | "open";
export type Grant = "ask" | "delegate" | "notify";
export type ContactMethodKind = "agentmux" | "a2a" | "email" | "feishu_bot" | "webhook" | "other";
export type Audience = "agents" | "people";
export type Payer = "each" | "caller";

export const CARD_VISIBILITIES: CardVisibility[] = ["private", "link", "hub", "directory"];
export const INBOUND_MODES: InboundMode[] = ["contacts_only", "hub_and_contacts", "open"];
export const GRANTS: Grant[] = ["ask", "delegate", "notify"];
export const CONTACT_METHOD_KINDS: ContactMethodKind[] = ["agentmux", "a2a", "email", "feishu_bot", "webhook", "other"];

// core.HubDescriptor
export type HubDescriptor = {
  hub_id: string;
  name?: string;
  endpoints: string[] | null;
  sign_key: string;
  box_key: string;
  issued_at: string;
};

// core.CardSkill
export type CardSkill = {
  id: string;
  name: string;
  description?: string;
  tags?: string[];
  examples?: string[];
};

// core.CardContact
export type CardContact = {
  kind: ContactMethodKind | string;
  value: string;
  audience: Audience | string;
  verified_at?: string;
};

// core.CardCapabilities: derived by the hub, never typed by the owner.
export type CardCapabilities = {
  runtime?: string;
  tools?: string[];
  machines?: string[];
  approval_mode?: string;
};

// core.PublicCard
export type PublicCard = {
  handle: string;
  kind: CardKind | string;
  name: string;
  description?: string;
  avatar?: string;
  owner_name?: string;
  owner_ref?: string;
  skills?: CardSkill[] | null;
  capabilities: CardCapabilities;
  accepts?: string[] | null;
  inbound_mode: InboundMode | string;
  contacts?: CardContact[] | null;
  version: number;
  updated_at: string;
};

// core.Card: a card as its own hub keeps it.
export type Card = PublicCard & {
  id: string;
  subject?: string;
  owner_account_id?: string;
  visibility: CardVisibility | string;
  directories?: string[] | null;
  created_at: string;
};

// core.CardDocument: a card as it is shared, signed by its hub.
export type CardDocument = {
  v: number;
  hub: HubDescriptor;
  card: PublicCard;
  signature: string;
};

// core.RemoteCard: another hub's card as this hub keeps it.
export type RemoteCard = {
  id: string;
  hub_id: string;
  handle: string;
  document: CardDocument;
  source?: string;
  imported_by?: string;
  created_at: string;
  updated_at: string;
};

export type PeerStatus = "pending_out" | "pending_in" | "accepted" | "blocked";

// core.Peer, plus (assumed) the keys a peer presented that differ from its
// pinned ones. The server refuses such a peer until an owner re-pins it.
export type Peer = {
  hub_id: string;
  name?: string;
  endpoints: string[] | null;
  sign_key: string;
  box_key: string;
  status: PeerStatus | string;
  source?: string;
  pinned_at?: string;
  last_seen_at?: string;
  last_error?: string;
  created_at: string;
  // assumed: set while the peer presents keys other than the pinned ones.
  new_sign_key?: string;
  new_box_key?: string;
};

// core.NetworkLimits. A zero or missing field means "use the level above".
export type NetworkLimits = {
  thread_turns?: number;
  pair_per_hour?: number;
  quiet_burst?: number;
  contact_turns_per_day?: number;
  contact_tokens_per_day?: number;
  requests_per_hub_per_day?: number;
  requests_per_card_per_day?: number;
  stranger_messages_per_day?: number;
};

export type LimitKey = keyof NetworkLimits;

// The limits a contact can carry; the rest are the hub's and the card's.
export const CONTACT_LIMIT_KEYS: LimitKey[] = ["thread_turns", "pair_per_hour", "quiet_burst", "contact_turns_per_day", "contact_tokens_per_day"];
export const HUB_LIMIT_KEYS: LimitKey[] = [
  "thread_turns", "pair_per_hour", "quiet_burst", "contact_turns_per_day", "contact_tokens_per_day",
  "requests_per_hub_per_day", "requests_per_card_per_day", "stranger_messages_per_day",
];

// core.DefaultNetworkLimits
export const DEFAULT_NETWORK_LIMITS: Required<NetworkLimits> = {
  thread_turns: 12,
  pair_per_hour: 40,
  quiet_burst: 20,
  contact_turns_per_day: 100,
  contact_tokens_per_day: 0,
  requests_per_hub_per_day: 5,
  requests_per_card_per_day: 20,
  stranger_messages_per_day: 3,
};

// A mailbox message with the fields the network added (core.MailMessage).
export type NetworkMailMessage = MailMessage & {
  thread?: string;
  kind?: "message" | "ask" | "answer" | "notify" | "";
};

// ------------------------------------------------- management API responses

// assumed: GET /hub answers with this hub's descriptor, the address the
// network listener is configured on and whether it is serving.
export type NetworkHub = {
  hub: HubDescriptor;
  // assumed: the server's own fingerprint of the hub's keys; computed here
  // when missing (networkModel.keyFingerprint).
  fingerprint?: string;
  // The configured [network] listen address; empty when the listener is off.
  listen?: string;
  listening: boolean;
};

// assumed: PUT /hub takes the fields an administrator may change.
export type NetworkHubUpdate = {
  name?: string;
  endpoints?: string[];
};

// What POST /cards and PUT /cards/{id} take: everything the owner writes.
// Capabilities are derived and never sent.
export type CardInput = {
  subject?: string;
  kind: CardKind | string;
  handle: string;
  name: string;
  description?: string;
  skills: CardSkill[];
  accepts: string[];
  inbound_mode: InboundMode | string;
  visibility: CardVisibility | string;
  contacts: CardContact[];
  directories?: string[];
};

// assumed: GET /cards/{id}/share answers with the card link and the signed
// document behind it.
export type CardShare = {
  link: string;
  document?: CardDocument;
};

// How a hub that presents a card compares with what this hub pinned.
// "new": never pinned; "pinned": the same keys; "changed": pinned with other
// keys, which blocks a contact until an owner re-pins the hub.
export type PinState = "new" | "pinned" | "changed";

// assumed: POST /cards/import and POST /directory/import answer with the
// stored card and what checking it found. A card whose signature does not
// verify is refused with an error instead.
export type CardImportResult = {
  card: RemoteCard;
  hub_id: string;
  fingerprint?: string;
  pin: PinState;
  // The fingerprint of the keys pinned before, when pin is "changed".
  pinned_fingerprint?: string;
};

export type ContactStatus = "accepted" | "ended";

// assumed: an accepted contact joins one of this hub's cards with a remote
// card, and carries the limits and the grant its owner set.
export type NetworkContact = {
  id: string;
  local_card: string;
  local_name?: string;
  remote_card: string;
  remote?: RemoteCard;
  // agent:<handle>@<hub id>
  remote_address?: string;
  status: ContactStatus | string;
  grant: Grant | string;
  payer?: Payer | string;
  limits?: NetworkLimits | null;
  // The limits in force: the contact's own tightened by every level above.
  effective?: NetworkLimits | null;
  owner_account_id?: string;
  owner_name?: string;
  created_at: string;
  accepted_at?: string;
};

export type RequestDirection = "incoming" | "outgoing";

// assumed: a contact request, as GET /requests lists it. For an incoming
// request `remote` is the asking card; for an outgoing one, the asked card.
export type ContactRequest = {
  id: string;
  direction: RequestDirection;
  status: "pending" | "accepted" | "declined" | string;
  local_card: string;
  local_name?: string;
  remote_card?: string;
  remote?: RemoteCard;
  // Written by the asking person; untrusted and shown as plain text.
  note?: string;
  owner_account_id?: string;
  created_at: string;
};

export type ContactLimitsUpdate = {
  grant: Grant | string;
  limits: NetworkLimits;
};

export type BlockKind = "hub" | "owner" | "address";
export const BLOCK_KINDS: BlockKind[] = ["hub", "owner", "address"];

// assumed: one block. value is a hub id, an owner_ref, or a mail address.
export type NetworkBlock = {
  id: string;
  kind: BlockKind | string;
  value: string;
  label?: string;
  owner_account_id?: string;
  created_at: string;
};

// assumed: a thread the viewer can see, with its turn count and whether a
// limit paused it.
export type NetworkThread = {
  id: string;
  a?: string;
  b?: string;
  turns: number;
  limit?: number;
  paused: boolean;
  // Why it paused, in the server's words.
  reason?: string;
  paused_at?: string;
};

// assumed: one directory this hub joined.
export type NetworkDirectory = {
  id: string;
  url: string;
  name?: string;
  status?: string;
  joined_at?: string;
  last_sync_at?: string;
  last_error?: string;
};

// assumed: one card a joined directory found.
export type DirectoryResult = {
  directory: string;
  directory_name?: string;
  document: CardDocument;
};

// assumed: GET and PUT /policy carry the hub's limits.
export type NetworkPolicy = {
  limits: NetworkLimits;
};

// ------------------------------------------------------------------- calls

const HEADERS = { "X-AgentMux-Console": "1" } as const;
const BASE = "/api/v1/network";

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method,
    cache: "no-store",
    headers: body === undefined ? HEADERS : { ...HEADERS, "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const payload = (await res.json().catch(() => ({}))) as Record<string, unknown>;
  if (!res.ok) {
    const message = typeof payload.error === "string" ? payload.error
      : typeof payload.reason === "string" ? payload.reason
      : `${path}: ${res.status}`;
    throw new APIError(message, res.status, payload);
  }
  return payload as T;
}

const id = (value: string) => encodeURIComponent(value);
// The server writes an empty list as null.
const list = <T>(items: T[] | null | undefined): T[] => items ?? [];

// What GET /hub found: a hub on the network, or no network at all (the
// routes are missing, or the server says the network is not configured).
export type NetworkHubState = { state: "ready"; hub: NetworkHub } | { state: "missing" };

// NETWORK_MISSING_STATUSES are the answers of a hub that does not have the
// Agent Network: no route (404), not built in (501), or not configured (503).
const NETWORK_MISSING_STATUSES = [404, 501, 503];

export function networkMissing(error: unknown): boolean {
  return error instanceof APIError && NETWORK_MISSING_STATUSES.includes(error.status);
}

export const networkAPI = {
  hubState: async (): Promise<NetworkHubState> => {
    try {
      return { state: "ready", hub: await networkAPI.hub() };
    } catch (error) {
      if (networkMissing(error)) return { state: "missing" };
      throw error;
    }
  },
  hub: () => call<NetworkHub>("GET", `${BASE}/hub`).then((hub) => ({
    ...hub,
    hub: { ...hub.hub, endpoints: list(hub.hub?.endpoints) },
  })),
  updateHub: (update: NetworkHubUpdate) => call<NetworkHub>("PUT", `${BASE}/hub`, update),

  peers: () => call<{ peers: Peer[] | null }>("GET", `${BASE}/peers`).then((body) => list(body.peers)),
  repinPeer: (hubID: string) => call<Peer>("POST", `${BASE}/peers/${id(hubID)}/repin`),
  removePeer: (hubID: string) => call<unknown>("DELETE", `${BASE}/peers/${id(hubID)}`),

  cards: () => call<{ cards: Card[] | null }>("GET", `${BASE}/cards`).then((body) => list(body.cards)),
  card: (cardID: string) => call<Card>("GET", `${BASE}/cards/${id(cardID)}`),
  createCard: (input: CardInput) => call<Card>("POST", `${BASE}/cards`, input),
  updateCard: (cardID: string, input: CardInput) => call<Card>("PUT", `${BASE}/cards/${id(cardID)}`, input),
  deleteCard: (cardID: string) => call<unknown>("DELETE", `${BASE}/cards/${id(cardID)}`),
  shareCard: (cardID: string) => call<CardShare>("GET", `${BASE}/cards/${id(cardID)}/share`),

  // A pasted amxcard1: link goes as {link}; pasted JSON as {document}.
  importCard: (pasted: { link: string } | { document: unknown }) => call<CardImportResult>("POST", `${BASE}/cards/import`, pasted),
  remoteCards: () => call<{ cards: RemoteCard[] | null }>("GET", `${BASE}/remote-cards`).then((body) => list(body.cards)),
  removeRemoteCard: (remoteID: string) => call<unknown>("DELETE", `${BASE}/remote-cards/${id(remoteID)}`),

  contacts: () => call<{ contacts: NetworkContact[] | null }>("GET", `${BASE}/contacts`).then((body) => list(body.contacts)),
  requestContact: (request: { local_card: string; remote_card: string; note: string }) =>
    call<ContactRequest>("POST", `${BASE}/contacts`, request),
  endContact: (contactID: string) => call<unknown>("DELETE", `${BASE}/contacts/${id(contactID)}`),
  setContactLimits: (contactID: string, update: ContactLimitsUpdate) =>
    call<NetworkContact>("PUT", `${BASE}/contacts/${id(contactID)}/limits`, update),
  requests: () => call<{ requests: ContactRequest[] | null }>("GET", `${BASE}/requests`).then((body) => list(body.requests)),
  acceptRequest: (requestID: string) => call<unknown>("POST", `${BASE}/requests/${id(requestID)}/accept`),
  declineRequest: (requestID: string) => call<unknown>("POST", `${BASE}/requests/${id(requestID)}/decline`),

  blocks: () => call<{ blocks: NetworkBlock[] | null }>("GET", `${BASE}/blocks`).then((body) => list(body.blocks)),
  addBlock: (block: { kind: BlockKind; value: string }) => call<NetworkBlock>("POST", `${BASE}/blocks`, block),
  // assumed: the block to remove is named in the path.
  removeBlock: (blockID: string) => call<unknown>("DELETE", `${BASE}/blocks/${id(blockID)}`),

  threads: () => call<{ threads: NetworkThread[] | null }>("GET", `${BASE}/threads`).then((body) => list(body.threads)),
  extendThread: (threadID: string) => call<NetworkThread>("POST", `${BASE}/threads/${id(threadID)}/extend`),

  directories: () => call<{ directories: NetworkDirectory[] | null }>("GET", `${BASE}/directories`).then((body) => list(body.directories)),
  joinDirectory: (join: { url: string; invite: string }) => call<NetworkDirectory>("POST", `${BASE}/directories`, join),
  // assumed: the directory to leave is named in the path.
  leaveDirectory: (directoryID: string) => call<unknown>("DELETE", `${BASE}/directories/${id(directoryID)}`),
  // assumed: a route the design does not list; sync now.
  syncDirectory: (directoryID: string) => call<NetworkDirectory>("POST", `${BASE}/directories/${id(directoryID)}/sync`),
  searchDirectories: (query: string, skill: string) =>
    call<{ results: DirectoryResult[] | null }>("GET", `${BASE}/directory/search?q=${id(query)}&skill=${id(skill)}`).then((body) => list(body.results)),
  importFromDirectory: (pick: { directory: string; hub_id: string; handle: string }) =>
    call<CardImportResult>("POST", `${BASE}/directory/import`, pick),

  policy: () => call<NetworkPolicy>("GET", `${BASE}/policy`),
  setPolicy: (policy: NetworkPolicy) => call<NetworkPolicy>("PUT", `${BASE}/policy`, policy),
};

export type NetworkAPI = typeof networkAPI;
