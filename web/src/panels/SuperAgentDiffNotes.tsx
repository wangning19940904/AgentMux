import { MessageSquarePlus, Send, X } from "lucide-react";
import { Fragment, useState } from "react";
import { api } from "../api";
import type { SuperAgentReviewNote, SuperAgentTicketDiff } from "../api";
import { useI18n } from "../i18n";
import { useAsync } from "../useAsync";

type LineRef = { file: string; line: number; side: "new" | "old"; code: string };
const lineKey = (ref: { file: string; line: number; side?: string }) => `${ref.file}:${ref.side ?? "new"}:${ref.line}`;

// A Ticket's change against its base, where a person leaves notes on lines
// and sends them all at once. They reach the worker as a rework round of the
// person's own, not one of the router's.
export function TicketDiffReview({ ticketID, onSent }: { ticketID: string; onSent?: () => void }) {
  const { t } = useI18n();
  const diff = useAsync(() => api.superAgentTicketDiff(ticketID), [ticketID]);
  const [notes, setNotes] = useState<Record<string, SuperAgentReviewNote>>({});
  const [editing, setEditing] = useState<LineRef | null>(null);
  const [text, setText] = useState("");
  const [summary, setSummary] = useState("");
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState("");
  const keep = () => {
    if (!editing || !text.trim()) return;
    setNotes({ ...notes, [lineKey(editing)]: { file: editing.file, line: editing.line, side: editing.side, code: editing.code, text: text.trim() } });
    setEditing(null);
    setText("");
  };
  const drop = (key: string) => {
    const next = { ...notes };
    delete next[key];
    setNotes(next);
  };
  const send = async () => {
    setBusy(true);
    setMessage("");
    try {
      await api.sendSuperAgentReviewNotes(ticketID, Object.values(notes), summary);
      setNotes({});
      setSummary("");
      setMessage(t("superAgents.diff.sent"));
      onSent?.();
    } catch (error) {
      setMessage(String(error));
    } finally {
      setBusy(false);
    }
  };
  const data: SuperAgentTicketDiff | null = diff.data;
  const count = Object.keys(notes).length;
  return (
    <div className="super-agent-diff">
      {diff.error && <div className="session-notice warning" role="alert">{diff.error}</div>}
      {data?.unavailable && <div className="session-notice" role="status">{t("superAgents.diff.unavailable", { why: data.unavailable })}</div>}
      {data && !data.unavailable && data.files.length === 0 && <small>{t("superAgents.diff.empty")}</small>}
      {data?.truncated && <small>{t("superAgents.diff.truncated")}</small>}
      {(data?.files ?? []).map((file) => (
        <section key={file.path} className="super-agent-diff-file">
          <header><strong>{file.path}</strong> <small>{t(`superAgents.diff.status.${file.status}`)}</small></header>
          {file.binary && <small>{t("superAgents.diff.binary")}</small>}
          <table className="super-agent-diff-lines">
            <tbody>
              {file.hunks.map((hunk, hunkIndex) => (
                <Fragment key={hunkIndex}>
                  <tr className="hunk"><td colSpan={4}>{hunk.header}</td></tr>
                  {hunk.lines.map((line, lineIndex) => {
                    const ref: LineRef = line.kind === "del"
                      ? { file: file.path, line: line.old ?? 0, side: "old", code: line.text }
                      : { file: file.path, line: line.new ?? 0, side: "new", code: line.text };
                    const key = lineKey(ref);
                    const note = notes[key];
                    const label = t(ref.side === "old" ? "superAgents.diff.addNoteOld" : "superAgents.diff.addNote", { where: `${file.path}:${ref.line}` });
                    return (
                      <Fragment key={lineIndex}>
                        <tr className={`line-${line.kind}`}>
                          <td className="num">{line.old ?? ""}</td>
                          <td className="num">{line.new ?? ""}</td>
                          <td className="add-note">
                            <button type="button" aria-label={label} title={label}
                              onClick={() => { setEditing(ref); setText(note?.text ?? ""); }}><MessageSquarePlus size={12} /></button>
                          </td>
                          <td className="code"><code>{line.kind === "add" ? "+" : line.kind === "del" ? "-" : " "}{line.text}</code></td>
                        </tr>
                        {editing && lineKey(editing) === key && (
                          <tr className="note-editor"><td colSpan={4}>
                            <textarea autoFocus aria-label={t("superAgents.diff.note")} rows={3} value={text} onChange={(event) => setText(event.target.value)} />
                            <div className="control-row">
                              <button className="action" disabled={!text.trim()} onClick={keep}>{t("superAgents.diff.keepNote")}</button>
                              <button className="ghost-action" onClick={() => { setEditing(null); setText(""); }}>{t("common.cancel")}</button>
                            </div>
                          </td></tr>
                        )}
                        {note && !(editing && lineKey(editing) === key) && (
                          <tr className="note"><td colSpan={4}>
                            <span>{note.text}</span>{" "}
                            <button className="ghost-action" aria-label={t("superAgents.diff.dropNote")} onClick={() => drop(key)}><X size={12} /></button>
                          </td></tr>
                        )}
                      </Fragment>
                    );
                  })}
                </Fragment>
              ))}
            </tbody>
          </table>
        </section>
      ))}
      {data && !data.unavailable && (
        <div className="super-agent-diff-send">
          <textarea aria-label={t("superAgents.diff.summary")} placeholder={t("superAgents.diff.summary")} rows={2} value={summary} onChange={(event) => setSummary(event.target.value)} />
          <div className="control-row">
            <button className="action" disabled={busy || count === 0} onClick={() => void send()}><Send size={13} /> {t("superAgents.diff.send", { count: String(count) })}</button>
            <small>{t("superAgents.diff.sendHelp")}</small>
          </div>
        </div>
      )}
      {message && <div className="session-notice" role="status">{message}</div>}
    </div>
  );
}
