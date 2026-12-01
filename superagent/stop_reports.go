package superagent

import (
	"context"
	"crypto/sha256"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/framework"
)

// Stop reports. When a worker's turn ends without a usable report, or AgentMux
// loses it, the host tells the brain why with a fixed reason (core's
// SuperAgentStop… constants), beside the stalled and orphaned signals of
// supervision.go. Each is recorded on the Ticket under an id made from the
// Ticket, the turn and the reason, so seeing the same end again is a no-op;
// the event's dedupe key is the same id. A reason rests on something the host
// saw: an error, an empty answer, a report or question that asks for a
// decision, a turn its worker no longer has. Silence alone is never taken for
// an exit; it stays a stall.

const maxTicketStops = 20

var exitedPattern = regexp.MustCompile(`(?i)\b(exit status \d+|exited with (code|status)|process exited|signal: (killed|terminated|aborted|segmentation fault)|killed by signal)\b`)

// failureStop is the reason for a turn that failed with err. confirmed says
// whether its worker showed any sign of starting.
func failureStop(err error, confirmed bool) string {
	text := err.Error()
	switch {
	case framework.IsUsageLimit(text):
		return core.SuperAgentStopUsageLimit
	case exitedPattern.MatchString(text):
		return core.SuperAgentStopExited
	case !confirmed:
		return core.SuperAgentStopStartUnconfirmed
	}
	return core.SuperAgentStopErrored
}

// stopNote is what each reason tells the brain to consider.
var stopNote = map[string]string{
	core.SuperAgentStopFinishedWithoutReport: "its worker ended the turn without error but wrote no report, so nobody was told what it did. Look at its files and progress, or ask its worker with attach.",
	core.SuperAgentStopErrored:               "its turn failed with an error.",
	core.SuperAgentStopNeedsInput:            "its worker ended the turn waiting for a decision.",
	core.SuperAgentStopExited:                "its worker's process exited.",
	core.SuperAgentStopLost:                  "AgentMux lost its running turn: its worker no longer has it. AgentMux queued it again, and its worker resumes its conversation.",
	core.SuperAgentStopStartUnconfirmed:      "its turn failed before its worker showed any sign of starting, so the work may never have begun.",
	core.SuperAgentStopUsageLimit:            "its worker's framework reached its usage limit.",
}

// stopID names one turn's stop for one reason.
func stopID(ticketID string, turnStart time.Time, reason string) string {
	sum := sha256.Sum256([]byte(ticketID + "|" + turnStart.UTC().Format(time.RFC3339Nano) + "|" + reason))
	return fmt.Sprintf("stp_%x", sum[:8])
}

// recordStop keeps a stop on its Ticket. It reports false when the same stop
// was already recorded.
func (s *Service) recordStop(ctx context.Context, ticketID string, turnStart time.Time, reason, detail string, told bool) (core.SuperAgentTicketStop, bool) {
	now := s.now().UTC()
	stop := core.SuperAgentTicketStop{ID: stopID(ticketID, turnStart, reason), Reason: reason, Detail: oneLine(detail, 600), At: now}
	if told {
		stop.WokeAt = now
	}
	added := false
	err := s.quietlyMutateTicket(ctx, ticketID, func(ticket *core.SuperAgentTicket) bool {
		if slices.ContainsFunc(ticket.Stops, func(existing core.SuperAgentTicketStop) bool { return existing.ID == stop.ID }) {
			return false
		}
		ticket.Stops = append(slices.Clone(ticket.Stops), stop)
		if len(ticket.Stops) > maxTicketStops {
			ticket.Stops = ticket.Stops[len(ticket.Stops)-maxTicketStops:]
		}
		added = true
		return true
	})
	if err != nil {
		s.log.Warn("record a ticket's stop", "ticket", ticketID, "reason", reason, "err", err)
	}
	return stop, added
}

// stopLine is a stop as a line in an event the brain reads.
func stopLine(reason, detail string) string {
	line := fmt.Sprintf("Stop reason (from AgentMux's records): %s: %s", reason, stopNote[reason])
	if detail = strings.TrimSpace(detail); detail != "" {
		line += " Seen: " + oneLine(detail, 300)
	}
	return line
}

// reportStop records a stop and, the first time, wakes the brain with it on
// the Ticket's thread. It is for ends nothing else tells the brain about.
func (s *Service) reportStop(ctx context.Context, agent core.SuperAgent, ticket core.SuperAgentTicket, turnStart time.Time, reason, detail string) {
	stop, added := s.recordStop(ctx, ticket.ID, turnStart, reason, detail, false)
	if !added {
		return
	}
	text := fmt.Sprintf("AgentMux noticed this from its own records; no model looked at the work:\n- Ticket %s %q stopped. %s\n\nDecide what to do: ask its worker with attach, retry or stop it, tell the people waiting, or do nothing.\n", ticket.ID, ticket.Title, stopLine(reason, detail))
	if err := s.insertAgentMuxEvent(ctx, agent, ticket, core.SuperAgentTriggerSupervision, "Stopped: "+ticket.Title, text, ticket.Reply, "stop:"+stop.ID); err != nil {
		if ctx.Err() == nil {
			s.log.Error("tell the router a ticket stopped", "ticket", ticket.ID, "reason", reason, "err", err)
		}
		return
	}
	_ = s.quietlyMutateTicket(ctx, ticket.ID, func(current *core.SuperAgentTicket) bool {
		index := slices.IndexFunc(current.Stops, func(existing core.SuperAgentTicketStop) bool { return existing.ID == stop.ID })
		if index < 0 {
			return false
		}
		current.Stops = slices.Clone(current.Stops)
		current.Stops[index].WokeAt = s.now().UTC()
		return true
	})
}

// turnConfirmed reports whether a turn's worker showed any sign of starting:
// progress since the turn began, or a turn its worker named.
func (s *Service) turnConfirmed(ticket core.SuperAgentTicket, turnStart time.Time) bool {
	if ticket.Turn != nil {
		return true
	}
	s.mu.Lock()
	latest := s.activities[ticket.ID]
	s.mu.Unlock()
	return !latest.at.IsZero() && !latest.at.Before(turnStart)
}

// needsInput reports whether a finished turn ended waiting for a decision:
// its report asks for one, or the brain told it a person must answer.
func needsInput(ticket core.SuperAgentTicket, answer string, turnStart time.Time) (bool, string) {
	if strings.Contains(strings.ToUpper(answer), "DECISION NEEDED") {
		return true, "its report says DECISION NEEDED"
	}
	for _, ask := range ticket.WorkerAsks {
		if ask.Status == core.SuperAgentWorkerAskEscalated && ask.TurnStart.Equal(turnStart) {
			return true, "the router told it a person must answer: " + oneLine(ask.Question, 200)
		}
	}
	return false, ""
}

// turnStopNote is what finishTurn adds to the brain's ticket update for a
// turn that ended failed or waiting for input, and records on the Ticket.
// It is "" for a turn that ended well.
func (s *Service) turnStopNote(ctx context.Context, before, saved core.SuperAgentTicket, turnStart time.Time, answer string, runErr error) string {
	reason, detail := "", ""
	if runErr != nil {
		reason, detail = failureStop(runErr, s.turnConfirmed(before, turnStart)), runErr.Error()
	} else if waiting, why := needsInput(saved, answer, turnStart); waiting {
		reason, detail = core.SuperAgentStopNeedsInput, why
	}
	if reason == "" {
		return ""
	}
	if _, added := s.recordStop(ctx, saved.ID, turnStart, reason, detail, true); !added {
		return ""
	}
	return stopLine(reason, "")
}
