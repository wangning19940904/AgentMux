package core

import (
	"encoding/json"
	"time"
)

// Super Agent source kinds. Each kind is one reusable event stream; a
// SuperAgentSource is one configuration of a kind.
const (
	SuperAgentSourceFeishuMessage = "feishu_message"
	SuperAgentSourceFeishuDoc     = "feishu_doc"
	SuperAgentSourceSlackMessage  = "slack_message"
	SuperAgentSourceEmail         = "email"
	SuperAgentSourceGitHub        = "github_webhook"
	// SuperAgentSourceCallback is an address any system can post a request to,
	// such as a script that watches a tracker the agent has no Source for.
	SuperAgentSourceCallback = "callback"
	// SuperAgentSourceChannel is a channel bound to the agent's brain
	// (channels.agent_id). It is derived from the binding, never stored: the
	// channel engine runs the brain's turn, and the channel's own reply scope,
	// not an allowed list, decides who reaches it.
	SuperAgentSourceChannel = "channel"
)

// Trigger dispositions record what happened to each stored event.
const (
	SuperAgentDispositionPending  = "pending"
	SuperAgentDispositionFiltered = "filtered"
	SuperAgentDispositionFollowUp = "follow_up"
	SuperAgentDispositionAccepted = "accepted"
	SuperAgentDispositionIgnored  = "ignored"
	SuperAgentDispositionAnswered = "answered"
	SuperAgentDispositionStopped  = "stopped"
	SuperAgentDispositionFailed   = "failed"
	// SuperAgentDispositionBatched is an event answered together with an
	// earlier one from the same trigger, in that event's turn and thread.
	SuperAgentDispositionBatched = "batched"
)

// SuperAgentTriggerTicketUpdate tells the router that a Ticket's worker
// finished a turn, so it can report it, start dependent work or ask someone
// for a decision. An event from a Source has no kind.
const SuperAgentTriggerTicketUpdate = "ticket_update"

// SuperAgentTriggerTimer tells the router that a timer it set is due. Like a
// ticket update it comes from AgentMux, on the thread the timer was set on.
const SuperAgentTriggerTimer = "timer"

// SuperAgentTriggerSupervision tells the router what AgentMux noticed about
// its open Tickets from its own records, such as a Ticket that stopped making
// progress. Like a ticket update it comes from AgentMux, on the Tickets' thread.
const SuperAgentTriggerSupervision = "supervision"

// SuperAgentTriggerPlan tells the brain that a person approved or declined a
// plan it proposed. Like a ticket update it comes from AgentMux, on the
// thread the plan was proposed on.
const SuperAgentTriggerPlan = "plan"

// SuperAgentTriggerDailyReport asks the brain to write its daily report from
// the facts AgentMux gathered about the day. It comes from AgentMux, on the
// agent's own report thread, and its answer goes to the report's place.
const SuperAgentTriggerDailyReport = "daily_report"

// SuperAgentTriggerWorkerAsk tells the brain that a Ticket's worker asked it
// a question in the middle of its turn and waits for the answer. It comes from
// AgentMux, on the Ticket's thread, and the brain's reply goes to the worker,
// not to the thread.
const SuperAgentTriggerWorkerAsk = "worker_ask"

// SuperAgentDailyReportThread is the thread every daily report of an agent
// is written on, so the brain sees its earlier reports there.
const SuperAgentDailyReportThread = "report:daily"

// Supervision modes say what AgentMux does with the signals it derives from
// an agent's open Tickets. Empty is observe.
const (
	SuperAgentSupervisionObserve = "observe"
	SuperAgentSupervisionAct     = "act"
	SuperAgentSupervisionOff     = "off"
)

// Supervision signal kinds.
const (
	// SuperAgentSignalStalled is a running Ticket whose worker has shown no
	// progress for longer than its limit.
	SuperAgentSignalStalled = "stalled"
	// SuperAgentSignalOrphaned is a Ticket marked running that nothing runs,
	// or whose worker's machine cannot be reached.
	SuperAgentSignalOrphaned = "orphaned"
)

// Review verdicts: the brain's judgement of a Ticket after its worker
// finished a turn.
const (
	SuperAgentReviewAccepted  = "accepted"
	SuperAgentReviewRework    = "rework"
	SuperAgentReviewNeedsUser = "needs_user"
)

// Progress styles: how a Feishu request shows the work it started.
const (
	SuperAgentProgressText     = "text"
	SuperAgentProgressCard     = "card"
	SuperAgentProgressReaction = "reaction"
	SuperAgentProgressOff      = "off"
)

// SuperAgentProgress is what AgentMux shows in a Feishu thread about the
// Tickets one request started: a status reaction on the person's message and,
// unless Style is reaction, a message of its own it edits as the work moves.
// Edits count the edits of that message, since Feishu limits how often a text
// message can be edited.
type SuperAgentProgress struct {
	Style     string `json:"style"`
	ChannelID string `json:"channel_id"`
	ChatID    string `json:"chat_id"`
	// RequestID is the person's message, which carries the reaction.
	RequestID string `json:"request_id"`
	// ThreadID is the thread root when outbound replies must target a parent
	// message distinct from RequestID (for example Slack thread replies).
	ThreadID   string `json:"thread_id,omitempty"`
	Reaction   string `json:"reaction,omitempty"`
	ReactionID string `json:"reaction_id,omitempty"`
	// MessageID is the status message; Header the agent's reply it opens with.
	MessageID string    `json:"message_id,omitempty"`
	Header    string    `json:"header,omitempty"`
	Shown     string    `json:"shown,omitempty"`
	ShownAt   time.Time `json:"shown_at,omitzero"`
	Edits     int       `json:"edits,omitempty"`
	// Failures counts edits in a row that Feishu refused. Frozen is set once
	// the message cannot be edited any more; the reaction still follows the
	// work.
	Failures int  `json:"failures,omitempty"`
	Frozen   bool `json:"frozen,omitempty"`
	// Phase is the state last shown: working, stalled, done, failed or
	// stopped.
	Phase string `json:"phase,omitempty"`
	// Final is set once the status shows the work ended. A Ticket that runs
	// again opens it again.
	Final bool `json:"final,omitempty"`
	// Notes are the latest things the agent said about the request while its
	// work was still under way, oldest first. They are shown in the status
	// message instead of being sent. NotePending is set until the message
	// shows the newest one.
	Notes       []SuperAgentProgressNote `json:"notes,omitempty"`
	NotePending bool                     `json:"note_pending,omitempty"`
	// Moved counts how often the status moved to a new message because the
	// old one could not be edited any more.
	Moved int `json:"moved,omitempty"`
}

// SuperAgentProgressNote is one thing the agent said about a request whose
// work was still under way.
type SuperAgentProgressNote struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// SuperAgentTimerFollowUp is a one-off wake-up the router set for itself.
const SuperAgentTimerFollowUp = "follow_up"

// Timer states. A follow-up is done once it has fired.
const (
	SuperAgentTimerActive    = "active"
	SuperAgentTimerDone      = "done"
	SuperAgentTimerCancelled = "cancelled"
)

// Ticket states. A Ticket defines its own state instead of following the
// worker session: a follow-up can resume a ready Ticket on the same worker.
const (
	SuperAgentTicketQueued  = "queued"
	SuperAgentTicketRunning = "running"
	SuperAgentTicketReady   = "ready"
	SuperAgentTicketFailed  = "failed"
	SuperAgentTicketStopped = "stopped"
)

// SuperAgent is an agent: AgentMux has one kind. It has an identity, a home
// with memory and Tickets, a brain and the sources and worker policy around
// it. The brain is the Agent instance RouterAgentID names: its framework,
// model, approval mode and directory. An agent created through the Console or
// the agent-instances API shares its id with its brain, so channel bindings,
// grants and invocations that name the id reach the brain. The brain answers
// directly when it can and starts workers, as Tickets, when it cannot.
type SuperAgent struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Avatar is the agent's portrait: "preset:<id>" for one of the Console's
	// built-in portraits, or a small image as a data: URL. Empty shows the
	// portrait of the bot it answers through.
	Avatar string `json:"avatar,omitempty"`
	// RouterRuntime names an installed framework to route with. The host then
	// creates the router Agent, and RouterAgentID records which one it is.
	RouterRuntime string `json:"router_runtime,omitempty"`
	RouterAgentID string `json:"router_agent_id"`
	RouterPrompt  string `json:"router_prompt,omitempty"`
	// Prompts are the operator's own text for built-in prompt parts, by part
	// id. A part without one follows the built-in default.
	Prompts        map[string]SuperAgentPrompt `json:"prompts,omitempty"`
	MaxConcurrency int                         `json:"max_concurrency"`
	Workers        []SuperAgentWorker          `json:"workers"`
	// AutoWorkers lets the router launch a worker for a Ticket when none on the
	// roster suits it. WorkerRuntimes are the frameworks it may launch one with,
	// and default to the router's. AutoWorkerDir and AutoWorkerApprovalMode are
	// the operator's limits for those workers; a router decision cannot set them.
	AutoWorkers            bool     `json:"auto_workers,omitempty"`
	WorkerRuntimes         []string `json:"worker_runtimes,omitempty"`
	AutoWorkerDir          string   `json:"auto_worker_dir,omitempty"`
	AutoWorkerApprovalMode string   `json:"auto_worker_approval_mode,omitempty"`
	// WorkerMachines are the directories the router may launch a worker in
	// besides this machine's default one: paths on this machine, and paths on
	// other machines. Like the rest of the auto worker settings they are the
	// operator's: a router decision picks among them and cannot add one.
	WorkerMachines []SuperAgentMachine `json:"worker_machines,omitempty"`
	// WorkerProfiles are the operator's model settings for auto workers of
	// one framework, such as a strong model at high effort for hard work and
	// a small one at low effort for simple work. Each adds roster entries
	// auto:<framework>/<profile> wherever that framework's auto workers can
	// run, so the router matches the profile to the work. A decision picks
	// among them and cannot set a model or effort itself.
	WorkerProfiles []SuperAgentWorkerProfile `json:"worker_profiles,omitempty"`
	// ReviewRuntime names a framework whose fresh worker reviews the change
	// of a local worker in a git worktree after each finished turn, before the
	// brain hears about it. Empty turns independent review off.
	ReviewRuntime string `json:"review_runtime,omitempty"`
	// PlanApproval says when work needs the requester's approval before it
	// starts: off (empty, accept starts at once), always, above_low or
	// above_medium (work of a higher cost tier needs a plan). A Source's
	// "plan_approval" setting overrides it for the work its events start.
	PlanApproval string `json:"plan_approval,omitempty"`

	// Supervision is observe (empty), act or off: whether AgentMux records
	// the signals it derives from open Tickets, and whether it also wakes the
	// brain with them.
	Supervision string `json:"supervision,omitempty"`
	// Progress is how a Feishu request shows the work it started while that
	// work runs: text (empty), card, reaction or off. Text and card keep a
	// status reaction on the person's message and edit the agent's reply in
	// place; reaction keeps only the reaction.
	Progress  string             `json:"progress,omitempty"`
	Sources   []SuperAgentSource `json:"sources"`
	Enabled   bool               `json:"enabled"`
	CreatedAt time.Time          `json:"created_at"`
	UpdatedAt time.Time          `json:"updated_at"`

	// Dispatch lets a Ticket's worker hand sub-tasks to other workers on the
	// roster and read their results, within the host's limits. Off by default.
	Dispatch bool `json:"dispatch,omitempty"`

	// A2A publishes the agent over the A2A protocol at its card's address on
	// the hub's network listener (core/a2a.go). The hub generates the address
	// and the A2A Agent Card; callers need a key the owner issued.
	A2A bool `json:"a2a,omitempty"`

	// DailyReport has the brain write a short report of the day once a day.
	// Nil or not enabled sends none.
	DailyReport *SuperAgentDailyReport `json:"daily_report,omitempty"`

	// Delivery holds the rules for messages the agent sends without a person
	// asking in that turn. The zero value sends every message at once.
	Delivery SuperAgentDelivery `json:"delivery,omitzero"`

	// MemoryOwners are the people whose turns teach the brain's memory
	// without a provenance tag, in the triggers' own identities (a Feishu
	// open_id, a Slack user id, a GitHub login, an email address). Requests
	// sent from the Console are always the owner's.
	MemoryOwners []string `json:"memory_owners,omitempty"`

	// SharedMemory is empty (on) or "off": whether the brain is shown the
	// shared library's memory topics and may give them to a worker. The
	// library's instructions and skills reach the agent either way.
	SharedMemory string `json:"shared_memory,omitempty"`
	// MemoryForgetting is how the brain's memory forgets: a topic it has
	// not opened or changed for a while leaves the index shown with every
	// event and waits in memory/cold/. Nil forgets at the default pace and
	// deletes nothing.
	MemoryForgetting *SuperAgentMemoryForgetting `json:"memory_forgetting,omitempty"`
}

// SuperAgentMemoryForgetting sets the pace at which a brain's memory forgets.
type SuperAgentMemoryForgetting struct {
	// Disabled keeps every topic in the index however long it goes unused.
	// Topics already cold stay cold until the brain opens them.
	Disabled bool `json:"disabled,omitempty"`
	// CoolAfterDays is how long a topic may go unopened and unchanged before
	// it moves to cold storage. Zero is 30. The brain must also have worked
	// on a third as many days in that time.
	CoolAfterDays int `json:"cool_after_days,omitempty"`
	// DeleteAfterDays is how long a cold topic may go unopened before it is
	// deleted, counted from when it went cold. Zero never deletes. A deleted
	// topic's last version stays in the memory history for its lifetime.
	DeleteAfterDays int `json:"delete_after_days,omitempty"`
}

// SuperAgentDailyReport is when an agent writes its daily report and where it
// goes. The report covers the time since the previous one.
type SuperAgentDailyReport struct {
	Enabled bool `json:"enabled"`
	// At is the local time of day, "HH:MM". Empty is 09:00.
	At string `json:"at,omitempty"`
	// Timezone is an IANA zone such as "Asia/Shanghai". Empty is the
	// daemon's zone.
	Timezone string `json:"timezone,omitempty"`
	// To is the place the report is sent, as a post's "to" names it: chat:<id>
	// for a Feishu group, person:<login> or agent:<id> for a direct message,
	// or github:<owner/repo>#<number>. Empty keeps the report in the agent's
	// activity only.
	To string `json:"to,omitempty"`
	// Always sends a report on a day with nothing to say. By default such a
	// day is skipped.
	Always bool `json:"always,omitempty"`
}

// SuperAgentDelivery are an agent's rules for messages it sends on its own:
// Ticket reports, follow-ups, supervision and replies to events no person
// addressed to it. A reply to a person's message is never held. Each rule is
// off at its zero value. See docs/architecture/agent-notification-rules.md.
type SuperAgentDelivery struct {
	// QuietStart and QuietEnd are "HH:MM" in TimeZone; both empty turns quiet
	// hours off. A window whose start is after its end crosses midnight.
	QuietStart string `json:"quiet_start,omitempty"`
	QuietEnd   string `json:"quiet_end,omitempty"`
	// TimeZone is an IANA name such as Asia/Shanghai; empty is this machine's.
	TimeZone string `json:"time_zone,omitempty"`
	// DailyCap is how many such messages one chat or recipient gets per day
	// in TimeZone; 0 is no cap.
	DailyCap int `json:"daily_cap,omitempty"`
	// QuietChatMinutes holds a message until its chat has been quiet this
	// long; 0 sends at once.
	QuietChatMinutes int `json:"quiet_chat_minutes,omitempty"`
	// Held is what happens to messages held back by quiet hours or the cap:
	// queue (empty) sends them when the window opens, digest folds them into
	// one message per chat then.
	Held string `json:"held,omitempty"`
	// OncePerDay sends at most one message per day about one item in one
	// state to one chat, such as one Ticket's stalled signal.
	OncePerDay bool `json:"once_per_day,omitempty"`
}

// Delivery held modes (SuperAgentDelivery.Held). Queue is empty.
const (
	SuperAgentHeldQueue  = "queue"
	SuperAgentHeldDigest = "digest"
)

// Active reports whether any rule is on.
func (d SuperAgentDelivery) Active() bool {
	return d.QuietStart != "" || d.DailyCap > 0 || d.QuietChatMinutes > 0 || d.OncePerDay
}

// SuperAgentPrompt is an operator's text for one built-in prompt part. Base
// names the version of the default it was written against, so the Console can
// say when the default has changed since.
type SuperAgentPrompt struct {
	Text string `json:"text"`
	Base string `json:"base,omitempty"`
}

// SuperAgentWorker is one Agent the router may assign work to. An empty HostID
// is this daemon; otherwise it names a remote host reached over its SSH tunnel.
type SuperAgentWorker struct {
	ID           string `json:"id"`
	Label        string `json:"label,omitempty"`
	HostID       string `json:"host_id,omitempty"`
	AgentID      string `json:"agent_id"`
	Capabilities string `json:"capabilities,omitempty"`
	// CostTier overrides the tier derived from the worker's framework and
	// model: low, medium or high.
	CostTier string `json:"cost_tier,omitempty"`
}

// SuperAgentMachine is a directory an agent may launch workers in. An empty
// HostID is this machine; otherwise it names a device linked to this hub or an
// SSH host. Dir is a directory on that machine and Capabilities tells the
// router what it is good for. An empty Dir, allowed only on another machine,
// gives the workers a directory of their own there. ID names the entry on the
// roster, as auto:<framework>@<id>; it is assigned when the agent is saved,
// and an entry saved before IDs existed goes by its HostID.
type SuperAgentMachine struct {
	ID           string `json:"id,omitempty"`
	HostID       string `json:"host_id"`
	Dir          string `json:"dir,omitempty"`
	Capabilities string `json:"capabilities,omitempty"`
}

// SuperAgentWorkerProfile is one model setting for auto workers of a
// framework. ID names it on the roster, as auto:<framework>/<id>. An empty
// Model, ReasoningEffort or ServiceTier is what the framework's plain auto
// worker uses. Use tells the router what work the profile is for, and
// CostTier overrides the tier derived from its model.
type SuperAgentWorkerProfile struct {
	ID              string `json:"id"`
	RuntimeID       string `json:"runtime_id"`
	Model           string `json:"model,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	ServiceTier     string `json:"service_tier,omitempty"`
	Use             string `json:"use,omitempty"`
	CostTier        string `json:"cost_tier,omitempty"`
}

// SuperAgentMachineStatus is what an agent's machine can run right now.
type SuperAgentMachineStatus struct {
	HostID    string   `json:"host_id"`
	Name      string   `json:"name,omitempty"`
	Available bool     `json:"available"`
	Runtimes  []string `json:"runtimes,omitempty"`
	// Tools are, for each framework, what its workers on the machine can use
	// besides code, such as "browser" or "computer_use". Nil when the machine
	// cannot say.
	Tools  map[string][]string `json:"tools,omitempty"`
	Detail string              `json:"detail,omitempty"`
}

// HostedWorkerRequest asks a machine to keep a worker for an agent that lives
// on another machine. The machine that receives it decides what the worker
// may be: it checks the framework, the directory and the approval mode
// against what it has, exactly as it would for an agent of its own.
type HostedWorkerRequest struct {
	OwnerID string `json:"owner_id"`
	// PathID tells apart workers of one framework in different directories
	// on the machine. Empty keeps the single worker per framework.
	PathID       string `json:"path_id,omitempty"`
	OwnerName    string `json:"owner_name,omitempty"`
	RuntimeID    string `json:"runtime_id"`
	Dir          string `json:"dir,omitempty"`
	ApprovalMode string `json:"approval_mode,omitempty"`
	// Profile names the agent's worker profile, and Model, ReasoningEffort
	// and ServiceTier are its settings; the machine keeps one worker per
	// profile. An empty Profile is the framework's plain worker.
	Profile         string `json:"profile,omitempty"`
	Model           string `json:"model,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	ServiceTier     string `json:"service_tier,omitempty"`
}

// HostedWorker is the Agent a machine keeps for a HostedWorkerRequest.
type HostedWorker struct {
	AgentID       string `json:"agent_id"`
	Name          string `json:"name"`
	WorkDir       string `json:"work_dir"`
	WorkspaceMode string `json:"workspace_mode"`
	// Profile repeats the request's profile. A machine too old for profiles
	// leaves it empty, having launched the plain worker instead.
	Profile string `json:"profile,omitempty"`
}

// SuperAgentSource is one event stream. AllowedActors is the fail-closed list,
// in the Source's own identities, of who may originate work through it.
type SuperAgentSource struct {
	ID            string            `json:"id"`
	Kind          string            `json:"kind"`
	Name          string            `json:"name,omitempty"`
	Enabled       bool              `json:"enabled"`
	AllowedActors []string          `json:"allowed_actors"`
	Config        map[string]string `json:"config,omitempty"`
}

// SuperAgentTrigger is one immutable event. DedupeKey makes intake idempotent,
// so a redelivered webhook or a restarted poller creates one Ticket.
type SuperAgentTrigger struct {
	ID           string `json:"id"`
	SuperAgentID string `json:"super_agent_id"`
	SourceID     string `json:"source_id"`
	SourceKind   string `json:"source_kind"`
	DedupeKey    string `json:"dedupe_key"`
	ThreadKey    string `json:"thread_key"`
	Actor        string `json:"actor,omitempty"`
	ActorName    string `json:"actor_name,omitempty"`
	// ActorAvatar is the sender's portrait URL, when the platform has one.
	ActorAvatar string          `json:"actor_avatar,omitempty"`
	Addressed   bool            `json:"addressed"`
	Kind        string          `json:"kind,omitempty"`
	Title       string          `json:"title,omitempty"`
	Text        string          `json:"text"`
	Reply       json.RawMessage `json:"reply,omitempty"`
	Disposition string          `json:"disposition"`
	Reason      string          `json:"reason,omitempty"`
	TicketID    string          `json:"ticket_id,omitempty"`
	// SubjectTicketID is the Ticket an event from AgentMux itself is about,
	// and TimerID the follow-up that came due. They stay as written, while
	// TicketID moves to the Ticket the router acted on.
	SubjectTicketID string    `json:"subject_ticket_id,omitempty"`
	TimerID         string    `json:"timer_id,omitempty"`
	ReceivedAt      time.Time `json:"received_at"`
	UpdatedAt       time.Time `json:"updated_at"`
	// Answer is what the agent said back to the thread about this event: its
	// reply and any notice AgentMux added. Empty when it said nothing.
	Answer string `json:"answer,omitempty"`
	// Progress is set on a person's Feishu request that started work, while
	// AgentMux shows that work's state in the thread.
	Progress *SuperAgentProgress `json:"progress,omitempty"`
	// InReplyTo is the agent's own message this one replies to, when AgentMux
	// recorded what that message was about.
	InReplyTo *SuperAgentRepliedMessage `json:"in_reply_to,omitempty"`
	// External is set on a direct message from a party of another owner,
	// whose turn the host restricts.
	External *MailOrigin `json:"external,omitempty"`
}

// SuperAgentRepliedMessage is a message the agent posted that a person
// replied to: its text, the thread it was sent for and the Tickets it was
// about.
type SuperAgentRepliedMessage struct {
	MessageID string   `json:"message_id"`
	Text      string   `json:"text,omitempty"`
	ThreadKey string   `json:"thread_key,omitempty"`
	TicketIDs []string `json:"ticket_ids,omitempty"`
}

// SuperAgentTicket is one unit of authorized work and its current Assignment.
// ConversationID is stable, so retries and follow-ups continue the same native
// session on the same worker, whether that worker is local or remote.
type SuperAgentTicket struct {
	ID           string `json:"id"`
	SuperAgentID string `json:"super_agent_id"`
	SourceID     string `json:"source_id"`
	SourceKind   string `json:"source_kind"`
	ThreadKey    string `json:"thread_key"`
	TriggerID    string `json:"trigger_id"`
	// RequestID is the event whose work the Ticket belongs to: its own
	// Trigger, or for work started from another Ticket's news, that Ticket's
	// request. Empty on Tickets from before requests were recorded, which
	// belong to their Trigger.
	RequestID      string           `json:"request_id,omitempty"`
	Title          string           `json:"title"`
	Actor          string           `json:"actor,omitempty"`
	Worker         SuperAgentWorker `json:"worker"`
	ConversationID string           `json:"conversation_id"`
	Status         string           `json:"status"`
	Inputs         []string         `json:"inputs,omitempty"`
	Output         string           `json:"output,omitempty"`
	Error          string           `json:"error,omitempty"`
	ReplyError     string           `json:"reply_error,omitempty"`
	// Unreported is set from the end of a turn until the brain has taken its
	// report, so the request does not look finished while the brain may still
	// start more work for it.
	Unreported bool `json:"unreported,omitempty"`
	// StopReason says why the Ticket was stopped and on whose word.
	StopReason string          `json:"stop_reason,omitempty"`
	Reply      json.RawMessage `json:"reply,omitempty"`
	// DependsOn holds a queued Ticket until each of these is ready. A new
	// worktree starts from BaseTicket's latest commit instead of the default.
	DependsOn  []string `json:"depends_on,omitempty"`
	BaseTicket string   `json:"base_ticket,omitempty"`
	// Instructions are what the brain asked the worker to achieve when it
	// accepted the work.
	Instructions string `json:"instructions,omitempty"`
	// DoneWhen are the brain's acceptance criteria, and ExpectMinutes how long
	// it expects a turn to take. Both are optional: a Ticket without them is
	// done when its worker says so.
	DoneWhen      []string `json:"done_when,omitempty"`
	ExpectMinutes int      `json:"expect_minutes,omitempty"`
	// MCPServers are the registered MCP servers the brain gave this Ticket's
	// worker, by name. Each turn gets the ones still registered, turned on
	// and still the brain's to give.
	MCPServers []string `json:"mcp_servers,omitempty"`
	// Signals are what supervision noticed about the Ticket, oldest first.
	// One without ClearedAt still holds.
	Signals []SuperAgentTicketSignal `json:"signals,omitempty"`
	// Stops say why turns ended without the work moving on, oldest first;
	// see SuperAgentTicketStop.
	Stops []SuperAgentTicketStop `json:"stops,omitempty"`
	// Reviews are the brain's verdicts on the Ticket, oldest first, and
	// ReworkRounds how many times it was sent back to its worker.
	Reviews      []SuperAgentTicketReview `json:"reviews,omitempty"`
	ReworkRounds int                      `json:"rework_rounds,omitempty"`
	// AutoReview is the latest independent review of the Ticket's work.
	AutoReview *SuperAgentAutoReview `json:"auto_review,omitempty"`
	// Placement is set when the host ran the Ticket somewhere other than
	// where the brain named (machine_policy flexible).
	Placement *SuperAgentTicketPlacement `json:"placement,omitempty"`
	// Workspace is the directory the Ticket's worker writes in, and while
	// HeldSince is set, the Ticket's claim on it.
	Workspace *SuperAgentTicketWorkspace `json:"workspace,omitempty"`
	// Folder is the Ticket's own folder on its worker's machine, given to a
	// worker that shares its directory with other Tickets.
	Folder *SuperAgentTicketFolder `json:"folder,omitempty"`
	// Links are the other threads that steered or asked about this Ticket, so
	// the router can tell them when it moves.
	Links      []SuperAgentTicketLink `json:"links,omitempty"`
	Attempts   int                    `json:"attempts"`
	CreatedAt  time.Time              `json:"created_at"`
	StartedAt  time.Time              `json:"started_at,omitempty"`
	FinishedAt time.Time              `json:"finished_at,omitempty"`
	UpdatedAt  time.Time              `json:"updated_at"`

	// Helpers are the sub-tasks the Ticket's worker handed to other workers,
	// oldest first. DispatchKey is the SHA-256 of the token the worker was
	// given for that; empty when the agent did not allow dispatch.
	Helpers     []SuperAgentHelper `json:"helpers,omitempty"`
	DispatchKey string             `json:"dispatch_key,omitempty"`
	// WorkerAsks are the questions the Ticket's worker asked the brain in
	// the middle of a turn, oldest first; see SuperAgentWorkerAsk.
	WorkerAsks []SuperAgentWorkerAsk `json:"worker_asks,omitempty"`

	// Turn is the running turn of a Ticket whose worker keeps it going
	// without this AgentMux process, so a restart rejoins it instead of
	// starting it over. It is cleared when the turn ends.
	Turn *SuperAgentTicketTurn `json:"turn,omitempty"`

	// Race is set on each attempt of a race: several Tickets trying the same
	// work, of which the brain keeps one.
	Race *SuperAgentTicketRace `json:"race,omitempty"`
}

// Race states. Every attempt of a race carries the same state.
const (
	SuperAgentRaceRacing    = "racing"
	SuperAgentRaceJudging   = "judging"
	SuperAgentRaceNeedsUser = "needs_user"
	SuperAgentRaceDecided   = "decided"
)

// Race attempt outcomes, once the race is decided.
const (
	SuperAgentRaceWon  = "won"
	SuperAgentRaceLost = "lost"
)

// SuperAgentRaceAttempt is one attempt the brain asked for: who tries, and
// with which approach.
type SuperAgentRaceAttempt struct {
	WorkerID string `json:"worker_id"`
	Approach string `json:"approach,omitempty"`
}

// SuperAgentTicketRace is a Ticket's place in a race. The fields from ID to
// Comparison are the race's and the same on every attempt; Attempt,
// Approach, Outcome, Reason and Archive are this attempt's.
type SuperAgentTicketRace struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Attempt is this attempt's place, from 1, of Of.
	Attempt  int    `json:"attempt"`
	Of       int    `json:"of"`
	Approach string `json:"approach,omitempty"`
	// Attempts are the race's Tickets, in order; the race id is the first
	// one's with another prefix.
	Attempts []string `json:"attempts"`
	// BaseCommit is the commit every local attempt's worktree starts from.
	BaseCommit string `json:"base_commit,omitempty"`
	// Deadline is when the race may be judged with the attempts ready by
	// then.
	Deadline time.Time `json:"deadline"`
	State    string    `json:"state"`
	// JudgingAt is when the brain was asked to judge, and JudgedBecause why:
	// all_finished or deadline.
	JudgingAt     time.Time `json:"judging_at,omitzero"`
	JudgedBecause string    `json:"judged_because,omitempty"`
	Winner        string    `json:"winner,omitempty"`
	DecidedAt     time.Time `json:"decided_at,omitzero"`
	// Comparison is what a comparison reviewer found in the candidates.
	Comparison *SuperAgentAutoReview `json:"comparison,omitempty"`
	// Outcome is won or lost once the race is decided, and Reason why.
	Outcome string `json:"outcome,omitempty"`
	Reason  string `json:"reason,omitempty"`
	// Archive is where a losing attempt's unpushed commits and uncommitted
	// changes were saved before its worktree was removed.
	Archive string `json:"archive,omitempty"`
}

// SuperAgentTicketTurn is a worker turn AgentMux can rejoin: a remote
// worker's by its invocation id on HostID's daemon, a local worker's by the
// native session (thread) and turn ids its framework kept running. Delivered
// is how many of the Ticket's Inputs the turn was given; later ones wait for
// the next turn.
type SuperAgentTicketTurn struct {
	InvocationID string    `json:"invocation_id,omitempty"`
	HostID       string    `json:"host_id,omitempty"`
	SessionID    string    `json:"session_id,omitempty"`
	TurnID       string    `json:"turn_id,omitempty"`
	Delivered    int       `json:"delivered"`
	StartedAt    time.Time `json:"started_at"`
}

// SuperAgentTicketSignal is one stretch of time in which a supervision
// condition held for a Ticket. Since is when the condition began, as far as
// AgentMux can tell; WokeAt is when the brain was told, and stays zero in
// observe mode or while a wake-up waits for its turn.
type SuperAgentTicketSignal struct {
	Kind      string    `json:"kind"`
	Detail    string    `json:"detail"`
	Since     time.Time `json:"since"`
	At        time.Time `json:"at"`
	WokeAt    time.Time `json:"woke_at,omitzero"`
	ClearedAt time.Time `json:"cleared_at,omitzero"`
}

// SuperAgentTicketReview is one review of a Ticket. Round is the rework round
// a rework started; Refused says why AgentMux did not carry the review out.
type SuperAgentTicketReview struct {
	Verdict   string                  `json:"verdict"`
	Checks    []SuperAgentReviewCheck `json:"checks,omitempty"`
	Note      string                  `json:"note,omitempty"`
	Round     int                     `json:"round,omitempty"`
	Refused   string                  `json:"refused,omitempty"`
	TriggerID string                  `json:"trigger_id,omitempty"`
	At        time.Time               `json:"at"`
	// By names the person who wrote a review in the Console, with notes
	// on lines of the Ticket's change; empty for the brain's.
	By    string                 `json:"by,omitempty"`
	Notes []SuperAgentReviewNote `json:"notes,omitempty"`
}

// SuperAgentReviewNote is a person's note on one line of a Ticket's change:
// the file, the line's number in the new version (or the old one for a
// removed line, Side "old"), the line as it was shown, and the note.
type SuperAgentReviewNote struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Side string `json:"side,omitempty"`
	Code string `json:"code,omitempty"`
	Text string `json:"text"`
}

// SuperAgentAutoReview is what an independent reviewer found in a Ticket's
// work. Count and Blocking are the reviewer's own counts of its findings and
// of the P0 and P1 ones among them, -1 when it gave none. Error says why the
// review could not run.
type SuperAgentAutoReview struct {
	Runtime  string    `json:"runtime"`
	Findings string    `json:"findings,omitempty"`
	Count    int       `json:"count"`
	Blocking int       `json:"blocking"`
	Error    string    `json:"error,omitempty"`
	At       time.Time `json:"at"`
}

// SuperAgentHelper is one sub-task a Ticket's worker handed to another worker
// of the same agent. It runs only while its parent's turn runs, and its result
// is the helper's final answer.
type SuperAgentHelper struct {
	ID             string           `json:"id"`
	WorkerID       string           `json:"worker_id"`
	Worker         SuperAgentWorker `json:"worker"`
	Title          string           `json:"title,omitempty"`
	Instructions   string           `json:"instructions"`
	ConversationID string           `json:"conversation_id"`
	// Status is running, done, failed or stopped.
	Status     string    `json:"status"`
	Result     string    `json:"result,omitempty"`
	Error      string    `json:"error,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	FinishedAt time.Time `json:"finished_at,omitzero"`
}

// SuperAgentWorkerAsk is one question a Ticket's worker asked the brain
// while its turn ran (amux ask). The worker waits until Deadline for Answer.
// Status is waiting, answered, escalated (a person must answer, and the
// worker was told to end its turn), expired (nobody answered in time), or
// closed (the turn ended first). TurnStart names the turn it was asked in.
type SuperAgentWorkerAsk struct {
	ID         string    `json:"id"`
	Question   string    `json:"question"`
	Status     string    `json:"status"`
	Answer     string    `json:"answer,omitempty"`
	TriggerID  string    `json:"trigger_id,omitempty"`
	AskedAt    time.Time `json:"asked_at"`
	Deadline   time.Time `json:"deadline"`
	AnsweredAt time.Time `json:"answered_at,omitzero"`
	TurnStart  time.Time `json:"turn_start,omitzero"`
}

// Worker ask states.
const (
	SuperAgentWorkerAskWaiting   = "waiting"
	SuperAgentWorkerAskAnswered  = "answered"
	SuperAgentWorkerAskEscalated = "escalated"
	SuperAgentWorkerAskExpired   = "expired"
	SuperAgentWorkerAskClosed    = "closed"
)

// Helper states.
const (
	SuperAgentHelperRunning = "running"
	SuperAgentHelperDone    = "done"
	SuperAgentHelperFailed  = "failed"
	SuperAgentHelperStopped = "stopped"
)

// SuperAgentReviewCheck is the brain's judgement of one acceptance criterion.
type SuperAgentReviewCheck struct {
	Criterion string `json:"criterion"`
	Met       bool   `json:"met"`
	Evidence  string `json:"evidence,omitempty"`
}

// SuperAgentTicketLink is a thread other than a Ticket's own that cares about
// it, with the address a message to that thread goes to.
type SuperAgentTicketLink struct {
	ThreadKey string          `json:"thread_key"`
	SourceID  string          `json:"source_id"`
	Reply     json.RawMessage `json:"reply,omitempty"`
}

// SuperAgentTimer wakes an agent's router later. A due timer never starts a
// turn itself: it becomes a Trigger on ThreadKey, so it is ordered, retried
// and recorded like any other event. SourceID, SourceKind and Reply are those
// of the Trigger that set it, so the router's reply goes back to the same place.
type SuperAgentTimer struct {
	ID           string          `json:"id"`
	SuperAgentID string          `json:"super_agent_id"`
	Kind         string          `json:"kind"`
	Status       string          `json:"status"`
	ThreadKey    string          `json:"thread_key"`
	SourceID     string          `json:"source_id"`
	SourceKind   string          `json:"source_kind"`
	Reply        json.RawMessage `json:"reply,omitempty"`
	// TicketID is the Ticket a follow-up is about, if any. Stopping that
	// Ticket cancels the follow-up.
	TicketID string `json:"ticket_id,omitempty"`
	// Title is a short name for a follow-up that lists show: what it waits
	// for. Note is what the router told its later self to do when the timer
	// fires. A timer set before titles has none.
	Title string    `json:"title,omitempty"`
	Note  string    `json:"note"`
	DueAt time.Time `json:"due_at"`
	// SetBy is the Trigger whose turn set the timer.
	SetBy     string    `json:"set_by,omitempty"`
	FiredAt   time.Time `json:"fired_at,omitzero"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// SuperAgentWorkerStatus is the router's and the Console's view of a worker.
type SuperAgentWorkerStatus struct {
	WorkerID  string `json:"worker_id"`
	Available bool   `json:"available"`
	Detail    string `json:"detail,omitempty"`
	// RuntimeID is the worker Agent's framework, when its machine said.
	RuntimeID string `json:"runtime_id,omitempty"`
}

// Where a Ticket runs. MachinePolicyFixed runs it exactly where the brain
// named; MachinePolicyFlexible lets the host move it to another place the
// agent may use when that one cannot take it now.
const (
	MachinePolicyFixed    = "fixed"
	MachinePolicyFlexible = "flexible"
)

// SuperAgentTicketPlacement records that the host moved a Ticket.
type SuperAgentTicketPlacement struct {
	Policy string `json:"policy"`
	// RequestedWorkerID is the roster entry the brain named; WorkerID is
	// where the Ticket went, and Machine that place's machine name.
	RequestedWorkerID string    `json:"requested_worker_id"`
	WorkerID          string    `json:"worker_id"`
	HostID            string    `json:"host_id,omitempty"`
	Machine           string    `json:"machine,omitempty"`
	Reason            string    `json:"reason"`
	At                time.Time `json:"at"`
}

// SuperAgentTicketWorkspace is where a Ticket's worker writes. Isolated
// means the worker gets its own copy (a git worktree or the Ticket's own
// folder), so nothing conflicts. Otherwise the Ticket holds the directory
// from the start of its first turn (HeldSince) until it is ready, failed or
// stopped, and no other Ticket may start there meanwhile.
type SuperAgentTicketWorkspace struct {
	HostID    string    `json:"host_id,omitempty"`
	Dir       string    `json:"dir,omitempty"`
	Isolated  bool      `json:"isolated,omitempty"`
	HeldSince time.Time `json:"held_since,omitzero"`
}

// SuperAgentTicketFolder is a folder that belongs to one Ticket on its
// worker's machine (HostID, empty for this one). The worker is told to keep
// its clones, worktrees and other files for the Ticket there, and AgentMux
// removes it some time after the Ticket finishes, archiving the commits and
// changes that existed nowhere else in Archive on the same machine.
type SuperAgentTicketFolder struct {
	HostID    string    `json:"host_id,omitempty"`
	Path      string    `json:"path"`
	CreatedAt time.Time `json:"created_at"`
	RemovedAt time.Time `json:"removed_at,omitzero"`
	Archive   string    `json:"archive,omitempty"`
}

// Cost tiers say roughly what a worker's turn costs, from its framework and
// model, so a person can be asked before expensive work starts.
const (
	CostTierLow    = "low"
	CostTierMedium = "medium"
	CostTierHigh   = "high"
)

// Plan approval settings (SuperAgent.PlanApproval, and a Source's
// "plan_approval"). Off is empty on an agent; on a Source, empty follows the
// agent and PlanApprovalOff starts work at once whatever the agent says.
const (
	PlanApprovalOff         = "off"
	PlanApprovalAlways      = "always"
	PlanApprovalAboveLow    = "above_low"
	PlanApprovalAboveMedium = "above_medium"
)

// Plan states.
const (
	SuperAgentPlanPending  = "pending"
	SuperAgentPlanApproved = "approved"
	SuperAgentPlanDeclined = "declined"
	SuperAgentPlanExpired  = "expired"
)

// SuperAgentPlan is several Tickets the brain proposed together, waiting for
// the requester's approval before any of them starts.
type SuperAgentPlan struct {
	ID           string `json:"id"`
	SuperAgentID string `json:"super_agent_id"`
	Title        string `json:"title"`
	Summary      string `json:"summary,omitempty"`
	// Requester is who asked for the work (the event's actor).
	Requester     string               `json:"requester,omitempty"`
	RequesterName string               `json:"requester_name,omitempty"`
	ThreadKey     string               `json:"thread_key"`
	TriggerID     string               `json:"trigger_id"`
	Tickets       []SuperAgentPlanItem `json:"tickets"`
	// Tier is the highest tier among the Tickets.
	Tier   string `json:"tier"`
	Status string `json:"status"`
	// DecidedBy is who approved or declined it, or "remembered trust".
	DecidedBy string    `json:"decided_by,omitempty"`
	Note      string    `json:"note,omitempty"`
	TicketIDs []string  `json:"ticket_ids,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	DecidedAt time.Time `json:"decided_at,omitzero"`
	// Trigger is the event the plan answers; Tickets start from it. Never
	// sent to the Console.
	Trigger *SuperAgentTrigger `json:"trigger,omitempty"`
	// Card is the Feishu card that asks for a decision on the plan, when
	// AgentMux sent one.
	Card *SuperAgentPlanCard `json:"card,omitempty"`
	// Reply is the brain's reply to the event, shown at the top of the card
	// instead of as a message of its own when the card is in the event's
	// chat.
	Reply string `json:"reply,omitempty"`
}

// SuperAgentPlanCard is where a plan's card was posted, so a decision can
// redraw it.
type SuperAgentPlanCard struct {
	ChannelID string `json:"channel_id"`
	ChatID    string `json:"chat_id"`
	MessageID string `json:"message_id"`
}

// SuperAgentPlanItem is one proposed Ticket and where it would run now.
type SuperAgentPlanItem struct {
	Ref           string   `json:"ref,omitempty"`
	Title         string   `json:"title"`
	WorkerID      string   `json:"worker_id"`
	Instructions  string   `json:"instructions,omitempty"`
	DoneWhen      []string `json:"done_when,omitempty"`
	ExpectMinutes int      `json:"expect_minutes,omitempty"`
	DependsOn     []string `json:"depends_on,omitempty"`
	BaseTicket    string   `json:"base_ticket,omitempty"`
	MachinePolicy string   `json:"machine_policy,omitempty"`
	// Skills and Context are what the brain chose for the item's worker
	// from the shared library: skills by name, memory topics by file.
	Skills  []string `json:"skills,omitempty"`
	Context []string `json:"context,omitempty"`
	// MCPServers are the registered MCP servers the brain gave the item's
	// worker for this work.
	MCPServers []string `json:"mcp_servers,omitempty"`
	// Attempts make the item a race: one Ticket per attempt, judged
	// together. WorkerID is then empty.
	Attempts []SuperAgentRaceAttempt `json:"attempts,omitempty"`
	Tier     string                  `json:"tier"`
	// Where is the machine placement would run it on; PlacedWorkerID is set
	// when that is another roster entry than WorkerID.
	Where          string `json:"where"`
	PlacedWorkerID string `json:"placed_worker_id,omitempty"`
}

// SuperAgentTrust is a requester's standing approval: work for them at or
// under Tier starts without a plan card.
type SuperAgentTrust struct {
	Requester     string    `json:"requester"`
	RequesterName string    `json:"requester_name,omitempty"`
	Tier          string    `json:"tier"`
	ApprovedBy    string    `json:"approved_by,omitempty"`
	At            time.Time `json:"at"`
}

// SuperAgentRuntimeHealth is the health record of one framework on one
// machine, as an agent's roster shows it. State is ok, failing,
// usage_limit or unknown; HostID is empty for this machine.
type SuperAgentRuntimeHealth struct {
	HostID   string     `json:"host_id,omitempty"`
	Runtime  string     `json:"runtime"`
	State    string     `json:"state"`
	Reason   string     `json:"reason,omitempty"`
	ResetsAt *time.Time `json:"resets_at,omitempty"`
}

// FeishuUserGrant is one person's own authorization of a Feishu channel's app.
// With it the Console lists that person's groups and contacts and adds the
// channel's bot to a group as them, so the bot needs no scope to read people
// or chats it is not in. The tokens never leave the daemon.
type FeishuUserGrant struct {
	ChannelID        string    `json:"channel_id"`
	OpenID           string    `json:"open_id"`
	Name             string    `json:"name,omitempty"`
	AccessToken      string    `json:"access_token"`
	RefreshToken     string    `json:"refresh_token,omitempty"`
	AccessExpiresAt  time.Time `json:"access_expires_at"`
	RefreshExpiresAt time.Time `json:"refresh_expires_at,omitempty"`
	Scopes           []string  `json:"scopes,omitempty"`
	UpdatedAt        time.Time `json:"updated_at"`
}
