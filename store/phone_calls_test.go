package store

import (
	"context"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

func TestPhoneCallPersistence(t *testing.T) {
	st := openPostgresIntegrationStore(t)
	ctx := context.Background()
	base := time.Date(2026, 11, 30, 5, 0, 0, 0, time.UTC)
	open := core.PhoneCall{
		ID: "c1", Provider: "callpilot", TaskID: "call-1", Status: core.PhoneCallDialing,
		Request:   core.PhoneCallRequest{Name: "王", TargetPhone: "+8613800000000", Language: "zh", Objective: "o"},
		Meeting:   &core.PhoneCallMeetingRef{ChannelID: "ch", MeetingID: "m"},
		CreatedAt: base, UpdatedAt: base,
	}
	done := core.PhoneCall{ID: "c2", Provider: "callpilot", Status: core.PhoneCallEnded, CreatedAt: base.Add(time.Minute), UpdatedAt: base.Add(time.Minute),
		Transcript: []core.PhoneCallTranscriptEntry{{Type: "text", Role: "ai", Content: "您好"}}}
	for _, call := range []core.PhoneCall{open, done} {
		if err := st.SavePhoneCall(ctx, call); err != nil {
			t.Fatal(err)
		}
	}
	open.Status = core.PhoneCallInProgress
	open.Stage = "speaking"
	if err := st.SavePhoneCall(ctx, open); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetPhoneCall(ctx, "c1")
	if err != nil || got == nil || got.Stage != "speaking" || got.Meeting == nil || got.Meeting.MeetingID != "m" {
		t.Fatalf("call=%+v err=%v", got, err)
	}
	if missing, err := st.GetPhoneCall(ctx, "nope"); missing != nil || err != nil {
		t.Fatalf("missing=%+v err=%v", missing, err)
	}
	all, err := st.ListPhoneCalls(ctx, 10)
	if err != nil || len(all) != 2 || all[0].ID != "c2" || all[0].Transcript[0].Content != "您好" {
		t.Fatalf("list=%+v err=%v", all, err)
	}
	openCalls, err := st.ListOpenPhoneCalls(ctx)
	if err != nil || len(openCalls) != 1 || openCalls[0].ID != "c1" {
		t.Fatalf("open=%+v err=%v", openCalls, err)
	}
}
