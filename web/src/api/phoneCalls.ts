// Phone calls held by an AI voice agent, shown in the Meetings workspace.
// Like the mailbox, these calls always go to the Console's own server: the
// calls belong to the machine whose provider sign-in placed them.
import { getChecked, postChecked } from "./client";

export type PhoneCallStatus = "submitting" | "queued" | "dialing" | "in_progress" | "ended" | "failed" | "unknown";
export type PhoneCallLanguage = "zh" | "en";

export interface PhoneCallRequest {
  name: string;
  target_phone: string;
  target_name?: string;
  caller_phone?: string;
  language: PhoneCallLanguage;
  voice?: string;
  objective: string;
  background: string;
  strategy: string;
  user_profile: string;
  constraints: string;
}

export interface PhoneCallMeetingRef {
  target_id?: string;
  channel_id: string;
  meeting_id: string;
  topic?: string;
}

export interface PhoneCallTranscriptEntry {
  id?: string;
  type: "text" | "tool_request" | "tool_result" | "unknown" | string;
  role: "ai" | "remote" | "owner" | "unknown" | string;
  content?: string;
  ts?: number;
  barge_in?: boolean;
  tool?: string;
}

export interface PhoneCall {
  id: string;
  provider: string;
  task_id?: string;
  request: PhoneCallRequest;
  status: PhoneCallStatus;
  stage?: string;
  watch_url?: string;
  transcript: PhoneCallTranscriptEntry[] | null;
  meeting?: PhoneCallMeetingRef;
  error?: string;
  hangup_at?: string;
  created_by?: string;
  created_at: string;
  updated_at: string;
  connected_at?: string;
  ended_at?: string;
}

export interface PhoneCallProviderStatus {
  provider: string;
  display_name: string;
  available: boolean;
  signed_in: boolean;
  account?: string;
  version?: string;
  location?: string;
  voices?: string[];
  error?: string;
  checked_at: string;
}

export interface PhoneCallOverview {
  providers: PhoneCallProviderStatus[];
  calls: PhoneCall[];
}

export interface PhoneCallLogin {
  login_id?: string;
  status: "waiting" | "scanned" | "success" | "expired" | "rejected" | "timed_out" | string;
  qr_image?: string;
  expires_at?: string;
}

const local = { local: true };

export const phoneCallApi = {
  overview: () => getChecked<PhoneCallOverview>("/api/v1/phone-calls?limit=100", local),
  place: (request: PhoneCallRequest, meeting?: PhoneCallMeetingRef, provider?: string) =>
    postChecked<PhoneCall>("/api/v1/phone-calls", { provider, request, meeting }, local),
  get: (id: string) => getChecked<PhoneCall>(`/api/v1/phone-calls/${encodeURIComponent(id)}`, local),
  hangup: (id: string) => postChecked<PhoneCall>(`/api/v1/phone-calls/${encodeURIComponent(id)}/hangup`, {}, local),
  beginLogin: (provider?: string) => postChecked<PhoneCallLogin>("/api/v1/phone-calls/login", { provider }, local),
  completeLogin: (loginID: string, provider?: string) =>
    postChecked<PhoneCallLogin>("/api/v1/phone-calls/login/complete", { provider, login_id: loginID }, local),
};

export function phoneCallLive(call: PhoneCall) {
  return call.status === "submitting" || call.status === "queued" || call.status === "dialing" || call.status === "in_progress";
}

// maskPhone keeps the country code and the last four digits, for lists.
export function maskPhone(phone: string) {
  if (!/^\+?\d+$/.test(phone)) return phone;
  // Country codes vary in length; +1 and the two-digit ones (+86, +44, …)
  // cover nearly everything, and the mask only has to look right.
  const countryLength = !phone.startsWith("+") ? 0 : phone.startsWith("+1") || phone.startsWith("+7") ? 2 : 3;
  const country = phone.slice(0, countryLength);
  const rest = phone.slice(countryLength);
  if (rest.length <= 6) return phone;
  return `${country}${country ? " " : ""}${rest.slice(0, 3)}****${rest.slice(-4)}`;
}

// answered reports whether the person called said anything, which tells an
// ended call from one nobody picked up.
export function phoneCallAnswered(call: PhoneCall) {
  return (call.transcript ?? []).some((entry) => entry.type === "text" && entry.role === "remote" && (entry.content ?? "").trim() !== "");
}

export function defaultPhoneLanguage(phone: string): PhoneCallLanguage {
  const trimmed = phone.replace(/[\s\-().]/g, "");
  if (!trimmed.startsWith("+") || trimmed.startsWith("+86")) return "zh";
  return "en";
}
