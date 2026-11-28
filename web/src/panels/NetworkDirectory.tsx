import { Download, Search, X } from "lucide-react";
import { useMemo, useState, type FormEvent } from "react";
import { networkAPI, type CardImportResult, type DirectoryResult } from "../api/network";
import { Drawer } from "../components/ui";
import { AskForContact, EntryView, ImportVerification, PinBadge, PinNotice } from "./NetworkCardView";
import type { NetworkShared } from "./NetworkPanel";
import { contactAllowed, directoryEntries, directoryImportResult, entryFromImport, errorText, type CardEntry } from "./networkModel";
import { useNetworkText } from "./networkText";

// The Directory tab searches this hub's cards, the cards imported here and
// the directories this hub joined, and opens one card.

const fieldStyle = { display: "grid", gap: 4 } as const;

export function NetworkDirectory({ shared }: { shared: NetworkShared }) {
  const t = useNetworkText();
  const [query, setQuery] = useState("");
  const [skill, setSkill] = useState("");
  const [results, setResults] = useState<DirectoryResult[]>([]);
  const [searched, setSearched] = useState(false);
  const [searching, setSearching] = useState(false);
  const [searchError, setSearchError] = useState("");
  const [openKey, setOpenKey] = useState("");
  // The card a directory result became once imported, with its check.
  const [imported, setImported] = useState<CardImportResult | null>(null);

  const self = { hub_id: shared.hub.hub_id, name: shared.hub.name, fingerprint: shared.selfFingerprint };
  const entries = useMemo(() => directoryEntries({
    own: shared.cards, remote: shared.remoteCards, results, self, peers: shared.peers, query, skill,
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }), [shared.cards, shared.remoteCards, shared.peers, results, query, skill, self.hub_id, self.fingerprint]);
  // A card imported a moment ago may not be in the reloaded list yet.
  const open = entries.find((entry) => entry.key === openKey) ?? (imported ? entryFromImport(imported) : null);

  async function search(event: FormEvent) {
    event.preventDefault();
    setSearching(true);
    setSearchError("");
    try {
      const found = await networkAPI.searchDirectories(query.trim(), skill.trim());
      setResults(found.results);
      setSearched(true);
      // A directory that could not be searched; the others' results stay.
      if (found.errors.length > 0) setSearchError(found.errors.map((failure) => failure.error).join("; "));
    } catch (error) {
      setSearchError(errorText(error));
    } finally {
      setSearching(false);
    }
  }

  function close() {
    setOpenKey("");
    setImported(null);
  }

  const nothing = shared.cards.length === 0 && shared.remoteCards.length === 0 && results.length === 0;
  return (
    <section className="surface" aria-label={t("tab.directory")}>
      <form className="surface-body network-search" onSubmit={(event) => void search(event)}>
        <label style={fieldStyle}>
          <span>{t("directory.query")}</span>
          <input type="search" value={query} placeholder={t("directory.queryPlaceholder")} onChange={(event) => setQuery(event.target.value)} />
        </label>
        <label style={fieldStyle}>
          <span>{t("directory.skill")}</span>
          <input type="search" value={skill} placeholder={t("directory.skillPlaceholder")} onChange={(event) => setSkill(event.target.value)} />
        </label>
        <button className="primary-action" type="submit" disabled={searching}><Search size={15} /> {t("directory.search")}</button>
      </form>
      {searchError && <div className="surface-body"><div className="session-notice error" role="alert">{t("directory.searchFailed", { error: searchError })}</div></div>}
      {searched && !searchError && <div className="surface-body"><p className="muted">{t("directory.searched")}</p></div>}
      {nothing ? (
        <div className="empty-state">{t("directory.empty")}</div>
      ) : entries.length === 0 ? (
        <div className="empty-state">{t("directory.noMatch")}</div>
      ) : (
        <div className="surface-body">
          {entries.map((entry) => (
            <article className="agent-registry-row" key={entry.key}>
              <div className="agent-list-main">
                <span>
                  <strong>{entry.card.name}</strong>
                  <small>
                    {[entry.card.owner_name, entry.hubName || entry.hubID, (entry.card.skills ?? []).map((item) => item.name).join(", ")].filter(Boolean).join(" · ")}
                  </small>
                </span>
              </div>
              <div className="agent-list-meta">
                <span className="source-badge manual">{t(`source.${entry.source}`)}</span>
                <PinBadge pin={entry.pin} />
              </div>
              <div className="table-actions">
                <button className="ghost-action" type="button" onClick={() => { setImported(null); setOpenKey(entry.key); }}>{t("cards.open")}</button>
              </div>
            </article>
          ))}
        </div>
      )}
      <Drawer open={Boolean(open)} onClose={close}>
        {open && (
          <EntryDrawer
            entry={open}
            shared={shared}
            imported={imported?.card.id === open.remote?.id ? imported : null}
            onImported={(result) => {
              setImported(result);
              setOpenKey(`imported:${result.card.id}`);
              void shared.reloadRemoteCards();
              void shared.reloadPeers();
            }}
            onClose={close}
          />
        )}
      </Drawer>
    </section>
  );
}

function EntryDrawer({ entry, shared, imported, onImported, onClose }: {
  entry: CardEntry;
  shared: NetworkShared;
  imported: CardImportResult | null;
  onImported: (result: CardImportResult) => void;
  onClose: () => void;
}) {
  const t = useNetworkText();
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");

  async function importCard() {
    if (!entry.directory || busy) return;
    setBusy(true);
    setProblem("");
    try {
      const card = await networkAPI.importFromDirectory({
        directory: entry.directory.directory_id, hub_id: entry.hubID, handle: entry.card.handle,
      });
      onImported(directoryImportResult(card, entry.directory, shared.peers));
    } catch (error) {
      setProblem(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  // The pin state the import itself reported wins over what the page
  // derived from the peers it has loaded.
  const pin = imported?.pin ?? (entry.pin === "self" ? null : entry.pin);
  return (
    <div className="network-drawer">
      <div className="surface-header">
        <h2>{entry.card.name}</h2>
        <button className="ghost-action icon-action" type="button" onClick={onClose} aria-label={t("close")} title={t("close")}><X size={16} /></button>
      </div>
      <div className="surface-body network-drawer-body">
        {imported && <><div className="session-notice" role="status">{t("directory.imported")}</div><ImportVerification result={imported} /></>}
        <EntryView entry={imported ? { ...entry, pin: imported.pin } : entry} />
        {!imported && pin && <PinNotice pin={pin} />}
        {problem && <div className="session-notice error" role="alert">{problem}</div>}
        {entry.source === "mine" && <p className="muted">{t("directory.mineHint")}</p>}
        {entry.source === "directory" && (
          <>
            <p className="muted">{t("directory.importFirst")}</p>
            <div className="control-row">
              <button className="primary-action" type="button" disabled={busy} onClick={() => void importCard()}><Download size={14} /> {t("directory.import")}</button>
            </div>
          </>
        )}
        {entry.source === "imported" && entry.remote && (
          contactAllowed({ source: entry.source, pin: pin ?? "new" })
            ? <AskForContact remoteCardID={entry.remote.id} remoteName={entry.card.name} pin={pin ?? "new"} ownCards={shared.myCards} />
            : <p className="muted" role="note">{t("ask.blocked")}</p>
        )}
      </div>
    </div>
  );
}
