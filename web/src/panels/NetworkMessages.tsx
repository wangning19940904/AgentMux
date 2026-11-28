import { ArrowLeft, Eye, Pause, Send } from "lucide-react";
import { useCallback, useMemo, useRef, useState, type FormEvent, type KeyboardEvent } from "react";
import { mailboxAPI, type MailConversation, type MailParty } from "../api";
import { networkAPI, type NetworkMailMessage, type NetworkThread } from "../api/network";
import { usePolling } from "../hooks/usePolling";
import { useAsync } from "../useAsync";
import { conversationThread, messageState, threadKey, type OpenThread } from "./messagesModel";
import type { NetworkShared } from "./NetworkPanel";
import { errorText, groupByThread, pausedThreads, remoteParty } from "./networkModel";
import { useNetworkDates, useNetworkText } from "./networkText";

// Messages: the viewer's own conversations and their agents' conversations,
// on the mailbox API the removed Messages page used. Messages that carry a
// thread are grouped by it; a thread paused at its turn limit says so and
// can be extended by someone who owns a side of it. A party on another hub
// is named by its card and its hub.

const POLL_INTERVAL_MS = 10_000;

export function NetworkMessages({ shared }: { shared: NetworkShared }) {
  const t = useNetworkText();
  const overview = useAsync(() => mailboxAPI.overview(), []);
  const threads = useAsync(() => networkAPI.threads(), []);
  const [open, setOpen] = useState<OpenThread | null>(null);
  const openKey = threadKey(open);
  const messages = useAsync(async () => {
    if (!open) return { key: "", messages: [] as NetworkMailMessage[] };
    const list = open.watched ? await mailboxAPI.messages(open.self, open.peer) : await mailboxAPI.messages(open.peer);
    return { key: openKey, messages: list as NetworkMailMessage[] };
  }, [openKey]);

  const refresh = useCallback(() => {
    void overview.reload();
    void threads.reload();
    if (openKey) void messages.reload();
  }, [overview.reload, threads.reload, messages.reload, openKey]);
  usePolling(refresh, POLL_INTERVAL_MS);

  const paused = useMemo(() => pausedThreads(threads.data ?? []), [threads.data]);
  const describe = useCallback((party: MailParty) => {
    const remote = remoteParty(party.address, shared.remoteCards, shared.peers);
    return remote ? t("messages.remote", { card: remote.card, hub: remote.hub }) : party.name;
  }, [shared.remoteCards, shared.peers, t]);

  const mine = overview.data?.conversations ?? [];
  const watched = overview.data?.agent_conversations ?? [];
  const loaded = messages.data?.key === openKey ? messages.data.messages : null;
  const conversation = open ? [...mine, ...watched].find((item) => threadKey(conversationThread(item, open.watched)) === openKey) : undefined;

  return (
    <>
      {paused.size > 0 && (
        <PausedThreads threads={[...paused.values()]} onExtended={() => threads.reload()} />
      )}
      <section className="surface" aria-label={t("messages.title")}>
        <div className="surface-header">
          <div>
            <h2>{t("messages.title")}</h2>
            <p>{t("messages.subtitle")}</p>
          </div>
        </div>
        {overview.error && <div className="surface-body"><div className="session-notice error" role="alert">{t("loadFailed", { error: errorText(overview.error) })}</div></div>}
        <div className={`network-mail${open ? " network-mail-open" : ""}`}>
          <div className="network-mail-list">
            {!overview.data && !overview.error && <div className="empty-state">{t("loading")}</div>}
            {overview.data && mine.length === 0 && watched.length === 0 && <div className="empty-state">{t("messages.empty")}</div>}
            {mine.length > 0 && (
              <section aria-label={t("messages.mine")}>
                <h3 className="network-group-title">{t("messages.mine")}</h3>
                {mine.map((item) => (
                  <ConversationRow key={threadKey(conversationThread(item, false))} conversation={item} watched={false}
                    active={threadKey(conversationThread(item, false)) === openKey} describe={describe} onOpen={() => setOpen(conversationThread(item, false))} />
                ))}
              </section>
            )}
            {watched.length > 0 && (
              <section aria-label={t("messages.agents")}>
                <h3 className="network-group-title">{t("messages.agents")} <small className="muted">{t("messages.agentsHint")}</small></h3>
                {watched.map((item) => (
                  <ConversationRow key={threadKey(conversationThread(item, true))} conversation={item} watched
                    active={threadKey(conversationThread(item, true)) === openKey} describe={describe} onOpen={() => setOpen(conversationThread(item, true))} />
                ))}
              </section>
            )}
          </div>
          <div className="network-mail-pane">
            {open && conversation ? (
              <Conversation
                key={openKey}
                conversation={conversation}
                watched={open.watched}
                me={overview.data?.me.address ?? ""}
                messages={loaded}
                error={messages.error ? errorText(messages.error) : ""}
                paused={paused}
                describe={describe}
                onBack={() => setOpen(null)}
                onExtended={() => void threads.reload()}
                onSent={async () => { await Promise.all([messages.reload(), overview.reload()]); }}
              />
            ) : <div className="empty-state">{t("messages.choose")}</div>}
          </div>
        </div>
      </section>
    </>
  );
}

function PausedThreads({ threads, onExtended }: { threads: NetworkThread[]; onExtended: () => Promise<unknown> }) {
  const t = useNetworkText();
  return (
    <section className="surface" aria-label={t("messages.pausedTitle")}>
      <div className="surface-header">
        <div>
          <h2>{t("messages.pausedTitle")}</h2>
          <p>{t("messages.pausedHint")}</p>
        </div>
      </div>
      <div className="surface-body">
        {threads.map((thread) => (
          <article className="agent-registry-row" key={thread.id}>
            <div className="agent-list-main">
              <span className="provider-icon"><Pause size={15} /></span>
              <span>
                <strong>{[thread.a_name || thread.a, thread.b_name || thread.b].filter(Boolean).join(" ↔ ") || thread.id}</strong>
                <small>{t("messages.paused", { reason: t("messages.pausedDefault") })}</small>
              </span>
            </div>
            <ExtendThread thread={thread} onExtended={onExtended} />
          </article>
        ))}
      </div>
    </section>
  );
}

function ExtendThread({ thread, onExtended }: { thread: NetworkThread; onExtended: () => Promise<unknown> | void }) {
  const t = useNetworkText();
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  async function extend() {
    setBusy(true);
    setProblem("");
    try {
      await networkAPI.extendThread(thread.id);
      await onExtended();
    } catch (error) {
      setProblem(errorText(error));
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="table-actions">
      {thread.limit ? <small className="muted">{t("messages.turns", { turns: thread.turns, limit: thread.limit })}</small> : null}
      {/* An administrator sees every thread; only an owner of a side may extend one. */}
      {thread.can_extend && <button className="primary-action" type="button" disabled={busy} onClick={() => void extend()}>{t("messages.extend")}</button>}
      {problem && <span className="session-notice error" role="alert">{problem}</span>}
    </div>
  );
}

function ConversationRow({ conversation, watched, active, describe, onOpen }: {
  conversation: MailConversation;
  watched: boolean;
  active: boolean;
  describe: (party: MailParty) => string;
  onOpen: () => void;
}) {
  const t = useNetworkText();
  const date = useNetworkDates();
  const { self, peer, last } = conversation;
  const unread = active ? 0 : conversation.unread;
  return (
    <button type="button" className={`network-mail-row${active ? " active" : ""}${unread > 0 ? " unread" : ""}`} aria-current={active ? "true" : undefined} onClick={onOpen}>
      <span className="network-mail-row-title">
        {watched ? `${describe(self)} ↔ ${describe(peer)}` : describe(peer)}
        {unread > 0 && <span className="network-unread">{unread}</span>}
      </span>
      <span className="network-mail-row-preview">
        {messageState(last) === "failed" ? `${t("messages.failed")} · ` : ""}{last.text.replace(/\s+/g, " ").trim()}
      </span>
      <time dateTime={last.created_at}>{date(last.created_at)}</time>
    </button>
  );
}

function Conversation({ conversation, watched, me, messages, error, paused, describe, onBack, onExtended, onSent }: {
  conversation: MailConversation;
  watched: boolean;
  me: string;
  messages: NetworkMailMessage[] | null;
  error: string;
  paused: Map<string, NetworkThread>;
  describe: (party: MailParty) => string;
  onBack: () => void;
  onExtended: () => void;
  onSent: () => Promise<unknown>;
}) {
  const t = useNetworkText();
  const date = useNetworkDates();
  const { self, peer } = conversation;
  const groups = useMemo(() => groupByThread(messages ?? []), [messages]);
  const ownAddress = watched ? self.address : me;
  const author = (message: NetworkMailMessage) => {
    if (message.from === me) return t("messages.you");
    const party = message.from === self.address ? self : message.from === peer.address ? peer : null;
    return party ? describe(party) : message.from_name || message.from;
  };
  return (
    <div className="network-conversation">
      <header className="network-conversation-header">
        <button className="ghost-action icon-action" type="button" onClick={onBack} aria-label={t("messages.back")} title={t("messages.back")}><ArrowLeft size={16} /></button>
        <h3>{watched ? `${describe(self)} ↔ ${describe(peer)}` : describe(peer)}</h3>
      </header>
      <div className="network-messages" aria-live="polite">
        {error && <div className="session-notice error" role="alert">{error}</div>}
        {!messages && !error && <div className="empty-state">{t("loading")}</div>}
        {messages && messages.length === 0 && <div className="empty-state">{t("messages.threadEmpty")}</div>}
        {groups.map((group, index) => {
          const pause = group.thread ? paused.get(group.thread) : undefined;
          return (
            <section className="network-thread" key={`${group.thread}:${index}`} aria-label={group.thread ? `${t("messages.thread")} ${group.thread}` : t("messages.noThread")}>
              {group.thread && <h4 className="network-group-title">{t("messages.thread")} · <span className="network-mono">{group.thread}</span></h4>}
              {group.messages.map((message) => {
                const state = messageState(message);
                return (
                  <article key={message.id} className={`network-message ${message.from === ownAddress ? "end" : "start"}`}>
                    <header>{author(message)}{message.kind && message.kind !== "message" ? ` · ${message.kind}` : ""}</header>
                    {/* Message text may come from another hub: plain text only. */}
                    <div className="network-bubble network-text">{message.text}</div>
                    <footer>
                      <time dateTime={message.created_at}>{date(message.created_at)}</time>
                      {state === "waiting" && <span> · {t("messages.waiting")}</span>}
                      {state === "failed" && <span className="network-failed"> · {t("messages.failed")}{message.error ? `: ${message.error}` : ""}</span>}
                    </footer>
                  </article>
                );
              })}
              {pause && (
                <div className="session-notice warning network-paused" role="status">
                  <span>{t("messages.paused", { reason: t("messages.pausedDefault") })}</span>
                  <ExtendThread thread={pause} onExtended={onExtended} />
                </div>
              )}
            </section>
          );
        })}
      </div>
      {watched ? (
        <div className="network-readonly" role="note"><Eye size={15} aria-hidden="true" /> {t("messages.readOnly", { a: describe(self), b: describe(peer) })}</div>
      ) : (
        <Composer to={peer.address} onSent={onSent} />
      )}
    </div>
  );
}

function Composer({ to, onSent }: { to: string; onSent: () => Promise<unknown> }) {
  const t = useNetworkText();
  const [draft, setDraft] = useState("");
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  const sending = useRef(false);

  async function send(event?: FormEvent) {
    event?.preventDefault();
    const text = draft.trim();
    if (!text || sending.current) return;
    sending.current = true;
    setBusy(true);
    setProblem("");
    try {
      await mailboxAPI.send(to, text);
      setDraft("");
      await onSent();
    } catch (error) {
      // The draft stays, so nothing typed is lost.
      setProblem(errorText(error));
    } finally {
      sending.current = false;
      setBusy(false);
    }
  }

  function keyDown(event: KeyboardEvent<HTMLTextAreaElement>) {
    if (event.key === "Enter" && !event.shiftKey && !event.nativeEvent.isComposing) {
      event.preventDefault();
      void send();
    }
  }

  return (
    <form className="network-composer" onSubmit={(event) => void send(event)}>
      <textarea rows={2} aria-label={t("messages.write")} placeholder={t("messages.write")} value={draft}
        onChange={(event) => { setDraft(event.target.value); setProblem(""); }} onKeyDown={keyDown} />
      {problem && <div className="session-notice error" role="alert">{problem}</div>}
      <div className="control-row">
        <button className="primary-action" type="submit" disabled={busy || !draft.trim()}><Send size={14} /> {t("messages.send")}</button>
      </div>
    </form>
  );
}
