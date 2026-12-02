package mcpserver

import "fmt"

// Access is what a tool may do, declared once per tool in toolAccess. The
// server will not serve a tool without a declaration, and the class decides
// the checks the server makes before the handler runs (authorize). Every
// class acts for the caller's own Ticket only: the token names it, and no
// tool takes another Ticket's id.
type Access string

const (
	// AccessReads reads what the caller's Ticket may see and changes
	// nothing.
	AccessReads Access = "reads"
	// AccessWritesOwnTicket records something on the caller's own Ticket,
	// such as a question for its router.
	AccessWritesOwnTicket Access = "writes_own_ticket"
	// AccessSendsMessages sends a message as the caller's agent, to an
	// address the agent may write to.
	AccessSendsMessages Access = "sends_messages"
	// AccessStartsWork starts work on another worker. It needs an agent
	// that allows dispatch, and the new work is held to the caller's
	// approval mode: a child may never run in a broader one.
	AccessStartsWork Access = "starts_work"
)

// toolAccess is the one table of every tool's access class.
var toolAccess = map[string]Access{
	toolRoster:        AccessReads,
	toolDispatchRead:  AccessReads,
	toolAskRead:       AccessReads,
	toolAsk:           AccessWritesOwnTicket,
	toolPost:          AccessSendsMessages,
	toolDispatchStart: AccessStartsWork,
}

func knownAccess(access Access) bool {
	switch access {
	case AccessReads, AccessWritesOwnTicket, AccessSendsMessages, AccessStartsWork:
		return true
	}
	return false
}

// available reports whether a caller is offered a tool of this class at
// all: starting helpers needs an agent that allows dispatch.
func (a Access) available(caller Caller) bool {
	return a != AccessStartsWork || caller.Dispatch
}

// authorize is the check every call of the class passes before its handler
// runs. The services check again, under their own locks; this keeps a
// caller from reaching a handler its class does not allow.
func (a Access) authorize(caller Caller) error {
	if !knownAccess(a) {
		return fmt.Errorf("this tool has no access class")
	}
	if !a.available(caller) {
		return fmt.Errorf("%s does not let its workers start helpers", caller.AgentName)
	}
	return nil
}

// narrow holds a start to the caller's approval mode. A handler of
// AccessStartsWork builds its request through this, and a test checks that
// each one does.
func narrow(request DispatchStart) DispatchStart {
	request.WithinCallerApproval = true
	return request
}
