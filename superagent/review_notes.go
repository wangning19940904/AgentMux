package superagent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/wangning19940904/AgentMux/core"
)

// Review notes. A person reads a Ticket's change in the Console
// (ticket_diff.go), leaves notes on its lines and sends them as one batch.
// They reach the worker as a rework round written by that person: recorded on
// the Ticket as a rework review with By and the notes, queued as the worker's
// next input, and never counted against the brain's rework rounds, which
// bound only the brain's own verdicts.

const (
	maxReviewNotes     = 50
	maxReviewNoteText  = 2000
	maxReviewNoteFile  = 300
	maxReviewNoteCode  = 500
	maxReviewNotesLead = 2000
)

// SendReviewNotes checks a person's notes on a Ticket's change and sends them
// to its worker as one rework round.
func (s *Service) SendReviewNotes(ctx context.Context, ticketID string, notes []core.SuperAgentReviewNote, summary, by string) (core.SuperAgentTicket, error) {
	ticket, err := s.store.GetSuperAgentTicket(ctx, ticketID)
	if err != nil {
		return core.SuperAgentTicket{}, err
	}
	if ticket == nil {
		return core.SuperAgentTicket{}, ErrNotFound
	}
	summary = strings.TrimSpace(summary)
	if len(notes) == 0 && summary == "" {
		return core.SuperAgentTicket{}, errors.New("send at least one note")
	}
	if len(notes) > maxReviewNotes {
		return core.SuperAgentTicket{}, fmt.Errorf("send at most %d notes at once", maxReviewNotes)
	}
	if utf8.RuneCountInString(summary) > maxReviewNotesLead {
		return core.SuperAgentTicket{}, fmt.Errorf("the summary is longer than %d characters", maxReviewNotesLead)
	}
	diff, _ := s.TicketDiff(ctx, ticketID)
	clean := make([]core.SuperAgentReviewNote, 0, len(notes))
	for index, note := range notes {
		note.File, note.Text, note.Side = strings.TrimSpace(note.File), strings.TrimSpace(note.Text), strings.TrimSpace(note.Side)
		switch {
		case note.File == "" || utf8.RuneCountInString(note.File) > maxReviewNoteFile || strings.ContainsAny(note.File, "\n\r"):
			return core.SuperAgentTicket{}, fmt.Errorf("note %d names no file", index+1)
		case note.Line < 1:
			return core.SuperAgentTicket{}, fmt.Errorf("note %d names no line", index+1)
		case note.Text == "":
			return core.SuperAgentTicket{}, fmt.Errorf("note %d is empty", index+1)
		case utf8.RuneCountInString(note.Text) > maxReviewNoteText:
			return core.SuperAgentTicket{}, fmt.Errorf("note %d is longer than %d characters", index+1, maxReviewNoteText)
		case note.Side != "" && note.Side != "new" && note.Side != "old":
			return core.SuperAgentTicket{}, fmt.Errorf(`note %d: side is "new" or "old"`, index+1)
		}
		if note.Side == "new" {
			note.Side = ""
		}
		// The line as the change has it now, when it is there; the
		// Console's copy otherwise.
		if code, ok := diffLineText(diff, note.File, note.Line, note.Side == "old"); ok {
			note.Code = code
		}
		note.Code = truncateRunes(strings.TrimRight(strings.ReplaceAll(note.Code, "\n", " "), " \t"), maxReviewNoteCode)
		clean = append(clean, note)
	}
	by = firstNonEmpty(strings.TrimSpace(by), "a person")
	record := core.SuperAgentTicketReview{
		Verdict: core.SuperAgentReviewRework, Note: truncateRunes(summary, maxReviewNoteRunes),
		By: by, Notes: clean, At: s.now().UTC(),
	}
	input := reviewNotesInput(by, summary, clean)
	var saved core.SuperAgentTicket
	err = s.mutateTicket(ctx, ticketID, func(current *core.SuperAgentTicket) error {
		if current.Status == core.SuperAgentTicketStopped {
			return conflictError(fmt.Sprintf("ticket %s was stopped and cannot take notes; start new work instead", current.ID))
		}
		current.Reviews = append(current.Reviews, record)
		current.Inputs = append(current.Inputs, input)
		if current.Status != core.SuperAgentTicketRunning {
			current.Status = core.SuperAgentTicketQueued
			current.Attempts = 0
			current.Error = ""
		}
		saved = *current
		return nil
	})
	if err != nil {
		return core.SuperAgentTicket{}, err
	}
	s.appendProgress(saved, fmt.Sprintf("%s sent %d review notes", by, len(clean)))
	return saved, nil
}

// reviewNotesInput is the worker's input for a person's notes.
func reviewNotesInput(by, summary string, notes []core.SuperAgentReviewNote) string {
	var text strings.Builder
	fmt.Fprintf(&text, "REVIEW NOTES from %s, a person who read your change in the AgentMux Console (not the router; this round does not count against its rework rounds). Address each note in the code, then report again: what you changed for each note, and any you disagree with and why.\n", by)
	if summary != "" {
		text.WriteString("\n" + summary + "\n")
	}
	for index, note := range notes {
		where := fmt.Sprintf("%s:%d", note.File, note.Line)
		if note.Side == "old" {
			where += " (a removed line; the number is in the old version)"
		}
		fmt.Fprintf(&text, "\n%d. %s\n", index+1, where)
		if note.Code != "" {
			text.WriteString("   > " + note.Code + "\n")
		}
		for _, line := range strings.Split(note.Text, "\n") {
			text.WriteString("   " + line + "\n")
		}
	}
	return text.String()
}

// diffLineText finds a line of a file in a change: by its new number, or by
// its old one for a removed line.
func diffLineText(diff TicketDiff, file string, line int, old bool) (string, bool) {
	for _, changed := range diff.Files {
		if changed.Path != file {
			continue
		}
		for _, hunk := range changed.Hunks {
			for _, candidate := range hunk.Lines {
				if (old && candidate.Kind == "del" && candidate.Old == line) || (!old && candidate.Kind != "del" && candidate.New == line) {
					return candidate.Text, true
				}
			}
		}
	}
	return "", false
}
