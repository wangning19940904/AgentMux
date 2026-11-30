import { Copy, Download, ExternalLink, KeyRound, Pencil, Plus, Trash2, X } from "lucide-react";
import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { mailboxAPI } from "../api";
import {
  CARD_VISIBILITIES,
  CONTACT_METHOD_KINDS,
  GRANTS,
  INBOUND_MODES,
  networkAPI,
  type A2AKey,
  type Card,
  type CardA2A,
  type CardImportResult,
  type ContactSuggestion,
} from "../api/network";
import { confirmAction } from "../components/ConfirmDialog";
import { Drawer } from "../components/ui";
import { useAsync } from "../useAsync";
import { AskForContact, CardView, ImportVerification, PinBadge } from "./NetworkCardView";
import type { NetworkShared } from "./NetworkPanel";
import {
  a2aAddress,
  capabilityLines,
  cardFormFrom,
  cardFormProblem,
  cardInputFrom,
  emptyCardForm,
  entryFromImport,
  errorText,
  parseCardPaste,
  pinStateFor,
  hubFingerprint,
  suggestHandle,
  unusedSuggestions,
  withKind,
  withSuggestions,
  type CardForm,
} from "./networkModel";
import { useNetworkDates, useNetworkText } from "./networkText";

// My cards: the viewer's cards (every card for an administrator), a form to
// create and edit one, the card link, and importing someone else's card.
// The server also lists other owners' cards that are visible on the hub;
// those are on the Directory tab, not here.

const fieldStyle = { display: "grid", gap: 4 } as const;

type Editing = { mode: "new" } | { mode: "edit"; card: Card } | null;

export function NetworkCards({ shared }: { shared: NetworkShared }) {
  const t = useNetworkText();
  const [editing, setEditing] = useState<Editing>(null);
  const [importing, setImporting] = useState(false);
  const [busy, setBusy] = useState("");
  const [notice, setNotice] = useState("");
  const [problem, setProblem] = useState("");
  const [link, setLink] = useState<{ id: string; link: string } | null>(null);
  const [openRemote, setOpenRemote] = useState("");

  async function run(key: string, action: () => Promise<unknown>) {
    setBusy(key);
    setProblem("");
    setNotice("");
    try {
      await action();
    } catch (error) {
      setProblem(errorText(error));
    } finally {
      setBusy("");
    }
  }

  async function copyLink(card: Card) {
    await run(`share:${card.id}`, async () => {
      const share = await networkAPI.shareCard(card.id);
      setLink({ id: card.id, link: share.link });
      try {
        await navigator.clipboard?.writeText(share.link);
        setNotice(t("cards.copied"));
      } catch {
        // The link is shown below to copy by hand.
      }
    });
  }

  const remote = shared.remoteCards.find((card) => card.id === openRemote);
  return (
    <>
      <section className="surface" aria-label={t(shared.admin ? "cards.adminTitle" : "cards.title")}>
        <div className="surface-header">
          <div>
            <h2>{t(shared.admin ? "cards.adminTitle" : "cards.title")}</h2>
            <p>{t("cards.subtitle")}</p>
          </div>
          <div className="table-actions">
            <button className="ghost-action" type="button" onClick={() => { setImporting(true); setEditing(null); }}><Download size={15} /> {t("cards.import")}</button>
            <button className="primary-action" type="button" onClick={() => { setEditing({ mode: "new" }); setImporting(false); }}><Plus size={15} /> {t("cards.new")}</button>
          </div>
        </div>
        {notice && <div className="surface-body"><div className="session-notice" role="status">{notice}</div></div>}
        {problem && <div className="surface-body"><div className="session-notice error" role="alert">{problem}</div></div>}
        {importing && <ImportCard shared={shared} onClose={() => setImporting(false)} />}
        {editing && (
          <CardEditor
            key={editing.mode === "edit" ? editing.card.id : "new"}
            shared={shared}
            card={editing.mode === "edit" ? editing.card : null}
            onCancel={() => setEditing(null)}
            onSaved={() => {
              setEditing(null);
              setNotice(t("cards.saved"));
              void shared.reloadCards();
            }}
          />
        )}
        {shared.myCards.length === 0 ? (
          <div className="empty-state">{t("cards.empty")}</div>
        ) : (
          <div className="surface-body">
            {shared.myCards.map((card) => (
              <article className="agent-registry-row network-card-row" key={card.id}>
                <div className="agent-list-main">
                  <span>
                    <strong>{card.name}</strong>
                    <small>
                      <span className="network-mono">{card.handle}</span>
                      {" · "}{t(`inbound.${card.inbound_mode}`)}
                      {shared.admin ? ` · ${t("cards.ownedBy", { name: card.owner_name || (card.owner_account_id ? card.owner_account_id : t("cards.adminOwned")) })}` : ""}
                    </small>
                  </span>
                </div>
                <div className="agent-list-meta">
                  {card.a2a?.enabled && card.a2a.url && <span className="source-badge" title={card.a2a.url}>{t("cards.a2a.title")}</span>}
                  <span className="source-badge manual">{t(`visibility.${card.visibility}`)}</span>
                </div>
                <div className="table-actions">
                  <button className="ghost-action" type="button" disabled={Boolean(busy)} onClick={() => void copyLink(card)}><Copy size={14} /> {t("cards.copyLink")}</button>
                  <button className="ghost-action" type="button" onClick={() => { setEditing({ mode: "edit", card }); setImporting(false); }}><Pencil size={14} /> {t("cards.edit")}</button>
                  <button className="ghost-action danger-action" type="button" disabled={Boolean(busy)} onClick={() => void (async () => {
                    if (!(await confirmAction(t("cards.deleteConfirm", { name: card.name }), { danger: true }))) return;
                    await run(`delete:${card.id}`, async () => {
                      await networkAPI.deleteCard(card.id);
                      await shared.reloadCards();
                    });
                  })()}><Trash2 size={14} /> {t("cards.delete")}</button>
                </div>
                {link?.id === card.id && (
                  <div className="network-link">
                    <code className="network-mono" aria-label={t("cards.copyLink")}>{link.link}</code>
                    <small className="muted">{t(card.visibility === "private" ? "cards.privateHint" : "cards.linkHint")}</small>
                  </div>
                )}
              </article>
            ))}
          </div>
        )}
      </section>

      <section className="surface" aria-label={t("cards.imported")}>
        <div className="surface-header"><h3>{t("cards.imported")}</h3></div>
        {shared.remoteCards.length === 0 ? (
          <div className="empty-state">{t("cards.importedEmpty")}</div>
        ) : (
          <div className="surface-body">
            {shared.remoteCards.map((card) => (
              <article className="agent-registry-row" key={card.id}>
                <div className="agent-list-main">
                  <span>
                    <strong>{card.document.card.name}</strong>
                    <small>{[card.document.card.owner_name, card.document.hub.name || card.hub_id].filter(Boolean).join(" · ")}</small>
                  </span>
                </div>
                <div className="agent-list-meta"><PinBadge pin={pinStateFor(card.document.hub, shared.peers)} /></div>
                <div className="table-actions">
                  <button className="ghost-action" type="button" onClick={() => setOpenRemote(card.id)}>{t("cards.open")}</button>
                  <button className="ghost-action danger-action" type="button" disabled={Boolean(busy)} onClick={() => void (async () => {
                    if (!(await confirmAction(t("cards.removeImportedConfirm", { name: card.document.card.name }), { danger: true }))) return;
                    await run(`remote:${card.id}`, async () => {
                      await networkAPI.removeRemoteCard(card.id);
                      await shared.reloadRemoteCards();
                    });
                  })()}><Trash2 size={14} /> {t("remove")}</button>
                </div>
              </article>
            ))}
          </div>
        )}
      </section>

      <Drawer open={Boolean(remote)} onClose={() => setOpenRemote("")}>
        {remote && (() => {
          const pin = pinStateFor(remote.document.hub, shared.peers);
          return (
            <div className="network-drawer">
              <div className="surface-header">
                <h2>{remote.document.card.name}</h2>
                <button className="ghost-action icon-action" type="button" onClick={() => setOpenRemote("")} aria-label={t("close")} title={t("close")}><X size={16} /></button>
              </div>
              <div className="surface-body network-drawer-body">
                <CardView card={remote.document.card} hubID={remote.hub_id} hubName={remote.document.hub.name ?? ""}
                  fingerprint={hubFingerprint(remote.document.hub)} pin={pin} untrusted />
                <AskForContact remoteCardID={remote.id} remoteName={remote.document.card.name} pin={pin} ownCards={shared.myCards} />
              </div>
            </div>
          );
        })()}
      </Drawer>
    </>
  );
}

// ImportCard checks a pasted card and shows what the check found before
// anything else can be done with it.
function ImportCard({ shared, onClose }: { shared: NetworkShared; onClose: () => void }) {
  const t = useNetworkText();
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  const [result, setResult] = useState<CardImportResult | null>(null);

  async function check(event: FormEvent) {
    event.preventDefault();
    const paste = parseCardPaste(text);
    if (!paste) {
      setProblem(t("import.invalid"));
      return;
    }
    setBusy(true);
    setProblem("");
    try {
      setResult(await networkAPI.importCard(paste));
      void shared.reloadRemoteCards();
      void shared.reloadPeers();
    } catch (error) {
      setProblem(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  if (result) {
    const entry = entryFromImport(result);
    return (
      <div className="surface-body network-form" aria-label={t("import.title")}>
        <h3>{t("import.title")}</h3>
        <ImportVerification result={result} />
        <CardView card={entry.card} hubID={entry.hubID} hubName={entry.hubName} fingerprint={entry.fingerprint} pin={entry.pin} untrusted />
        {result.pin !== "key_changed" && (
          <AskForContact remoteCardID={result.card.id} remoteName={entry.card.name} pin={result.pin} ownCards={shared.myCards} />
        )}
        <div className="control-row">
          <button className="ghost-action" type="button" onClick={onClose}>{t("import.done")}</button>
        </div>
      </div>
    );
  }

  return (
    <form className="surface-body network-form" onSubmit={(event) => void check(event)} aria-label={t("import.title")}>
      <h3>{t("import.title")}</h3>
      <label style={fieldStyle}>
        <span>{t("import.hint")}</span>
        <textarea rows={4} spellCheck={false} className="network-mono" value={text} onChange={(event) => { setText(event.target.value); setProblem(""); }} />
      </label>
      {problem && <div className="session-notice error" role="alert">{problem}</div>}
      <div className="control-row">
        <button className="primary-action" type="submit" disabled={busy || !text.trim()}>{t("import.check")}</button>
        <button className="ghost-action" type="button" onClick={onClose}>{t("cancel")}</button>
      </div>
    </form>
  );
}

// CardEditor creates a card for one of the viewer's agents (or the viewer)
// or edits one. Capabilities are the hub's to fill in.
function CardEditor({ shared, card, onCancel, onSaved }: {
  shared: NetworkShared;
  card: Card | null;
  onCancel: () => void;
  onSaved: () => void;
}) {
  const t = useNetworkText();
  const creating = !card;
  // Who the viewer may publish: the parties they answer for.
  const parties = useAsync(async () => {
    if (!creating) return null;
    const [overview, directory] = await Promise.all([mailboxAPI.overview(), mailboxAPI.directory()]);
    const known = new Map([...directory.parties, overview.me].map((party) => [party.address, party]));
    const controlled = overview.controlled.filter((address) => address !== overview.me.address)
      .map((address) => known.get(address))
      .filter((party): party is NonNullable<typeof party> => Boolean(party) && party!.kind === "agent" && !party!.address.startsWith("agent:a2a_"));
    return { me: overview.me, agents: controlled };
  }, [creating]);
  const [form, setForm] = useState<CardForm>(() => card ? cardFormFrom(card) : emptyCardForm());
  // What the agent already has: its email and Feishu bot addresses, and
  // whether the hub writes an A2A address on its card.
  const subjectAddress = card ? card.subject ?? "" : form.subject;
  const suggestions = useAsync(async () => subjectAddress ? networkAPI.contactSuggestions(subjectAddress) : null, [subjectAddress]);
  const suggested: ContactSuggestion[] = suggestions.data?.contacts ?? [];
  // A new card lists them from the start; an existing one offers them.
  const prefilled = useRef("");
  useEffect(() => {
    if (!creating || !subjectAddress || !suggestions.data || prefilled.current === subjectAddress) return;
    prefilled.current = subjectAddress;
    const found = suggestions.data.contacts ?? [];
    setForm((current) => current.subject === subjectAddress ? { ...current, contacts: withSuggestions(current.contacts, found) } : current);
  }, [creating, subjectAddress, suggestions.data]);
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  const taken = useMemo(() => new Set(shared.cards.map((item) => item.subject).filter(Boolean)), [shared.cards]);

  function pick(address: string) {
    const options = parties.data;
    if (!options) return;
    const party = address === options.me.address ? options.me : options.agents.find((item) => item.address === address);
    if (!party) {
      setForm(emptyCardForm());
      return;
    }
    setForm((current) => ({
      ...current,
      subject: party.address,
      kind: party.kind === "person" ? "person" : "agent",
      name: party.name,
      description: current.description || party.description || "",
      handle: suggestHandle(party.name) || current.handle,
    }));
  }

  async function submit(event: FormEvent) {
    event.preventDefault();
    const key = cardFormProblem(form);
    if (key) {
      setProblem(t(key));
      return;
    }
    setBusy(true);
    setProblem("");
    try {
      const input = cardInputFrom(form);
      await (card ? networkAPI.updateCard(card.id, input) : networkAPI.createCard(input));
      onSaved();
    } catch (error) {
      setProblem(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  const update = (patch: Partial<CardForm>) => { setForm((current) => ({ ...current, ...patch })); setProblem(""); };
  const capabilities = card ? capabilityLines(card) : [];
  const address = `${form.kind === "person" ? "person" : "agent"}:${form.handle || "…"}@${shared.hub.hub_id}`;
  return (
    <form className="surface-body network-form network-editor" onSubmit={(event) => void submit(event)} aria-label={t(creating ? "cards.new" : "cards.edit")}>
      <h3>{creating ? t("cards.new") : card.name}</h3>
      {creating && (
        <label style={fieldStyle}>
          <span>{t("cards.pick")}</span>
          {parties.error ? <span className="session-notice error" role="alert">{errorText(parties.error)}</span> : !parties.data ? (
            <span className="muted">{t("loading")}</span>
          ) : (
            <select value={form.subject} onChange={(event) => pick(event.target.value)}>
              <option value="">{t("cards.pickChoose")}</option>
              <option value={parties.data.me.address} disabled={taken.has(parties.data.me.address)}>{t("cards.pickYou", { name: parties.data.me.name })}</option>
              {parties.data.agents.map((party) => (
                <option key={party.address} value={party.address} disabled={taken.has(party.address)}>
                  {[party.name, party.machine].filter(Boolean).join(" · ")}
                </option>
              ))}
            </select>
          )}
          <small className="muted">{parties.data && parties.data.agents.length === 0 ? t("cards.noParties") : t("cards.pickHint")}</small>
        </label>
      )}
      {(!creating || form.subject) && (
        <>
          <div className="network-form-row">
            <label style={fieldStyle}>
              <span>{t("cards.name")}</span>
              <input value={form.name} onChange={(event) => update({ name: event.target.value })} />
            </label>
            <label style={fieldStyle}>
              <span>{t("cards.handle")}</span>
              <input value={form.handle} autoCapitalize="none" spellCheck={false} className="network-mono"
                onChange={(event) => update({ handle: event.target.value.toLowerCase() })} />
              <small className="muted">{t("cards.handleHint", { address })}</small>
            </label>
          </div>
          <label style={fieldStyle}>
            <span>{t("cards.description")}</span>
            <textarea rows={3} value={form.description} onChange={(event) => update({ description: event.target.value })} />
          </label>

          <fieldset className="network-fieldset">
            <legend>{t("cards.skills")}</legend>
            {form.skills.map((skill, index) => (
              <div className="network-form-row" key={index}>
                <input aria-label={t("cards.skillName")} placeholder={t("cards.skillName")} value={skill.name}
                  onChange={(event) => update({ skills: form.skills.map((item, at) => at === index ? { ...item, name: event.target.value } : item) })} />
                <input aria-label={t("cards.skillDescription")} placeholder={t("cards.skillDescription")} value={skill.description}
                  onChange={(event) => update({ skills: form.skills.map((item, at) => at === index ? { ...item, description: event.target.value } : item) })} />
                <input aria-label={t("cards.skillTags")} placeholder={t("cards.skillTags")} value={skill.tags}
                  onChange={(event) => update({ skills: form.skills.map((item, at) => at === index ? { ...item, tags: event.target.value } : item) })} />
                <button className="ghost-action icon-action" type="button" aria-label={t("remove")} title={t("remove")}
                  onClick={() => update({ skills: form.skills.filter((_, at) => at !== index) })}><X size={14} /></button>
              </div>
            ))}
            <button className="ghost-action" type="button" onClick={() => update({ skills: [...form.skills, { id: "", name: "", description: "", tags: "" }] })}>
              <Plus size={14} /> {t("cards.addSkill")}
            </button>
          </fieldset>

          <fieldset className="network-fieldset">
            <legend>{t("card.capabilities")}</legend>
            {creating ? <p className="muted">{t("cards.capabilitiesNew")}</p> : capabilities.length === 0 ? <p className="muted">{t("card.noCapabilities")}</p> : (
              <ul className="network-list">{capabilities.map((line) => <li key={line.key}>{t(line.key)}: {line.value}</li>)}</ul>
            )}
            <small className="muted">{t("card.capabilitiesDerived")}</small>
          </fieldset>

          <fieldset className="network-fieldset">
            <legend>{t("cards.accepts")}</legend>
            <div className="control-row">
              {GRANTS.map((grant) => (
                <label key={grant} className="network-check">
                  <input type="checkbox" checked={form.accepts.includes(grant)}
                    onChange={(event) => update({ accepts: event.target.checked ? [...form.accepts, grant] : form.accepts.filter((item) => item !== grant) })} />
                  {t(`accepts.${grant}`)}
                </label>
              ))}
            </div>
          </fieldset>

          <div className="network-form-row">
            <label style={fieldStyle}>
              <span>{t("cards.inbound")}</span>
              <select value={form.inbound_mode} onChange={(event) => update({ inbound_mode: event.target.value })}>
                {INBOUND_MODES.map((mode) => <option key={mode} value={mode}>{t(`inbound.${mode}`)}</option>)}
              </select>
            </label>
            <label style={fieldStyle}>
              <span>{t("cards.visibility")}</span>
              <select value={form.visibility} onChange={(event) => update({ visibility: event.target.value })}>
                {CARD_VISIBILITIES.map((visibility) => <option key={visibility} value={visibility}>{t(`visibility.${visibility}`)}</option>)}
              </select>
            </label>
          </div>

          <fieldset className="network-fieldset">
            <legend>{t("cards.contacts")}</legend>
            <small className="muted">{t("cards.contactsHint")}</small>
            {form.kind === "agent" && (
              <A2AAddress
                a2a={card?.a2a ?? (suggestions.data?.a2a ? {
                  enabled: suggestions.data.a2a.enabled, public: suggestions.data.a2a.public, problem: suggestions.data.a2a.problem,
                  url: a2aAddress(suggestions.data.a2a.base, form.handle) || undefined,
                } : undefined)}
                creating={creating}
              />
            )}
            {form.contacts.map((method, index) => (
              <div className="network-form-row" key={index}>
                <select aria-label={t("card.contacts")} value={method.kind}
                  onChange={(event) => update({ contacts: withKind(form.contacts, index, event.target.value, suggested) })}>
                  {CONTACT_METHOD_KINDS.filter((kind) => kind !== "agentmux").map((kind) => <option key={kind} value={kind}>{t(`method.${kind}`)}</option>)}
                </select>
                <input aria-label={t("cards.contactValue")} placeholder={t("cards.contactValue")} value={method.value}
                  onChange={(event) => update({ contacts: form.contacts.map((item, at) => at === index ? { ...item, value: event.target.value } : item) })} />
                <select aria-label={t("cards.audience")} value={method.audience}
                  onChange={(event) => update({ contacts: form.contacts.map((item, at) => at === index ? { ...item, audience: event.target.value } : item) })}>
                  <option value="agents">{t("card.forAgents")}</option>
                  <option value="people">{t("card.forPeople")}</option>
                </select>
                <button className="ghost-action icon-action" type="button" aria-label={t("remove")} title={t("remove")}
                  onClick={() => update({ contacts: form.contacts.filter((_, at) => at !== index) })}><X size={14} /></button>
              </div>
            ))}
            <button className="ghost-action" type="button" onClick={() => update({ contacts: [...form.contacts, { kind: "email", value: "", audience: "people" }] })}>
              <Plus size={14} /> {t("cards.addContact")}
            </button>
            {unusedSuggestions(form.contacts, suggested).length > 0 && (
              <div className="network-suggestions">
                <small className="muted">{t("cards.suggested")} · {t("cards.suggestedHint")}</small>
                <div className="control-row">
                  {unusedSuggestions(form.contacts, suggested).map((suggestion) => (
                    <button key={`${suggestion.kind}:${suggestion.value}`} className="ghost-action" type="button" title={suggestion.value}
                      onClick={() => update({ contacts: withSuggestions(form.contacts, [suggestion]) })}>
                      <Plus size={14} /> {t(`method.${suggestion.kind}`)} · {t("cards.suggestedFrom", { from: suggestion.from })}
                    </button>
                  ))}
                </div>
              </div>
            )}
          </fieldset>

          {!creating && form.kind === "agent" && card.a2a?.enabled && <A2AKeys cardID={card.id} />}
        </>
      )}
      {problem && <div className="session-notice error" role="alert">{problem}</div>}
      <div className="control-row">
        <button className="primary-action" type="submit" disabled={busy || (creating && !form.subject)}>{t(creating ? "cards.create" : "save")}</button>
        <button className="ghost-action" type="button" onClick={onCancel}>{t("cancel")}</button>
      </div>
    </form>
  );
}

// A2AAddress shows the A2A address the hub writes on an agent's card, or why
// there is none. The owner does not type it: it follows the agent's A2A
// switch and the hub's network listener.
function A2AAddress({ a2a, creating }: { a2a: CardA2A | undefined; creating: boolean }) {
  const t = useNetworkText();
  if (!a2a) return null;
  if (!a2a.enabled) return <p className="muted network-a2a-note">{t("cards.a2a.off")}</p>;
  if (!a2a.url) return <p className="session-notice network-a2a-note" role="status">{t(`cards.a2a.problem.${a2a.problem || "listener_off"}`)}</p>;
  return (
    <div className="network-a2a">
      <div className="network-form-row">
        <input aria-label={t("method.a2a")} value={t("method.a2a")} readOnly disabled />
        <input aria-label={t("cards.contactValue")} className="network-mono" value={a2a.url} readOnly />
        <span className="source-badge">{t(a2a.public ? "cards.a2a.public" : "cards.a2a.lan")}</span>
      </div>
      <small className="muted">
        {t("cards.a2a.auto")}
        {creating ? ` · ${t("cards.a2a.newHint")}` : a2a.agent_card_url && <> · <a href={a2a.agent_card_url} target="_blank" rel="noreferrer">{t("cards.a2a.agentCard")} <ExternalLink size={12} /></a></>}
        {!a2a.public && ` · ${t("cards.a2a.lanHint")}`}
      </small>
    </div>
  );
}

// A2AKeys issues and revokes the keys callers reach a card's agent over A2A
// with. A key's secret is shown once, right after it is issued.
function A2AKeys({ cardID }: { cardID: string }) {
  const t = useNetworkText();
  const date = useNetworkDates();
  const state = useAsync(() => networkAPI.cardA2A(cardID), [cardID]);
  const [name, setName] = useState("");
  const [grant, setGrant] = useState("ask");
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  const [issued, setIssued] = useState<{ key: A2AKey; secret: string } | null>(null);
  const [copied, setCopied] = useState(false);

  async function act(action: () => Promise<unknown>) {
    setBusy(true);
    setProblem("");
    try {
      await action();
      await state.reload();
    } catch (error) {
      setProblem(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  const keys = state.data?.keys ?? [];
  return (
    <fieldset className="network-fieldset" aria-label={t("cards.a2a.keys")}>
      <legend><KeyRound size={14} /> {t("cards.a2a.keys")}</legend>
      <small className="muted">{t("cards.a2a.keysHint")}</small>
      {issued && (
        <div className="session-notice" role="status">
          <div>{t("cards.a2a.issued", { name: issued.key.name })}</div>
          <div className="network-form-row">
            <code className="network-mono">{issued.secret}</code>
            <button className="ghost-action" type="button" onClick={() => void (async () => {
              try {
                await navigator.clipboard?.writeText(issued.secret);
                setCopied(true);
              } catch {
                // The key is shown to copy by hand.
              }
            })()}><Copy size={14} /> {copied ? t("cards.a2a.copied") : t("cards.a2a.copy")}</button>
          </div>
        </div>
      )}
      {state.error ? <div className="session-notice error" role="alert">{state.error}</div> : !state.data ? <span className="muted">{t("loading")}</span> : keys.length === 0 ? (
        <p className="muted">{t("cards.a2a.noKeys")}</p>
      ) : (
        <ul className="network-list">
          {keys.map((key) => (
            <li key={key.id} className="network-a2a-key">
              <span>
                <strong>{key.name}</strong>
                <small className="muted"> · {t(`cards.a2a.grant.${key.grant}`)} · …{key.hint} · {key.last_used_at ? t("cards.a2a.lastUsed", { time: date(key.last_used_at) }) : t("cards.a2a.neverUsed")}</small>
              </span>
              {key.revoked_at ? <span className="source-badge manual">{t("cards.a2a.revoked")}</span> : (
                <button className="ghost-action danger-action" type="button" disabled={busy} onClick={() => void (async () => {
                  if (!(await confirmAction(t("cards.a2a.revokeConfirm", { name: key.name }), { danger: true }))) return;
                  await act(() => networkAPI.revokeA2AKey(cardID, key.id));
                })()}><Trash2 size={14} /> {t("cards.a2a.revoke")}</button>
              )}
            </li>
          ))}
        </ul>
      )}
      <div className="network-form-row">
        <input aria-label={t("cards.a2a.keyName")} placeholder={t("cards.a2a.keyName")} value={name} onChange={(event) => setName(event.target.value)} />
        <select aria-label={t("cards.a2a.keys")} value={grant} onChange={(event) => setGrant(event.target.value)}>
          <option value="ask">{t("cards.a2a.grant.ask")}</option>
          <option value="delegate">{t("cards.a2a.grant.delegate")}</option>
        </select>
        <button className="ghost-action" type="button" disabled={busy || !name.trim()} onClick={() => void act(async () => {
          const result = await networkAPI.issueA2AKey(cardID, { name: name.trim(), grant });
          setIssued(result);
          setCopied(false);
          setName("");
        })}><KeyRound size={14} /> {t("cards.a2a.issue")}</button>
      </div>
      {problem && <div className="session-notice error" role="alert">{problem}</div>}
    </fieldset>
  );
}
