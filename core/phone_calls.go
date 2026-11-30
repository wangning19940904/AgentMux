package core

import "time"

// Phone calls are outbound calls an AI voice agent holds on the operator's
// behalf: it dials TargetPhone, works toward Objective within Constraints and
// reports a transcript. They live in the Meetings workspace next to video
// meetings; a call may be started from a meeting and keep a reference to it.

// PhoneCallRequest is what the operator asks for. The field set follows the
// o-callpilot task contract, which other providers can map onto.
type PhoneCallRequest struct {
	// Name is how the caller introduces the person they act for (a full name
	// or only a surname).
	Name        string `json:"name"`
	TargetPhone string `json:"target_phone"`
	TargetName  string `json:"target_name,omitempty"`
	// CallerPhone is a call-back number the agent may give out; it never
	// selects the line the call is placed from.
	CallerPhone string `json:"caller_phone,omitempty"`
	// Language is "zh" or "en".
	Language string `json:"language"`
	// Voice is a provider voice id; empty uses the provider default.
	Voice       string `json:"voice,omitempty"`
	Objective   string `json:"objective"`
	Background  string `json:"background"`
	Strategy    string `json:"strategy"`
	UserProfile string `json:"user_profile"`
	Constraints string `json:"constraints"`
}

// PhoneCallMeetingRef ties a call to the meeting it was started from.
type PhoneCallMeetingRef struct {
	TargetID  string `json:"target_id,omitempty"`
	ChannelID string `json:"channel_id"`
	MeetingID string `json:"meeting_id"`
	Topic     string `json:"topic,omitempty"`
}

// Phone call statuses. The provider's own fine-grained state is kept in
// PhoneCall.Stage; Status is the coarse lifecycle the console sorts by.
const (
	PhoneCallSubmitting = "submitting" // being handed to the provider
	PhoneCallQueued     = "queued"     // accepted, pre-checks running
	PhoneCallDialing    = "dialing"    // the line is being set up or rings
	PhoneCallInProgress = "in_progress"
	PhoneCallEnded      = "ended"  // the call finished (goal met or not)
	PhoneCallFailed     = "failed" // never connected, or the provider refused it
	PhoneCallUnknown    = "unknown"
)

// PhoneCallTerminal reports whether status is final.
func PhoneCallTerminal(status string) bool {
	return status == PhoneCallEnded || status == PhoneCallFailed
}

// PhoneCallTranscriptEntry is one message or event of a call, in provider
// order. Role is "ai", "remote" (the person called), "owner" (the operator
// after taking over) or "unknown"; Type is "text", "tool_request",
// "tool_result" or "unknown".
type PhoneCallTranscriptEntry struct {
	ID      string  `json:"id,omitempty"`
	Type    string  `json:"type"`
	Role    string  `json:"role"`
	Content string  `json:"content,omitempty"`
	TS      float64 `json:"ts,omitempty"`
	BargeIn bool    `json:"barge_in,omitempty"`
	// Tool names the tool of a tool_request/tool_result entry, such as
	// "hangup" or "owner_reminder".
	Tool string `json:"tool,omitempty"`
}

// PhoneCall is one call and everything known about it.
type PhoneCall struct {
	ID       string           `json:"id"`
	Provider string           `json:"provider"`
	TaskID   string           `json:"task_id,omitempty"`
	Request  PhoneCallRequest `json:"request"`
	Status   string           `json:"status"`
	// Stage is the provider's own state, such as "ringing" or "speaking".
	Stage string `json:"stage,omitempty"`
	// WatchURL is the provider's live view of the call, when it offers one.
	WatchURL     string                     `json:"watch_url,omitempty"`
	Transcript   []PhoneCallTranscriptEntry `json:"transcript"`
	Meeting      *PhoneCallMeetingRef       `json:"meeting,omitempty"`
	Error        string                     `json:"error,omitempty"`
	HangupAt     time.Time                  `json:"hangup_at,omitzero"`
	CreatedBy    string                     `json:"created_by,omitempty"`
	CreatedAt    time.Time                  `json:"created_at"`
	UpdatedAt    time.Time                  `json:"updated_at"`
	ConnectedAt  time.Time                  `json:"connected_at,omitzero"`
	EndedAt      time.Time                  `json:"ended_at,omitzero"`
	LastPolledAt time.Time                  `json:"last_polled_at,omitzero"`
	PollFailures int                        `json:"poll_failures,omitempty"`
}

// PhoneCallProviderStatus says whether a provider can place calls now.
type PhoneCallProviderStatus struct {
	Provider    string    `json:"provider"`
	DisplayName string    `json:"display_name"`
	Available   bool      `json:"available"`
	SignedIn    bool      `json:"signed_in"`
	Account     string    `json:"account,omitempty"`
	Version     string    `json:"version,omitempty"`
	Location    string    `json:"location,omitempty"`
	Voices      []string  `json:"voices,omitempty"`
	Error       string    `json:"error,omitempty"`
	CheckedAt   time.Time `json:"checked_at"`
}

// PhoneCallLogin is one QR sign-in attempt with a provider. Status is
// "waiting", "scanned", "success", "expired", "rejected" or "timed_out".
type PhoneCallLogin struct {
	LoginID   string    `json:"login_id,omitempty"`
	Status    string    `json:"status"`
	QRImage   string    `json:"qr_image,omitempty"` // data: URL
	ExpiresAt time.Time `json:"expires_at,omitzero"`
}
