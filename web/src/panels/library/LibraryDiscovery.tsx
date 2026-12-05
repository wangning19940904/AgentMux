import { Download, RefreshCw } from "lucide-react";
import { useState } from "react";
import { libraryAPI, type LibraryImportResult, type LibraryItem, type LibraryScan } from "../../api";
import { confirmAction } from "../../components/ConfirmDialog";
import { useI18n } from "../../i18n";
import {
  failedImportIDs,
  groupScan,
  importRequests,
  itemNeedsReplace,
  itemSelectable,
  mcpCommandLine,
  scanItems,
  selectedItems,
} from "../libraryModel";

function errorMessage(error: unknown) {
  return error instanceof Error ? error.message : String(error);
}

// What the agent frameworks on this machine hold in their own files, for the
// operator to bring into the library. Nothing is read until they ask.
export function LibraryDiscovery({ instructionsDirty, readOnly, onImported }: {
  // The shared instructions have edits that are not saved yet.
  instructionsDirty: boolean;
  // The library is the hub's: frameworks are imported there, not here.
  readOnly: boolean;
  onImported: () => void;
}) {
  const { t, language } = useI18n();
  const [scan, setScan] = useState<LibraryScan | null>(null);
  const [scanning, setScanning] = useState(false);
  const [importing, setImporting] = useState(false);
  const [selected, setSelected] = useState<ReadonlySet<string>>(new Set());
  const [results, setResults] = useState<Record<string, LibraryImportResult>>({});
  const [summary, setSummary] = useState("");
  const [error, setError] = useState("");

  const groups = groupScan(scan);
  const picked = selectedItems(scan, selected);
  const busy = scanning || importing;

  async function runScan() {
    setScanning(true);
    try {
      const next = await libraryAPI.discover();
      const selectable = new Set(scanItems(next).filter(itemSelectable).map((item) => item.id));
      setScan(next);
      setSelected((current) => new Set([...current].filter((id) => selectable.has(id))));
    } catch (scanError) {
      setError(errorMessage(scanError));
    } finally {
      setScanning(false);
    }
  }

  function startScan() {
    setError("");
    setSummary("");
    setResults({});
    void runScan();
  }

  function toggle(ids: string[], on: boolean) {
    setSelected((current) => {
      const next = new Set(current);
      ids.forEach((id) => (on ? next.add(id) : next.delete(id)));
      return next;
    });
  }

  async function importSelected() {
    if (picked.length === 0 || busy) return;
    setError("");
    setSummary("");
    // An import rewrites AGENTS.md; saving the editor afterwards would undo it.
    if (instructionsDirty && picked.some((item) => item.kind === "instructions")) {
      setError(t("library.discovery.saveInstructionsFirst"));
      return;
    }
    const replacing = picked.filter(itemNeedsReplace);
    if (replacing.length > 0) {
      const names = replacing.map((item) => `${t(`library.kind.${item.kind}`)}: ${item.name}`).join("\n");
      const accepted = await confirmAction(t("library.discovery.replaceConfirm", { names }), {
        confirmLabel: t("library.discovery.replace"),
      });
      if (!accepted) return;
    }
    setImporting(true);
    const collected: Record<string, LibraryImportResult> = {};
    try {
      for (const request of importRequests(picked)) {
        const response = await libraryAPI.importItems(request.ids, request.replace);
        for (const result of response.results ?? []) collected[result.id] = result;
      }
    } catch (importError) {
      setError(errorMessage(importError));
    }
    const outcome = Object.values(collected);
    const failed = failedImportIDs(outcome);
    setResults(collected);
    if (outcome.length > 0) {
      setSummary(t("library.discovery.imported", { done: outcome.length - failed.length, total: picked.length }));
    }
    // What failed stays picked, to try again once its cause is dealt with.
    setSelected(new Set(failed));
    setImporting(false);
    onImported();
    await runScan();
  }

  if (readOnly) {
    // An import the hub's library refused leaves its reason here.
    return (
      <section className="surface library-discovery">
        <div className="surface-header">
          <div>
            <h2>{t("library.discovery.title")}</h2>
            <p className="subtle-copy">{t("library.discovery.onHub")}</p>
          </div>
        </div>
        {error && <div className="surface-body library-discovery-body"><div className="session-notice error">{error}</div></div>}
      </section>
    );
  }

  return (
    <section className="surface library-discovery">
      <div className="surface-header">
        <div>
          <h2>{t("library.discovery.title")}</h2>
          <p className="subtle-copy">{t("library.discovery.help")}</p>
        </div>
        <div className="control-row">
          <button className="ghost-action" type="button" disabled={busy} onClick={startScan}>
            <RefreshCw size={14} className={scanning ? "spin" : ""} />
            {scanning ? t("library.discovery.scanning") : t(scan ? "library.discovery.scanAgain" : "library.discovery.scan")}
          </button>
          <button className="action" type="button" disabled={busy || picked.length === 0} onClick={() => void importSelected()}>
            <Download size={14} />
            {importing ? t("library.discovery.importing") : t("library.discovery.importSelected", { count: picked.length })}
          </button>
        </div>
      </div>
      <div className="surface-body library-discovery-body">
        {error && <div className="session-notice error">{error}</div>}
        {summary && <div className="session-notice">{summary}</div>}
        {!scan && !scanning && !error && <div className="empty-state">{t("library.discovery.notScanned")}</div>}
        {scan && (
          <p className="library-scan-time">
            {t("library.discovery.scannedAt", { time: new Date(scan.scanned_at).toLocaleTimeString(language === "zh" ? "zh-CN" : "en-US") })}
          </p>
        )}
        {scan && groups.length === 0 && <div className="empty-state">{t("library.discovery.empty")}</div>}
        {groups.map((group) => (
          <section className="library-framework" key={group.framework} aria-label={group.name}>
            <header className="library-framework-header">
              <h3>{group.name}</h3>
              <span className="pill">{group.count}</span>
              <code>{group.root}</code>
            </header>
            {group.kinds.map(({ kind, items }) => {
              const selectable = items.filter(itemSelectable).map((item) => item.id);
              const allPicked = selectable.length > 0 && selectable.every((id) => selected.has(id));
              return (
                <div className="library-kind" key={kind}>
                  <div className="library-kind-header">
                    <strong>{t(`library.kind.${kind}`)}</strong>
                    <span className="pill">{items.length}</span>
                    <button
                      className="ghost-action"
                      type="button"
                      disabled={busy || selectable.length === 0}
                      onClick={() => toggle(selectable, !allPicked)}
                    >
                      {t(allPicked ? "library.discovery.clear" : "library.discovery.selectAll")}
                    </button>
                  </div>
                  <p className="library-kind-help">{t(`library.kindHelp.${kind}`)}</p>
                  <div className="library-items">
                    {items.map((item) => (
                      <DiscoveredItem
                        key={item.id}
                        item={item}
                        checked={selected.has(item.id) && itemSelectable(item)}
                        disabled={busy}
                        result={results[item.id]}
                        onToggle={(on) => toggle([item.id], on)}
                      />
                    ))}
                  </div>
                </div>
              );
            })}
          </section>
        ))}
      </div>
    </section>
  );
}

const STATE_TONE: Record<string, string> = { imported: " success", differs: " warning" };

function DiscoveredItem({ item, checked, disabled, result, onToggle }: {
  item: LibraryItem;
  checked: boolean;
  disabled: boolean;
  result?: LibraryImportResult;
  onToggle: (on: boolean) => void;
}) {
  const { t } = useI18n();
  const text = item.description || item.preview;
  const command = mcpCommandLine(item);
  return (
    <article className="library-item" data-item-id={item.id}>
      <div className="library-item-heading">
        <label className="library-item-pick">
          <input
            type="checkbox"
            checked={checked}
            disabled={disabled || !itemSelectable(item)}
            onChange={(event) => onToggle(event.target.checked)}
          />
          <strong>{item.name}</strong>
        </label>
        {item.blocked
          ? <span className="status-badge danger"><span className="status-dot" />{t("library.state.blocked")}</span>
          : <span className={`status-badge${STATE_TONE[item.state] ?? ""}`}><span className="status-dot" />{t(`library.state.${item.state}`)}</span>}
        {item.kind === "memory" && item.group && <span className="pill">{t("library.discovery.project", { group: item.group })}</span>}
        {item.mcp && <span className="pill">{item.mcp.transport}</span>}
      </div>
      <div className="library-item-detail">
        {text && <p className="library-item-text" title={item.preview}>{text}</p>}
        {command && <code className="resource-command-detail">{command}</code>}
        {(item.mcp?.env_keys ?? []).length > 0 && (
          <p className="library-item-meta">{t("library.discovery.environment", { keys: item.mcp!.env_keys!.join(", ") })}</p>
        )}
        <code className="library-item-path">{item.path}</code>
        {item.note && <p className="library-item-note">{item.note}</p>}
        {result?.error && <p className="library-item-note error" role="alert">{result.error}</p>}
      </div>
    </article>
  );
}
