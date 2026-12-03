package core

import (
	"context"
	"testing"
)

type resolverStub struct{ AgentSession }

func (resolverStub) ResolveInteraction(context.Context, string, AgentInteractionResponse) error {
	return nil
}

type relayReportingStub struct {
	resolverStub
	relays bool
}

func (s relayReportingStub) RelaysApprovals() bool { return s.relays }

func TestRelaysApprovals(t *testing.T) {
	for name, tc := range map[string]struct {
		session any
		want    bool
	}{
		"plain session":       {struct{ AgentSession }{}, false},
		"resolver":            {resolverStub{}, true},
		"resolver, relay off": {relayReportingStub{relays: false}, false},
		"resolver, relay on":  {relayReportingStub{relays: true}, true},
	} {
		if got := relaysApprovals(tc.session); got != tc.want {
			t.Errorf("%s: relaysApprovals = %v, want %v", name, got, tc.want)
		}
	}
}
