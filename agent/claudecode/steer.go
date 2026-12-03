package claudecode

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"github.com/wangning19940904/AgentMux/core"
)

// steerSession is the stdin transport for a claude new enough to take a
// message mid-turn (minSteerVersion). It adds steering and interrupting to
// relaySession, with or without the permission relay.
//
// A steer is a user message written to stdin with a fresh uuid. While a tool
// runs, Claude appends it to the next tool result and answers it in the same
// native turn; once the final text is streaming, Claude finishes the turn
// with a result and answers the steer in a second native turn on the same
// process. Either way the turn ends only when no steer is outstanding (see
// pump), and the answers are joined into one (streamMapper.carry).
type steerSession struct {
	*relaySession
}

var _ core.InteractiveAgentSession = (*steerSession)(nil)

// ActiveTurnID returns the running turn's id, or "" when no turn can take a
// steer.
func (s *steerSession) ActiveTurnID() string {
	s.turnMu.Lock()
	defer s.turnMu.Unlock()
	if !s.active || s.closing {
		return ""
	}
	return s.turnID
}

// Steer writes text into the running turn. It returns *core.SteerRejectedError
// when there is no turn to take it, so the caller keeps the message queued.
func (s *steerSession) Steer(_ context.Context, text string) error {
	id := uuid.NewString()
	data, err := json.Marshal(userLine(id, text))
	if err != nil {
		return err
	}
	s.turnMu.Lock()
	switch {
	case !s.active || s.stdin == nil:
		s.turnMu.Unlock()
		return &core.SteerRejectedError{Reason: "当前没有可追加的 turn"}
	case s.closing:
		s.turnMu.Unlock()
		return &core.SteerRejectedError{Reason: "当前 turn 正在结束"}
	}
	// Registered before the write: the result that would end the turn now
	// waits for this steer instead.
	s.steers[id] = true
	stdin := s.stdin
	s.turnMu.Unlock()

	s.writeMu.Lock()
	n, err := stdin.Write(append(data, '\n'))
	s.writeMu.Unlock()
	if err == nil {
		return nil
	}
	s.turnMu.Lock()
	delete(s.steers, id)
	s.turnMu.Unlock()
	if n == 0 {
		// Nothing reached Claude: the process is gone or stdin was closed.
		return &core.SteerRejectedError{Reason: "Claude 已不再接收输入：" + err.Error()}
	}
	return fmt.Errorf("write steer to claude: %w", err)
}

// Interrupt asks Claude to stop the running turn. Claude answers with an
// aborted result and then exits with status 1, which Send does not report
// as an error.
func (s *steerSession) Interrupt(context.Context) error {
	s.turnMu.Lock()
	if !s.active || s.stdin == nil {
		s.turnMu.Unlock()
		return nil
	}
	s.interrupted = true
	s.turnMu.Unlock()
	requestID := s.id + "-interrupt-" + uuid.NewString()
	return s.writeJSON(map[string]any{
		"type": "control_request", "request_id": requestID,
		"request": map[string]any{"subtype": "interrupt"},
	})
}
