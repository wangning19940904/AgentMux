import { Bot, LoaderCircle, MessageSquareText, Send, Users, Video, Volume2 } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import type { FormEvent } from "react";
import { api } from "../api";
import type { ActiveMeeting, MeetingChannel, MeetingDetail, MeetingResponseMode, MeetingTimelineItem, MeetingTurn } from "../api";
import { MeetingJoinControl } from "../MeetingControls";
import { useMeetings } from "../MeetingContext";
import { useI18n } from "../i18n";
import { SlidingSelection } from "../components/SlidingSelection";

function meetingKey(meeting: ActiveMeeting) {
  return `${meeting.target_id ?? ""}::${meeting.channel_id}::${meeting.id}`;
}

type TimelineEntry =
  | { type: "item"; at: string; item: MeetingTimelineItem }
  | { type: "turn"; at: string; turn: MeetingTurn };

// channelKey names a channel on its machine, as meetings and channels give it.
export function meetingChannelKey(targetID: string | undefined, channelID: string) {
  return `${targetID || "local"}::${channelID}`;
}

// MeetingsPanel shows the live meetings of the given channels (keys from
// meetingChannelKey), as an agent's page does for its own channels.
export function MeetingsPanel({ channelKeys, help }: { channelKeys: string[]; help?: string }) {
  const { t, language } = useI18n();
  const { overview: allMeetings, lastEvent, refresh } = useMeetings();
  const overview = useMemo(() => {
    const keys = new Set(channelKeys);
    const mine = (item: { target_id?: string; channel_id: string }) => keys.has(meetingChannelKey(item.target_id, item.channel_id));
    return { ...allMeetings, channels: allMeetings.channels.filter(mine), meetings: allMeetings.meetings.filter(mine) };
  }, [allMeetings, channelKeys]);
  const [selectedKey, setSelectedKey] = useState("");
  const [detail, setDetail] = useState<MeetingDetail | null>(null);
  const [mode, setMode] = useState<"direct" | "agent">("direct");
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [settingBusy, setSettingBusy] = useState(false);
  const [error, setError] = useState("");
  const timelineRef = useRef<HTMLDivElement>(null);

  const selected = useMemo(
    () => overview.meetings.find((meeting) => meetingKey(meeting) === selectedKey) ?? overview.meetings[0],
    [overview.meetings, selectedKey],
  );

  async function load(meeting = selected) {
    if (!meeting) { setDetail(null); return; }
    try {
      const result = await api.meetingActivity(meeting.target_id ?? "", meeting.channel_id, meeting.id);
      setDetail(result);
      setError("");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    }
  }

  useEffect(() => {
    if (!selected) { setSelectedKey(""); setDetail(null); return; }
    if (meetingKey(selected) !== selectedKey) setSelectedKey(meetingKey(selected));
    void load(selected);
  }, [selectedKey, selected?.id, selected?.target_id]);

  useEffect(() => {
    if (!selected || !lastEvent || lastEvent.meeting_id !== selected.id) return;
    if ((lastEvent.channel_id ?? selected.channel_id) !== selected.channel_id) return;
    if ((lastEvent.target_id ?? "") !== (selected.target_id ?? "")) return;
    void load(selected);
  }, [lastEvent]);

  useEffect(() => {
    const node = timelineRef.current;
    if (node) node.scrollTop = node.scrollHeight;
  }, [detail?.items?.length, detail?.turns?.length]);

  const entries = useMemo<TimelineEntry[]>(() => {
    if (!detail) return [];
    return [
      ...(detail.items ?? []).map((item) => ({ type: "item" as const, at: item.event_time, item })),
      ...(detail.turns ?? []).map((turn) => ({ type: "turn" as const, at: turn.created_at, turn })),
    ].sort((left, right) => new Date(left.at).getTime() - new Date(right.at).getTime());
  }, [detail]);

  async function submit(event: FormEvent) {
    event.preventDefault();
    const content = text.trim();
    if (!selected || !content || busy) return;
    setBusy(true); setError("");
    try {
      if (mode === "direct") {
        await api.sendMeetingMessage(selected.target_id ?? "", selected.channel_id, selected.id, content);
      } else {
        await api.askMeeting(selected.target_id ?? "", selected.channel_id, selected.id, content);
      }
      setText("");
      await load(selected);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setBusy(false);
    }
  }

  async function changeResponseMode(nextMode: MeetingResponseMode) {
    if (!selected || settingBusy || nextMode === (selected.response_mode ?? "stream_text")) return;
    setSettingBusy(true); setError("");
    try {
      await api.setMeetingResponseMode(selected.target_id ?? "", selected.channel_id, nextMode);
      await refresh(false);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setSettingBusy(false);
    }
  }

  if (overview.meetings.length === 0) {
    return (
      <div className="meeting-page">
        <MeetingPageToolbar help={help} channels={overview.channels} />
        <section className="surface meeting-panel-empty">
          <div className="meeting-empty-icon"><Video size={28} /></div>
          <h2>{t("meetings.emptyTitle")}</h2>
          <p>{t("meetings.emptyHint")}</p>
        </section>
      </div>
    );
  }

  return (
    <div className="meeting-page">
      <MeetingPageToolbar help={help} channels={overview.channels} />
      <section className="meeting-workspace">
        <aside className="surface meeting-list-pane">
        <header><h2>{t("meetings.active")}</h2><span className="count-badge">{overview.meetings.length}</span></header>
        <div className="meeting-list">
          {overview.meetings.map((meeting) => {
            const active = meetingKey(meeting) === meetingKey(selected);
            return (
              <button className={`meeting-list-item${active ? " active" : ""}`} key={meetingKey(meeting)} onClick={() => setSelectedKey(meetingKey(meeting))} type="button">
                <span className="meeting-list-live"><span />{meeting.meeting_number || meeting.id}</span>
                <strong>{meeting.topic || t("meeting.untitled")}</strong>
                <small>{meeting.target_name || t("meeting.localMachine")} · {meeting.channel_name}</small>
                <span className="meeting-list-meta"><Users size={13} />{meeting.participant_count ?? 0}<span>{meeting.agent_name || meeting.bot_name}</span></span>
              </button>
            );
          })}
        </div>
        </aside>

        <div className="surface meeting-conversation-pane">
        <header className="meeting-conversation-header">
          <div><span className="eyebrow">{selected.meeting_number}</span><h2>{selected.topic || t("meeting.untitled")}</h2><p>{selected.bot_name || t("meeting.botNameUnavailable")} · {selected.agent_name || t("meeting.agentUnavailable")}</p></div>
          <div className="meeting-header-actions">
            <label className="meeting-response-mode">
              <Volume2 size={15} />
              <span>{t("meetings.responseMode")}</span>
              <select
                aria-label={t("meetings.responseMode")}
                disabled={settingBusy}
                onChange={(event) => void changeResponseMode(event.target.value as MeetingResponseMode)}
                value={selected.response_mode ?? "stream_text"}
              >
                <option value="stream_text">{t("meetings.responseModeStreamText")}</option>
                <option value="final_text">{t("meetings.responseModeFinalText")}</option>
                <option value="text_voice">{t("meetings.responseModeTextVoice")}</option>
                <option value="voice">{t("meetings.responseModeVoice")}</option>
              </select>
              {settingBusy && <LoaderCircle className="spin" size={14} />}
            </label>
            <span className="meeting-live-pill"><span />{t("meetings.live")}</span>
          </div>
        </header>
        <div className="meeting-timeline" ref={timelineRef}>
          {entries.length === 0 && <div className="meeting-timeline-empty">{t("meetings.noActivity")}</div>}
          {entries.map((entry) => entry.type === "turn"
            ? <TurnEntry key={`turn-${entry.turn.id}`} turn={entry.turn} />
            : <ActivityEntry key={`item-${entry.item.id}`} item={entry.item} language={language} />)}
        </div>
        <form className="meeting-composer" onSubmit={submit}>
          <SlidingSelection className="segmented meeting-composer-modes" selected={mode}>
            <button className={mode === "direct" ? "active" : ""} onClick={() => setMode("direct")} type="button"><MessageSquareText size={15} />{t("meetings.direct")}</button>
            <button className={mode === "agent" ? "active" : ""} onClick={() => setMode("agent")} type="button"><Bot size={15} />{t("meetings.askAgent")}</button>
          </SlidingSelection>
          {mode === "agent" && <p className="meeting-composer-hint">{t("meetings.agentHint")}</p>}
          <div className="meeting-composer-row">
            <textarea aria-label={t("meetings.messagePlaceholder")} disabled={busy} onChange={(event) => setText(event.target.value)} placeholder={mode === "agent" ? t("meetings.questionPlaceholder") : t("meetings.messagePlaceholder")} rows={2} value={text} />
            <button className="action" disabled={busy || !text.trim()} type="submit">{busy ? <LoaderCircle className="spin" size={17} /> : <Send size={17} />}</button>
          </div>
          {error && <div className="session-notice error">{error}</div>}
        </form>
        </div>
      </section>
    </div>
  );
}

function MeetingPageToolbar({ help, channels }: { help?: string; channels: MeetingChannel[] }) {
  const { t } = useI18n();
  return (
    <header className="meeting-page-toolbar">
      <p>{help ?? t("meetings.subtitle")}</p>
      <MeetingJoinControl channels={channels} />
    </header>
  );
}

function ActivityEntry({ item, language }: { item: MeetingTimelineItem; language: string }) {
	const { t } = useI18n();
  const time = new Date(item.event_time).toLocaleTimeString(language === "zh" ? "zh-CN" : "en-US", { hour: "2-digit", minute: "2-digit" });
  if (["participant_joined", "participant_left", "share_started", "share_ended"].includes(item.kind)) {
		const action = item.kind === "participant_joined" ? t("meetings.participantJoined") : item.kind === "participant_left" ? t("meetings.participantLeft") : item.kind === "share_started" ? t("meetings.shareStarted", { title: item.share_title || t("meetings.sharedContent") }) : t("meetings.shareEnded");
		return <div className="meeting-system-entry"><span>{time}</span>{item.actor?.name || t("meetings.participant")} {action}{item.share_url && <a href={item.share_url} target="_blank" rel="noreferrer">{t("meetings.view")}</a>}</div>;
  }
	if (item.kind === "reaction") return <div className="meeting-reaction-entry"><span>{item.actor?.name || t("meetings.participant")}</span><strong>{item.text}</strong><time>{time}</time></div>;
  const bot = item.kind === "bot" || item.actor?.participant_type === "bot";
  return (
    <div className={`meeting-message-entry${bot ? " bot" : ""}${item.kind === "transcript" ? " transcript" : ""}`}>
      <div className="meeting-message-avatar">{bot ? <Bot size={16} /> : (item.actor?.name || "?").slice(0, 1)}</div>
		<div><header><strong>{item.actor?.name || (bot ? "Bot" : t("meetings.participant"))}</strong><span>{item.kind === "transcript" ? t("meetings.transcript") : t("meetings.chat")}</span><time>{time}</time></header><p>{item.text}</p></div>
    </div>
  );
}

function TurnEntry({ turn }: { turn: MeetingTurn }) {
	const { t } = useI18n();
	return <div className="meeting-app-question"><span>{t("meetings.appOnly")}</span><Bot size={15} /><p>{turn.question}</p><small>{turn.status === "running" ? t("meetings.answering") : turn.status === "failed" ? t("meetings.answerFailed", { error: turn.error ?? t("meetings.unknownError") }) : t("meetings.answerSent")}</small></div>;
}
