import { Ban, Check, Pencil, Trash2, X } from "lucide-react";
import { useState, type FormEvent } from "react";
import {
  BLOCK_SCOPES,
  CONTACT_LIMIT_KEYS,
  DEFAULT_NETWORK_LIMITS,
  networkAPI,
  type BlockScope,
  type ContactPolicy,
  type NetworkContact,
  type RemoteCard,
} from "../api/network";
import { confirmAction } from "../components/ConfirmDialog";
import { StatusBadge } from "../components/ui";
import { useAsync } from "../useAsync";
import { PinBadge } from "./NetworkCardView";
import type { NetworkShared } from "./NetworkPanel";
import { errorText, hubFingerprint, limitDrafts, limitsFromDrafts, pinStateFor, type LimitDrafts } from "./networkModel";
import { useNetworkDates, useNetworkText } from "./networkText";

// Contacts: accepted contacts with their grant and limits, incoming and
// outgoing contact requests, and blocks.

const fieldStyle = { display: "grid", gap: 4 } as const;

// ContactRow is a contact with what its owner allows the other side. The
// contact list carries no grant or limits: they are read for each contact
// from /contacts/{id}/limits, and are null when that could not be read.
type ContactRow = { contact: NetworkContact; policy: ContactPolicy | null };

async function contactPolicy(contactID: string): Promise<ContactPolicy | null> {
  try {
    return (await networkAPI.contactLimits(contactID)) ?? null;
  } catch {
    return null;
  }
}

async function loadContacts(): Promise<ContactRow[]> {
  const contacts = await networkAPI.contacts();
  const policies = await Promise.all(contacts.map((contact) => contactPolicy(contact.id)));
  return contacts.map((contact, index) => ({ contact, policy: policies[index] }));
}

export function NetworkContacts({ shared }: { shared: NetworkShared }) {
  const contacts = useAsync(loadContacts, []);
  const requests = useAsync(() => networkAPI.requests(), []);
  const blocks = useAsync(() => networkAPI.blocks(), []);
  const reloadAll = async () => {
    await Promise.all([contacts.reload(), requests.reload(), shared.reloadPeers(), shared.reloadRemoteCards()]);
  };
  return (
    <>
      <Requests shared={shared} requests={requests.data} error={requests.error} onChanged={reloadAll} />
      <Contacts shared={shared} contacts={contacts.data} error={contacts.error} onChanged={reloadAll} />
      <Blocks blocks={blocks.data} error={blocks.error} onChanged={() => blocks.reload()} />
    </>
  );
}

function useRunner() {
  const [busy, setBusy] = useState("");
  const [problem, setProblem] = useState("");
  async function run(key: string, action: () => Promise<unknown>): Promise<boolean> {
    setBusy(key);
    setProblem("");
    try {
      await action();
      return true;
    } catch (error) {
      setProblem(errorText(error));
      return false;
    } finally {
      setBusy("");
    }
  }
  return { busy, problem, setProblem, run };
}

// A contact names its two sides by id, handle and address. The local card
// and, while it is on file, the remote card say the rest.
function localCard(shared: NetworkShared, contact: NetworkContact) {
  return shared.cards.find((card) => card.id === contact.local_card_id);
}

function localName(shared: NetworkShared, contact: NetworkContact): string {
  return localCard(shared, contact)?.name || contact.local_handle;
}

function remoteCard(shared: NetworkShared, contact: NetworkContact): RemoteCard | undefined {
  return shared.remoteCards.find((card) => card.id === contact.remote_card_id)
    ?? shared.remoteCards.find((card) => card.hub_id === contact.remote_hub_id && card.handle === contact.remote_handle);
}

function remoteName(contact: NetworkContact, card?: RemoteCard): string {
  return contact.remote_name || card?.document.card.name || contact.remote_handle || contact.remote_address;
}

function remoteHubName(contact: NetworkContact, card?: RemoteCard): string {
  return contact.remote_hub_name || card?.document.hub.name || contact.remote_hub_id;
}

function Requests({ shared, requests, error, onChanged }: {
  shared: NetworkShared;
  requests: NetworkContact[] | null;
  error: string | null;
  onChanged: () => Promise<unknown>;
}) {
  const t = useNetworkText();
  const date = useNetworkDates();
  const { busy, problem, run } = useRunner();
  // "in": the other hub asked. The server lists pending requests both ways
  // and this hub's requests the other hub declined.
  const incoming = (requests ?? []).filter((request) => request.direction === "in" && request.status === "pending");
  const outgoing = (requests ?? []).filter((request) => request.direction === "out");
  return (
    <section className="surface" aria-label={t("requests.incoming")}>
      <div className="surface-header"><div><h2>{t("requests.incoming")}</h2></div></div>
      {(problem || error) && <div className="surface-body"><div className="session-notice error" role="alert">{problem || errorText(error)}</div></div>}
      {!requests && !error ? <div className="empty-state">{t("loading")}</div> : incoming.length === 0 ? (
        <div className="empty-state">{t("requests.emptyIncoming")}</div>
      ) : (
        <div className="surface-body">
          {incoming.map((request) => {
            const remote = remoteCard(shared, request);
            const hub = remote?.document.hub;
            const card = remote?.document.card;
            const name = remoteName(request, remote);
            const local = localName(shared, request);
            return (
              <article className="agent-registry-row network-request" key={request.id} aria-label={t("requests.asks", { remote: name, local })}>
                <div className="agent-list-main">
                  <span>
                    <strong>{t("requests.asks", { remote: name, local })}</strong>
                    <small>
                      {[request.remote_owner_name || card?.owner_name, remoteHubName(request, remote), date(request.requested_at)].filter(Boolean).join(" · ")}
                    </small>
                    {hub && <small className="network-mono">{t("card.fingerprint")}: {hubFingerprint(hub)}</small>}
                  </span>
                </div>
                <div className="agent-list-meta">{hub && <PinBadge pin={pinStateFor(hub, shared.peers)} />}</div>
                <div className="table-actions">
                  <button className="primary-action" type="button" disabled={Boolean(busy)}
                    onClick={() => void run(request.id, async () => { await networkAPI.acceptRequest(request.id); await onChanged(); })}>
                    <Check size={14} /> {t("requests.accept")}
                  </button>
                  <button className="ghost-action" type="button" disabled={Boolean(busy)} onClick={() => void (async () => {
                    if (!(await confirmAction(t("requests.declineConfirm", { name }), { danger: true }))) return;
                    await run(request.id, async () => { await networkAPI.declineRequest(request.id); await onChanged(); });
                  })()}>
                    <X size={14} /> {t("requests.decline")}
                  </button>
                </div>
                {request.note && (
                  <div className="network-note">
                    <small className="muted">{t("requests.note")} · {t("requests.noteUntrusted")}</small>
                    {/* The note is the asking person's text: shown as text, never as markup. */}
                    <p className="network-text">{request.note}</p>
                  </div>
                )}
                {card?.description && <p className="network-text muted">{card.description}</p>}
              </article>
            );
          })}
        </div>
      )}
      <div className="surface-header"><h3>{t("requests.outgoing")}</h3></div>
      {requests && outgoing.length === 0 ? <div className="empty-state">{t("requests.emptyOutgoing")}</div> : (
        <div className="surface-body">
          {outgoing.map((request) => {
            const remote = remoteCard(shared, request);
            return (
              <article className="agent-registry-row" key={request.id}>
                <div className="agent-list-main">
                  <span>
                    <strong>{t("requests.asked", { local: localName(shared, request), remote: remoteName(request, remote) })}</strong>
                    <small>{[remoteHubName(request, remote), date(request.requested_at)].filter(Boolean).join(" · ")}</small>
                    {request.status === "expired" && request.problem && <small className="muted">{request.problem}</small>}
                  </span>
                </div>
                <div className="agent-list-meta">
                  <StatusBadge tone={request.status === "accepted" ? "success" : request.status === "declined" ? "danger" : request.status === "expired" ? "neutral" : "warning"}
                    label={t(`requests.status.${request.status}`)} />
                </div>
              </article>
            );
          })}
        </div>
      )}
    </section>
  );
}

// limitSummary lists the limits in force for a contact: the levels above it
// tightened by its own, as the server worked them out.
function limitSummary(policy: ContactPolicy, t: ReturnType<typeof useNetworkText>): string {
  const limits = { ...DEFAULT_NETWORK_LIMITS, ...(policy.effective ?? {}) };
  return CONTACT_LIMIT_KEYS
    .filter((key) => key !== "contact_tokens_per_day" || limits[key])
    .map((key) => `${t(`limit.${key}`)} ${limits[key] || t("contacts.off")}`)
    .join(" · ");
}

function Contacts({ shared, contacts, error, onChanged }: {
  shared: NetworkShared;
  contacts: ContactRow[] | null;
  error: string | null;
  onChanged: () => Promise<unknown>;
}) {
  const t = useNetworkText();
  const { busy, problem, run } = useRunner();
  const [editing, setEditing] = useState("");
  const items = (contacts ?? []).filter((row) => row.contact.status !== "ended");
  return (
    <section className="surface" aria-label={t("contacts.title")}>
      <div className="surface-header">
        <div>
          <h2>{t("contacts.title")}</h2>
          <p>{t("contacts.subtitle")}</p>
        </div>
      </div>
      {(problem || error) && <div className="surface-body"><div className="session-notice error" role="alert">{problem || errorText(error)}</div></div>}
      {!contacts && !error ? <div className="empty-state">{t("loading")}</div> : items.length === 0 ? (
        <div className="empty-state">{t("contacts.empty")}</div>
      ) : (
        <div className="surface-body">
          {items.map(({ contact, policy }) => {
            const card = remoteCard(shared, contact);
            const local = localName(shared, contact);
            const remote = remoteName(contact, card);
            // The contact does not say who owns it; its local card does.
            const owner = localCard(shared, contact)?.owner_name;
            return (
              <article className="agent-registry-row network-contact" key={contact.id}>
                <div className="agent-list-main">
                  <span>
                    <strong>{t("contacts.with", { local, remote })}</strong>
                    <small>
                      {[remoteHubName(contact, card), shared.admin && owner ? t("contacts.ownedBy", { name: owner }) : ""].filter(Boolean).join(" · ")}
                    </small>
                    {policy && <small>{limitSummary(policy, t)}</small>}
                  </span>
                </div>
                <div className="agent-list-meta">
                  {policy && <span className="source-badge manual">{t(`grant.${policy.grant}`)}</span>}
                </div>
                <div className="table-actions">
                  {/* Without the limits in force there is nothing to edit from. */}
                  <button className="ghost-action" type="button" disabled={!policy} onClick={() => setEditing(editing === contact.id ? "" : contact.id)}>
                    <Pencil size={14} /> {t("contacts.editLimits")}
                  </button>
                  <button className="ghost-action danger-action" type="button" disabled={Boolean(busy)} onClick={() => void (async () => {
                    if (!(await confirmAction(t("contacts.endConfirm", { local, remote }), { danger: true }))) return;
                    await run(contact.id, async () => { await networkAPI.endContact(contact.id); await onChanged(); });
                  })()}>
                    <Trash2 size={14} /> {t("contacts.end")}
                  </button>
                </div>
                {editing === contact.id && policy && (
                  <LimitsEditor contact={contact} policy={policy} onCancel={() => setEditing("")} onSaved={async () => { setEditing(""); await onChanged(); }} />
                )}
              </article>
            );
          })}
        </div>
      )}
    </section>
  );
}

// LimitsEditor changes a contact's grant and limits. The server refuses a
// limit looser than the level above and says why; that reason is shown.
function LimitsEditor({ contact, policy, onCancel, onSaved }: {
  contact: NetworkContact;
  policy: ContactPolicy;
  onCancel: () => void;
  onSaved: () => Promise<unknown>;
}) {
  const t = useNetworkText();
  const [grant, setGrant] = useState(policy.grant === "delegate" ? "delegate" : "ask");
  const [drafts, setDrafts] = useState<LimitDrafts>(() => limitDrafts(policy.limits, CONTACT_LIMIT_KEYS));
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  // What an empty field uses: the hub's limits tightened by the card's.
  const inherited = { ...DEFAULT_NETWORK_LIMITS, ...(policy.above ?? {}) };

  async function submit(event: FormEvent) {
    event.preventDefault();
    const { limits, invalid } = limitsFromDrafts(drafts);
    if (invalid) {
      setProblem(t("contacts.invalidNumber"));
      return;
    }
    setBusy(true);
    setProblem("");
    try {
      await networkAPI.setContactLimits(contact.id, { grant, limits });
      await onSaved();
    } catch (error) {
      setProblem(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form className="network-form network-limits" onSubmit={(event) => void submit(event)} aria-label={t("contacts.editLimits")}>
      <label style={fieldStyle}>
        <span>{t("contacts.grant")}</span>
        <select value={grant} onChange={(event) => setGrant(event.target.value === "delegate" ? "delegate" : "ask")}>
          <option value="ask">{t("grant.ask")}</option>
          <option value="delegate">{t("grant.delegate")}</option>
        </select>
      </label>
      <p className="muted">{t("contacts.limitsHint")}</p>
      <div className="network-limit-grid">
        {CONTACT_LIMIT_KEYS.map((key) => (
          <label key={key} style={fieldStyle}>
            <span>{t(`limit.${key}`)}</span>
            <input inputMode="numeric" value={drafts[key] ?? ""} placeholder={t("contacts.inherit", { value: inherited[key] || t("contacts.off") })}
              onChange={(event) => { setDrafts({ ...drafts, [key]: event.target.value }); setProblem(""); }} />
            <small className="muted">{t(`limit.${key}.hint`)}</small>
          </label>
        ))}
      </div>
      {problem && <div className="session-notice error" role="alert">{problem}</div>}
      <div className="control-row">
        <button className="primary-action" type="submit" disabled={busy}>{t("save")}</button>
        <button className="ghost-action" type="button" onClick={onCancel}>{t("cancel")}</button>
      </div>
    </form>
  );
}

function Blocks({ blocks, error, onChanged }: {
  blocks: Awaited<ReturnType<typeof networkAPI.blocks>> | null;
  error: string | null;
  onChanged: () => Promise<unknown>;
}) {
  const t = useNetworkText();
  const date = useNetworkDates();
  const { busy, problem, setProblem, run } = useRunner();
  const [scope, setScope] = useState<BlockScope>("hub");
  const [value, setValue] = useState("");

  async function add(event: FormEvent) {
    event.preventDefault();
    if (!value.trim()) return;
    const added = await run("add", async () => { await networkAPI.addBlock({ scope, value: value.trim() }); await onChanged(); });
    if (added) setValue("");
  }

  return (
    <section className="surface" aria-label={t("blocks.title")}>
      <div className="surface-header">
        <div>
          <h2>{t("blocks.title")}</h2>
          <p>{t("blocks.subtitle")}</p>
        </div>
      </div>
      <form className="surface-body network-search" onSubmit={(event) => void add(event)}>
        <label style={fieldStyle}>
          <span>{t("blocks.kind")}</span>
          <select value={scope} onChange={(event) => { setScope(event.target.value as BlockScope); setProblem(""); }}>
            {BLOCK_SCOPES.map((item) => <option key={item} value={item}>{t(`blocks.kind.${item}`)}</option>)}
          </select>
        </label>
        <label style={fieldStyle}>
          <span>{t("blocks.value")}</span>
          <input className="network-mono" spellCheck={false} value={value} placeholder={t(`blocks.placeholder.${scope}`)} onChange={(event) => setValue(event.target.value)} />
        </label>
        <button className="primary-action" type="submit" disabled={Boolean(busy) || !value.trim()}><Ban size={14} /> {t("blocks.add")}</button>
      </form>
      {(problem || error) && <div className="surface-body"><div className="session-notice error" role="alert">{problem || errorText(error)}</div></div>}
      {!blocks && !error ? <div className="empty-state">{t("loading")}</div> : (blocks ?? []).length === 0 ? (
        <div className="empty-state">{t("blocks.empty")}</div>
      ) : (
        <div className="surface-body">
          {(blocks ?? []).map((block) => (
            <article className="agent-registry-row" key={block.id}>
              <div className="agent-list-main">
                <span>
                  <strong className="network-mono">{block.value}</strong>
                  <small>{[t(`blocks.kind.${block.scope}`), block.note, date(block.created_at)].filter(Boolean).join(" · ")}</small>
                </span>
              </div>
              <div className="table-actions">
                <button className="ghost-action" type="button" disabled={Boolean(busy)} onClick={() => void (async () => {
                  if (!(await confirmAction(t("blocks.removeConfirm", { value: block.value }))) ) return;
                  await run(block.id, async () => { await networkAPI.removeBlock(block.id); await onChanged(); });
                })()}>
                  <Trash2 size={14} /> {t("remove")}
                </button>
              </div>
            </article>
          ))}
        </div>
      )}
    </section>
  );
}
