import { Save } from "lucide-react";
import { useEffect, useState } from "react";
import { api } from "../api";
import { useI18n } from "../i18n";
import { useAsync } from "../useAsync";

// An agent's PERSONA.md: its standing character and role, which its router
// and chat brain read with every event below AgentMux's rules. The agent may
// edit it too, so the editor shows what is saved now and saves the whole file.
export function PersonaEditor({ agentID }: { agentID: string }) {
  const { t } = useI18n();
  const persona = useAsync(() => api.superAgentPersona(agentID), [agentID]);
  const [draft, setDraft] = useState("");
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  useEffect(() => { setDraft(persona.data?.text ?? ""); }, [persona.data]);
  const save = async () => {
    setBusy(true);
    setFailure("");
    try {
      await api.saveSuperAgentPersona(agentID, draft);
      await persona.reload();
    } catch (error) {
      setFailure(String(error));
    } finally {
      setBusy(false);
    }
  };
  const changed = draft !== (persona.data?.text ?? "");
  return (
    <div className="super-agent-persona">
      <p className="muted">{t("superAgents.persona.help")}</p>
      {persona.error && <div className="session-notice warning" role="alert">{persona.error}</div>}
      {failure && <div className="session-notice warning" role="alert">{failure}</div>}
      <textarea aria-label={t("superAgents.persona")} rows={10} value={draft} onChange={(event) => setDraft(event.target.value)} disabled={persona.loading} />
      <div className="control-row">
        <button className="action" disabled={busy || !changed} onClick={() => void save()}><Save size={13} /> {t("superAgents.persona.save")}</button>
        <small>{persona.data?.seed ? t("superAgents.persona.seed") : persona.data?.summary ? t("superAgents.persona.summary", { summary: persona.data.summary }) : ""}</small>
      </div>
    </div>
  );
}

// The earlier versions of one memory file, kept outside the agent's home:
// read one, and write it back.
export function MemoryHistory({ agentID }: { agentID: string }) {
  const { t } = useI18n();
  const [file, setFile] = useState("memory/MEMORY.md");
  const [shown, setShown] = useState("memory/MEMORY.md");
  const versions = useAsync(() => api.superAgentMemoryVersions(agentID, shown), [agentID, shown]);
  const [open, setOpen] = useState<{ id: string; content: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState("");
  const view = async (id: string) => {
    setNote("");
    try {
      const version = await api.superAgentMemoryVersion(agentID, shown, id);
      setOpen({ id, content: version.content ?? "" });
    } catch (error) {
      setNote(String(error));
    }
  };
  const restore = async (id: string) => {
    setBusy(true);
    setNote("");
    try {
      await api.restoreSuperAgentMemoryVersion(agentID, shown, id);
      setNote(t("superAgents.memoryHistory.restored"));
      setOpen(null);
      await versions.reload();
    } catch (error) {
      setNote(String(error));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="super-agent-memory-history">
      <p className="muted">{t("superAgents.memoryHistory.help")}</p>
      <div className="control-row">
        <input aria-label={t("superAgents.memoryHistory.file")} value={file} onChange={(event) => setFile(event.target.value)} list="super-agent-memory-files" />
        <datalist id="super-agent-memory-files"><option value="memory/MEMORY.md" /><option value="PERSONA.md" /></datalist>
        <button className="ghost-action" onClick={() => { setOpen(null); setShown(file.trim()); }}>{t("superAgents.memoryHistory.show")}</button>
      </div>
      {(versions.error || note) && <div className="session-notice warning" role="status">{versions.error || note}</div>}
      {!versions.loading && (versions.data ?? []).length === 0 && !versions.error && <small>{t("superAgents.memoryHistory.none")}</small>}
      <ul className="super-agent-memory-versions">
        {(versions.data ?? []).map((version) => (
          <li key={version.id}>
            <span>{new Date(version.at).toLocaleString()} · {version.cause} · {t("superAgents.memoryHistory.size", { size: String(version.size) })}</span>{" "}
            <button className="ghost-action" onClick={() => void view(version.id)}>{t("superAgents.memoryHistory.view")}</button>
            <button className="ghost-action" disabled={busy} onClick={() => void restore(version.id)}>{t("superAgents.memoryHistory.restore")}</button>
            {open?.id === version.id && <pre className="super-agent-memory-version">{open.content}</pre>}
          </li>
        ))}
      </ul>
    </div>
  );
}
