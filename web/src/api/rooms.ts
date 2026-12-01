// Rooms of the Agent Network (docs/architecture/agent-rooms.md §10). Every
// call the Rooms tab makes is here, with the shapes the Go handlers write:
// the JSON tags of core/network_rooms.go and mailbox.RoomView. Like the rest
// of the network, these calls go to the Console's own server.
import { APIError } from "./client";
import type { MailParty } from "./mailbox";

export type ReplyMode = "default" | "all" | "mentions";
export const REPLY_MODES: ReplyMode[] = ["default", "mentions", "all"];
export type RoomGrant = "ask" | "delegate";
export type MemberState = "active" | "muted" | "left" | "invited";
export type PostKind = "post" | "reply" | "notice" | "decision";
export type WakeReason = "mention" | "everyone" | "default" | "all" | "handoff";
export type TurnState = "pending" | "delivered" | "replied" | "canceled" | "dropped" | "refused";

// core.Room
export type Room = {
  id: string;
  name: string;
  description?: string;
  reply_mode: ReplyMode;
  default_member?: string;
  request_turns: number;
  hourly_turns: number;
  share_history: boolean;
  created_by: string;
  last_seq: number;
  paused_at?: string;
  pause_reason?: string;
  budget_from?: string;
  created_at: string;
  updated_at: string;
};

// core.RoomMember
export type RoomMember = {
  id: string;
  room_id: string;
  kind: "person" | "agent";
  address: string;
  card_id?: string;
  handle: string;
  name: string;
  description?: string;
  owner_name?: string;
  role?: string;
  grant?: RoomGrant;
  state: MemberState;
  joined_seq: number;
  seen_seq: number;
  added_by?: string;
  joined_at: string;
  left_at?: string;
};

// core.RoomRequest
export type RoomRequest = {
  id: string;
  room_id: string;
  seq: number;
  by_address: string;
  by_name?: string;
  turns: number;
  stopped_at?: string;
  stopped_by?: string;
  ended_reason?: string;
  created_at: string;
};

// mailbox.RoomView
export type RoomView = Room & {
  members: RoomMember[];
  live_requests: RoomRequest[];
  me?: string;
  can: { manage: boolean; post: boolean };
  owned: string[];
  candidates?: MailParty[] | null;
};

// core.RoomPost
export type RoomPost = {
  room_id: string;
  seq: number;
  id: string;
  kind: PostKind;
  author?: string;
  author_address?: string;
  author_name?: string;
  text: string;
  request_id?: string;
  turn_id?: string;
  mentions?: string[] | null;
  woke?: { member: string; reason: WakeReason }[] | null;
  ignored?: { name: string; reason: string }[] | null;
  created_at: string;
};

// core.RoomTurn
export type RoomTurn = {
  id: string;
  room_id: string;
  request_id: string;
  member_id: string;
  reason: WakeReason;
  cause_seq: number;
  cause_address: string;
  state: TurnState;
  through_seq?: number;
  attempts?: number;
  error?: string;
  created_at: string;
  delivered_at?: string;
  finished_at?: string;
};

// core.RoomDecision
export type RoomDecision = {
  id: string;
  room_id: string;
  seq?: number;
  text: string;
  by_address: string;
  by_name?: string;
  proposed: boolean;
  created_at: string;
  digested_at?: string;
};

// mailbox.RoomSettings: a field left out is unchanged.
export type RoomSettings = Partial<{
  name: string;
  description: string;
  reply_mode: ReplyMode;
  default_member: string;
  request_turns: number;
  hourly_turns: number;
  share_history: boolean;
}>;

export type MemberChange = Partial<{ role: string; grant: RoomGrant; muted: boolean }>;

// mailbox.RoomElsewhere: on this hub, one of the viewer's agents in a room
// another hub orders (core.RoomRemote), with the turns it got there.
export type RoomElsewhere = {
  id: string;
  host_hub: string;
  host_name?: string;
  room_id: string;
  room_name: string;
  description?: string;
  card_id: string;
  handle: string;
  agent_address: string;
  agent_name?: string;
  inviter_name?: string;
  inviter_card: string;
  role?: string;
  grant: RoomGrant;
  state: "invited" | "joined" | "declined" | "left";
  created_at: string;
  updated_at: string;
  turns: RemoteTurn[];
};

// core.RoomRemoteTurn
export type RemoteTurn = {
  turn_id: string;
  remote_id: string;
  request_id: string;
  cause_name?: string;
  text: string;
  received_at: string;
  delivered_at?: string;
  reply?: string;
  replied_at?: string;
  stopped_at?: string;
};

const HEADERS = { "X-AgentMux-Console": "1" } as const;
const BASE = "/api/v1/network/rooms";

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method,
    cache: "no-store",
    headers: body === undefined ? HEADERS : { ...HEADERS, "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const payload = ((await res.json().catch(() => null)) ?? {}) as Record<string, unknown>;
  if (!res.ok) {
    const message = typeof payload.error === "string" ? payload.error : `${path}: ${res.status}`;
    throw new APIError(message, res.status, payload);
  }
  return payload as T;
}

const id = (value: string) => encodeURIComponent(value);
const list = <T>(items: T[] | null | undefined): T[] => (Array.isArray(items) ? items : []);

// roomView fills the lists the server may send as null.
export const roomView = (room: RoomView): RoomView => ({
  ...room,
  members: list(room.members),
  live_requests: list(room.live_requests),
  owned: list(room.owned),
  candidates: list(room.candidates),
});

export const roomsAPI = {
  rooms: () => call<{ rooms: RoomView[] | null }>("GET", BASE).then((body) => list(body.rooms).map(roomView)),
  create: (settings: RoomSettings) => call<RoomView>("POST", BASE, settings).then(roomView),
  room: (roomID: string) => call<RoomView>("GET", `${BASE}/${id(roomID)}`).then(roomView),
  update: (roomID: string, settings: RoomSettings) => call<RoomView>("PUT", `${BASE}/${id(roomID)}`, settings).then(roomView),
  addMember: (roomID: string, add: { address?: string; card_id?: string; role?: string }) =>
    call<RoomMember>("POST", `${BASE}/${id(roomID)}/members`, add),
  updateMember: (roomID: string, memberID: string, change: MemberChange) =>
    call<RoomMember>("PUT", `${BASE}/${id(roomID)}/members/${id(memberID)}`, change),
  removeMember: (roomID: string, memberID: string) => call<unknown>("DELETE", `${BASE}/${id(roomID)}/members/${id(memberID)}`),
  posts: (roomID: string) => call<{ posts: RoomPost[] | null }>("GET", `${BASE}/${id(roomID)}/posts`).then((body) => list(body.posts)),
  post: (roomID: string, text: string) => call<RoomPost>("POST", `${BASE}/${id(roomID)}/posts`, { text }),
  // An empty requestID stops every live request of the room.
  stop: (roomID: string, requestID = "") => call<{ stopped: number }>("POST", `${BASE}/${id(roomID)}/stop`, { request_id: requestID }),
  extend: (roomID: string) => call<RoomView>("POST", `${BASE}/${id(roomID)}/extend`, {}).then(roomView),
  decisions: (roomID: string) =>
    call<{ decisions: RoomDecision[] | null }>("GET", `${BASE}/${id(roomID)}/decisions`).then((body) => list(body.decisions)),
  decide: (roomID: string, text: string, seq = 0) => call<RoomDecision>("POST", `${BASE}/${id(roomID)}/decisions`, { text, seq }),
  turns: (roomID: string) => call<{ turns: RoomTurn[] | null }>("GET", `${BASE}/${id(roomID)}/turns`).then((body) => list(body.turns)),

  // The viewer's agents in rooms other hubs order.
  elsewhere: () => call<{ rooms: RoomElsewhere[] | null }>("GET", `${BASE}/elsewhere`)
    .then((body) => list(body.rooms).map((room) => ({ ...room, turns: list(room.turns) }))),
  answer: (remoteID: string, accept: boolean, grant: RoomGrant = "ask") =>
    call<RoomElsewhere>("POST", `${BASE}/elsewhere/${id(remoteID)}/${accept ? "accept" : "decline"}`, accept ? { grant } : {}),
  setElsewhereGrant: (remoteID: string, grant: RoomGrant) => call<RoomElsewhere>("PUT", `${BASE}/elsewhere/${id(remoteID)}`, { grant }),
  leaveElsewhere: (remoteID: string) => call<RoomElsewhere>("POST", `${BASE}/elsewhere/${id(remoteID)}/leave`, {}),
};

export type RoomsAPI = typeof roomsAPI;
