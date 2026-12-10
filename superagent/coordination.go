package superagent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/workspace"
)

// A Super Agent coordinates work across threads and channels. The router sees
// every open Ticket, the places it can post to and who is there, and wakes up
// whenever a worker finishes a turn. This file builds that view and carries
// out what the router decides to do with it.

const (
	// openTicketWindow keeps finished Tickets in the router's view for a while,
	// so it can still answer questions about them and build on them.
	openTicketWindow = 72 * time.Hour
	maxOpenTickets   = 30
	// maxStoppedTickets bounds the work stopped on other threads that the
	// router is shown.
	maxStoppedTickets = 20
	ticketListLimit   = 200
	// spokenChatLookback is how many recent events are searched for a person
	// writing to the agent in a Feishu chat outside its groups.
	spokenChatLookback = 2000
	// maxReportRunes bounds the worker report quoted in a ticket update. The
	// router reads result.md for the rest.
	maxReportRunes   = 6000
	placesTTL        = 10 * time.Minute
	placesErrorTTL   = 2 * time.Minute
	placesTimeout    = 8 * time.Second
	scopeCheckTTL    = 30 * time.Minute
	maxPeoplePerChat = 40
	ticketProgress   = "progress.md"
	maxProgressBytes = 256 << 10
	outputThrottle   = 20 * time.Second
	// feishuGroupMessages is the scope that delivers group messages that do
	// not mention the bot, such as replies in a ticket's thread.
	feishuGroupMessages = "im:message.group_msg"
)

// ticketView is one Ticket as the router is shown it.
type ticketView struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Status     string   `json:"status"`
	Worker     string   `json:"worker_id"`
	Thread     string   `json:"thread"`
	WaitingFor []string `json:"waiting_for,omitempty"`
	DependsOn  []string `json:"depends_on,omitempty"`
	BaseTicket string   `json:"base_ticket,omitempty"`
	// DoneWhen and ExpectMinutes are what the brain asked for when it
	// accepted the work.
	DoneWhen      []string     `json:"done_when,omitempty"`
	ExpectMinutes int          `json:"expect_minutes,omitempty"`
	Linked        []threadLink `json:"linked_threads,omitempty"`
	// Signals are what supervision noticed that still holds, in act mode.
	Signals []string `json:"signals,omitempty"`
	// Review is the latest review's verdict, and how much rework is left.
	Review string `json:"review,omitempty"`
	// Moved says where AgentMux ran the Ticket instead of where it was
	// accepted, and why.
	Moved string `json:"moved,omitempty"`
	// Holds is the directory the Ticket holds now.
	Holds    string `json:"holds,omitempty"`
	Started  string `json:"started,omitempty"`
	Updated  string `json:"updated"`
	Activity string `json:"last_activity,omitempty"`
	Folder   string `json:"folder,omitempty"`
	// StopReason is why a stopped Ticket was stopped. RepliedTo marks a
	// Ticket the agent's message that this event replies to was about.
	StopReason string `json:"stop_reason,omitempty"`
	RepliedTo  bool   `json:"replied_to,omitempty"`

	// Helpers are the sub-tasks its worker handed to other workers that
	// still run.
	Helpers []string `json:"helpers,omitempty"`
	// Race is the Ticket's place in a race, if it is an attempt of one.
	Race string `json:"race,omitempty"`
}

// stoppedView is work stopped on another thread, as the router is shown it.
type stoppedView struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Thread  string `json:"thread"`
	Stopped string `json:"stopped"`
	Reason  string `json:"reason,omitempty"`
}

type threadLink struct {
	Where string `json:"where"`
	To    string `json:"to"`
}

// placeView is somewhere post can send to, with the people there.
type placeView struct {
	To     string       `json:"to"`
	Kind   string       `json:"kind"`
	Name   string       `json:"name,omitempty"`
	About  string       `json:"about,omitempty"`
	People []personView `json:"people,omitempty"`
}

type personView struct {
	Name   string `json:"name"`
	OpenID string `json:"open_id,omitempty"`
	UserID string `json:"user_id,omitempty"`
}

// Directory resolves the names of a Feishu bot's groups and the people in
// them. FeishuAPI implements it.
type Directory interface {
	Chats(ctx context.Context, channelID string) (FeishuChatList, error)
	Members(ctx context.Context, channelID string, chatIDs []string) (FeishuUserList, error)
}

// feishuPlaces is one channel's groups and members, cached.
type feishuPlaces struct {
	at     time.Time
	err    error
	names  map[string]string
	people map[string][]personView
}

// scopeState is the latest scope check of one channel.
type scopeState struct {
	at          time.Time
	mentionOnly bool
	applyURL    string
}

// activity is the latest thing a running worker did.
// steps counts the tools it called this turn, and tool says what kind the
// latest one was.
type activity struct {
	at    time.Time
	text  string
	steps int
	tool  string
}

// routerView assembles everything the router is shown with an event.
func (s *Service) routerView(ctx context.Context, agent core.SuperAgent, trigger core.SuperAgentTrigger, tickets []core.SuperAgentTicket) routerContext {
	view := routerContext{Memory: s.memoryIndex(agent.ID), Persona: s.personaShown(agent.ID), Machines: s.machineStatuses(ctx, agent), Statuses: s.workerStatuses(ctx, agent)}
	view.Health = s.rosterHealth(ctx, agent, view.Statuses)
	view.Library = libraryFor(agent, s.libraryCatalog(ctx))
	view.WorkerMCP = s.assignableMCPNames(ctx, agent)
	view.Workspaces = s.workspaceViews(ctx, agent)
	view.Tiers = s.rosterTiers(ctx, agent, view.Statuses)
	if agent.AutoWorkers {
		view.LocalTools = s.localTools(agent.WorkerRuntimes)
	}
	names := map[string]string{}
	for _, source := range agent.Sources {
		if !source.Enabled {
			continue
		}
		switch source.Kind {
		case core.SuperAgentSourceFeishuMessage, core.SuperAgentSourceSlackMessage:
			isSlack := source.Kind == core.SuperAgentSourceSlackMessage
			channelID := strings.TrimSpace(source.Config["channel_id"])
			places := s.feishuPlacesFor(ctx, channelID, splitList(source.Config["chat_ids"]))
			chats := splitList(source.Config["chat_ids"])
			if len(chats) == 0 {
				for id := range places.names {
					chats = append(chats, id)
				}
				slices.Sort(chats)
			}
			var groupNames []string
			placeKind := "Feishu group: a new message in the group"
			if isSlack {
				placeKind = "Slack channel: a new message in the channel"
			}
			for _, chatID := range chats {
				name := places.names[chatID]
				names[chatID] = name
				groupNames = append(groupNames, firstNonEmpty(name, chatID))
				people := places.people[chatID]
				if isSlack && len(people) > 0 {
					slackPeople := make([]personView, len(people))
					for index, person := range people {
						slackPeople[index] = personView{Name: person.Name, UserID: firstNonEmpty(person.UserID, person.OpenID)}
					}
					people = slackPeople
				}
				view.Places = append(view.Places, placeView{
					To: "chat:" + chatID, Kind: placeKind, Name: name, People: people,
				})
			}
			if state := s.scopeState(channelID); state.mentionOnly && source.Config["require_mention"] != "false" {
				if isSlack {
					view.Notes = append(view.Notes, fmt.Sprintf("Slack may deliver only messages that @mention you in %s: the bot lacks channels:history or groups:history. When you need an answer in a thread, ask people to @mention you in it.", strings.Join(groupNames, ", ")))
				} else {
					view.Notes = append(view.Notes, fmt.Sprintf("Feishu delivers only messages that @mention you in %s: the bot's app lacks the %s permission. When you need an answer in a thread, ask people to @mention you in it.", strings.Join(groupNames, ", "), feishuGroupMessages))
				}
			}
		case core.SuperAgentSourceGitHub:
			if repo := strings.TrimSpace(source.Config["repo"]); repo != "" {
				view.Places = append(view.Places, placeView{To: "github:" + repo + "#<number>", Kind: "GitHub: a comment on any issue or pull request of " + repo})
			}
		}
	}
	view.Places = append(view.Places, s.mailPlaces(ctx, agent)...)
	view.Where = describeThread(trigger.ThreadKey, trigger.DedupeKey, names)
	view.Asks = s.asksIn(agent.ID, trigger.ThreadKey, names)
	view.Plans = s.pendingPlanViews(ctx, agent.ID, trigger.ThreadKey, names)
	if mode := planApproval(agent, trigger.SourceID); mode != "" {
		trusted := ""
		if requester, _ := s.requester(ctx, agent.ID, trigger); requester != "" {
			trusted = s.trustedTier(ctx, agent.ID, requester)
		}
		card, elsewhere := s.planDelivery(agent, trigger)
		view.PlanNote = planNote(mode, trusted, card, elsewhere)
	}
	view.Timers = s.timerViews(ctx, agent.ID, trigger.ThreadKey)
	view.Recent = s.recentSent(ctx, agent, trigger, names)
	var repliedTickets []string
	if replied := trigger.InReplyTo; replied != nil {
		view.RepliedTo, repliedTickets = repliedView(*replied, trigger.ThreadKey, names), replied.TicketIDs
		note := "This event replies to a message you sent (replying_to in the event). Unless it says otherwise, \"this\", \"it\" or \"这个\" in it mean the work that message was about"
		if len(repliedTickets) > 0 {
			note += ": " + strings.Join(repliedTickets, ", ") + ", marked replied_to in OPEN TICKETS"
		}
		view.Notes = append(view.Notes, note+", not other work in the same chat.")
	}
	if s.statusRequest(ctx, trigger) != "" {
		view.Notes = append(view.Notes, statusNote)
	}
	now := s.now()
	view.Now = now.Format(time.RFC3339) + " (" + now.Weekday().String() + ")"
	shown := 0
	for _, ticket := range newestFirst(tickets) {
		onThread := ticket.ThreadKey == trigger.ThreadKey
		about := slices.Contains(repliedTickets, ticket.ID)
		recent := now.Sub(ticket.UpdatedAt) < openTicketWindow
		stopped := ticket.Status == core.SuperAgentTicketStopped
		if !onThread && !about && stopped {
			if recent && len(view.Stopped) < maxStoppedTickets {
				view.Stopped = append(view.Stopped, stoppedView{
					ID: ticket.ID, Title: ticket.Title, Thread: describeThread(ticket.ThreadKey, "", names),
					Stopped: ago(now, firstTime(ticket.FinishedAt, ticket.UpdatedAt)), Reason: ticket.StopReason,
				})
			}
			continue
		}
		if !about && (shown >= maxOpenTickets || !recent && (!onThread || stopped)) {
			continue
		}
		shown++
		entry := ticketView{
			ID: ticket.ID, Title: ticket.Title, Status: ticket.Status, Worker: ticket.Worker.ID,
			Thread: "this thread", DependsOn: ticket.DependsOn, BaseTicket: ticket.BaseTicket,
			DoneWhen: ticket.DoneWhen, ExpectMinutes: ticket.ExpectMinutes,
			Updated: ago(now, ticket.UpdatedAt), StopReason: ticket.StopReason, RepliedTo: about,
		}
		if !onThread {
			entry.Thread = describeThread(ticket.ThreadKey, "", names)
		}
		if !ticket.StartedAt.IsZero() {
			entry.Started = ago(now, ticket.StartedAt)
		}
		if ticket.Status == core.SuperAgentTicketQueued {
			entry.WaitingFor = s.unmetDependencies(ctx, ticket)
		}
		for _, link := range ticket.Links {
			if link.ThreadKey != trigger.ThreadKey {
				entry.Linked = append(entry.Linked, threadLink{Where: describeThread(link.ThreadKey, "", names), To: link.ThreadKey})
			}
		}
		if ticket.Status == core.SuperAgentTicketRunning {
			if latest, ok := s.latestActivity(ticket.ID); ok {
				entry.Activity = ago(now, latest.at) + ": " + latest.text
			}
		}
		if supervisionMode(agent) == core.SuperAgentSupervisionAct {
			entry.Signals = signalLines(ticket)
		}
		entry.Review = reviewSummary(ticket)
		if holdsWorkspace(ticket) {
			entry.Holds = ticket.Workspace.Dir + " on " + s.machineLabel(ticket.Workspace.HostID)
		}
		if moved := ticket.Placement; moved != nil {
			entry.Moved = fmt.Sprintf("from %s to %s on %s: %s", moved.RequestedWorkerID, moved.WorkerID, firstNonEmpty(moved.Machine, "this machine"), moved.Reason)
		}
		entry.Helpers = helperLines(ticket)
		entry.Race = raceLine(ticket)
		if s.existingTicketDir(ticket) != "" {
			entry.Folder = ticketsDirName + "/" + ticket.ID
		}
		view.Tickets = append(view.Tickets, entry)
	}
	return view
}

// repliedView is the agent's own message an event replies to, as the router
// is shown it.
func repliedView(replied core.SuperAgentRepliedMessage, threadKey string, names map[string]string) map[string]any {
	view := map[string]any{"your_message": replied.Text}
	if replied.ThreadKey != "" && replied.ThreadKey != threadKey {
		view["sent_for"] = describeThread(replied.ThreadKey, "", names)
	}
	if len(replied.TicketIDs) > 0 {
		view["ticket_ids"] = replied.TicketIDs
	}
	return view
}

func firstTime(times ...time.Time) time.Time {
	for _, at := range times {
		if !at.IsZero() {
			return at
		}
	}
	return time.Time{}
}

// spokenFeishuChat finds a Feishu chat outside the agent's groups where a
// person has written to the agent, such as a direct chat with its bot, so the
// agent can write there again. Only recent events count: spokenChatLookback
// of them.
func (s *Service) spokenFeishuChat(ctx context.Context, agent core.SuperAgent, chatID string) (destination, bool) {
	if chatID == "" {
		return destination{}, false
	}
	type chatSourceInfo struct {
		channelID string
		prefix    string
	}
	sources := map[string]chatSourceInfo{}
	for _, source := range agent.Sources {
		if source.Enabled && isChatMessageSource(source.Kind) {
			if channelID := strings.TrimSpace(source.Config["channel_id"]); channelID != "" {
				prefix := "feishu:"
				if source.Kind == core.SuperAgentSourceSlackMessage {
					prefix = "slack:"
				}
				sources[source.ID] = chatSourceInfo{channelID: channelID, prefix: prefix}
			}
		}
	}
	if len(sources) == 0 {
		return destination{}, false
	}
	triggers, err := s.store.ListSuperAgentTriggers(ctx, agent.ID, spokenChatLookback)
	if err != nil {
		return destination{}, false
	}
	for _, trigger := range triggers {
		info, ok := sources[trigger.SourceID]
		if !ok || trigger.Actor == "" || trigger.Actor == "agentmux" {
			continue
		}
		if strings.HasPrefix(trigger.ThreadKey, info.prefix+info.channelID+":"+chatID+":") {
			reply, _ := json.Marshal(feishuReply{ChannelID: info.channelID, ChatID: chatID})
			return destination{sourceID: trigger.SourceID, reply: reply}, true
		}
	}
	return destination{}, false
}

func newestFirst(tickets []core.SuperAgentTicket) []core.SuperAgentTicket {
	sorted := slices.Clone(tickets)
	slices.SortStableFunc(sorted, func(a, b core.SuperAgentTicket) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return sorted
}

func ago(now, at time.Time) string {
	if at.IsZero() {
		return ""
	}
	elapsed := now.Sub(at)
	switch {
	case elapsed < time.Minute:
		return "just now"
	case elapsed < time.Hour:
		return fmt.Sprintf("%dm ago", int(elapsed.Minutes()))
	case elapsed < 48*time.Hour:
		return fmt.Sprintf("%dh%02dm ago", int(elapsed.Hours()), int(elapsed.Minutes())%60)
	default:
		return fmt.Sprintf("%dd ago", int(elapsed.Hours()/24))
	}
}

// describeThread says where a thread is in words people use. messageID, when
// it is the thread's root, marks a new message rather than a reply.
func describeThread(threadKey, messageID string, chatNames map[string]string) string {
	switch {
	case strings.HasPrefix(threadKey, "feishu:"):
		parts := strings.SplitN(strings.TrimPrefix(threadKey, "feishu:"), ":", 3)
		if len(parts) != 3 {
			return threadKey
		}
		group := parts[1]
		if name := chatNames[parts[1]]; name != "" {
			group = strconv.Quote(name)
		}
		if messageID != "" && parts[2] == messageID {
			return "Feishu group " + group + ", a new message"
		}
		return "Feishu group " + group + ", a thread"
	case strings.HasPrefix(threadKey, "slack:"):
		parts := strings.SplitN(strings.TrimPrefix(threadKey, "slack:"), ":", 3)
		if len(parts) != 3 {
			return threadKey
		}
		group := parts[1]
		if name := chatNames[parts[1]]; name != "" {
			group = "#" + name
		}
		if strings.HasPrefix(parts[1], "D") && chatNames[parts[1]] == "" {
			if messageID != "" && parts[2] == messageID {
				return "Slack DM " + group + ", a new message"
			}
			return "Slack DM " + group + ", a thread"
		}
		if messageID != "" && parts[2] == messageID {
			return "Slack channel " + group + ", a new message"
		}
		return "Slack channel " + group + ", a thread"
	case strings.HasPrefix(threadKey, "github:"):
		return "GitHub " + strings.TrimPrefix(threadKey, "github:")
	case strings.HasPrefix(threadKey, "email:"):
		return "an email thread"
	case strings.HasPrefix(threadKey, "feishu_doc:"):
		return "Feishu document " + strings.TrimPrefix(threadKey, "feishu_doc:")
	case strings.HasPrefix(threadKey, "console:"):
		return "the AgentMux Console"
	case strings.HasPrefix(threadKey, mailThreadPrefix):
		return "direct messages with " + strings.TrimPrefix(threadKey, mailThreadPrefix)
	case strings.HasPrefix(threadKey, channelSourcePrefix):
		return "a chat with you on channel " + strings.SplitN(strings.TrimPrefix(threadKey, channelSourcePrefix), ":", 2)[0]
	}
	return threadKey
}

// feishuPlacesFor returns a channel's group names and members, from cache when
// fresh. A failure leaves the router with chat ids only.
func (s *Service) feishuPlacesFor(ctx context.Context, channelID string, chatIDs []string) feishuPlaces {
	if s.directory == nil || channelID == "" {
		return feishuPlaces{}
	}
	key := channelID + "|" + strings.Join(chatIDs, ",")
	s.mu.Lock()
	cached, ok := s.places[key]
	s.mu.Unlock()
	ttl := placesTTL
	if cached.err != nil {
		ttl = placesErrorTTL
	}
	if ok && s.now().Sub(cached.at) < ttl {
		return cached
	}
	lookupCtx, cancel := context.WithTimeout(ctx, placesTimeout)
	defer cancel()
	places := feishuPlaces{at: s.now(), names: map[string]string{}, people: map[string][]personView{}}
	chats, err := s.directory.Chats(lookupCtx, channelID)
	if err == nil {
		for _, chat := range chats.Items {
			places.names[chat.ChatID] = chat.Name
		}
		members := chatIDs
		if len(members) == 0 {
			for id := range places.names {
				members = append(members, id)
			}
		}
		if list, memberErr := s.directory.Members(lookupCtx, channelID, members); memberErr == nil {
			for _, user := range list.Items {
				for _, chatID := range user.ChatIDs {
					if len(places.people[chatID]) < maxPeoplePerChat {
						places.people[chatID] = append(places.people[chatID], personView{Name: user.Name, OpenID: user.OpenID})
					}
				}
			}
		} else {
			s.log.Debug("super agent could not list Feishu group members", "channel", channelID, "err", memberErr)
		}
	} else {
		places.err = err
		s.log.Debug("super agent could not list Feishu groups", "channel", channelID, "err", err)
	}
	s.mu.Lock()
	s.places[key] = places
	s.mu.Unlock()
	return places
}

// checkChatScopes records whether a chat message Source can receive channel/group
// messages that do not mention its bot. Without that scope, replies in a
// ticket's thread silently never arrive, so the Source shows a warning and the
// router is told to ask for mentions.
func (s *Service) checkChatScopes(ctx context.Context, source core.SuperAgentSource) {
	if source.Kind == core.SuperAgentSourceSlackMessage {
		s.checkSlackScopes(ctx, source)
		return
	}
	if s.scopes == nil || source.Kind != core.SuperAgentSourceFeishuMessage || source.Config["require_mention"] == "false" {
		s.recordSourceWarning(source.ID, "")
		return
	}
	channelID := strings.TrimSpace(source.Config["channel_id"])
	s.mu.Lock()
	state, ok := s.scopeChecks[channelID]
	s.mu.Unlock()
	if !ok || s.now().Sub(state.at) >= scopeCheckTTL {
		checkCtx, cancel := context.WithTimeout(ctx, placesTimeout)
		status, err := s.scopes.ScopeStatus(checkCtx, channelID, []string{feishuGroupMessages}, nil)
		cancel()
		if err != nil {
			s.log.Debug("super agent could not check Feishu scopes", "channel", channelID, "err", err)
			return
		}
		state = scopeState{at: s.now(), mentionOnly: len(status.Tenant.Missing)+len(status.Tenant.Pending) > 0, applyURL: status.Tenant.ApplyURL}
		s.mu.Lock()
		s.scopeChecks[channelID] = state
		s.mu.Unlock()
	}
	if !state.mentionOnly {
		s.recordSourceWarning(source.ID, "")
		return
	}
	warning := "Only messages that @mention the bot reach this Super Agent, including replies in a ticket's thread: the bot's Feishu app lacks the " + feishuGroupMessages + " permission. Add it and publish a new app version to receive the rest."
	if state.applyURL != "" {
		warning += " " + state.applyURL
	}
	s.recordSourceWarning(source.ID, warning)
}

func (s *Service) checkSlackScopes(ctx context.Context, source core.SuperAgentSource) {
	if s.slackScopes == nil || source.Config["require_mention"] == "false" {
		s.recordSourceWarning(source.ID, "")
		return
	}
	channelID := strings.TrimSpace(source.Config["channel_id"])
	s.mu.Lock()
	state, ok := s.scopeChecks[channelID]
	s.mu.Unlock()
	if !ok || s.now().Sub(state.at) >= scopeCheckTTL {
		checkCtx, cancel := context.WithTimeout(ctx, placesTimeout)
		status, err := s.slackScopes.ScopeStatus(checkCtx, channelID)
		cancel()
		if err != nil {
			s.log.Debug("super agent could not check Slack scopes", "channel", channelID, "err", err)
			return
		}
		missingHistory := slices.Contains(status.Missing, "channels:history") || slices.Contains(status.Missing, "groups:history")
		state = scopeState{at: s.now(), mentionOnly: missingHistory}
		s.mu.Lock()
		s.scopeChecks[channelID] = state
		s.mu.Unlock()
	}
	if !state.mentionOnly {
		s.recordSourceWarning(source.ID, "")
		return
	}
	s.recordSourceWarning(source.ID, "Slack channel messages that do not @mention the bot may not arrive: grant channels:history and groups:history in your Slack App settings and reinstall the app.")
}

func (s *Service) scopeState(channelID string) scopeState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scopeChecks[channelID]
}

// destination is where a post goes: a Source and its reply address.
type destination struct {
	sourceID string
	reply    []byte
}

// resolveDestination checks a post's "to" against what this Super Agent
// knows: its Tickets and their linked threads, its Feishu groups and its
// GitHub repository. Nothing else can be addressed.
func (s *Service) resolveDestination(ctx context.Context, agent core.SuperAgent, to string, refs map[string]string) (destination, error) {
	to = strings.TrimSpace(to)
	if id, ok := refs[to]; ok {
		to = id
	}
	unknown := fmt.Errorf("cannot post to %q: use a ticket id, a \"to\" value from OPEN TICKETS or PLACES, or github:<owner/repo>#<number>", to)
	switch {
	case strings.HasPrefix(to, "tkt_"):
		ticket, err := s.agentTicket(ctx, agent.ID, to)
		if err != nil {
			return destination{}, err
		}
		if len(ticket.Reply) == 0 {
			return destination{}, fmt.Errorf("ticket %s came from the Console, which has no thread to post to", to)
		}
		return destination{sourceID: ticket.SourceID, reply: ticket.Reply}, nil
	case strings.HasPrefix(to, "chat:"):
		chatID := strings.TrimPrefix(to, "chat:")
		for _, source := range agent.Sources {
			if !source.Enabled || !isChatMessageSource(source.Kind) {
				continue
			}
			channelID := strings.TrimSpace(source.Config["channel_id"])
			chats := splitList(source.Config["chat_ids"])
			allowed := slices.Contains(chats, chatID)
			if len(chats) == 0 {
				_, allowed = s.feishuPlacesFor(ctx, channelID, nil).names[chatID]
			}
			if allowed {
				reply, _ := json.Marshal(feishuReply{ChannelID: channelID, ChatID: chatID})
				return destination{sourceID: source.ID, reply: reply}, nil
			}
		}
		if found, ok := s.spokenFeishuChat(ctx, agent, chatID); ok {
			return found, nil
		}
		return destination{}, fmt.Errorf("cannot post to %q: it is not one of this Super Agent's chats, nor a chat where someone has written to it", to)
	case strings.HasPrefix(to, core.MailPartyAgent+":") || strings.HasPrefix(to, core.MailPartyPerson+":"):
		return s.mailDestination(ctx, agent, to)
	case strings.HasPrefix(to, "github:"):
		if known, ok := s.knownThread(ctx, agent.ID, to); ok {
			return known, nil
		}
		repo, number, found := strings.Cut(strings.TrimPrefix(to, "github:"), "#")
		n, err := strconv.Atoi(number)
		if !found || err != nil || n <= 0 || !strings.Contains(repo, "/") {
			return destination{}, unknown
		}
		for _, source := range agent.Sources {
			if !source.Enabled || source.Kind != core.SuperAgentSourceGitHub {
				continue
			}
			if want := strings.TrimSpace(source.Config["repo"]); want == "" || strings.EqualFold(want, repo) {
				reply, _ := json.Marshal(githubReply{Repo: repo, Number: n})
				return destination{sourceID: source.ID, reply: reply}, nil
			}
		}
		return destination{}, fmt.Errorf("cannot post to %q: no GitHub trigger of this Super Agent covers %s", to, repo)
	}
	if known, ok := s.knownThread(ctx, agent.ID, to); ok {
		return known, nil
	}
	return destination{}, unknown
}

// knownThread finds the latest reply address of a thread one of this Super
// Agent's Tickets lives on or is linked to, or that waits on an ask.
func (s *Service) knownThread(ctx context.Context, agentID, threadKey string) (destination, bool) {
	tickets, err := s.store.ListSuperAgentTickets(ctx, agentID, ticketListLimit)
	if err != nil {
		return s.askedFrom(agentID, threadKey)
	}
	for _, ticket := range newestFirst(tickets) {
		if strings.EqualFold(ticket.ThreadKey, threadKey) && len(ticket.Reply) > 0 {
			return destination{sourceID: ticket.SourceID, reply: ticket.Reply}, true
		}
		for _, link := range ticket.Links {
			if strings.EqualFold(link.ThreadKey, threadKey) && len(link.Reply) > 0 {
				return destination{sourceID: link.SourceID, reply: link.Reply}, true
			}
		}
	}
	return s.askedFrom(agentID, threadKey)
}

// agentTicket loads a Ticket and checks that it belongs to this Super Agent.
func (s *Service) agentTicket(ctx context.Context, agentID, id string) (*core.SuperAgentTicket, error) {
	ticket, err := s.store.GetSuperAgentTicket(ctx, id)
	if err != nil {
		return nil, err
	}
	if ticket == nil || ticket.SuperAgentID != agentID {
		return nil, fmt.Errorf("ticket %q is not one of this Super Agent's tickets", id)
	}
	return ticket, nil
}

// unmetDependencies lists the Tickets a queued Ticket still waits for.
func (s *Service) unmetDependencies(ctx context.Context, ticket core.SuperAgentTicket) []string {
	var waiting []string
	for _, id := range ticket.DependsOn {
		dependency, err := s.store.GetSuperAgentTicket(ctx, id)
		if err != nil || dependency == nil || dependency.Status != core.SuperAgentTicketReady {
			waiting = append(waiting, id)
		}
	}
	return waiting
}

// unblockedBy lists the Tickets that waited for this one and now have all
// they need, including any that already started.
func (s *Service) unblockedBy(ctx context.Context, ticketID string) []string {
	waiting, err := s.store.ListSuperAgentTicketsByStatus(ctx, core.SuperAgentTicketQueued, core.SuperAgentTicketRunning)
	if err != nil {
		return nil
	}
	var out []string
	for _, ticket := range waiting {
		if slices.Contains(ticket.DependsOn, ticketID) && len(s.unmetDependencies(ctx, ticket)) == 0 {
			out = append(out, ticket.ID)
		}
	}
	return out
}

// baseCommit is the commit a Ticket's new worktree starts from: the latest
// commit in its base Ticket's work/.
func (s *Service) baseCommit(ctx context.Context, ticket core.SuperAgentTicket) string {
	// Every attempt of a race starts from the commit pinned when it opened.
	if ticket.Race != nil && ticket.Race.BaseCommit != "" {
		return ticket.Race.BaseCommit
	}
	if ticket.BaseTicket == "" {
		return ""
	}
	base, err := s.store.GetSuperAgentTicket(ctx, ticket.BaseTicket)
	if err != nil || base == nil {
		return ""
	}
	dir := s.existingTicketDir(*base)
	if dir == "" {
		return ""
	}
	work := filepath.Join(dir, ticketWorkDir)
	output, err := exec.CommandContext(ctx, "git", "-C", work, "rev-parse", "HEAD").Output()
	if err != nil {
		// The base Ticket's worktree was removed after it finished; its
		// branch still holds the commit.
		if note, ok := workspace.ReadRemovedWorktree(work); ok && note.Commit != "" {
			return note.Commit
		}
		s.log.Warn("super agent could not read base ticket's commit", "ticket", ticket.ID, "base", base.ID, "err", err)
		return ""
	}
	return strings.TrimSpace(string(output))
}

// ticketBackground tells a new worker about the Tickets it builds on.
func (s *Service) ticketBackground(ctx context.Context, agentID string, dependsOn []string, base string) []string {
	home, err := s.homeDir(agentID)
	if err != nil {
		return nil
	}
	var lines []string
	if len(dependsOn) > 0 {
		var refs []string
		for _, id := range dependsOn {
			label := id
			if ticket, err := s.store.GetSuperAgentTicket(ctx, id); err == nil && ticket != nil {
				label = fmt.Sprintf("%q (%s)", ticket.Title, filepath.Join(home, ticketsDirName, id, ticketResultFile))
			}
			refs = append(refs, label)
		}
		lines = append(lines, "This ticket starts after "+strings.Join(refs, ", ")+" finished. Read their results before you start.")
	}
	if base != "" {
		lines = append(lines, "Your working directory starts from the last commit of ticket "+base+", so its changes are already there. Build on them; don't redo them.")
	}
	return lines
}

// wakeRouter tells the router a Ticket's worker finished a turn, on the
// Ticket's thread, so it can tell people and move dependent work along.
func (s *Service) wakeRouter(ctx context.Context, agent core.SuperAgent, ticket core.SuperAgentTicket, replyTo []byte, report string, failed bool, review string) error {
	var text strings.Builder
	if failed {
		fmt.Fprintf(&text, "Ticket %s %q failed: %s\n", ticket.ID, ticket.Title, report)
	} else {
		fmt.Fprintf(&text, "Ticket %s %q finished a turn and is ready.\n", ticket.ID, ticket.Title)
	}
	if unblocked := s.unblockedBy(ctx, ticket.ID); len(unblocked) > 0 {
		fmt.Fprintf(&text, "AgentMux is now starting %s, which waited for it.\n", strings.Join(unblocked, ", "))
	}
	if len(ticket.Links) > 0 {
		var where []string
		for _, link := range ticket.Links {
			where = append(where, link.ThreadKey)
		}
		fmt.Fprintf(&text, "Other threads that care about it (post \"to\" these): %s\n", strings.Join(where, ", "))
	}
	if !failed {
		fmt.Fprintf(&text, "\nWorker's report:\n%s\n", truncateRunes(strings.TrimSpace(report), maxReportRunes))
		if review != "" {
			fmt.Fprintf(&text, "\n%s\n", review)
		}
		if len(ticket.DoneWhen) > 0 {
			fmt.Fprintf(&text, "\nCheck the report against its done_when, and its files where you can, then answer with a review action. Rework rounds used: %d of %d.\n", ticket.ReworkRounds, maxReworkRounds)
		}
	}
	return s.insertAgentMuxEvent(ctx, agent, ticket, core.SuperAgentTriggerTicketUpdate, "Ticket update: "+ticket.Title, text.String(), replyTo, "ticket:"+ticket.ID+":"+uuid.NewString())
}

// insertAgentMuxEvent stores an event from AgentMux itself about a Ticket, on
// the Ticket's thread, for the router to take like any other.
func (s *Service) insertAgentMuxEvent(ctx context.Context, agent core.SuperAgent, ticket core.SuperAgentTicket, kind, title, text string, replyTo []byte, dedupeKey string) error {
	now := s.now().UTC()
	trigger := core.SuperAgentTrigger{
		ID: "sat_" + uuid.NewString(), SuperAgentID: agent.ID, SourceID: ticket.SourceID, SourceKind: ticket.SourceKind,
		DedupeKey: dedupeKey, ThreadKey: ticket.ThreadKey,
		Actor: "agentmux", ActorName: "AgentMux", Addressed: true, Kind: kind,
		TicketID: ticket.ID, SubjectTicketID: ticket.ID, Title: title, Text: text, Reply: replyTo,
		Disposition: core.SuperAgentDispositionPending, ReceivedAt: now, UpdatedAt: now,
	}
	if _, err := s.store.InsertSuperAgentTrigger(ctx, trigger); err != nil {
		return err
	}
	s.notify()
	return nil
}

// relayReport is what people get when the router cannot tell them about a
// finished turn itself: the worker's own words.
func (s *Service) relayReport(ctx context.Context, agent core.SuperAgent, trigger core.SuperAgentTrigger) {
	ticket, err := s.store.GetSuperAgentTicket(ctx, trigger.TicketID)
	if err != nil || ticket == nil {
		return
	}
	text := ticket.Output
	if ticket.Status == core.SuperAgentTicketFailed {
		text = fmt.Sprintf("I could not finish “%s”: %s", ticket.Title, ticket.Error)
	}
	if _, err := s.deliver(ctx, agent, ticket.SourceID, trigger.Reply, text, ticketReportDelivery(*ticket)); err != nil {
		_ = s.mutateTicket(ctx, ticket.ID, func(current *core.SuperAgentTicket) error {
			current.ReplyError = err.Error()
			return nil
		})
	}
}

// workerSteerer is a WorkerRunner that can add input to a running turn.
type workerSteerer interface {
	Steer(ctx context.Context, worker core.SuperAgentWorker, conversationID, text string) error
}

// steer delivers text to a running Ticket's current turn, when its worker's
// framework allows it.
func (s *Service) steer(ctx context.Context, ticket core.SuperAgentTicket, text string) error {
	steerer, ok := s.workers.(workerSteerer)
	if !ok {
		return core.ErrSteerUnsupported
	}
	steerCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return steerer.Steer(steerCtx, ticket.Worker, ticket.ConversationID, text)
}

// progressRecorder writes what a worker does during a turn to progress.md,
// so the router can say how work is going while it runs.
func (s *Service) progressRecorder(ticket core.SuperAgentTicket) func(core.InvocationStreamEvent) {
	seen := map[string]bool{}
	var lastOutput time.Time
	var steps int
	var tool string
	return func(event core.InvocationStreamEvent) {
		var line string
		switch {
		case event.ToolName != "" && event.ToolCallID != "" && !seen[event.ToolCallID]:
			seen[event.ToolCallID] = true
			steps++
			tool = toolKind(event.ToolName)
			line = event.ToolName
			if input := oneLine(event.ToolInput, 160); input != "" {
				line += ": " + input
			}
		case event.Type == string(core.EventOutput) && !event.Final && strings.TrimSpace(event.Text) != "":
			if s.now().Sub(lastOutput) < outputThrottle {
				return
			}
			lastOutput = s.now()
			line = "said: " + oneLine(event.Text, 200)
		default:
			return
		}
		at := s.now().UTC()
		s.mu.Lock()
		s.activities[ticket.ID] = activity{at: at, text: line, steps: steps, tool: tool}
		s.mu.Unlock()
		s.appendProgress(ticket, fmt.Sprintf("- %s %s\n", at.Format("15:04:05"), line))
	}
}

func (s *Service) latestActivity(ticketID string) (activity, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	latest, ok := s.activities[ticketID]
	return latest, ok
}

func (s *Service) appendProgress(ticket core.SuperAgentTicket, line string) {
	dir := s.existingTicketDir(ticket)
	if dir == "" {
		return
	}
	path := filepath.Join(dir, ticketProgress)
	if info, err := os.Stat(path); err == nil && info.Size() > maxProgressBytes {
		_ = os.Rename(path, filepath.Join(dir, "progress.old.md"))
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	_, _ = file.WriteString(line)
	_ = file.Close()
}

// oneLine shortens text to one line of at most limit runes.
func oneLine(text string, limit int) string {
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == '\r' }), " ")
	text = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text))
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return text
}
