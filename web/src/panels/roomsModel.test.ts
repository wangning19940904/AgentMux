import { describe, expect, it } from "vitest";
import type { RoomMember, RoomPost, RoomRequest, RoomTurn } from "../api/rooms";
import {
  activeMembers, canEditRole, canRemove, canSetGrant, clampTurns, defaultChoices, memberIndex, postAuthor,
  elsewhereGroups, remoteTurnState, roomStatus, stoppableRequest, turnCounts, wakeLines,
} from "./roomsModel";
import { roomsEn, roomsZh, translateRooms } from "./roomsText";

function member(overrides: Partial<RoomMember>): RoomMember {
  return {
    id: "rmm_1", room_id: "room_1", kind: "agent", address: "agent:a1", handle: "planner", name: "Planner",
    state: "active", joined_seq: 0, seen_seq: 0, joined_at: "", ...overrides,
  };
}

const alice = member({ id: "rmm_alice", kind: "person", address: "person:alice", handle: "alice", name: "Alice" });
const planner = member({ id: "rmm_planner" });
const reviewer = member({ id: "rmm_reviewer", address: "agent:a2", handle: "reviewer", name: "Reviewer", owner_name: "Bob", grant: "ask" });
const gone = member({ id: "rmm_gone", handle: "gone", state: "left" });
const request: RoomRequest = { id: "rrq_1", room_id: "room_1", seq: 3, by_address: "person:alice", turns: 2, created_at: "" };

function post(overrides: Partial<RoomPost>): RoomPost {
  return { room_id: "room_1", seq: 3, id: "rmp_1", kind: "post", text: "", created_at: "", ...overrides };
}

describe("rooms model", () => {
  it("says whether a room is paused, running or quiet", () => {
    expect(roomStatus({ paused_at: "2026-12-01T10:00:00Z", live_requests: [request] })).toBe("paused");
    expect(roomStatus({ live_requests: [request] })).toBe("running");
    expect(roomStatus({ live_requests: [] })).toBe("quiet");
  });

  it("lists the members still in the room, people first, and the agents that can be the default", () => {
    expect(activeMembers([planner, gone, alice, reviewer]).map((m) => m.handle)).toEqual(["alice", "planner", "reviewer"]);
    expect(defaultChoices([planner, gone, alice, reviewer]).map((m) => m.handle)).toEqual(["planner", "reviewer"]);
  });

  it("names whom a post woke and why, and who wrote it", () => {
    const members = memberIndex([alice, planner, reviewer]);
    const woke = post({ author: "rmm_alice", woke: [{ member: "rmm_planner", reason: "mention" }, { member: "rmm_x", reason: "handoff" }] });
    expect(wakeLines(woke, members)).toEqual([
      { member: "rmm_planner", handle: "planner", reason: "mention" },
      { member: "rmm_x", handle: "rmm_x", reason: "handoff" },
    ]);
    expect(postAuthor(woke, members)).toEqual({ handle: "alice", name: "Alice", agent: false });
    expect(postAuthor(post({ author: "rmm_planner" }), members).agent).toBe(true);
    // An author who left keeps the name on the post.
    expect(postAuthor(post({ author: "rmm_gone", author_name: "Gone" }), members)).toEqual({ handle: "", name: "Gone", agent: false });
  });

  it("offers Stop only beside the person's post that opened a live request", () => {
    expect(stoppableRequest(post({ request_id: "rrq_1" }), [request])).toBe(request);
    expect(stoppableRequest(post({ request_id: "rrq_1", kind: "reply" }), [request])).toBeUndefined();
    expect(stoppableRequest(post({ request_id: "rrq_2" }), [request])).toBeUndefined();
    expect(stoppableRequest(post({}), [request])).toBeUndefined();
  });

  it("counts turns by state", () => {
    const turn = (state: RoomTurn["state"]): RoomTurn => ({
      id: state, room_id: "room_1", request_id: "rrq_1", member_id: "rmm_planner", reason: "mention", cause_seq: 1, cause_address: "", state, created_at: "",
    });
    expect(turnCounts([turn("replied"), turn("replied"), turn("canceled"), turn("refused")])).toMatchObject({ replied: 2, canceled: 1, refused: 1, pending: 0 });
  });

  it("shows member controls as the server allows them", () => {
    const manager = { can: { manage: true, post: true }, owned: ["rmm_alice", "rmm_planner"] };
    const bob = { can: { manage: false, post: true }, owned: ["rmm_reviewer"] };
    // The manager writes roles and removes anyone; only an owner sets a grant.
    expect(canEditRole(manager, reviewer)).toBe(true);
    expect(canSetGrant(manager, reviewer)).toBe(false);
    expect(canSetGrant(manager, planner)).toBe(true);
    expect(canSetGrant(manager, alice)).toBe(false);
    expect(canEditRole(bob, planner)).toBe(false);
    expect(canSetGrant(bob, reviewer)).toBe(true);
    expect(canRemove(bob, reviewer)).toBe(true);
    expect(canRemove(bob, planner)).toBe(false);
    expect(canRemove(manager, gone)).toBe(false);
  });

  it("keeps a typed turn limit inside the server's bounds", () => {
    expect(clampTurns("12", 50)).toBe(12);
    expect(clampTurns("900", 500)).toBe(500);
    expect(clampTurns("0", 50)).toBeNull();
    expect(clampTurns("x", 50)).toBeNull();
  });

  it("has every word in both languages", () => {
    expect(Object.keys(roomsZh).sort()).toEqual(Object.keys(roomsEn).sort());
    expect(translateRooms("en", "rooms.liveRequest", { seq: 3, turns: 2, max: 8 })).toBe("Request #3: 2 of 8 turns");
    expect(translateRooms("zh", "rooms.status.running", { count: 2 })).toBe("2 个进行中的请求");
  });

  it("splits places in other hubs' rooms and says what became of their turns", () => {
    const place = (id: string, state: "invited" | "joined" | "declined" | "left") => ({
      id, host_hub: "hx", room_id: "r", room_name: "R", card_id: "c", handle: "h", agent_address: "agent:a", inviter_card: "agent:p@hx",
      grant: "ask" as const, state, created_at: "", updated_at: "", turns: [],
    });
    const groups = elsewhereGroups([place("1", "invited"), place("2", "joined"), place("3", "declined"), place("4", "left")]);
    expect(groups.invitations.map((p) => p.id)).toEqual(["1"]);
    expect(groups.joined.map((p) => p.id)).toEqual(["2"]);
    expect(remoteTurnState({})).toBe("received");
    expect(remoteTurnState({ delivered_at: "x" })).toBe("delivered");
    expect(remoteTurnState({ delivered_at: "x", reply: "ok" })).toBe("replied");
    expect(remoteTurnState({ delivered_at: "x", reply: "ok", stopped_at: "y" })).toBe("stopped");
  });
});
