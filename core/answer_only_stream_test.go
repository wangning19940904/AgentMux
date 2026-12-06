package core

import (
	"context"
	"testing"
)

type answerOnlyStream struct{ recordingTextReplyStream }

func (*answerOnlyStream) AnswerOnly() bool { return true }

func TestAnswerOnlyStreamGetsBareFinalAnswer(t *testing.T) {
	engine := NewEngine(nil, NewHookRunner(nil, nil))
	events := make(chan *Event, 3)
	events <- &Event{Type: EventToolUse, ToolCallID: "t1", ToolName: "exec_command", ToolInput: "ls"}
	events <- &Event{Type: EventToolUse, ToolCallID: "t1", ToolResult: "a.txt"}
	events <- &Event{Type: EventFinal, Text: "Done: one file."}
	close(events)
	stream := &answerOnlyStream{}
	engine.driveReplyStream(context.Background(), nil, stream, nil, events, nil)
	last := len(stream.updates) - 1
	if last < 0 || !stream.done[last] || stream.updates[last] != "Done: one file." {
		t.Fatalf("final update = %+v", stream.recordingTextReplyStream)
	}
}

func TestAnswerOnlyStreamNeverGetsAnEmptyFinalUpdate(t *testing.T) {
	engine := NewEngine(nil, NewHookRunner(nil, nil))
	events := make(chan *Event, 1)
	events <- &Event{Type: EventToolUse, ToolCallID: "t1", ToolName: "exec_command", ToolInput: "ls"}
	close(events)
	stream := &answerOnlyStream{}
	engine.driveReplyStream(context.Background(), nil, stream, nil, events, nil)
	last := len(stream.updates) - 1
	if last < 0 || stream.updates[last] != "(no reply)" {
		t.Fatalf("final update = %+v", stream.recordingTextReplyStream)
	}
}
