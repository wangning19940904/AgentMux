import { Copy, Download, Pencil, Plus, Trash2, X } from "lucide-react";
import { useMemo, useState, type FormEvent } from "react";
import { mailboxAPI } from "../api";
import {
  CARD_VISIBILITIES,
  CONTACT_METHOD_KINDS,
  GRANTS,
  INBOUND_MODES,
  networkAPI,
  type Card,
  type CardImportResult,
} from "../api/network";
import { confirmAction } from "../components/ConfirmDialog";
import { Drawer } from "../components/ui";
import { useAsync } from "../useAsync";
import { AskForContact, CardView, ImportVerification, PinBadge } from "./NetworkCardView";
import type { NetworkShared } from "./NetworkPanel";
import {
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
  type CardForm,
} from "./networkModel";
import { useNetworkText } from "./networkText";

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
      .filter((party): party is NonNullable<typeof party> => Boolean(party) && party!.kind === "agent");
    return { me: overview.me, agents: controlled };
  }, [creating]);
  const [form, setForm] = useState<CardForm>(() => card ? cardFormFrom(card) : emptyCardForm());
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
            {form.contacts.map((method, index) => (
              <div className="network-form-row" key={index}>
                <select aria-label={t("card.contacts")} value={method.kind}
                  onChange={(event) => update({ contacts: form.contacts.map((item, at) => at === index ? { ...item, kind: event.target.value } : item) })}>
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
          </fieldset>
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
