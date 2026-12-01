// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { roomsAPI, type RoomElsewhere, type RoomPost, type RoomView } from "../api/rooms";
import { I18nProvider } from "../i18n";
import { NetworkRooms } from "./NetworkRooms";
import type { NetworkShared } from "./NetworkPanel";

vi.mock("../api/rooms", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/rooms")>();
  const calls = Object.fromEntries(Object.keys(actual.roomsAPI).map((name) => [name, vi.fn()]));
  return { ...actual, roomsAPI: calls };
});

const mocked = roomsAPI as unknown as Record<keyof typeof roomsAPI, ReturnType<typeof vi.fn>>;

// Shaped as mailbox.RoomView and core.RoomPost write them.
const room: RoomView = {
  id: "room_1", name: "Release 4.2", description: "Ship by Friday", reply_mode: "default", default_member: "rmm_planner",
  request_turns: 8, hourly_turns: 30, share_history: false, created_by: "person:ning", last_seq: 4, created_at: "", updated_at: "",
  members: [
    { id: "rmm_ning", room_id: "room_1", kind: "person", address: "person:ning", handle: "ning", name: "Ning", state: "active", joined_seq: 0, seen_seq: 0, joined_at: "" },
    { id: "rmm_planner", room_id: "room_1", kind: "agent", address: "agent:a1", handle: "planner", name: "Planner", owner_name: "Ning", role: "plans the release", grant: "ask", state: "active", joined_seq: 0, seen_seq: 3, joined_at: "" },
    { id: "rmm_reviewer", room_id: "room_1", kind: "agent", address: "agent:a2", handle: "reviewer", name: "Reviewer", owner_name: "Bob", grant: "ask", state: "active", joined_seq: 1, seen_seq: 1, joined_at: "" },
  ],
  live_requests: [{ id: "rrq_1", room_id: "room_1", seq: 3, by_address: "person:ning", by_name: "Ning", turns: 2, created_at: "" }],
  me: "rmm_ning", can: { manage: true, post: true }, owned: ["rmm_ning", "rmm_planner"], candidates: [],
};

const posts: RoomPost[] = [
  { room_id: "room_1", seq: 3, id: "rmp_3", kind: "post", author: "rmm_ning", author_name: "Ning", text: "@planner what blocks us? <b>now</b>", request_id: "rrq_1",
    woke: [{ member: "rmm_planner", reason: "mention" }], ignored: [{ name: "plannr", reason: "is not in this room" }], created_at: "" },
  { room_id: "room_1", seq: 4, id: "rmp_4", kind: "reply", author: "rmm_planner", author_name: "Planner", text: "The review. @reviewer can you look?", request_id: "rrq_1",
    turn_id: "rmt_1", woke: [{ member: "rmm_reviewer", reason: "handoff" }], created_at: "" },
];

let container: HTMLDivElement;
let root: Root;

async function flush() {
  await act(async () => { for (let i = 0; i < 8; i += 1) await Promise.resolve(); });
}

function button(label: string, parent: ParentNode = document.body): HTMLButtonElement {
  const found = Array.from(parent.querySelectorAll("button")).find((item) => item.textContent?.trim().startsWith(label));
  if (!found) throw new Error(`Button not found: ${label}`);
  return found;
}

async function click(element: HTMLElement) {
  await act(async () => { element.click(); });
  await flush();
}

function setValue(element: HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement, value: string) {
  const prototype = Object.getPrototypeOf(element) as object;
  Object.getOwnPropertyDescriptor(prototype, "value")!.set!.call(element, value);
  act(() => { element.dispatchEvent(new Event(element instanceof HTMLSelectElement ? "change" : "input", { bubbles: true })); });
}

async function openRoom() {
  await act(async () => {
    root.render(<I18nProvider language="en"><NetworkRooms shared={{} as NetworkShared} /></I18nProvider>);
  });
  await flush();
  await click(button("Release 4.2"));
}

beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  mocked.rooms.mockResolvedValue([room]);
  mocked.room.mockResolvedValue(room);
  mocked.posts.mockResolvedValue(posts);
  mocked.turns.mockResolvedValue([]);
  mocked.elsewhere.mockResolvedValue([]);
  mocked.decisions.mockResolvedValue([{ id: "rmd_1", room_id: "room_1", text: "use PostgreSQL 18", by_address: "agent:a1", by_name: "Planner", proposed: true, created_at: "" }]);
});

afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
  document.body.innerHTML = "";
  vi.clearAllMocks();
});

describe("Rooms", () => {
  it("lists rooms and shows the conversation with who was woken and why", async () => {
    await openRoom();
    expect(document.body.textContent).toContain("1 live requests");
    const conversation = document.body.querySelector<HTMLElement>('section[aria-label="Conversation"]')!;
    expect(conversation.querySelector("b")).toBeNull();
    expect(conversation.textContent).toContain("@planner what blocks us? <b>now</b>");
    expect(conversation.textContent).toContain("Woke @planner · mentioned");
    expect(conversation.textContent).toContain("Woke @reviewer · hand-off");
    expect(conversation.textContent).toContain("@plannr is not in this room");
    // Roles show beside members; the owner's grant control only for agents the viewer owns.
    const members = document.body.querySelector<HTMLElement>('section[aria-label="Members"]')!;
    expect(members.querySelector<HTMLInputElement>('input[aria-label="Role in this room @planner"]')!.value).toBe("plans the release");
    expect(members.querySelectorAll("select")).toHaveLength(1);
    expect(document.body.textContent).toContain("use PostgreSQL 18");
    expect(document.body.textContent).toContain("proposed by Planner");
  });

  it("posts, stops a request and stops all", async () => {
    mocked.post.mockResolvedValue({});
    mocked.stop.mockResolvedValue({ stopped: 1 });
    await openRoom();
    setValue(document.body.querySelector<HTMLTextAreaElement>(".rooms-composer textarea")!, "@reviewer ship it");
    await click(button("Post"));
    expect(mocked.post).toHaveBeenCalledWith("room_1", "@reviewer ship it");
    // Stop sits beside the post that opened the live request.
    const opener = document.body.querySelector<HTMLElement>('li[data-seq="3"]')!;
    await click(button("Stop", opener));
    expect(mocked.stop).toHaveBeenCalledWith("room_1", "rrq_1");
    expect(document.body.querySelector('li[data-seq="4"] .rooms-stop')).toBeNull();
    await click(button("Stop all"));
    expect(mocked.stop).toHaveBeenCalledWith("room_1");
  });

  it("shows a paused room and extends it", async () => {
    const paused = { ...room, paused_at: "2026-12-01T10:00:00Z" };
    mocked.rooms.mockResolvedValue([paused]);
    mocked.room.mockResolvedValue(paused);
    mocked.extend.mockResolvedValue(room);
    await openRoom();
    expect(document.body.textContent).toContain("used its hourly budget of 30 agent turns and paused");
    await click(button("Extend"));
    expect(mocked.extend).toHaveBeenCalledWith("room_1");
  });

  it("creates a room", async () => {
    mocked.rooms.mockResolvedValue([]);
    mocked.create.mockResolvedValue({ ...room, id: "room_2" });
    await act(async () => {
      root.render(<I18nProvider language="en"><NetworkRooms shared={{} as NetworkShared} /></I18nProvider>);
    });
    await flush();
    expect(document.body.textContent).toContain("No rooms yet");
    await click(button("New room"));
    const form = document.body.querySelector<HTMLFormElement>('form[aria-label="New room"]')!;
    setValue(form.querySelector("input")!, "Incidents");
    setValue(form.querySelector("select")!, "mentions");
    await click(button("Create room", form));
    expect(mocked.create).toHaveBeenCalledWith({ name: "Incidents", description: "", reply_mode: "mentions" });
  });

  it("answers an invitation from another hub with a grant, and shows a joined room's turns", async () => {
    const base: RoomElsewhere = {
      id: "rmr_1", host_hub: "hxaaaaaaaaaaaaaaaa", host_name: "Host hub", room_id: "room_9", room_name: "Launch", card_id: "card_1",
      handle: "reviewer", agent_address: "agent:a2", agent_name: "Reviewer", inviter_name: "Alice", inviter_card: "agent:planner@hxaaaaaaaaaaaaaaaa",
      role: "reviews <b>migrations</b>", grant: "ask", state: "invited", created_at: "", updated_at: "", turns: [],
    };
    const joined: RoomElsewhere = {
      ...base, id: "rmr_2", room_name: "Ops", state: "joined", grant: "delegate",
      turns: [
        { turn_id: "rmt_1", remote_id: "rmr_2", request_id: "rrq_1", cause_name: "Alice", text: "", received_at: "", delivered_at: "x", reply: "Done." },
        { turn_id: "rmt_2", remote_id: "rmr_2", request_id: "rrq_2", cause_name: "Bob", text: "", received_at: "", delivered_at: "x", stopped_at: "y" },
      ],
    };
    mocked.elsewhere.mockResolvedValue([base, joined, { ...base, id: "rmr_3", state: "declined", room_name: "Old" }]);
    mocked.answer.mockResolvedValue({ ...base, state: "joined" });
    mocked.leaveElsewhere.mockResolvedValue({ ...joined, state: "left" });
    await openRoom();
    const section = document.body.querySelector<HTMLElement>('section[aria-label="Your agents in rooms on other hubs"]')!;
    expect(section.textContent).toContain("Alice on Host hub invites Reviewer to “Launch”");
    expect(section.querySelector("b")).toBeNull();
    expect(section.textContent).not.toContain("Old");
    expect(section.textContent).toContain("Answered: Done.");
    expect(section.textContent).toContain("stopped on the host");
    const invitation = section.querySelector<HTMLElement>(".rooms-invitation")!;
    setValue(invitation.querySelector("select")!, "delegate");
    await click(button("Accept", invitation));
    expect(mocked.answer).toHaveBeenCalledWith("rmr_1", true, "delegate");
    await click(button("Leave", section.querySelector<HTMLElement>(".rooms-joined")!));
    expect(mocked.leaveElsewhere).toHaveBeenCalledWith("rmr_2");
  });
});
