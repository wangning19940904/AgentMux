import { RefreshCw } from "lucide-react";
import { useState } from "react";
import { libraryAPI, type LibrarySyncStatus } from "../../api";
import { useI18n } from "../../i18n";
import { credentialLines, syncMinutes, syncNotice } from "../libraryModel";

// How this machine's library stands in its fleet: on a node, that it is the
// hub's and what the last mirror left open; on the hub, that linked machines
// mirror it. A machine linked to none shows nothing.
export function LibrarySync({ sync, onSynced }: {
  sync: LibrarySyncStatus | null;
  // Reads the library and the sync status again.
  onSynced: () => Promise<unknown>;
}) {
  const notice = syncNotice(sync);
  if (!sync || !notice) return null;
  return notice === "hub" ? <HubNotice sync={sync} /> : <NodeNotice sync={sync} onSynced={onSynced} />;
}

function HubNotice({ sync }: { sync: LibrarySyncStatus }) {
  const { t } = useI18n();
  return (
    <div className="session-notice library-sync library-sync-body">
      <p>{t("library.sync.hub")}</p>
      <SyncList label={t("library.sync.withoutShare")} lines={sync.without_share} />
    </div>
  );
}

function NodeNotice({ sync, onSynced }: { sync: LibrarySyncStatus; onSynced: () => Promise<unknown> }) {
  const { t, language } = useI18n();
  const [syncing, setSyncing] = useState(false);
  // Why the request to sync itself failed; sync.error is why the hub's answer did.
  const [failure, setFailure] = useState("");
  const credentials = credentialLines(sync.needs_credentials);
  const conflicts = sync.conflicts ?? [];
  const skipped = sync.skipped ?? [];
  const hasBody = Boolean(failure || sync.error) || conflicts.length + credentials.length + skipped.length > 0;

  async function syncNow() {
    setSyncing(true);
    setFailure("");
    try {
      await libraryAPI.syncNow();
    } catch (error) {
      setFailure(error instanceof Error ? error.message : String(error));
    }
    await onSynced();
    setSyncing(false);
  }

  return (
    <section className="surface library-sync">
      <div className="surface-header">
        <div>
          <h2>{t(sync.following ? "library.sync.node.title" : "library.sync.node.pendingTitle")}</h2>
          <p className="subtle-copy">
            {sync.following
              ? t("library.sync.node.help", { minutes: syncMinutes(sync.interval) })
              : t("library.sync.node.pendingHelp")}
          </p>
        </div>
        <div className="control-row">
          <span className="library-sync-time">
            {sync.synced_at
              ? t("library.sync.syncedAt", { time: new Date(sync.synced_at).toLocaleString(language === "zh" ? "zh-CN" : "en-US") })
              : t("library.sync.never")}
          </span>
          <button className="ghost-action" type="button" disabled={syncing} onClick={() => void syncNow()}>
            <RefreshCw size={14} className={syncing ? "spin" : ""} />
            {t(syncing ? "library.sync.syncing" : "library.sync.syncNow")}
          </button>
        </div>
      </div>
      {hasBody && (
        <div className="surface-body library-sync-body">
          {failure && <div className="session-notice error" role="alert">{failure}</div>}
          {sync.error && (
            <div className="session-notice warning library-sync-body" role="status">
              <p>{t("library.sync.failed", { error: sync.error })}</p>
              {sync.following && <p>{t("library.sync.kept")}</p>}
            </div>
          )}
          <SyncList label={t("library.sync.conflicts")} lines={conflicts} />
          {credentials.length > 0 && (
            <div className="library-sync-group">
              <strong>{t("library.sync.credentials")}</strong>
              <p>{t("library.sync.credentialsHelp")}</p>
              <ul>
                {credentials.map((line) => (
                  <li key={line.server}>
                    <span>{line.server}</span>{" "}<code>{line.variables.join(", ")}</code>
                  </li>
                ))}
              </ul>
            </div>
          )}
          <SyncList label={t("library.sync.skipped")} lines={skipped} />
        </div>
      )}
    </section>
  );
}

// Sentences the server wrote, under what they are about.
function SyncList({ label, lines }: { label: string; lines?: string[] }) {
  if (!lines || lines.length === 0) return null;
  return (
    <div className="library-sync-group">
      <strong>{label}</strong>
      <ul>
        {lines.map((line) => <li key={line}>{line}</li>)}
      </ul>
    </div>
  );
}
