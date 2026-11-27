package superagent

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// Batches and what the agent said lately.
//
// A system that reports through a trigger often sends several events at once,
// such as a tracker poller that finds three to-dos in one run. Answered one by
// one, in parallel, each gets its own reply, and each reply repeats what the
// others say. A trigger's batch_seconds holds its events that long after they
// arrive; then every pending event of that trigger that answers to the same
// place is answered in one router turn, on the first one's thread, as one
// event that lists them all. The others are recorded as batched into it, so
// each delivery still counts once.
//
// Whatever the trigger, the router is shown what the agent sent to the same
// chat lately, on any thread, so it does not tell a person the same thing
// twice, such as a sign-in that is still needed.

const (
	sourceBatchSeconds = "batch_seconds"
	maxBatchSeconds    = 600
	maxBatchEvents     = 20

	recentSentWindow = 12 * time.Hour
	maxRecentSent    = 8
	maxRecentRunes   = 300
)

// normalizeSourceBatch checks a Source's batch_seconds.
func normalizeSourceBatch(source *core.SuperAgentSource) error {
	if source.Config == nil {
		return nil
	}
	raw := strings.TrimSpace(source.Config[sourceBatchSeconds])
	if raw == "" || raw == "0" {
		delete(source.Config, sourceBatchSeconds)
		return nil
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds < 0 || seconds > maxBatchSeconds {
		return fmt.Errorf("batch_seconds must be a whole number of seconds from 0 to %d", maxBatchSeconds)
	}
	source.Config[sourceBatchSeconds] = strconv.Itoa(seconds)
	return nil
}

// batchWindow is how long an event waits for others from its trigger: 0 for
// AgentMux's own events and triggers that do not batch.
func (s *Service) batchWindow(trigger core.SuperAgentTrigger) time.Duration {
	if trigger.Kind != "" || trigger.SourceID == "" {
		return 0
	}
	claim, ok := s.claims.source(trigger.SourceID)
	if !ok {
		return 0
	}
	seconds, _ := strconv.Atoi(claim.source.Config[sourceBatchSeconds])
	return time.Duration(seconds) * time.Second
}

// batchable reports whether other can be answered in the same turn as lead:
// an event from the same trigger, answered in the same place.
func batchable(lead, other core.SuperAgentTrigger) bool {
	return other.ID != lead.ID && other.Kind == "" && other.SuperAgentID == lead.SuperAgentID &&
		other.SourceID == lead.SourceID && string(other.Reply) == string(lead.Reply)
}

// mergeBatch makes the lead event the one the router answers for the whole
// batch, and records the others as batched into it.
func (s *Service) mergeBatch(ctx context.Context, lead core.SuperAgentTrigger, others []core.SuperAgentTrigger) core.SuperAgentTrigger {
	if len(others) == 0 {
		return lead
	}
	all := append([]core.SuperAgentTrigger{lead}, others...)
	var text strings.Builder
	fmt.Fprintf(&text, "%d events from this trigger arrived together. Answer them in this one turn, with one reply that covers them all; work you start for any of them belongs to this thread.\n", len(all))
	titles := make([]string, 0, len(all))
	for index, event := range all {
		title := firstNonEmpty(event.Title, truncateRunes(oneLine(event.Text, 80), 80))
		titles = append(titles, title)
		fmt.Fprintf(&text, "\n--- Event %d of %d", index+1, len(all))
		if event.Title != "" {
			fmt.Fprintf(&text, ": %s", event.Title)
		}
		fmt.Fprintf(&text, " (from %s, its own thread %s)\n%s\n", firstNonEmpty(event.ActorName, event.Actor), event.ThreadKey, strings.TrimSpace(event.Text))
	}
	lead.Title = truncateRunes(fmt.Sprintf("%d events: %s", len(all), strings.Join(titles, "; ")), 200)
	lead.Text = text.String()
	lead.UpdatedAt = s.now().UTC()
	if err := s.store.UpdateSuperAgentTrigger(ctx, lead); err != nil && ctx.Err() == nil {
		s.log.Warn("record a batch on its first event", "trigger", lead.ID, "err", err)
	}
	s.mu.Lock()
	for _, other := range others {
		delete(s.notBefore, other.ID)
	}
	s.mu.Unlock()
	for _, other := range others {
		s.finishTrigger(ctx, other, core.SuperAgentDispositionBatched, "answered together with event "+lead.ID+" on its thread", "")
	}
	return lead
}

// sentTo names the chat or person a message to a reply target reaches, as
// the record of sent messages keeps it. A callback's results go to a Feishu
// chat, named as a chat Source's are.
func sentTo(source core.SuperAgentSource, target []byte) string {
	if source.Kind == core.SuperAgentSourceCallback {
		if place, ok := reportCardPlace(source, target); ok {
			return chatKey(place.ChannelID, place.ChatID)
		}
	}
	return recipientKey(source, target)
}

// recentView is a message the agent sent lately to the event's chat.
type recentView struct {
	Sent   string `json:"sent"`
	Thread string `json:"thread"`
	Text   string `json:"text"`
}

// recentSent lists what the agent sent to the chat an event answers to in the
// last recentSentWindow, on any thread, oldest first.
func (s *Service) recentSent(ctx context.Context, agent core.SuperAgent, trigger core.SuperAgentTrigger, names map[string]string) []recentView {
	source, ok := replySource(agent, trigger.SourceID)
	if !ok || len(trigger.Reply) == 0 {
		return nil
	}
	to := sentTo(source, trigger.Reply)
	if to == "" {
		return nil
	}
	s.sentMu.Lock()
	records, err := s.loadSent(ctx, agent.ID)
	s.sentMu.Unlock()
	if err != nil {
		return nil
	}
	now := s.now()
	var out []recentView
	for _, record := range records {
		if record.To != to || now.Sub(record.At) > recentSentWindow {
			continue
		}
		thread := "this thread"
		if record.About.Thread != trigger.ThreadKey {
			thread = describeThread(record.About.Thread, "", names)
		}
		out = append(out, recentView{Sent: ago(now, record.At), Thread: thread, Text: truncateRunes(record.Text, maxRecentRunes)})
	}
	if len(out) > maxRecentSent {
		out = out[len(out)-maxRecentSent:]
	}
	return out
}

// recentNote tells the router what to do with what it sent lately.
const recentNote = `Do not tell anyone here again what one of these already says and still holds, such as a sign-in or permission that is still missing, a question still unanswered or work still waiting: name it in a few words only when it changed or matters to a new decision. When that leaves nothing new to say, leave your reply empty.`
