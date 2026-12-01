import type { RoomElsewhere, RoomMember, RoomPost, RoomRequest, RoomTurn, RoomView, TurnState, WakeReason } from "../api/rooms";

// The Rooms tab's model: what the page shows about a room, kept apart from
// the components so it can be tested without rendering.

export type RoomStatus = "paused" | "running" | "quiet";

// roomStatus says whether a room is paused at its budget, has requests that
// may still wake agents, or is quiet.
export function roomStatus(room: Pick<RoomView, "paused_at" | "live_requests">): RoomStatus {
  if (room.paused_at) return "paused";
  return room.live_requests.length > 0 ? "running" : "quiet";
}

export function memberIndex(members: RoomMember[]): Map<string, RoomMember> {
  return new Map(members.map((member) => [member.id, member]));
}

// activeMembers are the members still in the room, people first.
export function activeMembers(members: RoomMember[]): RoomMember[] {
  return members
    .filter((member) => member.state !== "left")
    .sort((a, b) => (a.kind === b.kind ? 0 : a.kind === "person" ? -1 : 1));
}

// defaultChoices are the agents that can be the room's default.
export function defaultChoices(members: RoomMember[]): RoomMember[] {
  return members.filter((member) => member.kind === "agent" && member.state !== "left");
}

export type WakeLine = { member: string; handle: string; reason: WakeReason };

// wakeLines are whom a post woke, by handle.
export function wakeLines(post: RoomPost, members: Map<string, RoomMember>): WakeLine[] {
  return (post.woke ?? []).map((wake) => ({
    member: wake.member,
    handle: members.get(wake.member)?.handle ?? wake.member,
    reason: wake.reason,
  }));
}

// postAuthor names who wrote a post: a member's handle and kind, or the
// name the post kept when its author has left.
export function postAuthor(post: RoomPost, members: Map<string, RoomMember>): { handle: string; name: string; agent: boolean } {
  const member = post.author ? members.get(post.author) : undefined;
  return {
    handle: member?.handle ?? "",
    name: member?.name ?? post.author_name ?? "",
    agent: member?.kind === "agent",
  };
}

// stoppableRequest is the live request a person's post opened, so the page
// can offer Stop beside it.
export function stoppableRequest(post: RoomPost, live: RoomRequest[]): RoomRequest | undefined {
  if (post.kind !== "post" || !post.request_id) return undefined;
  return live.find((request) => request.id === post.request_id);
}

// turnCounts counts a room's recent turns by state.
export function turnCounts(turns: RoomTurn[]): Record<TurnState, number> {
  const counts: Record<TurnState, number> = { pending: 0, delivered: 0, replied: 0, canceled: 0, dropped: 0, refused: 0 };
  for (const turn of turns) counts[turn.state] = (counts[turn.state] ?? 0) + 1;
  return counts;
}

// The viewer's controls over a member, mirroring what the server allows.
export function canEditRole(view: Pick<RoomView, "can" | "owned">, member: RoomMember): boolean {
  return member.state !== "left" && (view.can.manage || view.owned.includes(member.id));
}

export function canSetGrant(view: Pick<RoomView, "owned">, member: RoomMember): boolean {
  return member.kind === "agent" && member.state !== "left" && view.owned.includes(member.id);
}

export function canRemove(view: Pick<RoomView, "can" | "owned">, member: RoomMember): boolean {
  return member.state !== "left" && (view.can.manage || view.owned.includes(member.id));
}

// requestFor finds the request a turn or post belongs to among the live ones.
export function requestLabel(requestID: string | undefined, live: RoomRequest[]): RoomRequest | undefined {
  return requestID ? live.find((request) => request.id === requestID) : undefined;
}

// clampTurns keeps a number typed into a turn limit inside the server's
// bounds.
export function clampTurns(value: string, max: number): number | null {
  const n = Number.parseInt(value, 10);
  if (!Number.isFinite(n) || n < 1) return null;
  return Math.min(n, max);
}

// elsewhereGroups splits the viewer's places in other hubs' rooms into the
// invitations waiting for an answer and the rooms their agents are in; the
// declined and departed ones are left out.
export function elsewhereGroups(rooms: RoomElsewhere[]): { invitations: RoomElsewhere[]; joined: RoomElsewhere[] } {
  return {
    invitations: rooms.filter((room) => room.state === "invited"),
    joined: rooms.filter((room) => room.state === "joined"),
  };
}

// remoteTurnState says what became of a turn an agent got from another hub.
export function remoteTurnState(turn: { delivered_at?: string; reply?: string; stopped_at?: string }): "stopped" | "replied" | "delivered" | "received" {
  if (turn.stopped_at) return "stopped";
  if (turn.reply) return "replied";
  return turn.delivered_at ? "delivered" : "received";
}
