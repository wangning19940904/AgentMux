// The Agent Network's management API (docs/architecture/agent-network.md
// §11.3). Every call the Network page makes is in this file, and so is every
// response shape, so paths and fields can be adjusted in one place. Like the
// mailbox, these calls always go to the Console's own server: the network
// belongs to this hub and to the person signed in to it.
//
// The types mirror what the Go handlers write: the JSON tags of
// core/network*.go, and the views in server/network_cards.go,
// server/network_peers.go, server/network_policy.go (mailbox/policy_manage.go)
// and server/network_directory.go. The server answers a list as a bare
// array, except the directory routes, which wrap theirs.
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
  pricing?: unknown;
  version: number;
  updated_at: string;
};

// A card of this hub as the server lists it (server.networkCardView):
// core.Card, the address other hubs write to, and whether the viewer owns
// it. GET /cards also lists other owners' cards that are visible on the hub;
// those have mine false and no subject, owner_account_id or directories.
export type Card = PublicCard & {
  id: string;
  subject?: string;
  owner_account_id?: string;
  visibility: CardVisibility | string;
  directories?: string[] | null;
  created_at: string;
  // agent:<handle>@<hub id>, or person:<handle>@<hub id>.
  address: string;
  mine: boolean;
  // The card's A2A address as its owner sees it; only on an agent card the
  // viewer owns (server.networkCardA2A).
  a2a?: CardA2A;
};

// server.networkCardA2A. problem names why there is no address.
export type A2AProblem = "listener_off" | "loopback_only" | "no_lan_address";
export type CardA2A = {
  enabled: boolean;
  url?: string;
  agent_card_url?: string;
  // false for an address on the hub machine's local network.
  public: boolean;
  problem?: A2AProblem | string;
};

// core.A2AKey: lets one caller reach one card's agent over A2A.
export type A2AKey = {
  id: string;
  card_id: string;
  name: string;
  grant: "ask" | "delegate" | string;
  hint: string;
  created_by?: string;
  created_at: string;
  last_used_at?: string;
  revoked_at?: string;
};

// GET /cards/{id}/a2a
export type CardA2AState = { a2a: CardA2A; keys: A2AKey[] | null };

// POST /cards/{id}/a2a/keys: the secret is shown once and never again.
export type IssuedA2AKey = { key: A2AKey; secret: string };

// GET /contact-suggestions?subject=: what a card editor can fill in from the
// agent's own channels (server.subjectSuggestions).
export type ContactSuggestion = CardContact & { from: string };
export type SubjectSuggestions = {
  contacts: ContactSuggestion[] | null;
  a2a?: { enabled: boolean; base?: string; public: boolean; problem?: A2AProblem | string };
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
  // "link", "request", or "directory:<directory id>".
  source?: string;
  imported_by?: string;
  created_at: string;
  updated_at: string;
};

export type PeerStatus = "pending_out" | "pending_in" | "accepted" | "blocked";

// core.Peer. The server sends no fingerprint for a peer; the page computes
// one from sign_key (networkModel.keyFingerprint).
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
  // Keys the hub presented that differ from the pinned ones. The server
  // refuses such a peer until an administrator re-pins it.
  new_sign_key?: string;
  new_box_key?: string;
  key_changed_at?: string;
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

// core.DefaultNetworkLimits. GET /policy also sends them as `defaults`.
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

// GET and PUT /hub (server.networkHubView): this hub as the Console shows
// it. It carries the hub's fingerprint, not its keys.
export type NetworkHub = {
  hub_id: string;
  name?: string;
  // The addresses other hubs are told: configured_endpoints when the config
  // sets any, else stored_endpoints.
  endpoints: string[];
  fingerprint: string;
  // What PUT /hub set.
  stored_endpoints: string[];
  // From config.toml; they win over the stored ones.
  configured_endpoints: string[];
  listening: boolean;
  // The address the network listener serves on; absent when it is off.
  listen_address?: string;
  // The listener address the Console set (PUT /hub listen), and the one
  // config.toml sets, which wins and cannot be changed from the Console.
  stored_listen: string;
  configured_listen: string;
  // Why stored_listen could not be opened when the server started.
  listen_error?: string;
  // Whether this server is itself a directory.
  directory: boolean;
};

// PUT /hub changes only the fields it is given. listen turns the network
// listener on at that address (host:port or a port) or off when empty.
export type NetworkHubUpdate = {
  name?: string;
  endpoints?: string[];
  listen?: string;
};

// What POST /cards and PUT /cards/{id} take (network.CardDraft): everything
// the owner writes. A field left out keeps its value on an update, so the
// description is always sent, empty to clear it. Capabilities are derived
// and never sent. On an update the server refuses another kind, subject or
// handle.
export type CardInput = {
  subject?: string;
  kind: CardKind | string;
  handle: string;
  name: string;
  description: string;
  skills: CardSkill[];
  accepts: string[];
  inbound_mode: InboundMode | string;
  visibility: CardVisibility | string;
  contacts: CardContact[];
  directories?: string[];
};

// GET /cards/{id}/share: the card link and the signed document behind it.
// A private card answers 422.
export type CardShare = {
  link: string;
  document: CardDocument;
};

// What this hub knows of the hub that presents a card (network.Pin*).
// "new": never seen; "known": seen, but no contact pinned its keys yet;
// "pinned": the same keys as pinned; "key_changed": pinned with other keys,
// which blocks a contact until an administrator re-pins the hub.
export type PinState = "new" | "known" | "pinned" | "key_changed";

// What POST /cards/import takes: the pasted amxcard1: link (or the card's
// JSON as text) as `card`, or the parsed JSON as `document`.
export type CardImport = { card: string } | { document: unknown };

// POST /cards/import (server.networkCardImport): the stored card and what
// checking it found. A card that does not verify is refused with 422.
export type CardImportResult = {
  card: RemoteCard;
  // agent:<handle>@<hub id>
  address: string;
  hub_id: string;
  hub_name?: string;
  fingerprint: string;
  pin: PinState;
  verified: boolean;
};

export type ContactDirection = "out" | "in";
export type ContactStatus = "pending" | "accepted" | "declined" | "ended" | "expired";

// core.NetworkContact: a contact, or a request for one, between a card of
// this hub and a card of another. GET /contacts lists the accepted ones;
// GET /requests the pending ones both ways ("in": the other hub asked) and
// this hub's requests the other hub declined. Its grant and limits are at
// /contacts/{id}/limits.
export type NetworkContact = {
  // nct_…
  id: string;
  request_id: string;
  direction: ContactDirection | string;
  status: ContactStatus | string;
  local_card_id: string;
  local_handle: string;
  local_address: string;
  remote_hub_id: string;
  remote_handle: string;
  // Set while the remote card is on file here.
  remote_card_id?: string;
  // agent:<handle>@<hub id>
  remote_address: string;
  // What the remote card says about itself; untrusted, shown as plain text.
  remote_name?: string;
  remote_owner_name?: string;
  remote_hub_name?: string;
  // Written by the asking person; untrusted and shown as plain text.
  note?: string;
  requested_by?: string;
  mail_contact_id?: string;
  // Why the other hub refused this hub's request.
  problem?: string;
  requested_at: string;
  decided_at?: string;
  created_at: string;
};

// GET and PUT /contacts/{id}/limits (mailbox.ContactPolicyView): what the
// owner of the local side allows the other side.
export type ContactPolicy = {
  local: string;
  remote: string;
  // The contact's own limits; a missing field uses `above`.
  limits: NetworkLimits;
  grant: Grant | string;
  updated_by?: string;
  updated_at: string;
  // The hub's limits tightened by the card's: the contact can only be
  // stricter.
  above: NetworkLimits;
  // `above` tightened by `limits`: what is in force.
  effective: NetworkLimits;
  notes: string[] | null;
};

// PUT /contacts/{id}/limits replaces the contact's limits and grant.
// `local` names the viewer's side when they own both.
export type ContactLimitsUpdate = {
  grant: Grant | string;
  limits: NetworkLimits;
  local?: string;
};

export type BlockScope = "hub" | "owner" | "address";
export const BLOCK_SCOPES: BlockScope[] = ["hub", "owner", "address"];

// core.NetworkBlock. value is a hub id, "<hub id>/<owner_ref>", or a mail
// address.
export type NetworkBlock = {
  id: string;
  // The account the block protects: absent for the administrators, "*" for
  // every party on this hub.
  owner?: string;
  scope: BlockScope | string;
  value: string;
  note?: string;
  created_by?: string;
  created_at: string;
};

// POST /blocks. `everyone`, an administrator's, blocks for every party on
// this hub.
export type BlockInput = {
  scope: BlockScope;
  value: string;
  note?: string;
  everyone?: boolean;
};

// GET /threads (mailbox.ThreadView): a conversation between parties of
// different owners. id is the `thread` of its mail messages; a and b are
// addresses.
export type NetworkThread = {
  id: string;
  a: string;
  b: string;
  a_name?: string;
  b_name?: string;
  turns: number;
  extra_turns: number;
  // How many turns it may run before it pauses.
  limit: number;
  paused: boolean;
  // Whether the viewer owns a side and may extend it.
  can_extend: boolean;
  paused_at?: string;
  person_at?: string;
  last_at: string;
  created_at: string;
};

// One directory this hub joined (server.joinedDirectoryView).
export type NetworkDirectory = {
  id: string;
  url: string;
  hub_id: string;
  name?: string;
  endpoints: string[] | null;
  sign_key: string;
  box_key: string;
  fingerprint: string;
  joined_at: string;
  last_sync_at?: string;
  last_error?: string;
  // Set on the directory whose relay this hub receives mail through.
  relay?: RelayStatus;
};

// network.RelayStatus: the relay a hub behind NAT receives through.
export type RelayStatus = {
  directory_id?: string;
  endpoint?: string;
  connected: boolean;
  since?: string;
  last_error?: string;
};

// network.DirectorySyncResult: what one sync changed.
export type DirectorySyncResult = {
  directory_id: string;
  published: string[] | null;
  withdrawn: string[] | null;
  unchanged: number;
  errors?: string[];
};

// POST /directories answers 201 with the directory and its first sync.
export type DirectoryJoinResult = {
  directory: NetworkDirectory;
  sync: DirectorySyncResult;
  sync_error?: string;
};

// network.DirectorySearchResult: one card a joined directory listed, its
// signature checked by this hub.
export type DirectoryResult = {
  directory_id: string;
  directory_name?: string;
  hub_id: string;
  handle: string;
  address: string;
  // The fingerprint of the key that signed the card.
  fingerprint: string;
  document: CardDocument;
  updated_at: string;
};

// network.DirectorySearchResults: the answer of every directory asked.
export type DirectorySearch = {
  results: DirectoryResult[];
  // Listings dropped because their card did not verify.
  dropped: number;
  // Per directory, where its next page starts.
  next?: Record<string, string>;
  // Directories that could not be searched.
  errors: { directory_id: string; error: string }[];
};

// GET and PUT /policy (mailbox.PolicyView), administrators only.
export type NetworkPolicy = {
  defaults: NetworkLimits;
  // What the administrators set; a missing field was not set.
  hub: NetworkLimits;
  // The defaults tightened by hub.
  effective: NetworkLimits;
  // Limits per card id.
  cards: Record<string, NetworkLimits> | null;
  notes: string[] | null;
};

// PUT /policy replaces the hub's limits and, for the cards named, theirs.
export type NetworkPolicyUpdate = {
  limits: NetworkLimits;
  cards?: Record<string, NetworkLimits>;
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
  const payload = ((await res.json().catch(() => null)) ?? {}) as Record<string, unknown>;
  if (!res.ok) {
    const message = typeof payload.error === "string" ? payload.error
      : typeof payload.reason === "string" ? payload.reason
      : `${path}: ${res.status}`;
    throw new APIError(message, res.status, payload);
  }
  return payload as T;
}

const id = (value: string) => encodeURIComponent(value);
// An empty list may come as null, and a body that is not JSON reads as {}.
const list = <T>(items: T[] | null | undefined): T[] => (Array.isArray(items) ? items : []);

// What GET /hub found: a hub on the network, or no network at all. The
// current server always answers GET /hub (a hub whose listener is off says
// listening false); a hub from before the Agent Network has no route.
export type NetworkHubState = { state: "ready"; hub: NetworkHub } | { state: "missing" };

// NETWORK_MISSING_STATUSES are the answers of a hub that does not have the
// Agent Network: no route (404), not built in (501), or not available (503).
const NETWORK_MISSING_STATUSES = [404, 501, 503];

export function networkMissing(error: unknown): boolean {
  return error instanceof APIError && NETWORK_MISSING_STATUSES.includes(error.status);
}

const hubView = (hub: NetworkHub): NetworkHub => ({
  ...hub,
  endpoints: list(hub.endpoints),
  stored_endpoints: list(hub.stored_endpoints),
  configured_endpoints: list(hub.configured_endpoints),
  stored_listen: hub.stored_listen ?? "",
  configured_listen: hub.configured_listen ?? "",
});

export const networkAPI = {
  hubState: async (): Promise<NetworkHubState> => {
    try {
      return { state: "ready", hub: await networkAPI.hub() };
    } catch (error) {
      if (networkMissing(error)) return { state: "missing" };
      throw error;
    }
  },
  hub: () => call<NetworkHub>("GET", `${BASE}/hub`).then(hubView),
  updateHub: (update: NetworkHubUpdate) => call<NetworkHub>("PUT", `${BASE}/hub`, update).then(hubView),

  peers: () => call<Peer[] | null>("GET", `${BASE}/peers`).then(list),
  repinPeer: (hubID: string) => call<Peer>("POST", `${BASE}/peers/${id(hubID)}/repin`),
  removePeer: (hubID: string) => call<unknown>("DELETE", `${BASE}/peers/${id(hubID)}`),

  cards: () => call<Card[] | null>("GET", `${BASE}/cards`).then(list),
  card: (cardID: string) => call<Card>("GET", `${BASE}/cards/${id(cardID)}`),
  createCard: (input: CardInput) => call<Card>("POST", `${BASE}/cards`, input),
  updateCard: (cardID: string, input: CardInput) => call<Card>("PUT", `${BASE}/cards/${id(cardID)}`, input),
  deleteCard: (cardID: string) => call<unknown>("DELETE", `${BASE}/cards/${id(cardID)}`),
  shareCard: (cardID: string) => call<CardShare>("GET", `${BASE}/cards/${id(cardID)}/share`),
  cardA2A: (cardID: string) => call<CardA2AState>("GET", `${BASE}/cards/${id(cardID)}/a2a`),
  issueA2AKey: (cardID: string, input: { name: string; grant: string }) =>
    call<IssuedA2AKey>("POST", `${BASE}/cards/${id(cardID)}/a2a/keys`, input),
  revokeA2AKey: (cardID: string, keyID: string) => call<unknown>("DELETE", `${BASE}/cards/${id(cardID)}/a2a/keys/${id(keyID)}`),
  contactSuggestions: (subject: string) =>
    call<SubjectSuggestions>("GET", `${BASE}/contact-suggestions?subject=${encodeURIComponent(subject)}`),

  importCard: (pasted: CardImport) => call<CardImportResult>("POST", `${BASE}/cards/import`, pasted),
  remoteCards: () => call<RemoteCard[] | null>("GET", `${BASE}/remote-cards`).then(list),
  removeRemoteCard: (remoteID: string) => call<unknown>("DELETE", `${BASE}/remote-cards/${id(remoteID)}`),

  // Accepted contacts.
  contacts: () => call<NetworkContact[] | null>("GET", `${BASE}/contacts`).then(list),
  // local_card and remote_card are a card id and a remote card id.
  requestContact: (request: { local_card: string; remote_card: string; note: string }) =>
    call<NetworkContact>("POST", `${BASE}/contacts`, request),
  endContact: (contactID: string) => call<NetworkContact>("DELETE", `${BASE}/contacts/${id(contactID)}`),
  contactLimits: (contactID: string) => call<ContactPolicy>("GET", `${BASE}/contacts/${id(contactID)}/limits`),
  setContactLimits: (contactID: string, update: ContactLimitsUpdate) =>
    call<ContactPolicy>("PUT", `${BASE}/contacts/${id(contactID)}/limits`, update),
  // Requests waiting for an answer, both ways, and this hub's declined ones.
  requests: () => call<NetworkContact[] | null>("GET", `${BASE}/requests`).then(list),
  acceptRequest: (requestID: string) => call<NetworkContact>("POST", `${BASE}/requests/${id(requestID)}/accept`),
  declineRequest: (requestID: string) => call<NetworkContact>("POST", `${BASE}/requests/${id(requestID)}/decline`),

  blocks: () => call<NetworkBlock[] | null>("GET", `${BASE}/blocks`).then(list),
  addBlock: (block: BlockInput) => call<NetworkBlock>("POST", `${BASE}/blocks`, block),
  // The server also takes DELETE /blocks?id=.
  removeBlock: (blockID: string) => call<unknown>("DELETE", `${BASE}/blocks/${id(blockID)}`),

  threads: () => call<NetworkThread[] | null>("GET", `${BASE}/threads`).then(list),
  extendThread: (threadID: string) => call<NetworkThread>("POST", `${BASE}/threads/${id(threadID)}/extend`),

  // The answer also says whether this server is itself a directory
  // (`serving`), which the page does not use.
  directories: () => call<{ directories: NetworkDirectory[] | null; serving?: boolean }>("GET", `${BASE}/directories`).then((body) => list(body.directories)),
  joinDirectory: (join: { url: string; invite: string }) => call<DirectoryJoinResult>("POST", `${BASE}/directories`, join),
  leaveDirectory: (directoryID: string) => call<unknown>("DELETE", `${BASE}/directories/${id(directoryID)}`),
  syncDirectory: (directoryID: string) => call<DirectorySyncResult>("POST", `${BASE}/directories/${id(directoryID)}/sync`),
  // Receive mail through a joined directory's relay, for a hub other hubs
  // cannot reach; one relay at a time.
  setDirectoryRelay: (directoryID: string, enabled: boolean) =>
    call<NetworkDirectory>("PUT", `${BASE}/directories/${id(directoryID)}/relay`, { enabled }),
  // The server also takes hub, directory, limit and after.
  searchDirectories: (query: string, skill: string): Promise<DirectorySearch> =>
    call<Partial<DirectorySearch>>("GET", `${BASE}/directory/search?q=${id(query)}&skill=${id(skill)}`).then((body) => ({
      ...body, results: list(body.results), dropped: body.dropped ?? 0, errors: list(body.errors),
    })),
  // Answers 201 with the stored card alone: no pin state and no fingerprint
  // (networkModel.directoryImportResult fills those in). `directory` is the
  // directory's id.
  importFromDirectory: (pick: { directory: string; hub_id: string; handle: string }) =>
    call<RemoteCard>("POST", `${BASE}/directory/import`, pick),

  policy: () => call<NetworkPolicy>("GET", `${BASE}/policy`),
  setPolicy: (update: NetworkPolicyUpdate) => call<NetworkPolicy>("PUT", `${BASE}/policy`, update),
};

export type NetworkAPI = typeof networkAPI;
