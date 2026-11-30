import { Brain, Check, Copy, Pencil, Trash2 } from "lucide-react";
import { RowDisclosure } from "../components/RowDisclosure";
import { Drawer, HeaderActions } from "../components/ui";
import { useState } from "react";
import { api, type MemoryEntry } from "../api";
import { useI18n } from "../i18n";
import { useAsync } from "../useAsync";
import { TargetBadge, targetKey } from "../components/TargetBadge";
import { HistorySearch } from "./HistorySearch";

export function MemoryPanel() {
  const { t, language } = useI18n();
  const [scope, setScope] = useState("");
  const [q, setQ] = useState("");
  const entries = useAsync(() => api.memory(scope, q), [scope, q]);
  const [content, setContent] = useState("");
  const [newScope, setNewScope] = useState("global");
  const [editingEntry, setEditingEntry] = useState<MemoryEntry | null>(null);
  const [busy, setBusy] = useState(false);
  const [adding, setAdding] = useState(false);
  const [copiedKey, setCopiedKey] = useState("");

  async function add() {
    if (!content.trim()) return;
    setBusy(true);
    try {
      await api.putMemory(
        editingEntry
          ? { ...editingEntry, scope: newScope, content }
          : { scope: newScope, content },
      );
      setContent("");
      setEditingEntry(null);
      setAdding(false);
      entries.reload();
    } finally {
      setBusy(false);
    }
  }

  function openNew() {
    setEditingEntry(null);
    setNewScope("global");
    setContent("");
    setAdding(true);
  }

  function openEdit(entry: MemoryEntry) {
    setEditingEntry(entry);
    setNewScope(entry.scope);
    setContent(entry.content);
    setAdding(true);
  }

  async function copyContent(key: string, value: string) {
    if (!value) return;
    try {
      await navigator.clipboard?.writeText(value);
      setCopiedKey(key);
      window.setTimeout(() => setCopiedKey((current) => (current === key ? "" : current)), 1500);
    } catch {
      return;
    }
  }

  async function remove(id: string, targetID?: string) {
    await api.deleteMemory(id, targetID);
    entries.reload();
  }

  return (
    <div className="page-stack">
      <p className="subtle-copy">{t("memory.subtitle")}</p>

      <section className="surface">
        <div className="surface-header">
          <div className="control-row">
            <h2>{t("nav.memory")}</h2>
            <span className="pill">{entries.data?.length ?? 0}</span>
          </div>
          <div className="control-row resource-filters">
            <input aria-label={t("memory.filterScope")} placeholder={t("memory.filterScope")} value={scope} onChange={(e) => setScope(e.target.value)} />
            <input aria-label={t("memory.searchText")} placeholder={t("memory.searchText")} value={q} onChange={(e) => setQ(e.target.value)} />
          </div>
          <HeaderActions>
            <button className="action" aria-expanded={adding} aria-controls="memory-editor" onClick={openNew}>
              {t("memory.add")}
            </button>
          </HeaderActions>
        </div>
        {entries.error && <div className="surface-body error">{entries.error}</div>}
        <div className="resource-card-grid memory-card-grid">
          {(entries.data ?? []).map((entry) => {
            const itemKey = targetKey(entry.target_id, entry.id);
            return (
            <RowDisclosure
              className="resource-card memory-card"
              key={itemKey}
              name={entry.scope}
              quickActions={
                <>
                  <button
                    className="ghost-action icon-action"
                    type="button"
                    title={t("sessions.copy")}
                    aria-label={t("sessions.copy")}
                    onClick={() => void copyContent(itemKey, entry.content)}
                  >
                    {copiedKey === itemKey ? <Check size={14} /> : <Copy size={14} />}
                  </button>
                  <button
                    className="ghost-action icon-action"
                    type="button"
                    title={t("common.edit")}
                    aria-label={t("common.edit")}
                    onClick={() => openEdit(entry)}
                  >
                    <Pencil size={14} />
                  </button>
                </>
              }
              summary={<div className="resource-card-heading"><span className="brand-icon"><Brain size={18} /></span><strong>{entry.scope}</strong></div>}
              preview={<>
                <p className="memory-preview">{entry.content}</p>
                <div className="resource-card-meta">
                  <TargetBadge target_id={entry.target_id} target_name={entry.target_name} />
                  <time dateTime={entry.updated_at}>{new Date(entry.updated_at).toLocaleDateString(language === "zh" ? "zh-CN" : "en-US")}</time>
                </div>
              </>}
            >
              <p className="memory-content">{entry.content}</p>
              <div className="table-actions">
                <button className="ghost-action" type="button" onClick={() => void copyContent(itemKey, entry.content)}>
                  {copiedKey === itemKey ? <Check size={14} /> : <Copy size={14} />}
                  {t("sessions.copy")}
                </button>
                <button className="ghost-action" type="button" onClick={() => openEdit(entry)}>
                  <Pencil size={14} />
                  {t("common.edit")}
                </button>
                <button className="ghost-action danger-action" onClick={() => remove(entry.id, entry.target_id)}>
                  <Trash2 size={14} />{t("common.delete")}
                </button>
              </div>
            </RowDisclosure>
            );
          })}
          {entries.data?.length === 0 && <div className="empty-state">{t("memory.empty")}</div>}
        </div>
      </section>

      <HistorySearch />
      <Drawer open={adding} onClose={() => { setAdding(false); setEditingEntry(null); }} className="agent-drawer" title={editingEntry ? `${t("common.edit")} · ${editingEntry.scope}` : t("memory.add")} subtitle={t("memory.subtitle")}>
        <form id="memory-editor" className="drawer-form" onSubmit={(event) => { event.preventDefault(); void add(); }}>
          <label className="field">
            <span>{t("memory.scope")}</span>
            <input value={newScope} placeholder={t("memory.scopePlaceholder")} onChange={(e) => setNewScope(e.target.value)} />
          </label>
          <label className="field">
            <span>{t("memory.content")}</span>
            <textarea value={content} placeholder={t("memory.contentPlaceholder")} onChange={(e) => setContent(e.target.value)} rows={6} />
          </label>
          <div className="control-row">
            <button className="ghost-action" type="button" onClick={() => { setAdding(false); setEditingEntry(null); }}>{t("common.cancel")}</button>
            <button className="action" type="submit" disabled={busy || !content.trim()}>{t("common.save")}</button>
          </div>
        </form>
      </Drawer>
    </div>
  );
}
