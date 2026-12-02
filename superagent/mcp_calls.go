package superagent

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/mailbox"
	"github.com/wangning19940904/AgentMux/mcpserver"
)

// Calls AgentMux's own MCP server (mcpserver/) makes for a Ticket's worker,
// besides Dispatch and WorkerAsk, which it calls as they are. Each takes the
// Ticket's token, like the worker CLIs, and keeps the rules where they
// already are: tokenTicket for the token, checkWorker and the roster for
// workers, resolveDestination and the mailbox for who may be written to,
// externalTurn for work that came from another owner.

// TicketCaller is the Ticket a token names, as the MCP server sees its
// caller.
type TicketCaller struct {
	TicketID  string `json:"ticket_id"`
	Title     string `json:"title,omitempty"`
	AgentID   string `json:"agent_id"`
	AgentName string `json:"agent_name"`
	// WorkerID is the roster entry the Ticket runs on, and ApprovalMode its
	// approval mode, "" when this machine cannot tell.
	WorkerID     string `json:"worker_id"`
	ApprovalMode string `json:"approval_mode,omitempty"`
	// Dispatch says whether the agent lets its workers start helpers.
	Dispatch bool `json:"dispatch"`
}

// TicketCaller checks a token for a caller that may act only while its
// Ticket's turn runs on this machine: a token of a Ticket elsewhere, or of
// one whose turn ended, is refused.
func (s *Service) TicketCaller(ctx context.Context, token string) (TicketCaller, error) {
	ticket, agent, err := s.tokenTicket(ctx, token)
	var elsewhere DispatchElsewhere
	if errors.As(err, &elsewhere) {
		return TicketCaller{}, dispatchRefusal(http.StatusUnauthorized, "the token names a Ticket on another machine; this server acts for this machine's Tickets only")
	}
	if err != nil {
		return TicketCaller{}, err
	}
	s.mu.Lock()
	_, running := s.running[agent.ID+"|"+ticket.ID]
	s.mu.Unlock()
	if !running || ticket.Status != core.SuperAgentTicketRunning {
		return TicketCaller{}, dispatchRefusal(http.StatusUnauthorized, "the Ticket's turn is not running; its token works here only during a turn")
	}
	return TicketCaller{
		TicketID: ticket.ID, Title: ticket.Title, AgentID: agent.ID, AgentName: agent.Name,
		WorkerID: ticket.Worker.ID, ApprovalMode: s.instanceApproval(ctx, ticket.Worker), Dispatch: agent.Dispatch,
	}, nil
}

// TicketRosterWorker is one worker a Ticket's helper may run on.
type TicketRosterWorker struct {
	ID           string `json:"id"`
	Label        string `json:"label,omitempty"`
	Location     string `json:"location"`
	Capabilities string `json:"capabilities,omitempty"`
	ApprovalMode string `json:"approval_mode,omitempty"`
	// WithinCaller is false for a worker whose approval mode allows more
	// than the caller's, which a helper may not run on.
	WithinCaller bool `json:"within_caller_approval"`
}

// TicketContact is an agent or person the Ticket's agent may write to.
type TicketContact struct {
	Address string `json:"address"`
	Kind    string `json:"kind"`
	Name    string `json:"name,omitempty"`
	Machine string `json:"machine,omitempty"`
	Online  bool   `json:"online"`
}

// TicketRoster is what a Ticket's worker may name: the workers for helpers
// and the mailbox contacts for posts.
type TicketRoster struct {
	Caller   TicketCaller         `json:"caller"`
	Workers  []TicketRosterWorker `json:"workers"`
	Contacts []TicketContact      `json:"contacts"`
}

// TicketRoster lists the workers the token's Ticket may start helpers on
// (none when its agent does not allow dispatch) and the contacts its agent
// may post to.
func (s *Service) TicketRoster(ctx context.Context, token string) (TicketRoster, error) {
	caller, err := s.TicketCaller(ctx, token)
	if err != nil {
		return TicketRoster{}, err
	}
	agent, err := s.store.GetSuperAgent(ctx, caller.AgentID)
	if err != nil {
		return TicketRoster{}, err
	}
	if agent == nil {
		return TicketRoster{}, dispatchRefusal(http.StatusUnauthorized, "the Ticket's agent no longer exists")
	}
	roster := TicketRoster{Caller: caller, Workers: []TicketRosterWorker{}, Contacts: []TicketContact{}}
	if agent.Dispatch {
		for _, id := range dispatchWorkerIDs(*agent) {
			entry := TicketRosterWorker{ID: id, Location: "local"}
			if runtimeID, _, pathID, ok := parseAutoWorker(id); ok {
				entry.Capabilities = "a new " + runtimeID + " worker AgentMux launches for the helper"
				if pathID != "" {
					entry.Location = "listed directory " + pathID
				}
			} else if worker, err := s.rosterWorker(*agent, id); err == nil {
				entry.Label, entry.Capabilities = worker.Label, worker.Capabilities
				if worker.HostID != "" {
					entry.Location = "remote"
				}
			}
			entry.ApprovalMode = s.workerApproval(ctx, *agent, id)
			entry.WithinCaller = ApprovalWithin(caller.ApprovalMode, entry.ApprovalMode)
			roster.Workers = append(roster.Workers, entry)
		}
	}
	if box := s.mailService(); box != nil {
		parties, err := box.Reachable(ctx, agentAddress(agent.ID))
		if err != nil && ctx.Err() != nil {
			return TicketRoster{}, err
		}
		for _, party := range parties {
			if len(roster.Contacts) >= maxMailPlaces {
				break
			}
			roster.Contacts = append(roster.Contacts, TicketContact{
				Address: party.Address, Kind: party.Kind, Name: party.Name, Machine: party.Machine, Online: party.Online,
			})
		}
	}
	return roster, nil
}

// TicketPostResult says where a post went.
type TicketPostResult struct {
	To   string `json:"to"`
	Sent bool   `json:"sent"`
}

// TicketPost sends a direct message from the token's Ticket's agent, as the
// brain's post action does, to an agent or person the agent may write to.
// Only mailbox addresses are taken: chats and pull requests stay the
// brain's. A Ticket that came from another owner's message may write only
// where that turn could.
func (s *Service) TicketPost(ctx context.Context, token, to, text string) (TicketPostResult, error) {
	caller, err := s.TicketCaller(ctx, token)
	if err != nil {
		return TicketPostResult{}, err
	}
	to, text = strings.TrimSpace(to), strings.TrimSpace(text)
	if text == "" {
		return TicketPostResult{}, dispatchRefusal(http.StatusBadRequest, "text is required")
	}
	if len([]rune(text)) > mailbox.MaxMessageRunes {
		return TicketPostResult{}, dispatchRefusal(http.StatusBadRequest, "text is longer than %d characters", mailbox.MaxMessageRunes)
	}
	if !strings.HasPrefix(to, core.MailPartyAgent+":") && !strings.HasPrefix(to, core.MailPartyPerson+":") {
		return TicketPostResult{}, dispatchRefusal(http.StatusBadRequest, "to must be an agent:… or person:… address from the roster's contacts")
	}
	ticket, agent, err := s.tokenTicket(ctx, token)
	if err != nil {
		return TicketPostResult{}, err
	}
	if ticket.TriggerID != "" {
		trigger, err := s.store.GetSuperAgentTrigger(ctx, ticket.TriggerID)
		if err != nil {
			return TicketPostResult{}, err
		}
		if trigger != nil {
			decision := routerDecision{Actions: []routerAction{{Action: actionPost, To: to}}}
			if err := s.externalTurn(ctx, *agent, *trigger, decision); err != nil {
				return TicketPostResult{}, dispatchRefusal(http.StatusForbidden, "%s", err.Error())
			}
		}
	}
	target, err := s.resolveDestination(ctx, *agent, to, nil)
	if err != nil {
		return TicketPostResult{}, dispatchRefusal(http.StatusForbidden, "%s", err.Error())
	}
	if target.sourceID != mailSourceID {
		return TicketPostResult{}, dispatchRefusal(http.StatusForbidden, "cannot post to %q: it is not a mailbox contact", to)
	}
	class := deliveryClass{ticketID: caller.TicketID, about: sentAbout{Tickets: []string{caller.TicketID}}}
	if _, err := s.deliver(ctx, *agent, target.sourceID, target.reply, text, class); err != nil {
		return TicketPostResult{}, err
	}
	return TicketPostResult{To: to, Sent: true}, nil
}

// MCPBackend is the service as AgentMux's MCP server calls it: each tool
// reaches the method the worker CLIs or the brain's actions reach.
func (s *Service) MCPBackend() mcpserver.Backend { return mcpBackend{s} }

type mcpBackend struct{ s *Service }

func (b mcpBackend) Caller(ctx context.Context, token string) (mcpserver.Caller, error) {
	caller, err := b.s.TicketCaller(ctx, token)
	if err != nil {
		return mcpserver.Caller{}, mcpError(err)
	}
	return mcpserver.Caller{TicketID: caller.TicketID, AgentName: caller.AgentName, Dispatch: caller.Dispatch}, nil
}

func (b mcpBackend) Roster(ctx context.Context, token string) (any, error) {
	roster, err := b.s.TicketRoster(ctx, token)
	return roster, mcpError(err)
}

func (b mcpBackend) DispatchStart(ctx context.Context, token string, start mcpserver.DispatchStart) (any, error) {
	result, err := b.s.DispatchStart(ctx, DispatchRequest{
		Token: token, Worker: start.Worker, Title: start.Title, Instructions: start.Instructions,
		WithinCallerApproval: start.WithinCallerApproval,
	})
	return result, mcpError(err)
}

func (b mcpBackend) DispatchRead(ctx context.Context, token, id string, waitSeconds int) (any, error) {
	result, err := b.s.DispatchRead(ctx, DispatchRequest{Token: token, ID: id, WaitSeconds: waitSeconds})
	return result, mcpError(err)
}

func (b mcpBackend) Ask(ctx context.Context, token string, call mcpserver.AskCall) (mcpserver.AskState, error) {
	request := WorkerAskRequest{Token: token, Question: call.Question, ID: call.ID, PollSeconds: call.PollSeconds}
	method := WorkerAskCallStart
	if call.ID != "" {
		method = WorkerAskCallRead
	}
	result, err := b.s.WorkerAsk(ctx, method, request)
	if err != nil {
		return mcpserver.AskState{}, mcpError(err)
	}
	return mcpserver.AskState{ID: result.ID, Status: result.Status, Result: result}, nil
}

func (b mcpBackend) Post(ctx context.Context, token, to, text string) (any, error) {
	result, err := b.s.TicketPost(ctx, token, to, text)
	return result, mcpError(err)
}

// mcpError turns the service's refusals into the MCP server's.
func mcpError(err error) error {
	var refused DispatchError
	var elsewhere DispatchElsewhere
	switch {
	case err == nil:
		return nil
	case errors.As(err, &refused):
		return mcpserver.Refusal{Status: refused.Status, Message: refused.Message}
	case errors.As(err, &elsewhere):
		return mcpserver.Refusal{Status: http.StatusNotFound, Message: "this Ticket is not on this machine"}
	}
	return err
}
