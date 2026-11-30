import { AlertTriangle, ChevronDown, LoaderCircle, Phone, PhoneCall as PhoneCallIcon, QrCode, X } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import type { FormEvent } from "react";
import { createPortal } from "react-dom";
import { defaultPhoneLanguage, phoneCallApi } from "./api";
import type { PhoneCall, PhoneCallLanguage, PhoneCallLogin, PhoneCallMeetingRef, PhoneCallProviderStatus, PhoneCallRequest } from "./api";
import { useMeetings } from "./MeetingContext";
import { useI18n } from "./i18n";

// The operator's own name and call-back number are remembered per browser,
// so every call does not ask for them again. Storage may be unavailable.
const PROFILE_KEY = "agentmux:phone-call-profile";

function loadProfile(): { name: string; caller_phone: string } {
  try {
    const parsed = JSON.parse(localStorage.getItem(PROFILE_KEY) ?? "{}") as { name?: unknown; caller_phone?: unknown };
    return {
      name: typeof parsed.name === "string" ? parsed.name : "",
      caller_phone: typeof parsed.caller_phone === "string" ? parsed.caller_phone : "",
    };
  } catch {
    return { name: "", caller_phone: "" };
  }
}

function saveProfile(name: string, callerPhone: string) {
  try {
    localStorage.setItem(PROFILE_KEY, JSON.stringify({ name, caller_phone: callerPhone }));
  } catch {
    // A private window keeps nothing; the form still works.
  }
}

export type CallDraft = Partial<PhoneCallRequest> & { meeting?: PhoneCallMeetingRef };

// Defaults the skill needs but people rarely want to write. They follow the
// call language, so a switch to English rewrites them unless edited.
function defaultStrategy(language: PhoneCallLanguage) {
  return language === "en"
    ? "Greet briefly and say you are calling on the client's behalf, then wait for a reply. Confirm one point at a time; give the client's name only when asked. Note every answer, then end politely."
    : "简短问候并说明代办来意，等待对方回应；之后逐项确认，需要核验身份时再提供委托人的姓名；记录每项答复后礼貌结束。";
}

function defaultConstraints(language: PhoneCallLanguage) {
  return language === "en"
    ? "Do not agree to payments, contracts or anything the client has not authorized; record such requests for the client to decide. Share only what this task needs."
    : "不承诺付款、签约或任何未经授权的事项，遇到时记录下来交由用户决定；只提供完成本次任务所需的信息。";
}

function defaultProfile(language: PhoneCallLanguage, name: string) {
  if (!name.trim()) return "";
  return language === "en"
    ? `The client is ${name.trim()}; no other identity details were given.`
    : `委托人：${name.trim()}，未提供其他身份信息。`;
}

function meetingBackground(language: PhoneCallLanguage, topic?: string) {
  if (!topic) return "";
  return language === "en" ? `Follow-up from the meeting "${topic}".` : `来自会议「${topic}」的跟进事项。`;
}

type FormState = Required<Omit<PhoneCallRequest, "voice" | "target_name" | "caller_phone">> & {
  voice: string;
  target_name: string;
  caller_phone: string;
};

function initialForm(draft: CallDraft | undefined): FormState {
  const profile = loadProfile();
  const language = (draft?.language ?? (draft?.target_phone ? defaultPhoneLanguage(draft.target_phone) : "zh")) as PhoneCallLanguage;
  const name = draft?.name ?? profile.name;
  return {
    name,
    target_phone: draft?.target_phone ?? "",
    target_name: draft?.target_name ?? "",
    caller_phone: draft?.caller_phone ?? profile.caller_phone,
    language,
    voice: draft?.voice ?? "",
    objective: draft?.objective ?? "",
    background: draft?.background ?? meetingBackground(language, draft?.meeting?.topic),
    strategy: draft?.strategy ?? defaultStrategy(language),
    user_profile: draft?.user_profile ?? defaultProfile(language, name),
    constraints: draft?.constraints ?? defaultConstraints(language),
  };
}

const VOICE_LABELS: Record<string, "phoneCalls.voiceDefault" | "phoneCalls.voiceMale" | "phoneCalls.voiceFemale"> = {
  default: "phoneCalls.voiceDefault",
  amateur_male: "phoneCalls.voiceMale",
  amateur_female: "phoneCalls.voiceFemale",
};

export function primaryProvider(providers: PhoneCallProviderStatus[]) {
  return providers[0];
}

// NewCallButton opens the dialog; MeetingsPanel also opens it with a draft.
export function NewCallButton({ onOpen }: { onOpen: () => void }) {
  const { t } = useI18n();
  return (
    <button className="action meeting-launch-button" onClick={onOpen} type="button">
      <PhoneCallIcon size={16} />
      <span>{t("phoneCalls.newCall")}</span>
    </button>
  );
}

export function NewCallDialog({ draft, onClose, onPlaced }: { draft?: CallDraft; onClose: () => void; onPlaced: (call: PhoneCall) => void }) {
  const { t } = useI18n();
  const { callProviders, refreshCalls, upsertCall } = useMeetings();
  const provider = primaryProvider(callProviders);
  const [form, setForm] = useState<FormState>(() => initialForm(draft));
  const [touched, setTouched] = useState<Set<keyof FormState>>(() => new Set(Object.keys(draft ?? {}) as (keyof FormState)[]));
  const [step, setStep] = useState<"edit" | "confirm">("edit");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [advanced, setAdvanced] = useState(false);

  function update<K extends keyof FormState>(key: K, value: FormState[K]) {
    setTouched((current) => new Set(current).add(key));
    setForm((current) => {
      const next = { ...current, [key]: value };
      // Keep the generated texts in step until the operator edits them.
      if (key === "target_phone" && !touched.has("language")) next.language = defaultPhoneLanguage(String(value));
      if (next.language !== current.language || key === "name") {
        if (!touched.has("strategy")) next.strategy = defaultStrategy(next.language);
        if (!touched.has("constraints")) next.constraints = defaultConstraints(next.language);
        if (!touched.has("user_profile")) next.user_profile = defaultProfile(next.language, next.name);
        if (!touched.has("background")) next.background = meetingBackground(next.language, draft?.meeting?.topic) || next.background;
      }
      return next;
    });
  }

  const missing = useMemo(() => {
    const required: (keyof FormState)[] = ["target_phone", "name", "objective", "background", "strategy", "user_profile", "constraints"];
    return required.filter((key) => !String(form[key]).trim());
  }, [form]);
  const ready = provider?.available && provider.signed_in;

  function review(event: FormEvent) {
    event.preventDefault();
    if (missing.length > 0) {
      setError(t("phoneCalls.missingFields"));
      if (missing.some((key) => key === "strategy" || key === "user_profile" || key === "constraints")) setAdvanced(true);
      return;
    }
    setError("");
    setStep("confirm");
  }

  async function place() {
    setBusy(true);
    setError("");
    saveProfile(form.name.trim(), form.caller_phone.trim());
    try {
      const call = await phoneCallApi.place({ ...form, voice: form.voice || undefined }, draft?.meeting, provider?.provider);
      upsertCall(call);
      onPlaced(call);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
      setStep("edit");
      void refreshCalls();
    } finally {
      setBusy(false);
    }
  }

  return createPortal(
    <div className="meeting-dialog-layer" role="presentation">
      <div aria-hidden="true" className="meeting-dialog-backdrop" />
      <section aria-labelledby="phone-call-title" aria-modal="true" className="surface meeting-dialog phone-call-dialog" role="dialog">
        <button aria-label={t("common.close")} className="meeting-dialog-close" disabled={busy} onClick={onClose} type="button">
          <X size={18} />
        </button>
        <div className="meeting-dialog-icon"><Phone size={16} /></div>
        <div className="meeting-dialog-heading">
          <span>{draft?.meeting?.topic ? t("phoneCalls.fromMeeting", { topic: draft.meeting.topic }) : t("phoneCalls.eyebrow")}</span>
          <h2 id="phone-call-title">{step === "confirm" ? t("phoneCalls.confirmTitle") : t("phoneCalls.dialogTitle")}</h2>
          <p>{t("phoneCalls.dialogHint")}</p>
        </div>

        {!ready && <ProviderNotice provider={provider} />}

        {step === "edit" ? (
          <form className="phone-call-form" onSubmit={review}>
            <div className="phone-call-form-row">
              <label>
                <span>{t("phoneCalls.targetPhone")}</span>
                <input autoFocus inputMode="tel" onChange={(event) => update("target_phone", event.target.value)} placeholder="+86 138 0000 0000" value={form.target_phone} />
              </label>
              <label>
                <span>{t("phoneCalls.targetName")} <em>{t("phoneCalls.optional")}</em></span>
                <input onChange={(event) => update("target_name", event.target.value)} placeholder={t("phoneCalls.targetNamePlaceholder")} value={form.target_name} />
              </label>
            </div>
            <label>
              <span>{t("phoneCalls.objective")}</span>
              <textarea onChange={(event) => update("objective", event.target.value)} placeholder={t("phoneCalls.objectivePlaceholder")} rows={2} value={form.objective} />
              <small>{t("phoneCalls.objectiveHint")}</small>
            </label>
            <label>
              <span>{t("phoneCalls.background")}</span>
              <textarea onChange={(event) => update("background", event.target.value)} placeholder={t("phoneCalls.backgroundPlaceholder")} rows={2} value={form.background} />
            </label>
            <div className="phone-call-form-row">
              <label>
                <span>{t("phoneCalls.yourName")}</span>
                <input onChange={(event) => update("name", event.target.value)} placeholder={t("phoneCalls.yourNamePlaceholder")} value={form.name} />
              </label>
              <label>
                <span>{t("phoneCalls.callerPhone")} <em>{t("phoneCalls.optional")}</em></span>
                <input inputMode="tel" onChange={(event) => update("caller_phone", event.target.value)} placeholder={t("phoneCalls.callerPhonePlaceholder")} value={form.caller_phone} />
              </label>
            </div>

            <button aria-expanded={advanced} className="phone-call-advanced-toggle" onClick={() => setAdvanced((open) => !open)} type="button">
              <ChevronDown className={advanced ? "open" : ""} size={15} />
              {t("phoneCalls.advanced")}
              <small>{form.language === "en" ? "English" : "中文"} · {t(VOICE_LABELS[form.voice || "default"])}</small>
            </button>
            {advanced && (
              <div className="phone-call-advanced">
                <div className="phone-call-form-row">
                  <label>
                    <span>{t("phoneCalls.language")}</span>
                    <select onChange={(event) => update("language", event.target.value as PhoneCallLanguage)} value={form.language}>
                      <option value="zh">中文</option>
                      <option value="en">English</option>
                    </select>
                  </label>
                  <label>
                    <span>{t("phoneCalls.voice")}</span>
                    <select onChange={(event) => update("voice", event.target.value === "default" ? "" : event.target.value)} value={form.voice || "default"}>
                      {(provider?.voices ?? ["default"]).map((voice) => (
                        <option key={voice} value={voice}>{VOICE_LABELS[voice] ? t(VOICE_LABELS[voice]) : voice}</option>
                      ))}
                    </select>
                  </label>
                </div>
                <label>
                  <span>{t("phoneCalls.strategy")}</span>
                  <textarea onChange={(event) => update("strategy", event.target.value)} rows={3} value={form.strategy} />
                </label>
                <label>
                  <span>{t("phoneCalls.constraints")}</span>
                  <textarea onChange={(event) => update("constraints", event.target.value)} rows={2} value={form.constraints} />
                </label>
                <label>
                  <span>{t("phoneCalls.userProfile")}</span>
                  <textarea onChange={(event) => update("user_profile", event.target.value)} rows={2} value={form.user_profile} />
                </label>
              </div>
            )}

            {error && <div className="session-notice error">{error}</div>}
            <div className="meeting-dialog-actions">
              <button className="ghost-action" onClick={onClose} type="button">{t("meeting.cancel")}</button>
              <button className="action" disabled={!ready} type="submit">{t("phoneCalls.review")}</button>
            </div>
          </form>
        ) : (
          <div className="phone-call-confirm">
            <p className="phone-call-confirm-summary">
              {t("phoneCalls.confirmSummary", { target: form.target_name.trim() || form.target_phone.trim(), objective: form.objective.trim() })}
            </p>
            <dl className="meeting-details">
              <div><dt>{t("phoneCalls.targetPhone")}</dt><dd>{form.target_phone.trim()}</dd></div>
              <div><dt>{t("phoneCalls.language")}</dt><dd>{form.language === "en" ? "English" : "中文"}</dd></div>
              <div><dt>{t("phoneCalls.voice")}</dt><dd>{t(VOICE_LABELS[form.voice || "default"])}</dd></div>
            </dl>
            <p className="phone-call-warning"><AlertTriangle size={15} />{t("phoneCalls.realCallWarning")}</p>
            {error && <div className="session-notice error">{error}</div>}
            <div className="meeting-dialog-actions">
              <button className="ghost-action" disabled={busy} onClick={() => setStep("edit")} type="button">{t("phoneCalls.back")}</button>
              <button autoFocus className="action" disabled={busy || !ready} onClick={() => void place()} type="button">
                {busy ? <LoaderCircle className="spin" size={16} /> : <PhoneCallIcon size={16} />}
                {t("phoneCalls.placeCall")}
              </button>
            </div>
          </div>
        )}
      </section>
    </div>,
    document.body,
  );
}

// ProviderNotice explains why calls cannot be placed and offers the sign-in.
function ProviderNotice({ provider }: { provider?: PhoneCallProviderStatus }) {
  const { t } = useI18n();
  if (!provider) return <div className="meeting-remote-warning"><AlertTriangle size={15} /><span>{t("phoneCalls.noProvider")}</span></div>;
  if (!provider.available) {
    return <div className="meeting-remote-warning"><AlertTriangle size={15} /><span>{provider.error || t("phoneCalls.providerUnavailable")}</span></div>;
  }
  return <ProviderSignIn provider={provider} />;
}

// ProviderSignIn shows the provider's QR code and waits for the scan. Each
// code lives about a minute; an expired one is replaced automatically.
export function ProviderSignIn({ provider }: { provider: PhoneCallProviderStatus }) {
  const { t } = useI18n();
  const { refreshCalls } = useMeetings();
  const [login, setLogin] = useState<PhoneCallLogin | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const active = useRef(true);

  useEffect(() => {
    active.current = true;
    return () => { active.current = false; };
  }, []);

  async function begin() {
    setBusy(true);
    setError("");
    try {
      const next = await phoneCallApi.beginLogin(provider.provider);
      if (!active.current) return;
      setLogin(next);
      if (next.status === "success") void refreshCalls();
    } catch (reason) {
      if (active.current) setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      if (active.current) setBusy(false);
    }
  }

  useEffect(() => {
    if (!login?.login_id || !["waiting", "scanned"].includes(login.status)) return;
    const timer = window.setTimeout(async () => {
      try {
        const next = await phoneCallApi.completeLogin(login.login_id!, provider.provider);
        if (!active.current) return;
        if (next.status === "expired") { void begin(); return; }
        setLogin((current) => ({ ...next, qr_image: next.qr_image || current?.qr_image }));
        if (next.status === "success") void refreshCalls();
      } catch (reason) {
        if (active.current) setError(reason instanceof Error ? reason.message : String(reason));
      }
    }, 2_500);
    return () => window.clearTimeout(timer);
  }, [login]);

  if (login?.status === "success") return <div className="phone-call-signin success">{t("phoneCalls.signedIn")}</div>;
  return (
    <div className="phone-call-signin">
      <div>
        <strong>{t("phoneCalls.signInTitle", { provider: provider.display_name })}</strong>
        <p>{login?.status === "scanned" ? t("phoneCalls.signInScanned") : login?.status === "rejected" || login?.status === "timed_out" ? t("phoneCalls.signInFailed") : t("phoneCalls.signInHint")}</p>
        {error && <div className="session-notice error">{error}</div>}
        {(!login || login.status === "rejected" || login.status === "timed_out") && (
          <button className="action" disabled={busy} onClick={() => void begin()} type="button">
            {busy ? <LoaderCircle className="spin" size={15} /> : <QrCode size={15} />}
            {t("phoneCalls.showQR")}
          </button>
        )}
      </div>
      {login?.qr_image && ["waiting", "scanned"].includes(login.status) && (
        <img alt={t("phoneCalls.qrAlt")} className="phone-call-qr" src={login.qr_image} />
      )}
    </div>
  );
}
