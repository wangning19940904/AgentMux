package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/wangning19940904/AgentMux/mailbox"
)

// Backend is what the tools call: the same service methods the worker CLIs
// and the brain's actions reach, so every rule stays where it is. The Super
// Agent service provides it (superagent.Service.MCPBackend). A refused call
// returns a Refusal; any other error is AgentMux's own failure.
type Backend interface {
	// Caller checks a token: the Ticket it names, while that Ticket's turn
	// runs on this machine.
	Caller(ctx context.Context, token string) (Caller, error)
	Roster(ctx context.Context, token string) (any, error)
	DispatchStart(ctx context.Context, token string, start DispatchStart) (any, error)
	DispatchRead(ctx context.Context, token, id string, waitSeconds int) (any, error)
	// Ask starts a question when call.ID is empty, else reads one.
	Ask(ctx context.Context, token string, call AskCall) (AskState, error)
	Post(ctx context.Context, token, to, text string) (any, error)
}

// Caller is the Ticket a token names.
type Caller struct {
	TicketID  string
	AgentName string
	// Dispatch says whether the Ticket's agent lets its workers start
	// helpers.
	Dispatch bool
}

// Refusal is a call the host refused, with the HTTP status that says why.
// Its message is shown to the model.
type Refusal struct {
	Status  int
	Message string
}

func (r Refusal) Error() string { return r.Message }

// DispatchStart is a request to start a helper.
type DispatchStart struct {
	Worker, Title, Instructions string
	// WithinCallerApproval holds the helper to the caller's approval mode.
	// Every tool of AccessStartsWork sets it (narrow).
	WithinCallerApproval bool
}

// AskCall starts a question (Question) or reads one (ID), waiting up to
// PollSeconds for it to change.
type AskCall struct {
	ID, Question string
	PollSeconds  int
}

// AskState is a question as the worker sees it: Status is "waiting" until
// it has an answer or the host stopped waiting, and Result is what the tool
// returns.
type AskState struct {
	ID, Status string
	Result     any
}

const (
	toolRoster        = "agentmux_roster"
	toolDispatchStart = "agentmux_dispatch_start"
	toolDispatchRead  = "agentmux_dispatch_read"
	toolAsk           = "agentmux_ask"
	toolAskRead       = "agentmux_ask_read"
	toolPost          = "agentmux_post"

	// maxToolWait keeps a waiting call under the tool-call timeouts of the
	// agent CLIs (Codex's default is 60 seconds).
	maxToolWait     = 50
	defaultToolWait = 45
	// Limits the services keep too; the schema states them to the model.
	maxWorkerID     = 200
	maxTitle        = 200
	maxInstructions = 20000
	maxQuestion     = 4000
	maxAddress      = 300
	maxHelperID     = 100
	maxDispatchWait = 30
)

// call is one tool call: the caller, the token that named it, and the
// arguments already checked against the tool's schema.
type call struct {
	token  string
	caller Caller
	args   json.RawMessage
}

// tool is one tool's model-facing definition and its handler.
type tool struct {
	name        string
	title       string
	description string
	input       *Schema
	handle      func(ctx context.Context, backend Backend, c call) (any, error)
}

func tools() []tool {
	return []tool{
		{
			name:  toolRoster,
			title: "AgentMux roster",
			description: "Show who you are acting for and who you can involve: your Ticket and agent, your approval mode, " +
				"the workers you may start helpers on (with each one's approval mode), and the agents and people your agent may message. " +
				"Call it before agentmux_dispatch_start or agentmux_post to get valid worker ids and addresses.",
			input: object(nil, map[string]*Schema{}),
			handle: func(ctx context.Context, backend Backend, c call) (any, error) {
				return backend.Roster(ctx, c.token)
			},
		},
		{
			name:  toolDispatchStart,
			title: "Start a helper",
			description: "Hand a self-contained sub-task to another worker, a helper, which works on it in parallel while you continue. " +
				"Returns the helper's id; read its result with agentmux_dispatch_read. " +
				"The helper sees only your instructions, not this conversation, and works in its own worker's directory, so say which files, branch or repository it needs and what to report back. " +
				"It cannot start helpers of its own and is stopped when your turn ends, so read the results you need before you finish. " +
				"At most 3 helpers run at once for your Ticket and 12 are started in all. " +
				"Only a worker from agentmux_roster whose approval mode is no broader than yours is accepted.",
			input: object([]string{"worker", "instructions"}, map[string]*Schema{
				"worker":       text("The worker to run the helper on: an id from agentmux_roster's workers, such as auto:codex.", 1, maxWorkerID),
				"title":        text("A few words naming the sub-task.", 0, maxTitle),
				"instructions": text("What the helper should do, where, and what it should report back.", 1, maxInstructions),
			}),
			handle: func(ctx context.Context, backend Backend, c call) (any, error) {
				var args struct{ Worker, Title, Instructions string }
				if err := json.Unmarshal(c.args, &args); err != nil {
					return nil, err
				}
				return backend.DispatchStart(ctx, c.token, narrow(DispatchStart{
					Worker: args.Worker, Title: args.Title, Instructions: args.Instructions,
				}))
			},
		},
		{
			name:  toolDispatchRead,
			title: "Read a helper",
			description: "Read a helper you started: its status (running, done, failed or stopped) and, once it is done, its final answer in result. " +
				"wait_seconds waits up to 30 seconds for a running helper to finish; call again while it is still running.",
			input: object([]string{"id"}, map[string]*Schema{
				"id":           text("The helper's id, as agentmux_dispatch_start returned it.", 1, maxHelperID),
				"wait_seconds": integer("How long to wait for a running helper to finish, 0 to 30 seconds. 0 answers at once.", 0, maxDispatchWait),
			}),
			handle: func(ctx context.Context, backend Backend, c call) (any, error) {
				var args struct {
					ID          string `json:"id"`
					WaitSeconds int    `json:"wait_seconds"`
				}
				if err := json.Unmarshal(c.args, &args); err != nil {
					return nil, err
				}
				return backend.DispatchRead(ctx, c.token, args.ID, args.WaitSeconds)
			},
		},
		{
			name:  toolAsk,
			title: "Ask the router",
			description: "Ask your router a question about this Ticket without ending your turn, when you need an answer you cannot find yourself: " +
				"which of two approaches people want, where something is, what was decided before. " +
				"The router does not see your conversation, so ask one self-contained question with the options you see and your recommendation. " +
				"It waits up to wait_seconds for the answer; if status is still waiting, call agentmux_ask_read with the returned id. " +
				"message says what to do. At most 3 questions a turn, one at a time. " +
				"If a person must decide, or no answer comes in time, finish what does not depend on it and end your turn with DECISION NEEDED.",
			input: object([]string{"question"}, map[string]*Schema{
				"question":     text("One self-contained question, with the options you see and your recommendation.", 1, maxQuestion),
				"wait_seconds": integer("How long this call waits for the answer, 0 to 50 seconds; 45 when left out.", 0, maxToolWait),
			}),
			handle: func(ctx context.Context, backend Backend, c call) (any, error) {
				var args struct {
					Question    string `json:"question"`
					WaitSeconds *int   `json:"wait_seconds"`
				}
				if err := json.Unmarshal(c.args, &args); err != nil {
					return nil, err
				}
				// The host keeps its own deadline for the answer; this call
				// only waits a while within it.
				state, err := backend.Ask(ctx, c.token, AskCall{Question: args.Question})
				if err != nil {
					return nil, err
				}
				return waitForAnswer(ctx, backend, c.token, state, toolWait(args.WaitSeconds))
			},
		},
		{
			name:  toolAskRead,
			title: "Wait for the router's answer",
			description: "Wait for the answer to a question you asked with agentmux_ask. " +
				"Call it again while status is waiting; message says what to do once it is not.",
			input: object([]string{"id"}, map[string]*Schema{
				"id":           text("The question's id, as agentmux_ask returned it.", 1, maxHelperID),
				"wait_seconds": integer("How long this call waits for the answer, 0 to 50 seconds; 45 when left out.", 0, maxToolWait),
			}),
			handle: func(ctx context.Context, backend Backend, c call) (any, error) {
				var args struct {
					ID          string `json:"id"`
					WaitSeconds *int   `json:"wait_seconds"`
				}
				if err := json.Unmarshal(c.args, &args); err != nil {
					return nil, err
				}
				state, err := backend.Ask(ctx, c.token, AskCall{ID: args.ID})
				if err != nil {
					return nil, err
				}
				return waitForAnswer(ctx, backend, c.token, state, toolWait(args.WaitSeconds))
			},
		},
		{
			name:  toolPost,
			title: "Message an agent or person",
			description: "Send a direct message as your agent to another agent or a person it may write to: an address from agentmux_roster's contacts, such as agent:reviewer or person:alice. " +
				"Use it to tell or ask someone outside this Ticket. Their reply goes to your agent's router, not to you, so do not wait for it here. " +
				"Chats and pull requests are not reachable this way.",
			input: object([]string{"to", "text"}, map[string]*Schema{
				"to":   text("The address to write to, from agentmux_roster's contacts.", 1, maxAddress),
				"text": text("The message. Say who you are and which work it is about; the reader does not see this conversation.", 1, mailbox.MaxMessageRunes),
			}),
			handle: func(ctx context.Context, backend Backend, c call) (any, error) {
				var args struct{ To, Text string }
				if err := json.Unmarshal(c.args, &args); err != nil {
					return nil, err
				}
				return backend.Post(ctx, c.token, args.To, args.Text)
			},
		},
	}
}

func toolWait(seconds *int) time.Duration {
	if seconds == nil {
		return defaultToolWait * time.Second
	}
	return time.Duration(*seconds) * time.Second
}

// waitForAnswer reads an ask until it is no longer waiting or wait has
// passed, whichever comes first.
func waitForAnswer(ctx context.Context, backend Backend, token string, state AskState, wait time.Duration) (any, error) {
	deadline := time.Now().Add(wait)
	for state.Status == "waiting" {
		left := time.Until(deadline)
		if left < time.Second {
			break
		}
		poll := int(min(left, 30*time.Second) / time.Second)
		next, err := backend.Ask(ctx, token, AskCall{ID: state.ID, PollSeconds: poll})
		if err != nil {
			return nil, err
		}
		state = next
	}
	return state.Result, nil
}

// toolset is the tools a server serves, each checked against toolAccess.
type toolset struct {
	order  []tool
	byName map[string]tool
}

func newToolset(list []tool) (*toolset, error) {
	set := &toolset{byName: map[string]tool{}}
	for _, t := range list {
		if _, ok := toolAccess[t.name]; !ok {
			return nil, fmt.Errorf("tool %s has no access class in toolAccess", t.name)
		}
		if !knownAccess(toolAccess[t.name]) {
			return nil, fmt.Errorf("tool %s has an unknown access class %q", t.name, toolAccess[t.name])
		}
		if t.description == "" || t.handle == nil {
			return nil, fmt.Errorf("tool %s needs a description and a handler", t.name)
		}
		if err := checkSchema(t.name, t.input); err != nil {
			return nil, err
		}
		if _, dup := set.byName[t.name]; dup {
			return nil, fmt.Errorf("tool %s is registered twice", t.name)
		}
		set.order = append(set.order, t)
		set.byName[t.name] = t
	}
	return set, nil
}
