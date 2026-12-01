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
