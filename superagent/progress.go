package superagent

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// Progress shows a person how the work their Feishu message started is going,
// without notifying them again until it ends. Their message carries a status
// reaction for as long as the work lasts, and the agent's reply, the one that
// said the work was taken on, is a status message AgentMux edits in place: as
// plain text or as a card, as the agent's Progress setting says. Edits come
// from what AgentMux already records about the Tickets, so no model is asked.
//
// A request is the person's message and all the work it led to: the Tickets
// accepted on it and the ones the brain started later from their news. While
// any of that is still under way, what the brain says about a finished turn
// is shown in the status message as its latest lines instead of being sent,
// so a request that takes thirty turns notifies people once, with the report
// on the whole of it, and not thirty times. The brain sends a message in
// between with a notify action.
//
// The state lives on the request's Trigger, so it survives a restart. A loop
// keeps every open request's reaction and message up to date.

// ChatProgress is the Engine's surface for showing progress in a chat.
type ChatProgress interface {
	AddChatStatusReaction(ctx context.Context, channelID, messageID, emoji string) string
	RemoveChatReaction(ctx context.Context, channelID, messageID, reactionID string)
	PostChatStatus(ctx context.Context, channelID, chatID, messageID, text string, card bool) (string, error)
	UpdateChatStatus(ctx context.Context, channelID, messageID, text string, card, done, failed bool) error
}

// Phases of a request's work, as the reaction and the message show them.
const (
	phaseWorking = "working"
	phaseStalled = "stalled"
	phaseDone    = "done"
	phaseFailed  = "failed"
	phaseStopped = "stopped"
)

const (
	progressInterval = 20 * time.Second
	// cardRefresh is the least time between two edits of a card that only
	// bring the times and counts up to date.
	cardRefresh = time.Minute
	// Feishu lets a text message be edited 20 times. Refreshes stop after
	// textRefreshes edits, which leaves the rest for changes of phase.
	textEditLimit = 19
	textRefreshes = 15
	// maxProgressFailures refused edits in a row freeze the message.
	maxProgressFailures = 3
	// A request with more Tickets than maxProgressLines shows their counts
	// and only the ones still open.
	maxProgressLines = 6
	// The status message keeps the latest maxProgressNotes things the brain
	// said, each cut to maxNoteRunes.
	maxProgressNotes = 3
	maxNoteRunes     = 240
	// reportGrace is how long a finished turn can wait for the brain before
	// the request stops counting it as under way.
	reportGrace = 30 * time.Minute
)

// movedNote is the last edit of a text status message that ran out of edits.
const movedNote = "⏩ 这条状态消息已达编辑次数上限，最新状态见本话题下方的新消息。"

// progressReactions are the Feishu emoji types for each phase; a stopped
// request has none.
var progressReactions = map[string]string{
	phaseWorking: "OnIt",
	phaseStalled: "Alarm",
	phaseDone:    "DONE",
	phaseFailed:  "CrossMark",
}

// progressStyle is the agent's setting, text when unset.
func progressStyle(agent core.SuperAgent) string {
	switch style := strings.ToLower(strings.TrimSpace(agent.Progress)); style {
	case core.SuperAgentProgressCard, core.SuperAgentProgressReaction, core.SuperAgentProgressOff:
		return style
	default:
		return core.SuperAgentProgressText
	}
}

func normalizeProgress(agent *core.SuperAgent) error {
	switch style := strings.ToLower(strings.TrimSpace(agent.Progress)); style {
	case "", core.SuperAgentProgressText:
		agent.Progress = ""
	case core.SuperAgentProgressCard, core.SuperAgentProgressReaction, core.SuperAgentProgressOff:
		agent.Progress = style
	default:
		return fmt.Errorf("progress must be %s, %s, %s or %s", core.SuperAgentProgressText, core.SuperAgentProgressCard, core.SuperAgentProgressReaction, core.SuperAgentProgressOff)
	}
	return nil
}

// textRefreshInterval spaces a text message's refreshes further apart as its
// edits run out, so they last about an hour and a half.
func textRefreshInterval(edits int) time.Duration {
	switch {
	case edits < 5:
		return 2 * time.Minute
	case edits < 10:
		return 5 * time.Minute
	default:
		return 10 * time.Minute
	}
}

// openProgress starts showing the work a person's request started. reply is
// the agent's answer, which becomes the status message's opening, or "" when
// it was already sent or there is none. It reports whether reply was
// delivered; when it was not, the caller sends it as usual.
func (s *Service) openProgress(ctx context.Context, agent core.SuperAgent, trigger *core.SuperAgentTrigger, reply string, ticketIDs []string) bool {
	style := progressStyle(agent)
	if s.progress == nil || style == core.SuperAgentProgressOff || !reactsTo(*trigger) || len(ticketIDs) == 0 {
		return false
	}
	var target feishuReply
	if err := json.Unmarshal(trigger.Reply, &target); err != nil || target.ChannelID == "" || target.ChatID == "" || target.MessageID == "" {
		return false
	}
	progress := &core.SuperAgentProgress{
		Style: style, ChannelID: target.ChannelID, ChatID: target.ChatID,
		RequestID: chatReactionMessageID(trigger.SourceKind, target.ChatID, target.MessageID),
		ThreadID:  target.ThreadID,
	}
	trigger.Progress = progress
	if style == core.SuperAgentProgressReaction {
		return false
	}
	var tickets []core.SuperAgentTicket
	for _, id := range ticketIDs {
		if ticket, err := s.store.GetSuperAgentTicket(ctx, id); err == nil && ticket != nil {
			tickets = append(tickets, *ticket)
		}
	}
	progress.Header = truncateRunes(strings.TrimSpace(reply), maxChatReplyRunes-1000)
	phase, status := s.describeProgress(ctx, tickets)
	text := progressText(progress.Header, status, "")
	id, err := s.progress.PostChatStatus(ctx, target.ChannelID, target.ChatID, target.threadTarget(), text, style == core.SuperAgentProgressCard)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("super agent could not post its progress; it shows only a reaction", "trigger", trigger.ID, "err", err)
		}
		progress.Header = ""
		return false
	}
	progress.MessageID, progress.Shown, progress.ShownAt, progress.Phase = id, text, s.now().UTC(), phase
	s.rememberSent(ctx, agent.ID, id, text, sentAbout{Thread: trigger.ThreadKey, Tickets: compactIDs(ticketIDs...)}, "")
	return progress.Header != ""
}

// progressText is a status message: the agent's reply it opened with, the
// state of the work and the latest things the agent said about it.
func progressText(header, status, notes string) string {
	return joinAnswer([]string{header, status, notes})
}

// requestOf is the request a Ticket's work belongs to.
func requestOf(ticket core.SuperAgentTicket) string {
	return firstNonEmpty(ticket.RequestID, ticket.TriggerID)
}

// requestFor is the request that work accepted on an event belongs to: the
// event itself, or for AgentMux's own news about a Ticket on this thread,
// that Ticket's request.
func (s *Service) requestFor(ctx context.Context, trigger core.SuperAgentTrigger) string {
	if id := firstNonEmpty(trigger.SubjectTicketID, trigger.TicketID); trigger.Kind != "" && id != "" {
		if ticket, err := s.store.GetSuperAgentTicket(ctx, id); err == nil && ticket != nil && ticket.SuperAgentID == trigger.SuperAgentID && ticket.ThreadKey == trigger.ThreadKey {
			return requestOf(*ticket)
		}
	}
	return trigger.ID
}

// awaitsBrain reports whether a Ticket's finished turn is still to be taken
// by the brain, which may start more work for the request.
func awaitsBrain(ticket core.SuperAgentTicket, now time.Time) bool {
	if !ticket.Unreported || ticket.FinishedAt.IsZero() || now.Sub(ticket.FinishedAt) >= reportGrace {
		return false
	}
	return ticket.Status == core.SuperAgentTicketReady || ticket.Status == core.SuperAgentTicketFailed
}

// showsNotes reports whether a request has a status message that can take a
// line from the brain. A text message out of edits hands over to a new one.
func showsNotes(progress *core.SuperAgentProgress) bool {
	return progress != nil && progress.MessageID != "" && !progress.Frozen
}

// statusRequest is the request an event from AgentMux about a Ticket belongs
// to, when that request has a status message that can show what the brain
// says about the event. It is "" for any other event.
func (s *Service) statusRequest(ctx context.Context, trigger core.SuperAgentTrigger) string {
	if trigger.Kind != core.SuperAgentTriggerTicketUpdate && trigger.Kind != core.SuperAgentTriggerSupervision {
		return ""
	}
	request := s.requestFor(ctx, trigger)
	if request == trigger.ID {
		return ""
	}
	root, err := s.store.GetSuperAgentTrigger(ctx, request)
	if err != nil || root == nil || root.ThreadKey != trigger.ThreadKey || !showsNotes(root.Progress) {
		return ""
	}
	return request
}

// requestOpen reports whether a request still has work under way: a Ticket
// queued or running, or one whose finished turn the brain has yet to take.
// except is the Ticket whose news the brain is answering now.
func (s *Service) requestOpen(ctx context.Context, agentID, threadKey, request, except string) bool {
	tickets, err := s.store.ListSuperAgentThreadTickets(ctx, agentID, threadKey)
	if err != nil {
		return false
	}
	now := s.now().UTC()
	for _, ticket := range tickets {
		if requestOf(ticket) != request {
			continue
		}
		switch ticket.Status {
		case core.SuperAgentTicketQueued, core.SuperAgentTicketRunning:
			return true
		}
		if ticket.ID != except && awaitsBrain(ticket, now) {
			return true
		}
	}
	return false
}

var (
	atMention      = regexp.MustCompile(`<at\b[^>]*>([^<]*)</at>`)
	slackAtMention = regexp.MustCompile(`<@([A-Z0-9]+)(?:\|([^>]+))?>`)
)

// noteProgress shows what the brain said about a request in its status
// message instead of sending it. It reports false when the request has no
// status message that can still show it, so the caller sends it.
func (s *Service) noteProgress(ctx context.Context, request, text string) bool {
	s.progressEdit.Lock()
	defer s.progressEdit.Unlock()
	trigger, err := s.store.GetSuperAgentTrigger(ctx, request)
	if err != nil || trigger == nil || !showsNotes(trigger.Progress) {
		return false
	}
	// A status message notifies nobody, so a mention in it is only a name.
	text = atMention.ReplaceAllString(text, "@$1")
	text = slackAtMention.ReplaceAllStringFunc(text, func(match string) string {
		parts := slackAtMention.FindStringSubmatch(match)
		if len(parts) >= 3 && parts[2] != "" {
			return "@" + parts[2]
		}
		if len(parts) >= 2 && parts[1] != "" {
			return "@" + parts[1]
		}
		return match
	})
	text = oneLine(text, maxNoteRunes)
	if text == "" {
		return false
	}
	progress := trigger.Progress
	notes := append(slices.Clone(progress.Notes), core.SuperAgentProgressNote{At: s.now().UTC(), Text: text})
	if len(notes) > maxProgressNotes {
		notes = notes[len(notes)-maxProgressNotes:]
	}
	progress.Notes, progress.NotePending, progress.Final = notes, true, false
	if err := s.store.UpdateSuperAgentTrigger(ctx, *trigger); err != nil {
		s.log.Warn("record super agent progress note", "trigger", request, "err", err)
		return false
	}
	s.watchProgress(request)
	return true
}

// noteLines are a status message's latest lines from the brain.
func noteLines(notes []core.SuperAgentProgressNote, now time.Time) string {
	if len(notes) == 0 {
		return ""
	}
	lines := []string{"最新进展"}
	for _, note := range notes {
		at := note.At.In(now.Location())
		layout := "15:04"
		if at.YearDay() != now.YearDay() || at.Year() != now.Year() {
			layout = "01-02 15:04"
		}
		lines = append(lines, "• "+at.Format(layout)+" "+note.Text)
	}
	return strings.Join(lines, "\n")
}

// watchProgress has the progress loop look at a request's Trigger soon.
func (s *Service) watchProgress(triggerID string) {
	if triggerID == "" {
		return
	}
	s.progressMu.Lock()
	s.progressSeq++
	s.progressWatch[triggerID] = s.progressSeq
	s.progressMu.Unlock()
	select {
	case s.progressWake <- struct{}{}:
	default:
	}
}

// runProgress keeps open requests' progress up to date until the daemon
// stops. It starts with the requests whose Tickets are still to finish.
func (s *Service) runProgress(ctx context.Context) {
	if s.progress == nil {
		return
	}
	if open, err := s.store.ListSuperAgentTicketsByStatus(ctx, core.SuperAgentTicketQueued, core.SuperAgentTicketRunning); err == nil {
		for _, ticket := range open {
			s.watchProgress(requestOf(ticket))
		}
	} else if ctx.Err() == nil {
		s.log.Warn("list open super agent tickets for progress", "err", err)
	}
	ticker := time.NewTicker(progressInterval)
	defer ticker.Stop()
	for {
		s.progressPass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.progressWake:
		}
	}
}

func (s *Service) progressPass(ctx context.Context) {
	s.progressMu.Lock()
	watched := make(map[string]uint64, len(s.progressWatch))
	for id, seq := range s.progressWatch {
		watched[id] = seq
	}
	s.progressMu.Unlock()
	for id, seq := range watched {
		if ctx.Err() != nil {
			return
		}
		finished, err := s.syncProgress(ctx, id)
		if err != nil {
			if ctx.Err() == nil {
				s.log.Warn("update super agent progress", "trigger", id, "err", err)
			}
			continue
		}
		if finished {
			s.progressMu.Lock()
			if s.progressWatch[id] == seq {
				delete(s.progressWatch, id)
			}
			s.progressMu.Unlock()
		}
	}
}

// syncProgress brings one request's reaction and message up to date and
// reports whether there is nothing left to watch.
func (s *Service) syncProgress(ctx context.Context, triggerID string) (bool, error) {
	// One change at a time to a request's progress, which noteProgress also
	// writes.
	s.progressEdit.Lock()
	defer s.progressEdit.Unlock()
	trigger, err := s.store.GetSuperAgentTrigger(ctx, triggerID)
	if err != nil {
		return false, err
	}
	if trigger == nil || trigger.Progress == nil {
		return true, nil
	}
	all, err := s.store.ListSuperAgentThreadTickets(ctx, trigger.SuperAgentID, trigger.ThreadKey)
	if err != nil {
		return false, err
	}
	var tickets []core.SuperAgentTicket
	var ids []string
	for _, ticket := range all {
		if requestOf(ticket) == trigger.ID {
			tickets = append(tickets, ticket)
			ids = append(ids, ticket.ID)
		}
	}
	if len(tickets) == 0 {
		return true, nil
	}
	progress := trigger.Progress
	before := *progress
	phase, status := s.describeProgress(ctx, tickets)
	s.syncReaction(ctx, progress, phase)
	upToDate, moved := s.syncMessage(ctx, progress, phase, status, noteLines(progress.Notes, s.now()))
	if moved != "" {
		s.rememberSent(ctx, trigger.SuperAgentID, moved, progress.Shown, sentAbout{Thread: trigger.ThreadKey, Tickets: compactIDs(ids...)}, "")
	}
	progress.Phase = phase
	ended := phase == phaseDone || phase == phaseFailed || phase == phaseStopped
	progress.Final = ended && upToDate
	if !reflect.DeepEqual(*progress, before) {
		if err := s.store.UpdateSuperAgentTrigger(ctx, *trigger); err != nil {
			return false, err
		}
	}
	return progress.Final, nil
}

func (s *Service) syncReaction(ctx context.Context, progress *core.SuperAgentProgress, phase string) {
	want := progressReactions[phase]
	if want == progress.Reaction {
		return
	}
	// The new mark goes on before the old one comes off, so the message is
	// never left unmarked while work goes on.
	id := ""
	if want != "" {
		id = s.progress.AddChatStatusReaction(ctx, progress.ChannelID, progress.RequestID, want)
	}
	if progress.ReactionID != "" {
		s.progress.RemoveChatReaction(ctx, progress.ChannelID, progress.RequestID, progress.ReactionID)
	}
	progress.Reaction, progress.ReactionID = want, id
}

// syncMessage edits the status message when it is due and reports whether
// it shows the latest status, or never will. A text message that runs out of
// edits while the work goes on hands over to a new one, whose id is returned.
func (s *Service) syncMessage(ctx context.Context, progress *core.SuperAgentProgress, phase, status, notes string) (bool, string) {
	text := progressText(progress.Header, status, notes)
	if progress.MessageID == "" || progress.Frozen {
		return true, ""
	}
	if text == progress.Shown {
		progress.NotePending = false
		return true, ""
	}
	card := progress.Style == core.SuperAgentProgressCard
	now := s.now().UTC()
	ended := phase == phaseDone || phase == phaseFailed || phase == phaseStopped
	// A change of phase and a new line from the brain are shown at once;
	// anything else waits for the next refresh.
	changed := phase != progress.Phase || progress.NotePending
	switch {
	case !card && progress.Edits >= textEditLimit-1 && changed && !ended:
		return s.moveStatus(ctx, progress, status, notes)
	case !card && progress.Edits >= textEditLimit:
		return true, ""
	case changed:
	case card && now.Sub(progress.ShownAt) < cardRefresh:
		return false, ""
	case !card && (progress.Moved > 0 || progress.Edits >= textRefreshes || now.Sub(progress.ShownAt) < textRefreshInterval(progress.Edits)):
		// A message the status moved to keeps its edits for changes.
		return false, ""
	}
	err := s.progress.UpdateChatStatus(ctx, progress.ChannelID, progress.MessageID, text, card, ended, phase == phaseFailed)
	if err != nil {
		return s.editRefused(progress, err), ""
	}
	progress.Shown, progress.ShownAt, progress.Failures, progress.NotePending = text, now, 0, false
	if !card {
		progress.Edits++
	}
	return true, ""
}

// editRefused counts a refused edit or post and reports whether the message
// is given up on.
func (s *Service) editRefused(progress *core.SuperAgentProgress, err error) bool {
	progress.Failures++
	if progress.Failures < maxProgressFailures {
		return false
	}
	progress.Frozen = true
	s.log.Warn("super agent stops editing its progress message", "message", progress.MessageID, "err", err)
	return true
}

// moveStatus continues a text status in a new message under the request,
// and spends the old message's last edit, when it has one, on saying so.
func (s *Service) moveStatus(ctx context.Context, progress *core.SuperAgentProgress, status, notes string) (bool, string) {
	text := progressText("", status, notes)
	id, err := s.progress.PostChatStatus(ctx, progress.ChannelID, progress.ChatID, firstNonEmpty(progress.ThreadID, progress.RequestID), text, false)
	if err != nil {
		return s.editRefused(progress, err), ""
	}
	if progress.Edits < textEditLimit {
		if err := s.progress.UpdateChatStatus(ctx, progress.ChannelID, progress.MessageID, progressText(progress.Header, movedNote, ""), false, false, false); err != nil && ctx.Err() == nil {
			s.log.Debug("super agent could not mark its old progress message", "message", progress.MessageID, "err", err)
		}
	}
	progress.MessageID, progress.Header, progress.Edits, progress.Moved = id, "", 0, progress.Moved+1
	progress.Shown, progress.ShownAt, progress.Failures, progress.NotePending = text, s.now().UTC(), 0, false
	return true, id
}

// describeProgress is the phase of a request's Tickets and the status lines
// its message shows: one line, one per Ticket when there are a few, or their
// counts and the ones still open when there are many.
func (s *Service) describeProgress(ctx context.Context, tickets []core.SuperAgentTicket) (string, string) {
	now := s.now().UTC()
	var newest time.Time
	for _, ticket := range tickets {
		if ticket.CreatedAt.After(newest) {
			newest = ticket.CreatedAt
		}
	}
	many := len(tickets) > maxProgressLines
	var lines []string
	var running, queued, checking, done, unfinished, stopped int
	live, stalled, failed := false, false, false
	for _, ticket := range tickets {
		line := s.ticketStatusLine(ctx, ticket, now)
		if len(tickets) > 1 {
			line = "• " + truncateRunes(ticket.Title, 40) + "：" + line
		}
		open := true
		switch {
		case ticket.Status == core.SuperAgentTicketQueued || ticket.Status == core.SuperAgentTicketRunning:
			live = true
			stalled = stalled || openSignal(ticket, core.SuperAgentSignalStalled)
			if ticket.Status == core.SuperAgentTicketRunning {
				running++
			} else {
				queued++
			}
		case awaitsBrain(ticket, now):
			live = true
			checking++
		case ticket.Status == core.SuperAgentTicketFailed:
			unfinished++
			// Work the brain started after a failure took its place.
			replaced := newest.After(ticket.FinishedAt) && !ticket.FinishedAt.IsZero()
			failed = failed || !replaced
			open = !replaced
		case ticket.Status == core.SuperAgentTicketStopped:
			stopped++
			open = false
		default:
			done++
			open = false
		}
		if !many || open {
			lines = append(lines, line)
		}
	}
	if many {
		hidden := 0
		if len(lines) > maxProgressLines {
			hidden, lines = len(lines)-maxProgressLines, lines[:maxProgressLines]
		}
		summary := []string{fmt.Sprintf("共 %d 项", len(tickets))}
		for _, count := range []struct {
			label string
			n     int
		}{{"⏳ 进行中", running}, {"🕒 排队", queued}, {"🔎 核对中", checking}, {"✅ 已完成", done}, {"❌ 未完成", unfinished}, {"⏹ 已停止", stopped}} {
			if count.n > 0 {
				summary = append(summary, fmt.Sprintf("%s %d", count.label, count.n))
			}
		}
		lines = append([]string{strings.Join(summary, " · ")}, lines...)
		if hidden > 0 {
			lines = append(lines, fmt.Sprintf("… 另有 %d 项未结束", hidden))
		}
	}
	phase := phaseDone
	switch {
	case live && stalled:
		phase = phaseStalled
	case live:
		phase = phaseWorking
	case failed:
		phase = phaseFailed
	case stopped == len(tickets):
		phase = phaseStopped
	}
	return phase, strings.Join(lines, "\n")
}

func (s *Service) ticketStatusLine(ctx context.Context, ticket core.SuperAgentTicket, now time.Time) string {
	switch ticket.Status {
	case core.SuperAgentTicketQueued:
		if len(s.unmetDependencies(ctx, ticket)) > 0 {
			return "🕒 等待前置任务完成"
		}
		if !ticket.StartedAt.IsZero() {
			return "⏳ 进行中 · 已用 " + minutesSince(ticket.StartedAt, now) + " · 即将继续"
		}
		return "🕒 排队中，即将开始"
	case core.SuperAgentTicketRunning:
		parts := []string{"⏳ 进行中", "已用 " + minutesSince(ticket.StartedAt, now)}
		if ticket.ReworkRounds > 0 {
			parts = append(parts, fmt.Sprintf("第 %d 轮修改", ticket.ReworkRounds))
		}
		latest, ok := s.latestActivity(ticket.ID)
		if ok && latest.steps > 0 {
			parts = append(parts, fmt.Sprintf("%d 步", latest.steps))
		}
		if openSignal(ticket, core.SuperAgentSignalStalled) && ok {
			parts[0] = "⚠️ 进行中"
			parts = append(parts, minutesSince(latest.at, now)+"没有新进展")
		} else if ok && latest.tool != "" {
			parts = append(parts, "最近："+latest.tool+"（"+agoText(latest.at, now)+"）")
		}
		return strings.Join(parts, " · ")
	case core.SuperAgentTicketReady:
		if awaitsBrain(ticket, now) {
			return "🔎 已交付，正在核对 · 用时 " + durationText(ticket.StartedAt, ticket.FinishedAt)
		}
		return "✅ 已完成 · 用时 " + durationText(ticket.StartedAt, ticket.FinishedAt)
	case core.SuperAgentTicketFailed:
		return "❌ 未完成 · 用时 " + durationText(ticket.StartedAt, ticket.FinishedAt)
	default:
		return "⏹ 已停止"
	}
}

func openSignal(ticket core.SuperAgentTicket, kind string) bool {
	return slices.ContainsFunc(ticket.Signals, func(signal core.SuperAgentTicketSignal) bool {
		return signal.Kind == kind && signal.ClearedAt.IsZero()
	})
}

// minutesSince is whole minutes, so a status changes at most once a minute.
func minutesSince(since, now time.Time) string {
	if since.IsZero() {
		return "不到 1 分钟"
	}
	return minutesText(now.Sub(since))
}

func durationText(start, end time.Time) string {
	if start.IsZero() || end.IsZero() {
		return "不到 1 分钟"
	}
	return minutesText(end.Sub(start))
}

func minutesText(elapsed time.Duration) string {
	minutes := int(elapsed / time.Minute)
	switch {
	case minutes < 1:
		return "不到 1 分钟"
	case minutes < 60:
		return fmt.Sprintf("%d 分钟", minutes)
	case minutes%60 == 0:
		return fmt.Sprintf("%d 小时", minutes/60)
	default:
		return fmt.Sprintf("%d 小时 %d 分钟", minutes/60, minutes%60)
	}
}

func agoText(at, now time.Time) string {
	if now.Sub(at) < time.Minute {
		return "刚刚"
	}
	return minutesText(now.Sub(at)) + "前"
}

// toolKind names what a worker's tool does in a few words. A status message
// can reach a whole group, so it never shows the tool's input, which can hold
// paths, commands or addresses.
func toolKind(name string) string {
	lower := strings.ToLower(name)
	has := func(words ...string) bool {
		return slices.ContainsFunc(words, func(word string) bool { return strings.Contains(lower, word) })
	}
	switch {
	case has("browser", "navigate", "webfetch", "web_fetch", "websearch", "web_search", "chrome", "playwright", "screenshot"):
		return "浏览网页"
	case has("bash", "shell", "exec", "command", "terminal"):
		return "运行命令"
	case has("edit", "write", "patch", "apply"):
		return "修改文件"
	case has("read", "grep", "glob", "search", "find", "view", "list") || lower == "ls":
		return "查看文件"
	case has("task", "agent", "dispatch"):
		return "分派子任务"
	case has("todo", "plan"):
		return "整理计划"
	default:
		return "使用工具"
	}
}

// reported records that the brain took a Ticket's finished turn, or that
// people were told of it without the brain, and has the request's status
// looked at again.
func (s *Service) reported(ctx context.Context, ticketID string) {
	if ticketID == "" {
		return
	}
	request := ""
	err := s.quietlyMutateTicket(ctx, ticketID, func(ticket *core.SuperAgentTicket) bool {
		request = requestOf(*ticket)
		if !ticket.Unreported {
			return false
		}
		ticket.Unreported = false
		return true
	})
	if err != nil && ctx.Err() == nil {
		s.log.Warn("mark super agent ticket reported", "ticket", ticketID, "err", err)
	}
	s.watchProgress(request)
}
