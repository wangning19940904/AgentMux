package claudecode

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// Claude can finish the original prompt after accepting a priority input.
// The first result must not close stdin or finish the channel task.
func TestSteerAcrossNativeResults(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	in, stdin := io.Pipe()
	defer in.Close()
	r := &steerableRelay{newRelaySession(&session{})}
	r.stdin = stdin
	r.active = true
	r.turnDone = make(chan struct{})
	r.steers = make(map[string]chan error)
	accepted := make(chan error, 1)
	go func() { accepted <- r.Steer(ctx, "follow up") }()
	var input struct{ UUID, Priority string }
	if err := json.NewDecoder(in).Decode(&input); err != nil || input.Priority != "next" || input.UUID == "" {
		t.Fatalf("priority input: %+v %v", input, err)
	}
	frames := strings.Join([]string{
		`{"type":"command_lifecycle","command_uuid":"` + input.UUID + `","state":"started"}`,
		`{"type":"result","subtype":"success","user_message_uuid":"original","result":"first"}`,
		`{"type":"result","subtype":"success","user_message_uuids":["` + input.UUID + `"],"result":"second"}`,
	}, "\n")
	var final []string
	if !r.pump(strings.NewReader(frames), "", func(e *core.Event) {
		if e.Final {
			final = append(final, e.Text)
		}
	}) {
		t.Fatal("no final result")
	}
	if err := <-accepted; err != nil {
		t.Fatal(err)
	}
	if len(final) != 1 || final[0] != "first\n\nsecond" {
		t.Fatalf("final answers: %q", final)
	}
	if err := r.Steer(ctx, "late"); err == nil {
		t.Fatal("accepted after final result")
	}
}

func TestRefusedSteerKeepsQueueItem(t *testing.T) {
	ack := make(chan error, 1)
	r := &relaySession{steers: map[string]chan error{"s": ack}}
	if r.steerLifecycle("s", "queued", true) {
		t.Fatal("queued is not terminal")
	}
	if !r.steerLifecycle("s", "refused", true) {
		t.Fatal("held original reply must finish")
	}
	if _, ok := (<-ack).(*core.SteerRejectedError); !ok {
		t.Fatal("missing explicit rejection")
	}
}
