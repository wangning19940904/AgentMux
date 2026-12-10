import { Bot, LoaderCircle, MessageSquareText, Phone, PhoneCall as PhoneCallIcon, Send, Users, Video, Volume2 } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import type { FormEvent } from "react";
import { api, maskPhone, phoneCallLive } from "../api";
import type { ActiveMeeting, MeetingChannel, MeetingDetail, MeetingResponseMode, MeetingTimelineItem, MeetingTurn, PhoneCall } from "../api";
import { MeetingJoinControl } from "../MeetingControls";
import { useMeetings } from "../MeetingContext";
import { useI18n } from "../i18n";
import { SlidingSelection } from "../components/SlidingSelection";
import { NewCallButton, NewCallDialog, ProviderSignIn, primaryProvider } from "../PhoneCallControls";
import type { CallDraft } from "../PhoneCallControls";
import { PhoneCallDetail, callStatusLabel, callTitle } from "./PhoneCallDetail";
import { localMachineLabel } from "../machineLabel";

// The Meetings workspace holds two kinds of live conversation the Agent takes
// part in: video meetings it joined and phone calls an AI voice agent places.
// One list shows both; the right pane shows the one selected.

function meetingKey(meeting: Pick<ActiveMeeting, "target_id" | "channel_id" | "id">) {
  return `m:${meeting.target_id ?? ""}::${meeting.channel_id}::${meeting.id}`;
}

function callKey(call: PhoneCall) {
  return `c:${call.id}`;
}

type TimelineEntry =
  | { type: "item"; at: string; item: MeetingTimelineItem }
  | { type: "turn"; at: string; turn: MeetingTurn }
  | { type: "call"; at: string; call: PhoneCall };

// channelKey names a channel on its machine, as meetings and channels give it.
export function meetingChannelKey(targetID: string | undefined, channelID: string) {
  return `${targetID || "local"}::${channelID}`;
}

// MeetingsPanel shows the live meetings of the given channels (keys from
// meetingChannelKey), as an agent's page does for its own channels, with the
// phone calls placed from those meetings and the calls tied to no meeting.
export function MeetingsPanel({ channelKeys, help }: { channelKeys: string[]; help?: string }) {
  const { t } = useI18n();
  const { overview: allMeetings, calls: allCalls } = useMeetings();
  const overview = useMemo(() => {
    const keys = new Set(channelKeys);
    const mine = (item: { target_id?: string; channel_id: string }) => keys.has(meetingChannelKey(item.target_id, item.channel_id));
    return { ...allMeetings, channels: allMeetings.channels.filter(mine), meetings: allMeetings.meetings.filter(mine) };
  }, [allMeetings, channelKeys]);
  const calls = useMemo(() => {
    const keys = new Set(channelKeys);
    return allCalls.filter((call) => !call.meeting || keys.has(meetingChannelKey(call.meeting.target_id, call.meeting.channel_id)));
  }, [allCalls, channelKeys]);
  const [selectedKey, setSelectedKey] = useState("");
  const [callDraft, setCallDraft] = useState<CallDraft | null>(null);

  const liveCalls = useMemo(() => calls.filter(phoneCallLive), [calls]);
  const pastCalls = useMemo(() => calls.filter((call) => !phoneCallLive(call)), [calls]);

  const selection = useMemo(() => {
    const meeting = overview.meetings.find((item) => meetingKey(item) === selectedKey);
    if (meeting) return { kind: "meeting" as const, meeting };
    const call = calls.find((item) => callKey(item) === selectedKey);
    if (call) return { kind: "call" as const, call };
    if (overview.meetings[0]) return { kind: "meeting" as const, meeting: overview.meetings[0] };
    const fallback = liveCalls[0] ?? pastCalls[0];
    return fallback ? { kind: "call" as const, call: fallback } : null;
  }, [overview.meetings, calls, liveCalls, pastCalls, selectedKey]);

  const activeKey = selection ? (selection.kind === "meeting" ? meetingKey(selection.meeting) : callKey(selection.call)) : "";

  function openMeetingOfCall(call: PhoneCall) {
    if (!call.meeting) return;
    setSelectedKey(meetingKey({ target_id: call.meeting.target_id, channel_id: call.meeting.channel_id, id: call.meeting.meeting_id }));
  }

  const dialog = callDraft && (
    <NewCallDialog
      draft={callDraft}
      onClose={() => setCallDraft(null)}
      onPlaced={(call) => { setCallDraft(null); setSelectedKey(callKey(call)); }}
    />
  );

  if (!selection) {
    return (
      <div className="meeting-page">
        <MeetingPageToolbar channels={overview.channels} help={help} onNewCall={() => setCallDraft({})} />
        <section className="surface meeting-panel-empty">
          <div className="meeting-empty-icon"><Video size={28} /></div>
          <h2>{t("meetings.emptyTitle")}</h2>
          <p>{t("meetings.emptyHint")}</p>
          <CallProviderFooter />
        </section>
        {dialog}
      </div>
    );
  }

  return (
    <div className="meeting-page">
      <MeetingPageToolbar channels={overview.channels} help={help} onNewCall={() => setCallDraft({})} />
      <section className="meeting-workspace">
        <aside className="surface meeting-list-pane">
          <div className="meeting-list">
            <header className="meeting-list-section"><h2>{t("meetings.live")}</h2><span className="count-badge">{overview.meetings.length + liveCalls.length}</span></header>
            {overview.meetings.length + liveCalls.length === 0 && <p className="meeting-list-empty">{t("meetings.nothingLive")}</p>}
            {overview.meetings.map((meeting) => (
              <button className={`meeting-list-item${meetingKey(meeting) === activeKey ? " active" : ""}`} key={meetingKey(meeting)} onClick={() => setSelectedKey(meetingKey(meeting))} type="button">
                <span className="meeting-list-live"><span /><Video size={12} />{meeting.meeting_number || meeting.id}</span>
                <strong>{meeting.topic || t("meeting.untitled")}</strong>
                <small>{meeting.target_name || localMachineLabel(t)} · {meeting.channel_name}</small>
                <span className="meeting-list-meta"><Users size={13} />{meeting.participant_count ?? 0}<span>{meeting.agent_name || meeting.bot_name}</span></span>
              </button>
            ))}
            {liveCalls.map((call) => <CallListItem active={callKey(call) === activeKey} call={call} key={call.id} onSelect={() => setSelectedKey(callKey(call))} />)}
            {pastCalls.length > 0 && (
              <header className="meeting-list-section"><h2>{t("phoneCalls.recent")}</h2><span className="count-badge">{pastCalls.length}</span></header>
            )}
            {pastCalls.map((call) => <CallListItem active={callKey(call) === activeKey} call={call} key={call.id} onSelect={() => setSelectedKey(callKey(call))} />)}
          </div>
          <CallProviderFooter compact />
        </aside>

        {selection.kind === "meeting"
          ? <MeetingConversation meeting={selection.meeting} onCall={(draft) => setCallDraft(draft)} onOpenCall={(call) => setSelectedKey(callKey(call))} />
          : <PhoneCallDetail call={selection.call} onOpenMeeting={openMeetingOfCall} onRedial={(draft) => setCallDraft(draft)} />}
      </section>
      {dialog}
    </div>
  );
}

function CallListItem({ call, active, onSelect }: { call: PhoneCall; active: boolean; onSelect: () => void }) {
  const { t, language } = useI18n();
  const live = phoneCallLive(call);
  const when = new Date(call.created_at).toLocaleString(language === "zh" ? "zh-CN" : "en-US", { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
  return (
    <button className={`meeting-list-item call${active ? " active" : ""}`} onClick={onSelect} type="button">
      <span className={`meeting-list-live call-status-${call.status}`}>{live && <span />}<Phone size={12} />{callStatusLabel(t, call)}</span>
      <strong>{callTitle(call)}</strong>
      <small>{call.request.objective}</small>
      <span className="meeting-list-meta">{call.request.target_name ? maskPhone(call.request.target_phone) : ""}<span>{when}</span></span>
    </button>
  );
}

// CallProviderFooter says whether calls can be placed and offers the sign-in.
function CallProviderFooter({ compact = false }: { compact?: boolean }) {
  const { t } = useI18n();
  const { callProviders, callsError } = useMeetings();
  const [signingIn, setSigningIn] = useState(false);
  const provider = primaryProvider(callProviders);
  if (callsError && !provider) return compact ? null : <p className="meeting-list-provider">{callsError}</p>;
  if (!provider) return null;
  if (signingIn && provider.available && !provider.signed_in) {
    return <div className="meeting-list-provider expanded"><ProviderSignIn provider={provider} /></div>;
  }
  const state = !provider.available ? "off" : provider.signed_in ? "on" : "warn";
  return (
    <div className={`meeting-list-provider ${state}`}>
      <span className="meeting-provider-dot" />
      <span>
        <strong>{provider.display_name}</strong>
        <small>
          {!provider.available
            ? (provider.error || t("phoneCalls.providerUnavailable"))
            : provider.signed_in
              ? t("phoneCalls.signedInAs", { account: provider.account || "—" })
              : t("phoneCalls.notSignedIn")}
        </small>
      </span>
      {provider.available && !provider.signed_in && (
        <button className="ghost-action" onClick={() => setSigningIn(true)} type="button">{t("phoneCalls.signIn")}</button>
      )}
    </div>
  );
}

function MeetingConversation({ meeting, onCall, onOpenCall }: {
  meeting: ActiveMeeting;
  onCall: (draft: CallDraft) => void;
  onOpenCall: (call: PhoneCall) => void;
}) {
  const { t, language } = useI18n();
  const { lastEvent, refresh, calls } = useMeetings();
  const [detail, setDetail] = useState<MeetingDetail | null>(null);
  const [mode, setMode] = useState<"direct" | "agent">("direct");
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [settingBusy, setSettingBusy] = useState(false);
  const [error, setError] = useState("");
  const timelineRef = useRef<HTMLDivElement>(null);

  const meetingCalls = useMemo(
    () => calls.filter((call) => call.meeting && call.meeting.meeting_id === meeting.id && call.meeting.channel_id === meeting.channel_id
      && (call.meeting.target_id ?? "") === (meeting.target_id ?? "")),
    [calls, meeting.id, meeting.channel_id, meeting.target_id],
  );

  async function load() {
    try {
      const result = await api.meetingActivity(meeting.target_id ?? "", meeting.channel_id, meeting.id);
      setDetail(result);
      setError("");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    }
  }

  useEffect(() => { setDetail(null); void load(); }, [meeting.id, meeting.channel_id, meeting.target_id]);

  useEffect(() => {
    if (!lastEvent || lastEvent.meeting_id !== meeting.id) return;
    if ((lastEvent.channel_id ?? meeting.channel_id) !== meeting.channel_id) return;
    if ((lastEvent.target_id ?? "") !== (meeting.target_id ?? "")) return;
    void load();
  }, [lastEvent]);

  const entries = useMemo<TimelineEntry[]>(() => [
    ...(detail?.items ?? []).map((item) => ({ type: "item" as const, at: item.event_time, item })),
    ...(detail?.turns ?? []).map((turn) => ({ type: "turn" as const, at: turn.created_at, turn })),
    ...meetingCalls.map((call) => ({ type: "call" as const, at: call.created_at, call })),
  ].sort((left, right) => new Date(left.at).getTime() - new Date(right.at).getTime()), [detail, meetingCalls]);

  useEffect(() => {
    const node = timelineRef.current;
    if (node) node.scrollTop = node.scrollHeight;
  }, [entries.length]);

  async function submit(event: FormEvent) {
    event.preventDefault();
    const content = text.trim();
    if (!content || busy) return;
    setBusy(true); setError("");
    try {
      if (mode === "direct") {
        await api.sendMeetingMessage(meeting.target_id ?? "", meeting.channel_id, meeting.id, content);
      } else {
        await api.askMeeting(meeting.target_id ?? "", meeting.channel_id, meeting.id, content);
      }
      setText("");
      await load();
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setBusy(false);
    }
  }

  async function changeResponseMode(nextMode: MeetingResponseMode) {
    if (settingBusy || nextMode === (meeting.response_mode ?? "stream_text")) return;
    setSettingBusy(true); setError("");
    try {
      await api.setMeetingResponseMode(meeting.target_id ?? "", meeting.channel_id, nextMode);
      await refresh(false);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setSettingBusy(false);
    }
  }

  const meetingRef = { target_id: meeting.target_id, channel_id: meeting.channel_id, meeting_id: meeting.id, topic: meeting.topic };

  return (
    <div className="surface meeting-conversation-pane">
      <header className="meeting-conversation-header">
        <div><span className="eyebrow">{meeting.meeting_number}</span><h2>{meeting.topic || t("meeting.untitled")}</h2><p>{meeting.bot_name || t("meeting.botNameUnavailable")} · {meeting.agent_name || t("meeting.agentUnavailable")}</p></div>
        <div className="meeting-header-actions">
          <label className="meeting-response-mode">
            <Volume2 size={15} />
            <span>{t("meetings.responseMode")}</span>
            <select
              aria-label={t("meetings.responseMode")}
              disabled={settingBusy}
              onChange={(event) => void changeResponseMode(event.target.value as MeetingResponseMode)}
              value={meeting.response_mode ?? "stream_text"}
            >
              <option value="stream_text">{t("meetings.responseModeStreamText")}</option>
              <option value="final_text">{t("meetings.responseModeFinalText")}</option>
              <option value="text_voice">{t("meetings.responseModeTextVoice")}</option>
              <option value="voice">{t("meetings.responseModeVoice")}</option>
            </select>
            {settingBusy && <LoaderCircle className="spin" size={14} />}
          </label>
          <button className="ghost-action" onClick={() => onCall({ meeting: meetingRef })} title={t("phoneCalls.callFromMeetingHint")} type="button">
            <PhoneCallIcon size={14} />{t("phoneCalls.callFromMeeting")}
          </button>
          <span className="meeting-live-pill"><span />{t("meetings.live")}</span>
        </div>
      </header>
      <div className="meeting-timeline" ref={timelineRef}>
        {entries.length === 0 && <div className="meeting-timeline-empty">{t("meetings.noActivity")}</div>}
        {entries.map((entry) => entry.type === "turn"
          ? <TurnEntry key={`turn-${entry.turn.id}`} turn={entry.turn} />
          : entry.type === "call"
            ? <CallTimelineEntry call={entry.call} key={`call-${entry.call.id}`} onOpen={() => onOpenCall(entry.call)} />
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
  );
}

function MeetingPageToolbar({ help, channels, onNewCall }: { help?: string; channels: MeetingChannel[]; onNewCall: () => void }) {
  const { t } = useI18n();
  return (
    <header className="meeting-page-toolbar">
      <p>{help ?? t("meetings.subtitle")}</p>
      <div className="meeting-page-toolbar-actions">
        <NewCallButton onOpen={onNewCall} />
        <MeetingJoinControl channels={channels} />
      </div>
    </header>
  );
}

function CallTimelineEntry({ call, onOpen }: { call: PhoneCall; onOpen: () => void }) {
  const { t } = useI18n();
  return (
    <button className={`meeting-call-entry call-status-${call.status}`} onClick={onOpen} type="button">
      <Phone size={15} />
      <span><strong>{callTitle(call)}</strong><small>{call.request.objective}</small></span>
      <em>{callStatusLabel(t, call)}</em>
    </button>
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
