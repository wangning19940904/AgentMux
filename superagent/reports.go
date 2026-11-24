package superagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/wangning19940904/AgentMux/core"
)

// Kept daily reports.
//
// The brain answers a report event with a report action that gives the report
// in parts: a summary, every task and where it stands, the lessons of the
// day, and what waits for a person. AgentMux keeps each report in the store's
// settings, never in the agent's home, which its brain can write. It sends the
// report as a card where the place can show one and as text elsewhere, and
// the Console lists the reports.
//
// A lesson waits for a person: confirming one that is not yet in the brain's
// memory writes it there; rejecting one the brain had already saved tells the
// brain to take it out. Lessons people decided are named in later report
// events, so the brain does not bring them up again.

const (
	actionReport      = "report"
	reportsSettingKey = "super_agent_reports:"
	maxReportsKept    = 60
	// reportCardAction names a report card's buttons in their callbacks.
	reportCardAction = "super_agent_report"

	maxReportTasks = 80
	// The brain is asked for five lessons at most; a few more are kept.
	maxReportLessons    = 8
	maxReportAttention  = 40
	maxReportOther      = 12
	maxReportTitle      = 200
	maxReportSummary    = 1500
	maxReportTaskDetail = 800
	maxLessonLine       = 400
	maxLessonDetail     = 8000
	maxAttentionDetail  = 3000

	// A card, and a report sent as text, is read in a minute: it names this
	// much of each part, each on a line, and the Console shows the rest.
	cardSummary   = 320
	cardTitle     = 70
	cardLine      = 110
	cardAttention = 5
	cardOpenTasks = 8
	cardDoneTasks = 5
	cardLessons   = 5
)

// ChatCards is the Engine's surface for cards in a chat.
type ChatCards interface {
	PostChatCard(ctx context.Context, channelID, chatID, messageID string, card core.ChatCard) (string, error)
	UpdateChatCard(ctx context.Context, channelID, messageID string, card core.ChatCard) error
}

// looseStrings reads a list of strings, or one string, since models write
// either.
type looseStrings []string

func (l *looseStrings) UnmarshalJSON(data []byte) error {
	var many []string
	if err := json.Unmarshal(data, &many); err == nil {
		*l = many
		return nil
	}
	var one string
	if err := json.Unmarshal(data, &one); err != nil {
		return errors.New(`"other" must be a list of strings`)
	}
	*l = nil
	if strings.TrimSpace(one) != "" {
		*l = []string{one}
	}
	return nil
}

// checkReport refuses a report action that says nothing.
func checkReport(action routerAction) error {
	if strings.TrimSpace(action.Summary) == "" && len(action.Tasks)+len(action.Lessons)+len(action.NeedsAttention)+len(action.Other) == 0 {
		return errors.New("a report action needs a summary, tasks, lessons or needs_attention")
	}
	return nil
}

// SetConsoleURL tells the service where people open the Console, for the
// links it puts in reports. Empty leaves reports without a link.
func (s *Service) SetConsoleURL(base string) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	s.consoleURL.Store(&base)
}

// reportLink is where the Console shows a report.
func (s *Service) reportLink(report core.SuperAgentReport) string {
	base := s.consoleURL.Load()
	if base == nil || *base == "" {
		return ""
	}
	return *base + "/#agents?agent=" + url.QueryEscape(report.SuperAgentID) + "&report=" + url.QueryEscape(report.ID)
}

func (s *Service) loadReports(ctx context.Context, agentID string) ([]core.SuperAgentReport, error) {
	var reports []core.SuperAgentReport
	err := s.loadSetting(ctx, reportsSettingKey+agentID, &reports)
	return reports, err
}

func (s *Service) saveReports(ctx context.Context, agentID string, reports []core.SuperAgentReport) error {
	slices.SortStableFunc(reports, func(a, b core.SuperAgentReport) int { return b.CreatedAt.Compare(a.CreatedAt) })
	if len(reports) > maxReportsKept {
		reports = reports[:maxReportsKept]
	}
	return s.saveSetting(ctx, reportsSettingKey+agentID, reports)
}

// Reports lists an agent's kept reports, newest first.
func (s *Service) Reports(ctx context.Context, agentID string) []core.SuperAgentReport {
	s.reportStoreMu.Lock()
	defer s.reportStoreMu.Unlock()
	reports, err := s.loadReports(ctx, strings.TrimSpace(agentID))
	if err != nil {
		s.log.Warn("load daily reports", "super_agent", agentID, "err", err)
		return nil
	}
	return reports
}

// openReport keeps a report whose event was just stored.
func (s *Service) openReport(ctx context.Context, report core.SuperAgentReport) {
	s.reportStoreMu.Lock()
	defer s.reportStoreMu.Unlock()
	reports, err := s.loadReports(ctx, report.SuperAgentID)
	if err == nil {
		err = s.saveReports(ctx, report.SuperAgentID, append(reports, report))
	}
	if err != nil {
		s.log.Warn("keep daily report", "super_agent", report.SuperAgentID, "err", err)
	}
}

// changeReport changes the report match finds and saves it. found is false
// when there is none.
func (s *Service) changeReport(ctx context.Context, agentID string, match func(core.SuperAgentReport) bool, change func(*core.SuperAgentReport) error) (report core.SuperAgentReport, found bool, err error) {
	s.reportStoreMu.Lock()
	defer s.reportStoreMu.Unlock()
	reports, err := s.loadReports(ctx, agentID)
	if err != nil {
		return core.SuperAgentReport{}, false, err
	}
	index := slices.IndexFunc(reports, match)
	if index < 0 {
		return core.SuperAgentReport{}, false, nil
	}
	if err := change(&reports[index]); err != nil {
		return reports[index], true, err
	}
	report = reports[index]
	return report, true, s.saveReports(ctx, agentID, reports)
}

// closeReport finishes the report of an event: the brain wrote it, or could
// not. An event from before reports were kept gets its report now.
func (s *Service) closeReport(ctx context.Context, agent core.SuperAgent, trigger core.SuperAgentTrigger, change func(*core.SuperAgentReport)) core.SuperAgentReport {
	finish := func(report *core.SuperAgentReport) error {
		report.Pending = false
		change(report)
		return nil
	}
	report, found, err := s.changeReport(ctx, agent.ID, func(report core.SuperAgentReport) bool { return report.TriggerID == trigger.ID }, finish)
	if err != nil {
		s.log.Warn("keep daily report", "super_agent", agent.ID, "err", err)
	}
	if found {
		return report
	}
	report = core.SuperAgentReport{
		ID: "rpt_" + uuid.NewString(), SuperAgentID: agent.ID, TriggerID: trigger.ID, Title: trigger.Title,
		From: trigger.ReceivedAt, To: trigger.ReceivedAt, CreatedAt: trigger.ReceivedAt,
	}
	_ = finish(&report)
	s.openReport(ctx, report)
	return report
}

// applyReport carries out the brain's answer to a report event: it keeps the
// report and sends it to the report's place.
func (s *Service) applyReport(ctx context.Context, agent core.SuperAgent, trigger core.SuperAgentTrigger, decision routerDecision) {
	reply := strings.TrimSpace(decision.Reply)
	index := slices.IndexFunc(decision.Actions, func(action routerAction) bool { return action.Action == actionReport })
	report := s.closeReport(ctx, agent, trigger, func(report *core.SuperAgentReport) {
		if index >= 0 {
			fillReport(report, decision.Actions[index])
		}
		report.Text = reply
		if reportHasParts(*report) {
			report.Text = reportText(*report, s.reportLink(*report))
		}
	})
	var reasons []string
	if decision.Reason != "" {
		reasons = append(reasons, decision.Reason)
	}
	if index >= 0 && decision.Actions[index].Reason != "" {
		reasons = append(reasons, decision.Actions[index].Reason)
	}
	note, err := s.sendReport(ctx, agent, trigger, report)
	if note != "" {
		reasons = append(reasons, note)
	}
	disposition := core.SuperAgentDispositionIgnored
	switch {
	case err != nil:
		disposition = core.SuperAgentDispositionFailed
		reasons = append(reasons, "failed: "+err.Error())
	case report.Text != "":
		disposition = core.SuperAgentDispositionAnswered
	}
	trigger.Answer = report.Text
	s.finishTrigger(ctx, trigger, disposition, strings.Join(reasons, "; "), "")
}

// sendReport sends a report to its place: as a card where the place shows
// one, as text otherwise. The note says how it went.
func (s *Service) sendReport(ctx context.Context, agent core.SuperAgent, trigger core.SuperAgentTrigger, report core.SuperAgentReport) (string, error) {
	if len(trigger.Reply) == 0 || strings.TrimSpace(report.Text) == "" {
		return "", nil
	}
	source, ok := replySource(agent, trigger.SourceID)
	if !ok {
		return "", nil
	}
	// refused says why a chat did not take the card, for the activity.
	refused := ""
	if place, ok := reportCardPlace(source, trigger.Reply); ok && s.cards != nil && reportHasParts(report) {
		placed := report
		placed.Card = &core.SuperAgentReportCard{SourceID: trigger.SourceID, ChannelID: place.ChannelID, ChatID: place.ChatID}
		messageID, err := s.cards.PostChatCard(ctx, place.ChannelID, place.ChatID, place.MessageID, s.reportCard(agent, placed))
		if err == nil {
			placed.Card.MessageID = messageID
			if _, _, err := s.changeReport(ctx, agent.ID, func(kept core.SuperAgentReport) bool { return kept.ID == report.ID }, func(kept *core.SuperAgentReport) error {
				kept.Card = placed.Card
				return nil
			}); err != nil {
				s.log.Warn("keep daily report card", "super_agent", agent.ID, "err", err)
			}
			s.rememberSent(ctx, agent.ID, messageID, report.Text, triggerAbout(trigger))
			s.noteChatActivity(recipientKey(source, trigger.Reply), s.now())
			return "sent as a card", nil
		}
		if ctx.Err() != nil {
			return "", err
		}
		s.log.Warn("daily report card refused; sending text", "super_agent", agent.ID, "err", err)
		refused = "the chat refused the card (" + oneLine(err.Error(), 200) + "); sent as text"
	}
	note, err := s.deliver(ctx, agent, trigger.SourceID, trigger.Reply, report.Text, triggerDelivery(trigger))
	if err != nil {
		if _, _, saveErr := s.changeReport(ctx, agent.ID, func(kept core.SuperAgentReport) bool { return kept.ID == report.ID }, func(kept *core.SuperAgentReport) error {
			kept.SendError = oneLine(err.Error(), maxReportLine)
			return nil
		}); saveErr != nil {
			s.log.Warn("keep daily report", "super_agent", agent.ID, "err", saveErr)
		}
	}
	if note != "" {
		note = "reply " + note
	}
	return strings.TrimPrefix(refused+"; "+note, "; "), err
}

// reportCardPlace is the chat a report's card goes to, when its place is a
// chat.
func reportCardPlace(source core.SuperAgentSource, target []byte) (feishuReply, bool) {
	switch source.Kind {
	case core.SuperAgentSourceFeishuMessage, core.SuperAgentSourceFeishuDoc, core.SuperAgentSourceChannel, core.SuperAgentSourceCallback:
	default:
		return feishuReply{}, false
	}
	var place feishuReply
	if json.Unmarshal(target, &place) != nil || place.ChannelID == "" || place.ChatID == "" {
		return feishuReply{}, false
	}
	return place, true
}

func reportHasParts(report core.SuperAgentReport) bool {
	written := slices.ContainsFunc(report.Tasks, func(task core.SuperAgentReportTask) bool { return !task.Recorded })
	return report.Summary != "" || written || len(report.Lessons)+len(report.NeedsAttention)+len(report.Other) > 0
}

// fillReport puts the brain's parts into a report, cut to size. The Tickets
// AgentMux recorded stay as tasks of their own unless the brain's tasks name
// them.
func fillReport(report *core.SuperAgentReport, parts routerAction) {
	recorded := report.Tasks
	report.Summary = cutText(parts.Summary, maxReportSummary)
	report.Tasks, report.Lessons, report.NeedsAttention, report.Other = nil, nil, nil, nil
	named := map[string]bool{}
	for _, task := range parts.Tasks {
		task.Title = oneLine(task.Title, maxReportTitle)
		if task.Title == "" || len(report.Tasks) == maxReportTasks {
			continue
		}
		task.Status = reportTaskStatus(task.Status)
		task.Detail, task.Next = cutText(task.Detail, maxReportTaskDetail), cutText(task.Next, maxReportTaskDetail)
		task.TicketIDs, task.Recorded = compactIDs(task.TicketIDs...), false
		for _, id := range task.TicketIDs {
			named[id] = true
		}
		report.Tasks = append(report.Tasks, task)
	}
	for _, task := range recorded {
		if task.Recorded && len(report.Tasks) < maxReportTasks && !slices.ContainsFunc(task.TicketIDs, func(id string) bool { return named[id] }) {
			report.Tasks = append(report.Tasks, task)
		}
	}
	for _, lesson := range parts.Lessons {
		lesson.Title = oneLine(lesson.Title, maxReportTitle)
		if lesson.Title == "" || len(report.Lessons) == maxReportLessons {
			continue
		}
		lesson.ID = fmt.Sprintf("l%d", len(report.Lessons)+1)
		lesson.Kind = lessonKind(lesson.Kind)
		lesson.When, lesson.Why = oneLine(lesson.When, maxLessonLine), oneLine(lesson.Why, maxLessonLine)
		lesson.Detail, lesson.Source = cutText(lesson.Detail, maxLessonDetail), oneLine(lesson.Source, maxReportTitle)
		lesson.File = memoryFileRef(lesson.File)
		lesson.Status = core.SuperAgentLessonProposed
		if lesson.File != "" {
			lesson.Status = core.SuperAgentLessonSaved
		}
		lesson.DecidedBy, lesson.DecidedAt = "", time.Time{}
		report.Lessons = append(report.Lessons, lesson)
	}
	for _, item := range parts.NeedsAttention {
		item.Title = oneLine(item.Title, maxReportTitle)
		if item.Title == "" || len(report.NeedsAttention) == maxReportAttention {
			continue
		}
		item.Who = oneLine(item.Who, maxReportTitle)
		item.Detail, item.Action = cutText(item.Detail, maxAttentionDetail), cutText(item.Action, maxAttentionDetail)
		item.TicketIDs = compactIDs(item.TicketIDs...)
		report.NeedsAttention = append(report.NeedsAttention, item)
	}
	for _, line := range parts.Other {
		if line = cutText(line, maxReportTaskDetail); line != "" && len(report.Other) < maxReportOther {
			report.Other = append(report.Other, line)
		}
	}
}

// cutText is text trimmed and cut to limit, with its line breaks kept.
func cutText(text string, limit int) string {
	text = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text))
	if runes := []rune(text); len(runes) > limit {
		return strings.TrimSpace(string(runes[:limit])) + "…"
	}
	return text
}

// reportTaskStatus reads the status a brain gave a task. An unknown one is
// in progress: a task is only called done when the brain said so.
func reportTaskStatus(status string) string {
	switch strings.ToLower(strings.NewReplacer(" ", "_", "-", "_").Replace(strings.TrimSpace(status))) {
	case "done", "completed", "complete", "finished", "ready":
		return core.SuperAgentReportTaskDone
	case "waiting", "blocked", "pending", "needs_user", "on_hold":
		return core.SuperAgentReportTaskWaiting
	case "failed", "error":
		return core.SuperAgentReportTaskFailed
	case "stopped", "cancelled", "canceled":
		return core.SuperAgentReportTaskStopped
	}
	return core.SuperAgentReportTaskInProgress
}

func lessonKind(kind string) string {
	switch kind = strings.ToLower(strings.TrimSpace(kind)); kind {
	case "rule", "procedure", "preference", "fact":
		return kind
	}
	return "lesson"
}

// memoryFileRef is a memory file as a lesson names it, memory/<name>.md, or
// empty when the brain named anything else.
func memoryFileRef(file string) string {
	name := filepath.Base(strings.TrimSpace(filepath.ToSlash(file)))
	if name == "." || name == "/" || !strings.HasSuffix(name, ".md") || name == memoryIndexFile {
		return ""
	}
	return memoryDirName + "/" + name
}

// reportWords are the words AgentMux itself puts on a report, in the
// language the report is written in.
type reportWords struct {
	report, tasks, lessons, attention, other   string
	done, inProgress, waiting, failed, stopped string
	more, open, toDecide, when, inMemory       string
	confirm, reject, keep, remove              string
	confirmed, rejected, by, wrote             string
	decideInConsole                            string
	kinds                                      map[string]string
}

var reportEnglish = reportWords{
	report: "Daily report", tasks: "Tasks", lessons: "Memory and lessons", attention: "Needs you", other: "Also",
	done: "done", inProgress: "in progress", waiting: "waiting", failed: "failed", stopped: "stopped",
	more: "%d more in AgentMux", open: "Full report in AgentMux", toDecide: "%d to decide", when: "When: ", inMemory: "In memory: %s",
	confirm: "Confirm", reject: "Reject", keep: "Keep", remove: "Remove",
	confirmed: "Confirmed", rejected: "Rejected", by: "by %s", wrote: "saved as %s",
	decideInConsole: "Confirm or reject in AgentMux.",
	kinds:           map[string]string{"rule": "rule", "procedure": "procedure", "preference": "preference", "fact": "fact", "lesson": "lesson"},
}

var reportChinese = reportWords{
	report: "工作日报", tasks: "任务", lessons: "记忆与经验", attention: "需要你处理", other: "其他",
	done: "已完成", inProgress: "进行中", waiting: "等待中", failed: "失败", stopped: "已停止",
	more: "另有 %d 项，见 AgentMux", open: "在 AgentMux 中查看完整日报", toDecide: "%d 项待确认", when: "适用：", inMemory: "已在记忆中：%s",
	confirm: "确认", reject: "拒绝", keep: "保留", remove: "移除",
	confirmed: "已确认", rejected: "已拒绝", by: "%s", wrote: "已保存为 %s",
	decideInConsole: "请在 AgentMux 中确认或拒绝。",
	kinds:           map[string]string{"rule": "规则", "procedure": "流程", "preference": "偏好", "fact": "事实", "lesson": "经验"},
}

// wordsFor picks Chinese for a report written in Chinese.
func wordsFor(report core.SuperAgentReport) reportWords {
	sample := report.Summary
	for _, task := range report.Tasks {
		if !task.Recorded {
			sample += task.Title + task.Detail
		}
	}
	for _, lesson := range report.Lessons {
		sample += lesson.Title
	}
	for _, item := range report.NeedsAttention {
		sample += item.Title
	}
	han, letters := 0, 0
	for _, r := range sample {
		switch {
		case unicode.Is(unicode.Han, r):
			han++
		case unicode.IsLetter(r):
			letters++
		}
	}
	if han > 0 && han*4 >= letters {
		return reportChinese
	}
	return reportEnglish
}

// reportStatusOrder is the order a report counts and lists work in: what is
// finished, then what still moves, then what went wrong.
var reportStatusOrder = []string{core.SuperAgentReportTaskDone, core.SuperAgentReportTaskInProgress, core.SuperAgentReportTaskWaiting, core.SuperAgentReportTaskFailed, core.SuperAgentReportTaskStopped}

func (w reportWords) status(status string) (mark, word string) {
	switch status {
	case core.SuperAgentReportTaskDone:
		return "✅", w.done
	case core.SuperAgentReportTaskWaiting:
		return "⏳", w.waiting
	case core.SuperAgentReportTaskFailed:
		return "❌", w.failed
	case core.SuperAgentReportTaskStopped:
		return "⏹", w.stopped
	}
	return "🔄", w.inProgress
}

// taskStats counts the tasks by status, leaving out a status nothing has.
func (w reportWords) taskStats(tasks []core.SuperAgentReportTask) []core.ChatCardStat {
	counts := map[string]int{}
	for _, task := range tasks {
		counts[task.Status]++
	}
	var stats []core.ChatCardStat
	for _, status := range reportStatusOrder {
		if counts[status] > 0 {
			_, word := w.status(status)
			stats = append(stats, core.ChatCardStat{Value: strconv.Itoa(counts[status]), Label: word})
		}
	}
	return stats
}

// taskCounts is "18 done · 2 waiting".
func (w reportWords) taskCounts(tasks []core.SuperAgentReportTask) string {
	var parts []string
	for _, stat := range w.taskStats(tasks) {
		parts = append(parts, stat.Value+" "+stat.Label)
	}
	return strings.Join(parts, " · ")
}

// shownTasks are the tasks a short report names: what is not done first,
// failures before the rest, then what is done, each up to its limit. left is
// how many it does not name.
func shownTasks(tasks []core.SuperAgentReportTask) (shown []core.SuperAgentReportTask, left int) {
	open, done := 0, 0
	for _, status := range []string{core.SuperAgentReportTaskFailed, core.SuperAgentReportTaskWaiting, core.SuperAgentReportTaskInProgress, core.SuperAgentReportTaskStopped, core.SuperAgentReportTaskDone} {
		for _, task := range tasks {
			switch {
			case task.Status != status:
			case status == core.SuperAgentReportTaskDone && done < cardDoneTasks:
				done++
				shown = append(shown, task)
			case status != core.SuperAgentReportTaskDone && open < cardOpenTasks:
				open++
				shown = append(shown, task)
			}
		}
	}
	return shown, len(tasks) - len(shown)
}

// lessonGist is the line under a lesson's title: when it applies, or the
// start of what it says for a lesson without that.
func (w reportWords) lessonGist(lesson core.SuperAgentReportLesson) string {
	if lesson.When != "" {
		return w.when + oneLine(lesson.When, cardLine)
	}
	return oneLine(lesson.Detail, cardLine)
}

// lessonState says what a person decided about a lesson, in a few words.
func (w reportWords) lessonState(lesson core.SuperAgentReportLesson) string {
	by := ""
	if lesson.DecidedBy != "" {
		by = " " + fmt.Sprintf(w.by, lesson.DecidedBy)
	}
	switch lesson.Status {
	case core.SuperAgentLessonConfirmed:
		return w.confirmed + by
	case core.SuperAgentLessonRejected:
		return w.rejected + by
	case core.SuperAgentLessonSaved:
		return fmt.Sprintf(w.inMemory, lesson.File)
	}
	return ""
}

func lessonOpen(lesson core.SuperAgentReportLesson) bool {
	return lesson.Status == core.SuperAgentLessonProposed || lesson.Status == core.SuperAgentLessonSaved
}

func lessonsOpen(report core.SuperAgentReport) int {
	open := 0
	for _, lesson := range report.Lessons {
		if lessonOpen(lesson) {
			open++
		}
	}
	return open
}

// keptReportZone is the zone a kept report's times are written in.
func (s *Service) keptReportZone(report core.SuperAgentReport) *time.Location {
	if report.Zone != "" {
		if zone, err := time.LoadLocation(report.Zone); err == nil {
			return zone
		}
	}
	return s.now().Location()
}

func (s *Service) reportSpan(report core.SuperAgentReport) string {
	zone := s.keptReportZone(report)
	return report.From.In(zone).Format("01-02 15:04") + " → " + report.To.In(zone).Format("01-02 15:04")
}

// attentionLine is what a person is asked to do: the action, or the start of
// the background when the brain gave none.
func attentionLine(item core.SuperAgentReportAttention) string {
	return oneLine(firstNonEmpty(item.Action, item.Detail), cardLine)
}

// reportText is a report as plain text, for places that show no card. Like
// the card it is short: what needs a person, where the work stands and the
// lessons by name. The Console has the rest.
func reportText(report core.SuperAgentReport, link string) string {
	w := wordsFor(report)
	var b strings.Builder
	b.WriteString(w.report + " · " + strings.TrimPrefix(report.Title, "Daily report ") + "\n")
	if report.Summary != "" {
		b.WriteString(cutText(report.Summary, cardSummary) + "\n")
	}
	if len(report.NeedsAttention) > 0 {
		fmt.Fprintf(&b, "\n%s · %d\n", w.attention, len(report.NeedsAttention))
		for index, item := range report.NeedsAttention {
			if index == cardAttention {
				b.WriteString(fmt.Sprintf(w.more, len(report.NeedsAttention)-cardAttention) + "\n")
				break
			}
			line := fmt.Sprintf("%d. %s", index+1, oneLine(item.Title, cardTitle))
			if item.Who != "" {
				line += " — " + oneLine(item.Who, cardTitle)
			}
			if ask := attentionLine(item); ask != "" {
				line += "\n   " + ask
			}
			b.WriteString(line + "\n")
		}
	}
	if len(report.Tasks) > 0 {
		fmt.Fprintf(&b, "\n%s · %d (%s)\n", w.tasks, len(report.Tasks), w.taskCounts(report.Tasks))
		shown, left := shownTasks(report.Tasks)
		for _, task := range shown {
			mark, _ := w.status(task.Status)
			line := mark + " " + oneLine(task.Title, cardTitle)
			if task.Next != "" && task.Status != core.SuperAgentReportTaskDone {
				line += " — " + oneLine(task.Next, cardLine)
			}
			b.WriteString(line + "\n")
		}
		if left > 0 {
			b.WriteString(fmt.Sprintf(w.more, left) + "\n")
		}
	}
	if len(report.Lessons) > 0 {
		heading := fmt.Sprintf("\n%s · %d", w.lessons, len(report.Lessons))
		if open := lessonsOpen(report); open > 0 {
			heading += " (" + fmt.Sprintf(w.toDecide, open) + ")"
		}
		b.WriteString(heading + "\n")
		for index, lesson := range report.Lessons {
			if index == cardLessons {
				b.WriteString(fmt.Sprintf(w.more, len(report.Lessons)-cardLessons) + "\n")
				break
			}
			line := fmt.Sprintf("%d. %s", index+1, oneLine(lesson.Title, cardTitle))
			if state := w.lessonState(lesson); state != "" {
				line += " (" + state + ")"
			}
			b.WriteString(line + "\n")
		}
		if link != "" && lessonsOpen(report) > 0 {
			b.WriteString(w.decideInConsole + "\n")
		}
	}
	if link != "" {
		b.WriteString("\n" + w.open + ": " + link + "\n")
	}
	return strings.TrimSpace(b.String())
}

// reportCard is a report as a card someone reads in a minute: the summary
// over the counts, what needs a person, the work that is not done and a few
// that is, and each lesson by its rule with its buttons. The Console has the
// details. Lessons can be decided on the card when it went through a Feishu
// message source, whose allowed senders say who may press.
func (s *Service) reportCard(agent core.SuperAgent, report core.SuperAgentReport) core.ChatCard {
	w := wordsFor(report)
	link := s.reportLink(report)
	grey := func(text string) string { return "<font color='grey'>" + text + "</font>" }
	card := core.ChatCard{
		Title: w.report + " · " + agent.Name,
		Tag:   strings.TrimPrefix(report.Title, "Daily report "),
		Tone:  core.ChatCardToneDone,
	}
	if !report.From.Equal(report.To) {
		card.Subtitle = s.reportSpan(report)
	}
	if len(report.NeedsAttention) > 0 || lessonsOpen(report) > 0 {
		card.Tone = core.ChatCardToneAttention
	}
	card.Sections = append(card.Sections, core.ChatCardSection{Markdown: cutText(report.Summary, cardSummary), Stats: w.taskStats(report.Tasks)})

	if len(report.NeedsAttention) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "**%s · %d**\n", w.attention, len(report.NeedsAttention))
		for index, item := range report.NeedsAttention {
			if index == cardAttention {
				b.WriteString(grey(fmt.Sprintf(w.more, len(report.NeedsAttention)-cardAttention)) + "\n")
				break
			}
			line := fmt.Sprintf("**%d. %s**", index+1, cardInline(oneLine(item.Title, cardTitle)))
			if item.Who != "" {
				line += "  " + grey(cardInline(oneLine(item.Who, cardTitle)))
			}
			if ask := attentionLine(item); ask != "" {
				line += "\n" + cardInline(ask)
			}
			b.WriteString(line + "\n")
		}
		card.Sections = append(card.Sections, core.ChatCardSection{Markdown: b.String(), Divider: true})
	}

	if len(report.Tasks) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "**%s · %d**\n", w.tasks, len(report.Tasks))
		shown, left := shownTasks(report.Tasks)
		for _, task := range shown {
			mark, _ := w.status(task.Status)
			line := mark + " " + cardInline(oneLine(task.Title, cardTitle))
			if task.Next != "" && task.Status != core.SuperAgentReportTaskDone {
				line += "  " + grey(cardInline(oneLine(task.Next, cardLine)))
			}
			b.WriteString(line + "\n")
		}
		if left > 0 {
			b.WriteString(grey(fmt.Sprintf(w.more, left)) + "\n")
		}
		card.Sections = append(card.Sections, core.ChatCardSection{Markdown: b.String(), Divider: true})
	}

	if len(report.Lessons) > 0 {
		decide := false
		if report.Card != nil {
			if source := s.agentSource(agent, report.Card.SourceID); source != nil && source.Kind == core.SuperAgentSourceFeishuMessage {
				decide = true
			}
		}
		heading := fmt.Sprintf("**%s · %d**", w.lessons, len(report.Lessons))
		if open := lessonsOpen(report); open > 0 {
			heading += "  " + grey(fmt.Sprintf(w.toDecide, open))
			if !decide {
				heading += "  " + grey(w.decideInConsole)
			}
		}
		card.Sections = append(card.Sections, core.ChatCardSection{Markdown: heading, Divider: true})
		for index, lesson := range report.Lessons {
			if index == cardLessons {
				card.Sections = append(card.Sections, core.ChatCardSection{Markdown: grey(fmt.Sprintf(w.more, len(report.Lessons)-cardLessons))})
				break
			}
			title := cardInline(oneLine(lesson.Title, cardTitle))
			if !lessonOpen(lesson) {
				// A decided lesson shrinks to a line.
				mark := "✅"
				if lesson.Status == core.SuperAgentLessonRejected {
					mark = "🚫"
				}
				card.Sections = append(card.Sections, core.ChatCardSection{Markdown: mark + " " + title + "  " + grey(w.lessonState(lesson))})
				continue
			}
			text := "**" + title + "**  " + grey(w.kinds[lessonKind(lesson.Kind)])
			if gist := w.lessonGist(lesson); gist != "" {
				text += "\n" + grey(cardInline(gist))
			}
			yes, no := w.confirm, w.reject
			if lesson.Status == core.SuperAgentLessonSaved {
				yes, no = w.keep, w.remove
				text += "\n" + grey(w.lessonState(lesson))
			}
			section := core.ChatCardSection{Markdown: text}
			if decide {
				value := func(verdict string) map[string]string {
					return map[string]string{"agent": report.SuperAgentID, "report": report.ID, "lesson": lesson.ID, "verdict": verdict}
				}
				section.Buttons = []core.ChatCardButton{
					{Label: yes, Style: "primary", Action: reportCardAction, Value: value("confirm")},
					{Label: no, Style: "danger", Action: reportCardAction, Value: value("reject")},
				}
			}
			card.Sections = append(card.Sections, section)
		}
	}

	if link != "" {
		card.Sections = append(card.Sections, core.ChatCardSection{Markdown: "[" + w.open + " →](" + link + ")", Divider: true})
	}
	return card
}

var cardInlineBreaks = regexp.MustCompile(`\s+`)

// cardInline is text on one line of a card, without the marks that would
// start or end bold text around it.
func cardInline(text string) string {
	return strings.ReplaceAll(cardInlineBreaks.ReplaceAllString(strings.TrimSpace(text), " "), "**", "")
}

// DecideReportLesson records a person's verdict on a lesson of a report.
// Confirming a lesson that is not in the brain's memory writes it there;
// rejecting one the brain had saved tells the brain to take it out. A lesson
// is decided once.
func (s *Service) DecideReportLesson(ctx context.Context, agentID, reportID, lessonID string, confirm bool, by string) (core.SuperAgentReport, error) {
	agent, err := s.store.GetSuperAgent(ctx, strings.TrimSpace(agentID))
	if err != nil {
		return core.SuperAgentReport{}, err
	}
	if agent == nil {
		return core.SuperAgentReport{}, ErrNotFound
	}
	by = oneLine(by, 80)
	var forget *core.SuperAgentReportLesson
	missing := false
	report, found, err := s.changeReport(ctx, agent.ID, func(report core.SuperAgentReport) bool { return report.ID == strings.TrimSpace(reportID) }, func(report *core.SuperAgentReport) error {
		index := slices.IndexFunc(report.Lessons, func(lesson core.SuperAgentReportLesson) bool { return lesson.ID == strings.TrimSpace(lessonID) })
		if index < 0 {
			missing = true
			return ErrNotFound
		}
		lesson := &report.Lessons[index]
		if !lessonOpen(*lesson) {
			return conflictError(fmt.Sprintf("this lesson was already %s by %s", lesson.Status, firstNonEmpty(lesson.DecidedBy, "someone")))
		}
		switch {
		case confirm && lesson.Status == core.SuperAgentLessonProposed:
			file, err := s.writeLesson(agent.ID, *report, *lesson, by)
			if err != nil {
				return fmt.Errorf("save the lesson to memory: %w", err)
			}
			lesson.File = file
		case !confirm && lesson.Status == core.SuperAgentLessonSaved:
			saved := *lesson
			forget = &saved
		}
		lesson.Status = core.SuperAgentLessonRejected
		if confirm {
			lesson.Status = core.SuperAgentLessonConfirmed
		}
		lesson.DecidedBy, lesson.DecidedAt = by, s.now().UTC()
		return nil
	})
	if err != nil {
		return report, err
	}
	if !found || missing {
		return report, ErrNotFound
	}
	if forget != nil {
		if err := s.insertLessonRejected(ctx, *agent, report, *forget, by); err != nil {
			s.log.Warn("tell the brain a memory was rejected", "super_agent", agent.ID, "err", err)
		}
	}
	s.refreshReportCard(ctx, *agent, report)
	s.notify()
	return report, nil
}

// refreshReportCard redraws a report's card after a decision.
func (s *Service) refreshReportCard(ctx context.Context, agent core.SuperAgent, report core.SuperAgentReport) {
	if s.cards == nil || report.Card == nil || report.Card.MessageID == "" {
		return
	}
	if err := s.cards.UpdateChatCard(ctx, report.Card.ChannelID, report.Card.MessageID, s.reportCard(agent, report)); err != nil && ctx.Err() == nil {
		s.log.Warn("update daily report card", "super_agent", agent.ID, "report", report.ID, "err", err)
	}
}

var lessonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// writeLesson saves a confirmed lesson as a file of its own in the brain's
// memory, with a line in the index, and returns the file as memory/<name>.
func (s *Service) writeLesson(agentID string, report core.SuperAgentReport, lesson core.SuperAgentReportLesson, by string) (string, error) {
	home, err := s.ensureHome(agentID)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, memoryDirName)
	ended := report.To.In(s.keptReportZone(report))
	day := ended.Format("20060102")
	slug := strings.Trim(lessonSlug.ReplaceAllString(strings.ToLower(lesson.Title), "-"), "-")
	if len(slug) > 40 {
		slug = strings.Trim(slug[:40], "-")
	}
	if slug == "" {
		slug = lesson.ID
	}
	name := fmt.Sprintf("lesson-%s-%s.md", day, slug)
	for attempt := 2; ; attempt++ {
		if _, err := os.Stat(filepath.Join(dir, name)); errors.Is(err, os.ErrNotExist) {
			break
		}
		name = fmt.Sprintf("lesson-%s-%s-%d.md", day, slug, attempt)
	}
	title := oneLine(lesson.Title, maxReportTitle)
	today := s.now().Format("2006-01-02")
	// The file reads as the rule: when it applies, what to do, why. Where
	// it came from goes last.
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", title)
	if lesson.When != "" {
		fmt.Fprintf(&b, "\nWhen: %s\n", lesson.When)
	}
	if lesson.Detail != "" {
		b.WriteString("\n" + lesson.Detail + "\n")
	}
	if lesson.Why != "" {
		fmt.Fprintf(&b, "\nWhy: %s\n", lesson.Why)
	}
	fmt.Fprintf(&b, "\nKind: %s.", lessonKind(lesson.Kind))
	if lesson.Source != "" {
		fmt.Fprintf(&b, " Source: %s.", strings.TrimRight(lesson.Source, ".。"))
	}
	fmt.Fprintf(&b, " Confirmed by %s on %s, from the daily report of %s.\n", firstNonEmpty(by, "a person"), today, ended.Format("2006-01-02"))
	if err := writeFileAtomic(filepath.Join(dir, name), []byte(b.String())); err != nil {
		return "", err
	}
	indexPath := filepath.Join(dir, memoryIndexFile)
	index, err := os.ReadFile(indexPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	text := strings.TrimRight(string(index), "\n")
	if text == "" {
		text = strings.TrimRight(memoryStarter, "\n")
	}
	// The index says when to open the file, which is what the brain needs
	// to find it again.
	linkTitle := strings.NewReplacer("[", "(", "]", ")").Replace(title)
	holds := lessonKind(lesson.Kind)
	if lesson.When != "" {
		holds += "; when: " + oneLine(lesson.When, 160)
	}
	text += fmt.Sprintf("\n- [%s](%s) — %s\n", linkTitle, name, holds)
	if err := writeFileAtomic(indexPath, []byte(text)); err != nil {
		return "", err
	}
	return memoryDirName + "/" + name, nil
}

// insertLessonRejected tells the brain, on its report thread, that a person
// rejected a memory it had saved.
func (s *Service) insertLessonRejected(ctx context.Context, agent core.SuperAgent, report core.SuperAgentReport, lesson core.SuperAgentReportLesson, by string) error {
	now := s.now().UTC()
	text := fmt.Sprintf(`%s rejected a memory you saved, which your report %q listed as a lesson:

Title: %s
File: %s

Take it out of that file, or delete the file when it holds nothing else, and bring memory/MEMORY.md up to date. Do not save it again. Take no other action, and leave your reply empty.`,
		firstNonEmpty(by, "A person"), report.Title, lesson.Title, lesson.File)
	trigger := core.SuperAgentTrigger{
		ID: "sat_" + uuid.NewString(), SuperAgentID: agent.ID,
		DedupeKey: "report_feedback:" + report.ID + ":" + lesson.ID, ThreadKey: core.SuperAgentDailyReportThread,
		Actor: "agentmux", ActorName: "AgentMux", Addressed: true, Kind: core.SuperAgentTriggerReportFeedback,
		Title: "Memory rejected", Text: text,
		Disposition: core.SuperAgentDispositionPending, ReceivedAt: now, UpdatedAt: now,
	}
	_, err := s.store.InsertSuperAgentTrigger(ctx, trigger)
	return err
}

// reportCardPress is a pressed button of a report card.
type reportCardPress struct {
	Action  string `json:"agentmux_action"`
	Agent   string `json:"agent"`
	Report  string `json:"report"`
	Lesson  string `json:"lesson"`
	Verdict string `json:"verdict"`
}

// handleReportCard takes a press on a report card: it decides the lesson
// when the person who pressed is an allowed sender of one of the agent's
// Feishu message sources on that channel. It reports whether the press was
// a report card's.
func (s *Service) handleReportCard(ctx context.Context, msg *core.Message) bool {
	if msg.Callback == nil || !strings.Contains(msg.Callback.ActionValue, reportCardAction) {
		return false
	}
	var press reportCardPress
	if json.Unmarshal([]byte(msg.Callback.ActionValue), &press) != nil || press.Action != reportCardAction {
		return false
	}
	agent, err := s.store.GetSuperAgent(ctx, press.Agent)
	if err != nil || agent == nil {
		s.log.Warn("report card for an unknown agent", "super_agent", press.Agent, "err", err)
		return true
	}
	say := func(text string) {
		reply, _ := json.Marshal(feishuReply{ChannelID: msg.ChannelID, ChatID: msg.ChatID, MessageID: msg.InteractionMessageID})
		if s.replies == nil || msg.ChatID == "" {
			return
		}
		source := core.SuperAgentSource{Kind: core.SuperAgentSourceFeishuMessage, Config: map[string]string{"channel_id": msg.ChannelID}}
		if _, err := s.replies.Send(ctx, source, reply, text); err != nil && ctx.Err() == nil {
			s.log.Warn("answer a report card press", "super_agent", agent.ID, "err", err)
		}
	}
	allowed := false
	for _, source := range agent.Sources {
		if source.Enabled && source.Kind == core.SuperAgentSourceFeishuMessage && strings.TrimSpace(source.Config["channel_id"]) == msg.ChannelID && actorAllowed(source, msg.UserID) {
			allowed = true
			break
		}
	}
	if !allowed {
		s.log.Warn("report card pressed by someone who is not an allowed sender", "super_agent", agent.ID, "actor", msg.UserID)
		say("Only people on this agent's allowed senders list can confirm or reject its lessons.")
		return true
	}
	by := firstNonEmpty(msg.UserName, msg.UserID)
	if entry, ok := s.feishuPeople(ctx, msg.ChannelID, msg.ChatID, []string{msg.UserID})[msg.UserID]; ok && entry.name != "" {
		by = entry.name
	}
	if _, err := s.DecideReportLesson(ctx, agent.ID, press.Report, press.Lesson, press.Verdict == "confirm", by); err != nil {
		s.log.Warn("decide a report lesson", "super_agent", agent.ID, "report", press.Report, "lesson", press.Lesson, "err", err)
		switch {
		case errors.Is(err, ErrConflict):
			say(strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + ".")
		case errors.Is(err, ErrNotFound):
			say("AgentMux no longer keeps this report.")
		default:
			say("That could not be recorded: " + oneLine(err.Error(), maxReportLine))
		}
	}
	return true
}
