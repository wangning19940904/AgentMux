import { Brain, Eye, Pencil, Trash2 } from "lucide-react";
import { useRef, useState } from "react";
import { libraryAPI, type LibraryTopic } from "../../api";
import { confirmAction } from "../../components/ConfirmDialog";
import { RowDisclosure } from "../../components/RowDisclosure";
import { Drawer } from "../../components/ui";
import { useI18n } from "../../i18n";
import { topicFileFromTitle, validTopicFile } from "../libraryModel";

type TopicDraft = { file: string; title: string; description: string; content: string };

const EMPTY: TopicDraft = { file: "", title: "", description: "", content: "" };

function errorMessage(error: unknown) {
  return error instanceof Error ? error.message : String(error);
}

// The shared memory: one topic per file, listed for every router.
export function LibraryMemory({ topics, disabled, readOnly, onChanged }: {
  topics: LibraryTopic[];
  disabled: boolean;
  // The library is the hub's: a topic can be opened and read, nothing more.
  readOnly: boolean;
  onChanged: () => void;
}) {
  const { t } = useI18n();
  const [open, setOpen] = useState(false);
  // The topic being edited; null while a new one is written.
  const [editing, setEditing] = useState<LibraryTopic | null>(null);
  const [draft, setDraft] = useState<TopicDraft>(EMPTY);
  // A new topic's file name follows its title until the operator types one.
  const [fileTyped, setFileTyped] = useState(false);
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [formError, setFormError] = useState("");
  const [listError, setListError] = useState("");
  const request = useRef(0);

  const fileTaken = !editing && topics.some((topic) => topic.file === draft.file);
  const fileValid = Boolean(editing) || validTopicFile(draft.file);
  const canSave = !readOnly && !busy && !loading && fileValid && !fileTaken && draft.content.trim() !== "";
  const openLabel = t(readOnly ? "library.memory.view" : "common.edit");
  const OpenIcon = readOnly ? Eye : Pencil;

  function openNew() {
    request.current += 1;
    setEditing(null);
    setDraft(EMPTY);
    setFileTyped(false);
    setLoading(false);
    setFormError("");
    setOpen(true);
  }

  async function openEdit(topic: LibraryTopic) {
    const current = ++request.current;
    setEditing(topic);
    setDraft({ file: topic.file, title: topic.title, description: topic.description ?? "", content: "" });
    setLoading(true);
    setFormError("");
    setOpen(true);
    try {
      const full = await libraryAPI.topic(topic.file);
      if (request.current !== current) return;
      setDraft({ file: full.file, title: full.title, description: full.description ?? "", content: full.content ?? "" });
      setLoading(false);
    } catch (error) {
      // The form stays locked: saving now would replace the topic with nothing.
      if (request.current === current) setFormError(errorMessage(error));
    }
  }

  function close() {
    request.current += 1;
    setOpen(false);
    setEditing(null);
  }

  async function save() {
    if (!canSave) return;
    setBusy(true);
    setFormError("");
    try {
      await libraryAPI.saveTopic({
        file: draft.file,
        title: draft.title.trim(),
        description: draft.description.trim(),
        content: draft.content,
      });
      close();
      onChanged();
    } catch (error) {
      setFormError(errorMessage(error));
    } finally {
      setBusy(false);
    }
  }

  async function remove(topic: LibraryTopic) {
    const accepted = await confirmAction(t("library.memory.deleteConfirm", { title: topic.title }), {
      danger: true,
      confirmLabel: t("common.delete"),
    });
    if (!accepted) return;
    setListError("");
    try {
      await libraryAPI.deleteTopic(topic.file);
      onChanged();
    } catch (error) {
      setListError(errorMessage(error));
    }
  }

  function setTitle(title: string) {
    setDraft((current) => ({
      ...current,
      title,
      file: editing || fileTyped ? current.file : topicFileFromTitle(title),
    }));
  }

  return (
    <section className="surface">
      <div className="surface-header">
        <div>
          <div className="control-row">
            <h2>{t("library.memory.title")}</h2>
            <span className="pill">{topics.length}</span>
          </div>
          <p className="subtle-copy">{t("library.memory.help")}</p>
        </div>
        {!readOnly && (
          <button className="action" type="button" disabled={disabled} aria-expanded={open} aria-controls="library-topic-editor" onClick={openNew}>
            {t("library.memory.add")}
          </button>
        )}
      </div>
      {listError && <div className="surface-body error">{listError}</div>}
      <div className="resource-card-grid memory-card-grid">
        {topics.map((topic) => (
          <RowDisclosure
            className="resource-card memory-card"
            key={topic.file}
            name={topic.title}
            quickActions={
              <button
                className="ghost-action icon-action"
                type="button"
                title={openLabel}
                aria-label={`${openLabel} · ${topic.title}`}
                onClick={() => void openEdit(topic)}
              >
                <OpenIcon size={14} />
              </button>
            }
            summary={<div className="resource-card-heading"><span className="brand-icon"><Brain size={18} /></span><strong>{topic.title}</strong></div>}
            preview={<>
              {topic.description && <p className="memory-preview">{topic.description}</p>}
              <div className="resource-card-meta">
                <code>{topic.file}</code>
                {topic.source && <span>{t("library.memory.importedFrom", { source: topic.source })}</span>}
              </div>
            </>}
          >
            {topic.description && <p className="memory-content">{topic.description}</p>}
            <div className="table-actions">
              <button className="ghost-action" type="button" onClick={() => void openEdit(topic)}>
                <OpenIcon size={14} />
                {openLabel}
              </button>
              {!readOnly && (
                <button className="ghost-action danger-action" type="button" onClick={() => void remove(topic)}>
                  <Trash2 size={14} />{t("common.delete")}
                </button>
              )}
            </div>
          </RowDisclosure>
        ))}
        {!disabled && topics.length === 0 && <div className="empty-state">{t("library.memory.empty")}</div>}
      </div>

      <Drawer
        open={open}
        onClose={close}
        className="agent-drawer"
        title={editing ? `${openLabel} · ${editing.title}` : t("library.memory.add")}
        subtitle={t("library.memory.help")}
      >
        <form id="library-topic-editor" className="drawer-form" onSubmit={(event) => { event.preventDefault(); void save(); }}>
          {editing?.source && (
            <div className="session-notice">
              {t(readOnly ? "library.memory.importedFrom" : "library.memory.importedHint", { source: editing.source })}
            </div>
          )}
          <label className="field">
            <span>{t("library.memory.topicTitle")}</span>
            <input value={draft.title} disabled={loading} readOnly={readOnly} onChange={(event) => setTitle(event.target.value)} />
          </label>
          <label className="field">
            <span>{t("common.description")}</span>
            <input value={draft.description} disabled={loading} readOnly={readOnly} onChange={(event) => setDraft({ ...draft, description: event.target.value })} />
          </label>
          <label className="field">
            <span>{t("library.memory.file")}</span>
            <input
              value={draft.file}
              readOnly={Boolean(editing)}
              disabled={Boolean(editing)}
              spellCheck={false}
              onChange={(event) => { setFileTyped(true); setDraft({ ...draft, file: event.target.value }); }}
            />
            {!editing && (
              <small className={draft.file && (!fileValid || fileTaken) ? "error" : undefined}>
                {fileTaken ? t("library.memory.fileExists") : t("library.memory.fileHelp")}
              </small>
            )}
          </label>
          <label className="field">
            <span>{t("library.memory.content")}</span>
            <textarea
              value={loading ? "" : draft.content}
              placeholder={loading ? (formError ? "" : t("common.loading")) : readOnly ? "" : t("library.memory.contentPlaceholder")}
              disabled={loading}
              readOnly={readOnly}
              rows={12}
              onChange={(event) => setDraft({ ...draft, content: event.target.value })}
            />
          </label>
          {formError && <div className="session-notice error">{formError}</div>}
          <div className="control-row">
            <button className="ghost-action" type="button" onClick={close}>{t(readOnly ? "common.close" : "common.cancel")}</button>
            {!readOnly && <button className="action" type="submit" disabled={!canSave}>{t("common.save")}</button>}
          </div>
        </form>
      </Drawer>
    </section>
  );
}
