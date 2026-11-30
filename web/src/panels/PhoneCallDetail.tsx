import { Bot, ExternalLink, LoaderCircle, PhoneOff, Redo2, User, Video } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { maskPhone, phoneCallAnswered, phoneCallApi, phoneCallLive } from "../api";
import type { PhoneCall, PhoneCallStatus, PhoneCallTranscriptEntry } from "../api";
import { useMeetings } from "../MeetingContext";
import { useI18n } from "../i18n";
import type { CallDraft } from "../PhoneCallControls";

type Translate = ReturnType<typeof useI18n>["t"];

const STEPS: PhoneCallStatus[] = ["queued", "dialing", "in_progress", "ended"];

export function callStatusLabel(t: Translate, call: PhoneCall) {
  switch (call.status) {
    case "submitting": return t("phoneCalls.statusSubmitting");
    case "queued": return t("phoneCalls.statusQueued");
    case "dialing": return call.stage === "ringing" ? t("phoneCalls.statusRinging") : t("phoneCalls.statusDialing");
    case "in_progress": return call.stage === "speaking" ? t("phoneCalls.statusSpeaking") : call.stage === "thinking" ? t("phoneCalls.statusThinking") : t("phoneCalls.statusTalking");
    case "ended": return phoneCallAnswered(call) ? t("phoneCalls.statusEnded") : t("phoneCalls.statusNoAnswer");
    case "failed": return t("phoneCalls.statusFailed");
    default: return t("phoneCalls.statusUnknown");
  }
}

export function callTitle(call: PhoneCall) {
  return call.request.target_name || maskPhone(call.request.target_phone);
}

function formatDuration(ms: number) {
  const seconds = Math.max(0, Math.round(ms / 1000));
  const minutes = Math.floor(seconds / 60);
  return `${minutes}:${String(seconds % 60).padStart(2, "0")}`;
}

// redialDraft is the same request again, for "Call again".
export function redialDraft(call: PhoneCall): CallDraft {
  return { ...call.request, meeting: call.meeting };
}

export function PhoneCallDetail({ call, onRedial, onOpenMeeting }: {
  call: PhoneCall;
  onRedial: (draft: CallDraft) => void;
  onOpenMeeting: (call: PhoneCall) => void;
}) {
  const { t, language } = useI18n();
  const { upsertCall } = useMeetings();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [now, setNow] = useState(Date.now());
  const transcriptRef = useRef<HTMLDivElement>(null);
  const live = phoneCallLive(call);

  useEffect(() => {
    if (!live) return;
    const timer = window.setInterval(() => setNow(Date.now()), 1_000);
    return () => window.clearInterval(timer);
  }, [live]);

  useEffect(() => {
    const node = transcriptRef.current;
    if (node) node.scrollTop = node.scrollHeight;
  }, [call.transcript?.length]);

  useEffect(() => setError(""), [call.id]);

  async function hangup() {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      upsertCall(await phoneCallApi.hangup(call.id));
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setBusy(false);
    }
  }

  const started = call.connected_at ? new Date(call.connected_at).getTime() : 0;
  const ended = call.ended_at ? new Date(call.ended_at).getTime() : now;
  const duration = started ? formatDuration(ended - started) : "";
  const stepIndex = call.status === "failed" || call.status === "unknown" ? -1 : Math.max(0, STEPS.indexOf(call.status === "submitting" ? "queued" : call.status));
  const time = (value: string) => new Date(value).toLocaleString(language === "zh" ? "zh-CN" : "en-US", { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
  const entries = (call.transcript ?? []).filter((entry) => entry.type === "text" ? Boolean(entry.content?.trim()) : entry.type !== "unknown");

  return (
    <div className="surface meeting-conversation-pane phone-call-pane">
      <header className="meeting-conversation-header">
        <div>
          <span className="eyebrow">{t("phoneCalls.eyebrow")} · {time(call.created_at)}</span>
          <h2>{callTitle(call)}</h2>
          <p>
            {call.request.target_phone}
            {duration && <> · {duration}</>}
            {" · "}{call.request.language === "en" ? "English" : "中文"}
            {call.created_by && <> · {t("phoneCalls.placedBy", { name: call.created_by })}</>}
          </p>
        </div>
        <div className="meeting-header-actions">
          {call.meeting && (
            <button className="ghost-action phone-call-meeting-link" onClick={() => onOpenMeeting(call)} type="button">
              <Video size={14} />{call.meeting.topic || t("meeting.untitled")}
            </button>
          )}
          {live && call.watch_url && (
            <a className="ghost-action" href={call.watch_url} rel="noreferrer" target="_blank" title={t("phoneCalls.watchHint")}>
              <ExternalLink size={14} />{t("phoneCalls.watchLive")}
            </a>
          )}
          {live ? (
            <button className="action phone-call-hangup" disabled={busy || !call.task_id} onClick={() => void hangup()} type="button">
              {busy ? <LoaderCircle className="spin" size={15} /> : <PhoneOff size={15} />}{t("phoneCalls.hangup")}
            </button>
          ) : (
            <button className="ghost-action" onClick={() => onRedial(redialDraft(call))} type="button">
              <Redo2 size={14} />{t("phoneCalls.callAgain")}
            </button>
          )}
        </div>
      </header>

      <div className="phone-call-body" ref={transcriptRef}>
        <ol className={`phone-call-steps${stepIndex < 0 ? " failed" : ""}`}>
          {STEPS.map((step, index) => (
            <li className={index < stepIndex || (index === stepIndex && !live) ? "done" : index === stepIndex ? "current" : ""} key={step}>
              <span />{t(`phoneCalls.step.${step}` as "phoneCalls.step.queued")}
            </li>
          ))}
          <li className="phone-call-status-text"><strong>{callStatusLabel(t, call)}</strong></li>
        </ol>

        <section className="phone-call-objective">
          <span>{t("phoneCalls.objective")}</span>
          <p>{call.request.objective}</p>
        </section>

        {call.error && <div className="session-notice error">{call.error}</div>}
        {error && <div className="session-notice error">{error}</div>}
        {call.hangup_at && live && <div className="meeting-system-entry"><span>{t("phoneCalls.hangupRequested")}</span></div>}

        <div className="phone-call-transcript">
          {entries.length === 0 && (
            <div className="meeting-timeline-empty">
              {live ? t("phoneCalls.waitingTranscript") : call.status === "ended" ? t("phoneCalls.noTranscript") : ""}
            </div>
          )}
          {entries.map((entry, index) => <TranscriptEntry call={call} entry={entry} key={entry.id ?? index} />)}
          {live && entries.length > 0 && call.status === "in_progress" && (
            <div className="phone-call-typing"><span /><span /><span /></div>
          )}
        </div>

        <details className="phone-call-request">
          <summary>{t("phoneCalls.requestDetails")}</summary>
          <dl>
            <dt>{t("phoneCalls.background")}</dt><dd>{call.request.background}</dd>
            <dt>{t("phoneCalls.strategy")}</dt><dd>{call.request.strategy}</dd>
            <dt>{t("phoneCalls.constraints")}</dt><dd>{call.request.constraints}</dd>
            <dt>{t("phoneCalls.userProfile")}</dt><dd>{call.request.user_profile}</dd>
            {call.request.caller_phone && <><dt>{t("phoneCalls.callerPhone")}</dt><dd>{call.request.caller_phone}</dd></>}
          </dl>
        </details>
      </div>
    </div>
  );
}

function TranscriptEntry({ call, entry }: { call: PhoneCall; entry: PhoneCallTranscriptEntry }) {
  const { t } = useI18n();
  if (entry.type !== "text") {
    const label = entry.tool === "hangup" || entry.tool === "hang_up"
      ? (entry.type === "tool_request" ? t("phoneCalls.toolHangupRequest") : t("phoneCalls.toolHangupDone"))
      : entry.tool === "owner_reminder" ? t("phoneCalls.toolOwnerReminder") : entry.tool || t("phoneCalls.toolEvent");
    return <div className="meeting-system-entry"><span>{label}</span></div>;
  }
  const mine = entry.role === "ai" || entry.role === "owner";
  const who = entry.role === "ai" ? t("phoneCalls.roleAI") : entry.role === "owner" ? t("phoneCalls.roleOwner") : entry.role === "remote" ? (call.request.target_name || t("phoneCalls.roleRemote")) : t("phoneCalls.roleUnknown");
  return (
    <div className={`meeting-message-entry${mine ? " bot" : ""}${entry.role === "owner" ? " owner" : ""}`}>
      <div className="meeting-message-avatar">{entry.role === "ai" ? <Bot size={16} /> : <User size={16} />}</div>
      <div>
        <header><strong>{who}</strong>{entry.barge_in && <span>{t("phoneCalls.interrupted")}</span>}</header>
        <p>{entry.content}</p>
      </div>
    </div>
  );
}
