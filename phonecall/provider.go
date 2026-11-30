// Package phonecall places outbound phone calls held by an AI voice agent and
// follows them to the end. A Provider talks to one calling service; Service
// keeps the calls, polls the live ones and tells subscribers what changed.
package phonecall

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// Provider places and follows calls with one calling service.
type Provider interface {
	// Name is the stable id stored on each call, such as "callpilot".
	Name() string
	// Status says whether calls can be placed now. It may reach the network.
	Status(ctx context.Context) core.PhoneCallProviderStatus
	// Submit places a call. It dials a real phone.
	Submit(ctx context.Context, req core.PhoneCallRequest) (Submission, error)
	// Poll returns the call's current state.
	Poll(ctx context.Context, taskID string) (Progress, error)
	// Hangup asks the service to end the call. The call is over only once
	// Poll reports it terminal.
	Hangup(ctx context.Context, taskID string) error
}

// LoginProvider is a Provider whose sign-in is a QR code scanned in an app.
type LoginProvider interface {
	BeginLogin(ctx context.Context) (core.PhoneCallLogin, error)
	CompleteLogin(ctx context.Context, loginID string) (core.PhoneCallLogin, error)
}

// VoiceLister is a Provider with a fixed set of voices; a request naming any
// other voice is refused before dialing.
type VoiceLister interface {
	Voices() []string
}

// Submission is a call the service accepted.
type Submission struct {
	TaskID   string
	WatchURL string
}

// Progress is one poll of a call.
type Progress struct {
	// Stage is the provider's own state ("ringing", "speaking", ...).
	Stage    string
	Status   string
	Terminal bool
	// Transcript is nil when the service sent none this time, which is not
	// the same as an empty transcript.
	Transcript []core.PhoneCallTranscriptEntry
	RetryAfter time.Duration
}

// Error is a provider failure with the provider's code.
type Error struct {
	Code      string
	Message   string
	Retryable bool
	// RetryAfter is the wait the service asked for, if any.
	RetryAfter time.Duration
}

func (e *Error) Error() string {
	if e.Code == "" {
		return e.Message
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Provider error codes the service acts on.
const (
	// CodeAuthRequired: the provider needs a new sign-in.
	CodeAuthRequired = "AUTH_REQUIRED"
	// CodeAcceptanceUnknown: the call may or may not have been placed.
	// Placing it again could ring the other side twice.
	CodeAcceptanceUnknown = "ACCEPTANCE_UNKNOWN"
	// CodeCloseUnknown: the hang-up may or may not have reached the service.
	CodeCloseUnknown = "CLOSE_STATUS_UNKNOWN"
	// CodeUnavailable: the provider is not installed or cannot start.
	CodeUnavailable = "PROVIDER_UNAVAILABLE"
)

// ErrorCode returns the provider code of err, or "".
func ErrorCode(err error) string {
	var perr *Error
	if errors.As(err, &perr) {
		return perr.Code
	}
	return ""
}

func retryable(err error) bool {
	var perr *Error
	return errors.As(err, &perr) && perr.Retryable
}

func retryAfter(err error) time.Duration {
	var perr *Error
	if errors.As(err, &perr) {
		return perr.RetryAfter
	}
	return 0
}
