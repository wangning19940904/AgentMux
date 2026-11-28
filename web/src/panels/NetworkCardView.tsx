import { CheckCircle2, CircleAlert, Send, ShieldAlert, ShieldCheck } from "lucide-react";
import { useState, type FormEvent, type ReactNode } from "react";
import { networkAPI, type Card, type CardImportResult, type PinState, type PublicCard } from "../api/network";
import { StatusBadge } from "../components/ui";
import { capabilityLines, errorText, hubFingerprint, methodForAgents, type CardEntry } from "./networkModel";
import { useNetworkText } from "./networkText";

// The card view and the actions every tab shares: the pin notice, the
// verification of an imported card, and asking for contact.
//
// Everything on a card from another hub is untrusted. It is rendered as
// text only: no HTML, no links that open by themselves, no remote images.

const fieldStyle = { display: "grid", gap: 4 } as const;

export function PinBadge({ pin }: { pin: PinState | "self" }) {
  const t = useNetworkText();
  const tone = pin === "changed" ? "danger" : pin === "pinned" || pin === "self" ? "success" : "neutral";
  return <StatusBadge tone={tone} label={t(`pin.${pin}`)} />;
}

export function PinNotice({ pin }: { pin: PinState }) {
  const t = useNetworkText();
  if (pin === "changed") {
    return (
      <div className="session-notice error network-pin-warning" role="alert">
        <ShieldAlert size={15} aria-hidden="true" />
        <span>{t("pin.changedHint")}</span>
      </div>
    );
  }
  return (
    <p className="muted network-pin-note" role="note">
      {pin === "pinned" ? <ShieldCheck size={14} aria-hidden="true" /> : <CircleAlert size={14} aria-hidden="true" />}
      <span>{t(pin === "pinned" ? "pin.pinnedHint" : "pin.newHint")}</span>
    </p>
  );
}

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="network-fact">
      <dt>{label}</dt>
      <dd>{children}</dd>
    </div>
  );
}

// CardView shows one card. untrusted marks text written on another hub.
export function CardView({ card, hubID, hubName, fingerprint, pin, untrusted }: {
  card: PublicCard;
  hubID: string;
  hubName: string;
  fingerprint: string;
  pin: PinState | "self";
  untrusted: boolean;
}) {
  const t = useNetworkText();
  const capabilities = capabilityLines(card);
  const skills = card.skills ?? [];
  const methods = card.contacts ?? [];
  const accepts = card.accepts ?? [];
  const kindKey = `kind.${card.kind}`;
  return (
    <article className="network-card" aria-label={card.name}>
      <header className="network-card-header">
        <div>
          <h3>{card.name}</h3>
          <small className="network-mono">{card.kind === "person" ? "person" : "agent"}:{card.handle}{hubID ? `@${hubID}` : ""}</small>
        </div>
        <div className="agent-list-meta">
          <span className="source-badge manual">{t(kindKey) === kindKey ? card.kind : t(kindKey)}</span>
          <PinBadge pin={pin} />
        </div>
      </header>
      {untrusted && <p className="muted network-untrusted" role="note">{t("card.untrusted")}</p>}
      <dl className="network-facts">
        {card.owner_name && <Fact label={t("card.owner")}>{card.owner_name}</Fact>}
        {card.description && <Fact label={t("card.description")}><span className="network-text">{card.description}</span></Fact>}
        <Fact label={t("card.skills")}>
          {skills.length === 0 ? <span className="muted">{t("card.noSkills")}</span> : (
            <ul className="network-list">
              {skills.map((skill) => (
                <li key={skill.id || skill.name}>
                  <strong>{skill.name}</strong>
                  {skill.description && <span className="network-text"> · {skill.description}</span>}
                  {(skill.tags ?? []).length > 0 && (
                    <span className="network-tags">{(skill.tags ?? []).map((tag) => <span key={tag} className="source-badge compact">{tag}</span>)}</span>
                  )}
                </li>
              ))}
            </ul>
          )}
        </Fact>
        <Fact label={t("card.capabilities")}>
          {capabilities.length === 0 ? <span className="muted">{t("card.noCapabilities")}</span> : (
            <ul className="network-list">
              {capabilities.map((line) => <li key={line.key}>{t(line.key)}: {line.value}</li>)}
            </ul>
          )}
          <small className="muted">{t("card.capabilitiesDerived")}</small>
        </Fact>
        {accepts.length > 0 && <Fact label={t("card.accepts")}>{accepts.map((item) => t(`accepts.${item}`)).join(", ")}</Fact>}
        <Fact label={t("card.inbound")}>{t(`inbound.${card.inbound_mode}`)}</Fact>
        <Fact label={t("card.contacts")}>
          {methods.length === 0 ? <span className="muted">{t("card.noContacts")}</span> : (
            <ul className="network-list">
              {methods.map((method, index) => (
                <li key={`${method.kind}:${method.value}:${index}`}>
                  <strong>{t(`method.${method.kind}`)}</strong>{" "}
                  {/* A contact address is shown, never made a link. */}
                  <span className="network-mono">{method.value}</span>{" "}
                  <StatusBadge tone={method.verified_at ? "success" : "warning"} label={t(method.verified_at ? "card.verified" : "card.unverified")} />{" "}
                  <span className="source-badge compact">{t(methodForAgents(method) ? "card.forAgents" : "card.forPeople")}</span>
                </li>
              ))}
            </ul>
          )}
        </Fact>
        <Fact label={t("card.hub")}>{hubName ? `${hubName} · ` : ""}<span className="network-mono">{hubID}</span></Fact>
        <Fact label={t("card.fingerprint")}><code className="network-mono">{fingerprint}</code></Fact>
      </dl>
    </article>
  );
}

export function EntryView({ entry }: { entry: CardEntry }) {
  return <CardView card={entry.card} hubID={entry.hubID} hubName={entry.hubName} fingerprint={entry.fingerprint} pin={entry.pin} untrusted={entry.source !== "mine"} />;
}

// ImportVerification is what checking an imported card found. It comes
// before anything else can be done with the card.
export function ImportVerification({ result }: { result: CardImportResult }) {
  const t = useNetworkText();
  const hub = result.card.document.hub;
  return (
    <div className="network-verification" aria-label={t("import.result")}>
      <p className="network-verified"><CheckCircle2 size={15} aria-hidden="true" /> <strong>{t("import.result")}</strong></p>
      <dl className="network-facts">
        <Fact label={t("import.hubID")}><span className="network-mono">{result.hub_id}</span>{hub.name ? ` · ${hub.name}` : ""}</Fact>
        <Fact label={t("card.fingerprint")}><code className="network-mono">{result.fingerprint || hubFingerprint(hub)}</code></Fact>
        {result.pin === "changed" && result.pinned_fingerprint && (
          <Fact label={t("import.pinnedBefore")}><code className="network-mono">{result.pinned_fingerprint}</code></Fact>
        )}
        <Fact label={t("card.hub")}><PinBadge pin={result.pin} /></Fact>
      </dl>
      <PinNotice pin={result.pin} />
    </div>
  );
}

// AskForContact sends a contact request from one of the viewer's cards to
// an imported card. A hub whose key changed cannot be asked.
export function AskForContact({ remoteCardID, remoteName, pin, ownCards, onSent }: {
  remoteCardID: string;
  remoteName: string;
  pin: PinState;
  ownCards: ReadonlyArray<Card>;
  onSent?: () => void;
}) {
  const t = useNetworkText();
  const [localCard, setLocalCard] = useState(ownCards[0]?.id ?? "");
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  const [sent, setSent] = useState(false);

  if (pin === "changed") return <p className="muted" role="note">{t("ask.blocked")}</p>;
  if (ownCards.length === 0) return <p className="muted" role="note">{t("ask.noCards")}</p>;
  if (sent) return <div className="session-notice" role="status">{t("ask.sent", { name: remoteName })}</div>;

  async function submit(event: FormEvent) {
    event.preventDefault();
    const from = localCard || ownCards[0]?.id;
    if (!from || busy) return;
    setBusy(true);
    setProblem("");
    try {
      await networkAPI.requestContact({ local_card: from, remote_card: remoteCardID, note: note.trim() });
      setSent(true);
      onSent?.();
    } catch (error) {
      setProblem(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form className="network-form" onSubmit={(event) => void submit(event)} aria-label={t("ask.title")}>
      <h4>{t("ask.title")}</h4>
      <label style={fieldStyle}>
        <span>{t("ask.from")}</span>
        <select value={localCard} onChange={(event) => setLocalCard(event.target.value)}>
          {ownCards.map((card) => <option key={card.id} value={card.id}>{card.name} ({card.handle})</option>)}
        </select>
      </label>
      <label style={fieldStyle}>
        <span>{t("ask.note")}</span>
        <textarea rows={3} value={note} placeholder={t("ask.notePlaceholder")} onChange={(event) => setNote(event.target.value)} />
      </label>
      {problem && <div className="session-notice error" role="alert">{problem}</div>}
      <div className="control-row">
        <button className="primary-action" type="submit" disabled={busy}><Send size={14} /> {t("ask.send")}</button>
      </div>
    </form>
  );
}
