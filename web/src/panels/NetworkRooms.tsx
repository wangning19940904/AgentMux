import { CircleStop, DoorOpen, Gavel, Play, Plus, Send } from "lucide-react";
import { useCallback, useMemo, useState, type FormEvent, type KeyboardEvent } from "react";
import {
  REPLY_MODES, roomsAPI,
  type ReplyMode, type RoomDecision, type RoomElsewhere, type RoomGrant, type RoomMember, type RoomPost, type RoomTurn, type RoomView,
} from "../api/rooms";
import { usePolling } from "../hooks/usePolling";
import { useAsync } from "../useAsync";
import type { NetworkShared } from "./NetworkPanel";
import { errorText } from "./networkModel";
import { useNetworkDates } from "./networkText";
import {
  activeMembers, canEditRole, canRemove, canSetGrant, clampTurns, defaultChoices, elsewhereGroups, memberIndex,
  postAuthor, remoteTurnState, roomStatus, stoppableRequest, wakeLines,
} from "./roomsModel";
import { useRoomsText } from "./roomsText";
import "./NetworkRooms.css";

// Rooms (docs/architecture/agent-rooms.md): the rooms the viewer can read,
// and one room open: its conversation with whom each post woke and why,
// Stop beside every live request, the pause with Extend, its members and
// their roles, its settings and its decision log. The server decides what
// the viewer may do; the page only hides controls it would refuse.

const POLL_INTERVAL_MS = 5_000;

// The tab takes the page's shared state like the others, though rooms need
// none of it yet.
export function NetworkRooms(_props: { shared: NetworkShared }) {
  const t = useRoomsText();
  const rooms = useAsync(() => roomsAPI.rooms(), []);
  const [openID, setOpenID] = useState("");
  usePolling(useCallback(() => void rooms.reload(), [rooms.reload]), POLL_INTERVAL_MS * 3);

  return (
    <section className="surface" aria-label={t("rooms.title")}>
      <div className="surface-header">
        <div>
          <h2>{t("rooms.title")}</h2>
          <p>{t("rooms.subtitle")}</p>
        </div>
      </div>
      {rooms.error && <div className="surface-body"><div className="session-notice error" role="alert">{t("rooms.failed", { error: errorText(rooms.error) })}</div></div>}
      <Elsewhere />
      <div className="rooms-layout">
        <div className="rooms-list">
          <NewRoom onCreated={async (room) => { await rooms.reload(); setOpenID(room.id); }} />
          {!rooms.data && !rooms.error && <div className="empty-state">…</div>}
          {rooms.data && rooms.data.length === 0 && <div className="empty-state">{t("rooms.empty")}</div>}
          {(rooms.data ?? []).map((room) => {
            const status = roomStatus(room);
            return (
              <button key={room.id} type="button" className={`rooms-row${room.id === openID ? " active" : ""}`} onClick={() => setOpenID(room.id)}>
                <span className="rooms-row-name">{room.name}</span>
                <span className={`rooms-status rooms-status-${status}`}>
                  {status === "running" ? t("rooms.status.running", { count: room.live_requests.length }) : t(`rooms.status.${status}`)}
                </span>
                <span className="muted">{t("rooms.membersCount", { count: activeMembers(room.members).length })}</span>
              </button>
            );
          })}
        </div>
        <div className="rooms-pane">
          {openID ? <OpenRoom key={openID} roomID={openID} onChanged={() => void rooms.reload()} /> : <div className="empty-state">{t("rooms.choose")}</div>}
        </div>
      </div>
    </section>
  );
}

function NewRoom({ onCreated }: { onCreated: (room: RoomView) => Promise<void> }) {
  const t = useRoomsText();
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [mode, setMode] = useState<ReplyMode>("default");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  if (!open) {
    return <button type="button" className="ghost-action rooms-new" onClick={() => setOpen(true)}><Plus size={15} /> {t("rooms.new")}</button>;
  }
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setBusy(true);
    setError("");
    try {
      const room = await roomsAPI.create({ name, description, reply_mode: mode });
      setOpen(false);
      setName("");
      setDescription("");
      await onCreated(room);
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };
  return (
    <form className="rooms-form" onSubmit={submit} aria-label={t("rooms.new")}>
      <label>{t("rooms.name")}<input value={name} onChange={(e) => setName(e.target.value)} required maxLength={120} /></label>
      <label>{t("rooms.description")}<textarea value={description} onChange={(e) => setDescription(e.target.value)} rows={2} /></label>
      <label>{t("rooms.replyMode")}
        <select value={mode} onChange={(e) => setMode(e.target.value as ReplyMode)}>
          {REPLY_MODES.map((m) => <option key={m} value={m}>{t(`rooms.replyMode.${m}`)}</option>)}
        </select>
      </label>
      {error && <div className="session-notice error" role="alert">{error}</div>}
      <div className="table-actions">
        <button type="button" className="ghost-action" onClick={() => setOpen(false)}>×</button>
        <button type="submit" className="primary-action" disabled={busy || !name.trim()}>{t("rooms.create")}</button>
      </div>
    </form>
  );
}

function OpenRoom({ roomID, onChanged }: { roomID: string; onChanged: () => void }) {
  const t = useRoomsText();
  const room = useAsync(() => roomsAPI.room(roomID), [roomID]);
  const posts = useAsync(() => roomsAPI.posts(roomID), [roomID]);
  const turns = useAsync(() => roomsAPI.turns(roomID), [roomID]);
  const decisions = useAsync(() => roomsAPI.decisions(roomID), [roomID]);
  const [error, setError] = useState("");

  const reload = useCallback(async () => {
    await Promise.all([room.reload(), posts.reload(), turns.reload(), decisions.reload()]);
  }, [room.reload, posts.reload, turns.reload, decisions.reload]);
  usePolling(useCallback(() => void reload(), [reload]), POLL_INTERVAL_MS);

  const act = useCallback(async (action: () => Promise<unknown>) => {
    setError("");
    try {
      await action();
      await reload();
      onChanged();
    } catch (err) {
      setError(errorText(err));
    }
  }, [reload, onChanged]);

  const view = room.data;
  if (!view) {
    return room.error ? <div className="session-notice error" role="alert">{t("rooms.failed", { error: errorText(room.error) })}</div> : <div className="empty-state">…</div>;
  }
  return (
    <div className="rooms-open">
      <header className="rooms-head">
        <div>
          <h3>{view.name}</h3>
          {view.description && <p className="muted">{view.description}</p>}
        </div>
        {view.live_requests.length > 0 && view.can.post && (
          <button type="button" className="ghost-action danger-action" title={t("rooms.stopHint")} onClick={() => void act(() => roomsAPI.stop(roomID))}>
            <CircleStop size={15} /> {t("rooms.stopAll")}
          </button>
        )}
      </header>
      {view.paused_at && (
        <div className="session-notice warning rooms-paused" role="status">
          <span>{t("rooms.paused", { count: view.hourly_turns })}</span>
          {(view.can.post || view.can.manage) && (
            <button type="button" className="primary-action" onClick={() => void act(() => roomsAPI.extend(roomID))}><Play size={15} /> {t("rooms.extend")}</button>
          )}
        </div>
      )}
      {error && <div className="session-notice error" role="alert">{error}</div>}
      <div className="rooms-columns">
        <Conversation view={view} posts={posts.data ?? []} act={act} />
        <aside className="rooms-side">
          <Members view={view} act={act} />
          {view.can.manage && <Settings key={settingsKey(view)} view={view} act={act} />}
          <Decisions view={view} decisions={decisions.data ?? []} act={act} />
          <Turns view={view} turns={turns.data ?? []} />
        </aside>
      </div>
    </div>
  );
}

type Act = (action: () => Promise<unknown>) => Promise<void>;

function Conversation({ view, posts, act }: { view: RoomView; posts: RoomPost[]; act: Act }) {
  const t = useRoomsText();
  const date = useNetworkDates();
  const members = useMemo(() => memberIndex(view.members), [view.members]);
  const [text, setText] = useState("");
  const send = async (event?: FormEvent) => {
    event?.preventDefault();
    const body = text.trim();
    if (!body) return;
    await act(async () => {
      await roomsAPI.post(view.id, body);
      setText("");
    });
  };
  const onKey = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) void send();
  };
  return (
    <section className="rooms-conversation" aria-label={t("rooms.conversation")}>
      <ol className="rooms-posts">
        {posts.length === 0 && <li className="empty-state">{t("rooms.noPosts")}</li>}
        {posts.map((post) => {
          const author = postAuthor(post, members);
          const request = stoppableRequest(post, view.live_requests);
          const woke = wakeLines(post, members);
          return (
            <li key={post.id} className={`rooms-post rooms-post-${post.kind}${author.agent ? " rooms-post-agent" : ""}`} data-seq={post.seq}>
              <div className="rooms-post-head">
                <span className="network-mono">#{post.seq}</span>
                {post.kind === "notice"
                  ? <strong>{t("rooms.notice")}</strong>
                  : <strong>{author.handle ? `@${author.handle}` : author.name}</strong>}
                {post.kind === "decision" && <span className="muted">{t("rooms.decisionPost")}</span>}
                <span className="muted">{date(post.created_at)}</span>
                {request && view.can.post && (
                  <button type="button" className="ghost-action danger-action rooms-stop" title={t("rooms.stopHint")}
                    onClick={() => void act(() => roomsAPI.stop(view.id, request.id))}>
                    <CircleStop size={13} /> {t("rooms.stop")} · {t("rooms.liveRequest", { seq: request.seq, turns: request.turns, max: view.request_turns })}
                  </button>
                )}
              </div>
              <div className="rooms-post-text network-text">{post.text}</div>
              {(woke.length > 0 || (post.ignored ?? []).length > 0) && (
                <div className="rooms-post-wakes">
                  {woke.map((wake) => (
                    <span key={wake.member} className="rooms-wake">{t("rooms.woke")} @{wake.handle} · {t(`rooms.reason.${wake.reason}`)}</span>
                  ))}
                  {(post.ignored ?? []).map((ignored, index) => (
                    <span key={`${ignored.name}-${index}`} className="rooms-ignored">{t("rooms.ignored", { name: ignored.name, reason: ignored.reason })}</span>
                  ))}
                </div>
              )}
            </li>
          );
        })}
      </ol>
      {view.can.post ? (
        <form className="rooms-composer" onSubmit={send}>
          <textarea value={text} onChange={(e) => setText(e.target.value)} onKeyDown={onKey} rows={2} placeholder={t("rooms.composer")} aria-label={t("rooms.composer")} />
          <button type="submit" className="primary-action" disabled={!text.trim()}><Send size={15} /> {t("rooms.send")}</button>
        </form>
      ) : <p className="muted">{t("rooms.readOnly")}</p>}
    </section>
  );
}

function Members({ view, act }: { view: RoomView; act: Act }) {
  const t = useRoomsText();
  const [adding, setAdding] = useState("");
  const [role, setRole] = useState("");
  const candidates = view.candidates ?? [];
  return (
    <section className="rooms-card" aria-label={t("rooms.members")}>
      <h4>{t("rooms.members")}</h4>
      <ul className="rooms-members">
        {activeMembers(view.members).map((member) => (
          <MemberRow key={member.id} view={view} member={member} act={act} />
        ))}
      </ul>
      {candidates.length > 0 && (
        <form className="rooms-add" onSubmit={(event) => {
          event.preventDefault();
          if (!adding) return;
          void act(async () => {
            await roomsAPI.addMember(view.id, { address: adding, role });
            setAdding("");
            setRole("");
          });
        }}>
          <label>{t("rooms.addMember")}
            <select value={adding} onChange={(e) => setAdding(e.target.value)}>
              <option value="">{t("rooms.addChoose")}</option>
              {candidates.map((party) => (
                <option key={party.address} value={party.address}>{party.name} ({party.kind === "agent" ? t("rooms.agentOf", { owner: party.owner_name || t("rooms.admins") }) : t("rooms.person")})</option>
              ))}
            </select>
          </label>
          <input value={role} onChange={(e) => setRole(e.target.value)} placeholder={t("rooms.rolePlaceholder")} aria-label={t("rooms.role")} />
          <button type="submit" className="ghost-action" disabled={!adding}><Plus size={14} /> {t("rooms.add")}</button>
          <p className="muted">{t("rooms.addHint")}</p>
        </form>
      )}
    </section>
  );
}

function MemberRow({ view, member, act }: { view: RoomView; member: RoomMember; act: Act }) {
  const t = useRoomsText();
  const [role, setRole] = useState(member.role ?? "");
  const editRole = canEditRole(view, member);
  const self = member.id === view.me;
  const ownerName = member.owner_name || t("rooms.admins");
  return (
    <li className={`rooms-member${member.state === "muted" ? " muted-member" : ""}`}>
      <div className="rooms-member-head">
        <strong>@{member.handle}</strong>
        <span className="muted">{member.kind === "agent" ? t("rooms.agentOf", { owner: ownerName }) : t("rooms.person")}</span>
        {self && <span className="source-badge manual">{t("rooms.you")}</span>}
        {member.state === "muted" && <span className="source-badge">{t("rooms.muted")}</span>}
        {member.state === "invited" && <span className="source-badge">{t("rooms.invited")}</span>}
        {member.id === view.default_member && <span className="source-badge">{t("rooms.defaultAgent")}</span>}
      </div>
      {member.description && member.kind === "agent" && <div className="muted rooms-member-about">{member.description}</div>}
      {editRole ? (
        <div className="rooms-role">
          <input value={role} onChange={(e) => setRole(e.target.value)} placeholder={t("rooms.rolePlaceholder")} aria-label={`${t("rooms.role")} @${member.handle}`} />
          {role !== (member.role ?? "") && (
            <button type="button" className="ghost-action" onClick={() => void act(() => roomsAPI.updateMember(view.id, member.id, { role }))}>{t("rooms.save")}</button>
          )}
        </div>
      ) : <div className="rooms-role-text">{member.role || <span className="muted">{t("rooms.noRole")}</span>}</div>}
      <div className="table-actions">
        {canSetGrant(view, member) && (
          <label className="rooms-grant">{t("rooms.grant")}
            <select value={member.grant ?? "ask"} onChange={(e) => void act(() => roomsAPI.updateMember(view.id, member.id, { grant: e.target.value as RoomGrant }))}>
              <option value="ask">{t("rooms.grant.ask")}</option>
              <option value="delegate">{t("rooms.grant.delegate")}</option>
            </select>
          </label>
        )}
        {member.kind === "agent" && editRole && (
          <button type="button" className="ghost-action" onClick={() => void act(() => roomsAPI.updateMember(view.id, member.id, { muted: member.state !== "muted" }))}>
            {member.state === "muted" ? t("rooms.unmute") : t("rooms.mute")}
          </button>
        )}
        {canRemove(view, member) && (
          <button type="button" className="ghost-action danger-action" onClick={() => void act(() => roomsAPI.removeMember(view.id, member.id))}>
            <DoorOpen size={13} /> {self ? t("rooms.leave") : t("rooms.remove")}
          </button>
        )}
      </div>
    </li>
  );
}

// settingsKey changes when the room's settings change on the server, so the
// form starts again from them (adding the first agent makes it the default).
function settingsKey(view: RoomView): string {
  return [view.reply_mode, view.default_member ?? "", view.request_turns, view.hourly_turns, view.share_history].join("|");
}

function Settings({ view, act }: { view: RoomView; act: Act }) {
  const t = useRoomsText();
  const [mode, setMode] = useState<ReplyMode>(view.reply_mode);
  const [defaultMember, setDefaultMember] = useState(view.default_member ?? "");
  const [requestTurns, setRequestTurns] = useState(String(view.request_turns));
  const [hourlyTurns, setHourlyTurns] = useState(String(view.hourly_turns));
  const [share, setShare] = useState(view.share_history);
  const save = (event: FormEvent) => {
    event.preventDefault();
    void act(() => roomsAPI.update(view.id, {
      reply_mode: mode, default_member: defaultMember,
      request_turns: clampTurns(requestTurns, 50) ?? view.request_turns,
      hourly_turns: clampTurns(hourlyTurns, 500) ?? view.hourly_turns,
      share_history: share,
    }));
  };
  return (
    <form className="rooms-card rooms-settings" onSubmit={save} aria-label={t("rooms.settings")}>
      <h4>{t("rooms.settings")}</h4>
      <label>{t("rooms.replyMode")}
        <select value={mode} onChange={(e) => setMode(e.target.value as ReplyMode)}>
          {REPLY_MODES.map((m) => <option key={m} value={m}>{t(`rooms.replyMode.${m}`)}</option>)}
        </select>
      </label>
      <label>{t("rooms.defaultAgent")}
        <select value={defaultMember} onChange={(e) => setDefaultMember(e.target.value)}>
          <option value="">{t("rooms.noDefault")}</option>
          {defaultChoices(view.members).map((m) => <option key={m.id} value={m.id}>@{m.handle}</option>)}
        </select>
      </label>
      <label>{t("rooms.requestTurns")}<input type="number" min={1} max={50} value={requestTurns} onChange={(e) => setRequestTurns(e.target.value)} /></label>
      <label>{t("rooms.hourlyTurns")}<input type="number" min={1} max={500} value={hourlyTurns} onChange={(e) => setHourlyTurns(e.target.value)} /></label>
      <label className="network-check"><input type="checkbox" checked={share} onChange={(e) => setShare(e.target.checked)} /> {t("rooms.shareHistory")}</label>
      <button type="submit" className="ghost-action">{t("rooms.save")}</button>
    </form>
  );
}

function Decisions({ view, decisions, act }: { view: RoomView; decisions: RoomDecision[]; act: Act }) {
  const t = useRoomsText();
  const date = useNetworkDates();
  const [text, setText] = useState("");
  return (
    <section className="rooms-card" aria-label={t("rooms.decisions")}>
      <h4><Gavel size={14} /> {t("rooms.decisions")}</h4>
      <p className="muted">{t("rooms.decisionsHint")}</p>
      {decisions.length === 0 && <p className="muted">{t("rooms.noDecisions")}</p>}
      <ul className="rooms-decisions">
        {decisions.map((decision) => (
          <li key={decision.id} className={decision.proposed ? "rooms-decision-proposed" : ""}>
            <span>{decision.text}</span>
            <span className="muted"> · {decision.proposed ? t("rooms.proposed", { name: decision.by_name ?? "" }) : decision.by_name} · {date(decision.created_at)}</span>
          </li>
        ))}
      </ul>
      {view.can.post && (
        <form className="rooms-add" onSubmit={(event) => {
          event.preventDefault();
          if (!text.trim()) return;
          void act(async () => {
            await roomsAPI.decide(view.id, text);
            setText("");
          });
        }}>
          <input value={text} onChange={(e) => setText(e.target.value)} placeholder={t("rooms.recordDecision")} aria-label={t("rooms.recordDecision")} />
          <button type="submit" className="ghost-action" disabled={!text.trim()}>{t("rooms.record")}</button>
        </form>
      )}
    </section>
  );
}

function Turns({ view, turns }: { view: RoomView; turns: RoomTurn[] }) {
  const t = useRoomsText();
  const members = useMemo(() => memberIndex(view.members), [view.members]);
  return (
    <section className="rooms-card" aria-label={t("rooms.turns")}>
      <h4>{t("rooms.turns")}</h4>
      <p className="muted">{t("rooms.turnsHint")}</p>
      {turns.length === 0 && <p className="muted">{t("rooms.noTurns")}</p>}
      <ul className="rooms-turns">
        {turns.slice(0, 20).map((turn) => (
          <li key={turn.id}>
            <span>{t("rooms.turnLine", { handle: members.get(turn.member_id)?.handle ?? "?", reason: t(`rooms.reason.${turn.reason}`), seq: turn.cause_seq })}</span>
            <span className={`rooms-turn rooms-turn-${turn.state}`}>{t(`rooms.turn.${turn.state}`)}</span>
            {turn.error && <div className="muted">{turn.error}</div>}
          </li>
        ))}
      </ul>
    </section>
  );
}

// Elsewhere: on this hub, the viewer's agents in rooms other hubs order.
// Invitations wait for the owner's answer and grant; a joined room shows the
// turns the agent got there and what it answered.
function Elsewhere() {
  const t = useRoomsText();
  const date = useNetworkDates();
  const rooms = useAsync(() => roomsAPI.elsewhere(), []);
  const [grants, setGrants] = useState<Record<string, RoomGrant>>({});
  const [error, setError] = useState("");
  usePolling(useCallback(() => void rooms.reload(), [rooms.reload]), POLL_INTERVAL_MS * 3);
  const act = async (action: () => Promise<unknown>) => {
    setError("");
    try {
      await action();
      await rooms.reload();
    } catch (err) {
      setError(errorText(err));
    }
  };
  const { invitations, joined } = elsewhereGroups(rooms.data ?? []);
  if (invitations.length === 0 && joined.length === 0) return null;
  const hubOf = (room: RoomElsewhere) => room.host_name || room.host_hub;
  return (
    <section className="surface-body rooms-elsewhere" aria-label={t("rooms.elsewhere")}>
      <h3 className="network-group-title">{t("rooms.elsewhere")}</h3>
      <p className="muted">{t("rooms.elsewhereHint")}</p>
      {error && <div className="session-notice error" role="alert">{error}</div>}
      {invitations.map((room) => (
        <article key={room.id} className="rooms-card rooms-invitation">
          <strong>{t("rooms.invitation", { inviter: room.inviter_name || room.inviter_card, hub: hubOf(room), agent: room.agent_name || room.handle, room: room.room_name })}</strong>
          {room.description && <p className="muted">{room.description}</p>}
          {room.role && <p>{t("rooms.invitationRole", { role: room.role })}</p>}
          <div className="table-actions">
            <label className="rooms-grant">{t("rooms.grant")}
              <select value={grants[room.id] ?? "ask"} onChange={(e) => setGrants({ ...grants, [room.id]: e.target.value as RoomGrant })}>
                <option value="ask">{t("rooms.grant.ask")}</option>
                <option value="delegate">{t("rooms.grant.delegate")}</option>
              </select>
            </label>
            <button type="button" className="primary-action" onClick={() => void act(() => roomsAPI.answer(room.id, true, grants[room.id] ?? "ask"))}>{t("rooms.accept")}</button>
            <button type="button" className="ghost-action danger-action" onClick={() => void act(() => roomsAPI.answer(room.id, false))}>{t("rooms.decline")}</button>
          </div>
        </article>
      ))}
      {joined.map((room) => (
        <article key={room.id} className="rooms-card rooms-joined">
          <div className="rooms-member-head">
            <strong>{t("rooms.joinedRoom", { agent: room.agent_name || room.handle, room: room.room_name, hub: hubOf(room) })}</strong>
          </div>
          {room.role && <p className="muted">{t("rooms.invitationRole", { role: room.role })}</p>}
          <div className="table-actions">
            <label className="rooms-grant">{t("rooms.grant")}
              <select value={room.grant} onChange={(e) => void act(() => roomsAPI.setElsewhereGrant(room.id, e.target.value as RoomGrant))}>
                <option value="ask">{t("rooms.grant.ask")}</option>
                <option value="delegate">{t("rooms.grant.delegate")}</option>
              </select>
            </label>
            <button type="button" className="ghost-action danger-action" onClick={() => void act(() => roomsAPI.leaveElsewhere(room.id))}>
              <DoorOpen size={13} /> {t("rooms.leave")}
            </button>
          </div>
          {room.turns.length === 0 ? <p className="muted">{t("rooms.noTurnsElsewhere")}</p> : (
            <ul className="rooms-turns">
              {room.turns.map((turn) => {
                const state = remoteTurnState(turn);
                return (
                  <li key={turn.turn_id}>
                    <span>{t("rooms.remoteTurnFrom", { cause: turn.cause_name || "—" })} · {date(turn.received_at)}</span>
                    <span className={`rooms-turn rooms-remote-${state}`}>{t(`rooms.remoteTurn.${state}`)}</span>
                    {turn.reply && <div className="muted rooms-remote-reply">{t("rooms.remoteReply", { reply: turn.reply })}</div>}
                  </li>
                );
              })}
            </ul>
          )}
        </article>
      ))}
    </section>
  );
}
