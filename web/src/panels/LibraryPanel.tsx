import { useEffect, useState } from "react";
import { activeRemoteID, libraryAPI } from "../api";
import { useI18n } from "../i18n";
import { useAsync } from "../useAsync";
import { LibraryDiscovery } from "./library/LibraryDiscovery";
import { LibraryMemory } from "./library/LibraryMemory";
import { LibrarySync } from "./library/LibrarySync";
import { libraryReadOnly } from "./libraryModel";

// The shared library of the machine this Console runs on: the AGENTS.md and
// the memory every agent there shares, and what its agent frameworks hold
// that could go into them. In a fleet the library is the hub's: a machine
// linked to the hub mirrors it and shows it read-only.
export function LibraryPanel() {
  const { t } = useI18n();
  // The library and how it stands against the hub are read together, so
  // every reload brings both.
  const library = useAsync(async () => {
    const [view, sync] = await Promise.all([libraryAPI.get(), libraryAPI.sync()]);
    return { view, sync };
  }, []);
  const view = library.data?.view;
  const sync = library.data?.sync ?? null;
  const readOnly = libraryReadOnly(view, sync);
  // baseline is the AGENTS.md as the server holds it; draft is the editor.
  const [text, setText] = useState({ baseline: "", draft: "" });
  const [saving, setSaving] = useState(false);
  const [saved, setSaved] = useState(false);
  const [saveError, setSaveError] = useState("");
  const dirty = text.draft !== text.baseline;
  const loaded = Boolean(view);

  // A reload, such as the one after an import, brings the file as it is now.
  // Edits not saved yet stay in the editor, unless the library is now the
  // hub's: they could not be saved, and the editor shows what the hub holds.
  useEffect(() => {
    if (!view) return;
    const next = view.instructions ?? "";
    setText((current) => ({ baseline: next, draft: readOnly || current.draft === current.baseline ? next : current.draft }));
  }, [view, readOnly]);

  async function save() {
    const draft = text.draft;
    setSaving(true);
    setSaved(false);
    setSaveError("");
    try {
      await libraryAPI.saveInstructions(draft);
      setText((current) => ({ baseline: draft, draft: current.draft }));
      setSaved(true);
      void library.reload();
    } catch (error) {
      setSaveError(error instanceof Error ? error.message : String(error));
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="page-stack library-page">
      <p className="subtle-copy">{t("library.subtitle")}</p>
      {activeRemoteID() && <div className="session-notice">{t("library.otherMachine")}</div>}
      {library.error && <div className="session-notice error">{library.error}</div>}
      <LibrarySync sync={sync} onSynced={library.reload} />

      <section className="surface">
        <div className="surface-header">
          <div>
            <h2>{t("library.instructions.title")}</h2>
            <p className="subtle-copy">{t("library.instructions.help")}</p>
          </div>
          {readOnly ? (
            <span className="status-badge">{t("library.sync.readOnly")}</span>
          ) : (
            <div className="control-row">
              {saved && !dirty && <span className="status-badge success"><span className="status-dot" />{t("library.instructions.saved")}</span>}
              <button
                className="ghost-action"
                type="button"
                disabled={!dirty || saving}
                onClick={() => { setText((current) => ({ ...current, draft: current.baseline })); setSaveError(""); }}
              >
                {t("common.reset")}
              </button>
              <button className="action" type="button" disabled={!loaded || !dirty || saving} onClick={() => void save()}>
                {t("common.save")}
              </button>
            </div>
          )}
        </div>
        <div className="surface-body library-instructions">
          <label className="field">
            <span>{t("library.instructions.label")}</span>
            <textarea
              className="library-instructions-editor"
              value={text.draft}
              placeholder={readOnly ? "" : t("library.instructions.placeholder")}
              disabled={!loaded}
              readOnly={readOnly}
              rows={14}
              spellCheck={false}
              onChange={(event) => { setSaved(false); setText((current) => ({ ...current, draft: event.target.value })); }}
            />
            {view?.instructions_path && <small><code>{view.instructions_path}</code></small>}
          </label>
          {saveError && <div className="session-notice error">{saveError}</div>}
        </div>
      </section>

      <LibraryMemory topics={view?.memory ?? []} disabled={!loaded} readOnly={readOnly} onChanged={() => void library.reload()} />
      <LibraryDiscovery instructionsDirty={dirty} readOnly={readOnly} onImported={() => void library.reload()} />
    </div>
  );
}
