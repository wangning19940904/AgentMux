package mailbox

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/network"
)

const otherHub = "hxabcdefghijklmnop"

// fakeCards is a card book with the cards a test puts in it.
type fakeCards struct {
	local  map[string]core.Card       // by subject
	remote map[string]core.RemoteCard // by address
}

func (c *fakeCards) LocalCard(context.Context, string) (*core.Card, error)         { return nil, nil }
func (c *fakeCards) LocalCardByHandle(context.Context, string) (*core.Card, error) { return nil, nil }
func (c *fakeCards) LocalCardBySubject(_ context.Context, address string) (*core.Card, error) {
	if card, ok := c.local[address]; ok {
		return &card, nil
	}
	return nil, nil
}
func (c *fakeCards) ListLocalCards(context.Context) ([]core.Card, error) { return nil, nil }
func (c *fakeCards) Document(context.Context, core.Card) (core.CardDocument, error) {
	return core.CardDocument{}, nil
}
func (c *fakeCards) RemoteCard(context.Context, string) (*core.RemoteCard, error) { return nil, nil }
func (c *fakeCards) RemoteCardByAddress(_ context.Context, hubID, handle string) (*core.RemoteCard, error) {
	if card, ok := c.remote["agent:"+handle+"@"+hubID]; ok {
		return &card, nil
	}
	return nil, nil
}
func (c *fakeCards) SaveRemoteCard(context.Context, core.CardDocument, string, string) (*core.RemoteCard, error) {
	return nil, nil
}

func (c *fakeCards) publish(subject, id, mode string) {
	c.local[subject] = core.Card{ID: id, Subject: subject, PublicCard: core.PublicCard{Handle: id, Kind: core.CardKindAgent, InboundMode: mode}}
}

func (c *fakeCards) know(handle, name, ownerRef string) {
	c.remote["agent:"+handle+"@"+otherHub] = core.RemoteCard{ID: "rc_" + handle, HubID: otherHub, Handle: handle, Document: core.CardDocument{
		Card: core.PublicCard{Handle: handle, Kind: core.CardKindAgent, Name: name, OwnerName: "Carol", OwnerRef: ownerRef},
	}}
}

func remoteAgent(handle string) core.MailParty {
	return core.MailParty{Address: "agent:" + handle + "@" + otherHub, Kind: core.MailPartyAgent, Name: handle, Owner: "hub:" + otherHub + "/own_carol"}
}

// newPolicyFixture is a hub with Alice's planner, Bob's reviewer, both
// people and an administrator, and the network's controls on.
func newPolicyFixture(t *testing.T, more ...core.MailParty) (*fixture, *fakeCards) {
	t.Helper()
	parties := append([]core.MailParty{
		agent("planner", "ten_alice"), agent("reviewer", "ten_bob"),
		person("alice", "ten_alice", false), person("bob", "ten_bob", false), person("root", "", true),
	}, more...)
	f := newFixture(t, parties...)
	cards := &fakeCards{local: map[string]core.Card{}, remote: map[string]core.RemoteCard{}}
	f.service.SetPolicy(NewPolicy(PolicyOptions{Store: f.store, Cards: func() network.CardBook { return cards }}))
	return f, cards
}

func (f *fixture) befriend(a, b string) {
	f.t.Helper()
	contact, err := f.service.AddContact(context.Background(), root, a, b)
	if err != nil || contact.Status != core.MailContactAccepted {
		f.t.Fatalf("contact %s %s = %+v, %v", a, b, contact, err)
	}
}

func (f *fixture) setHub(limits core.NetworkLimits) {
	f.t.Helper()
	if _, err := f.service.SetHubPolicy(context.Background(), root, limits, nil); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) checkInbound(from, to core.MailParty) (core.MailMessage, error) {
	message := core.MailMessage{ID: "mail_in_" + f.clock.Format("150405.000000000"), From: from.Address, To: to.Address, Text: "hello", CreatedAt: f.clock}
	err := f.service.check(context.Background(), from, to, &message)
	if err == nil {
		_, err = f.store.InsertMailMessage(context.Background(), message)
	}
	return message, err
}

func refusedWith(t *testing.T, err error, words string) {
	t.Helper()
	if !IsRefusal(err) || !strings.Contains(err.Error(), words) {
		t.Fatalf("want a refusal saying %q, got %v", words, err)
	}
}

func TestWithNoPolicySetTheMailboxBehavesAsBefore(t *testing.T) {
	f := newFixture(t, agent("planner", "ten_alice"), agent("reviewer", "ten_bob"), person("alice", "ten_alice", false))
	refusedWith(t, func() error { _, err := f.send("agent:planner", "agent:reviewer", "hi"); return err }(), "not contacts")
	message := f.mustSend("person:alice", "agent:planner", "hi")
	if message.Thread != "" || message.Origin != nil {
		t.Fatalf("without a policy a message gets no thread or origin: %+v", message)
	}
	if limit, err := f.service.pairLimit(context.Background(), agent("planner", "ten_alice"), agent("reviewer", "ten_bob")); err != nil || limit != agentExchangeLimit {
		t.Fatalf("pair limit = %d, %v", limit, err)
	}
	if _, err := f.service.Blocks(context.Background(), root); !errors.Is(err, ErrNoPolicy) {
		t.Fatalf("the controls' routes say they are off: %v", err)
	}
}

func TestABlockBeatsAContactAndAnAnswer(t *testing.T) {
	f, _ := newPolicyFixture(t)
	ctx := context.Background()
	f.befriend("agent:planner", "agent:reviewer")
	f.mustSend("agent:reviewer", "agent:planner", "hi")
	block, err := f.service.AddBlock(ctx, alice, core.NetworkBlockAddress, "agent:reviewer", "spam", false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.send("agent:reviewer", "agent:planner", "again")
	refusedWith(t, err, "a block covers agent:reviewer")
	// The block covers both directions, and an answer to a party that wrote first.
	_, err = f.send("agent:planner", "agent:reviewer", "answer")
	refusedWith(t, err, "a block covers")
	reachable, err := f.service.Reachable(ctx, "agent:planner")
	if err != nil {
		t.Fatal(err)
	}
	for _, party := range reachable {
		if party.Address == "agent:reviewer" {
			t.Fatalf("a blocked party is not listed: %+v", reachable)
		}
	}
	if err := f.service.RemoveBlock(ctx, bob, block.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("only the owner who set a block lifts it: %v", err)
	}
	if err := f.service.RemoveBlock(ctx, alice, block.ID); err != nil {
		t.Fatal(err)
	}
	f.mustSend("agent:reviewer", "agent:planner", "after the block")
}

func TestABlockOnAHubOrARemoteOwnerCoversEveryPartyBehindIt(t *testing.T) {
	reviewer, helper := remoteAgent("reviewer"), remoteAgent("helper")
	f, cards := newPolicyFixture(t, reviewer, helper)
	ctx := context.Background()
	cards.know("reviewer", "Carol's reviewer", "own_carol")
	cards.know("helper", "Carol's helper", "own_carol")
	f.befriend("agent:planner", reviewer.Address)
	f.befriend("agent:planner", helper.Address)
	planner := agent("planner", "ten_alice")
	if _, err := f.checkInbound(reviewer, planner); err != nil {
		t.Fatalf("a contact on another hub may write: %v", err)
	}
	if _, err := f.service.AddBlock(ctx, alice, core.NetworkBlockOwner, otherHub+"/own_carol", "", false); err != nil {
		t.Fatal(err)
	}
	_, err := f.checkInbound(helper, planner)
	refusedWith(t, err, "a block covers "+otherHub+"/own_carol")
	_, err = f.send("agent:planner", reviewer.Address, "hi")
	refusedWith(t, err, "a block covers")

	g, _ := newPolicyFixture(t, reviewer)
	g.befriend("agent:planner", reviewer.Address)
	if _, err := g.service.AddBlock(ctx, alice, core.NetworkBlockHub, otherHub, "", false); err != nil {
		t.Fatal(err)
	}
	_, err = g.checkInbound(reviewer, planner)
	refusedWith(t, err, "a block covers "+otherHub)
	if _, err := g.service.AddBlock(ctx, alice, core.NetworkBlockHub, "not-a-hub", "", false); !IsRefusal(err) {
		t.Fatalf("a hub block needs a hub id: %v", err)
	}
}

func TestInboundModeContactsOnlyIsTheDefault(t *testing.T) {
	f, cards := newPolicyFixture(t, remoteAgent("reviewer"))
	planner := agent("planner", "ten_alice")
	cards.know("reviewer", "Carol's reviewer", "own_carol")
	_, err := f.send("agent:reviewer", "agent:planner", "hi")
	refusedWith(t, err, "not contacts")
	cards.publish("agent:planner", "card_planner", core.InboundContactsOnly)
	_, err = f.checkInbound(remoteAgent("reviewer"), planner)
	refusedWith(t, err, "not contacts")
}

func TestHubAndContactsAdmitsPartiesOfThisHubOnly(t *testing.T) {
	f, cards := newPolicyFixture(t, remoteAgent("reviewer"))
	cards.know("reviewer", "Carol's reviewer", "own_carol")
	cards.publish("agent:planner", "card_planner", core.InboundHubAndContacts)
	f.mustSend("agent:reviewer", "agent:planner", "a colleague on this hub")
	_, err := f.checkInbound(remoteAgent("reviewer"), agent("planner", "ten_alice"))
	refusedWith(t, err, "not contacts")
}

func TestOpenAdmitsAVerifiedStrangerAFewTimesADay(t *testing.T) {
	stranger, unknown := remoteAgent("reviewer"), remoteAgent("nobody")
	f, cards := newPolicyFixture(t, stranger, unknown)
	planner := agent("planner", "ten_alice")
	cards.know("reviewer", "Carol's reviewer", "own_carol")
	cards.publish("agent:planner", "card_planner", core.InboundOpen)
	_, err := f.checkInbound(unknown, planner)
	refusedWith(t, err, "not contacts")
	for index := 0; index < core.DefaultNetworkLimits().StrangerMessagesPerDay; index++ {
		message, err := f.checkInbound(stranger, planner)
		if err != nil {
			t.Fatalf("message %d: %v", index+1, err)
		}
		if message.Origin == nil || !message.Origin.Verified || message.Origin.Name != "Carol's reviewer" || message.Origin.Grant != core.GrantAsk {
			t.Fatalf("a stranger's message is marked with its origin: %+v", message.Origin)
		}
	}
	_, err = f.checkInbound(stranger, planner)
	refusedWith(t, err, "only 3 messages a day without being a contact")
	f.clock = f.clock.Add(24 * time.Hour)
	if _, err := f.checkInbound(stranger, planner); err != nil {
		t.Fatalf("the next day a stranger may write again: %v", err)
	}
}

func TestAMessageGetsAThreadAndAReplyKeepsIt(t *testing.T) {
	f, _ := newPolicyFixture(t)
	f.befriend("agent:planner", "agent:reviewer")
	first := f.mustSend("agent:planner", "agent:reviewer", "question")
	if !strings.HasPrefix(first.Thread, "th_") {
		t.Fatalf("thread = %q", first.Thread)
	}
	if reply := f.mustSend("agent:reviewer", "agent:planner", "answer"); reply.Thread != first.Thread {
		t.Fatalf("a reply keeps its thread: %q, want %q", reply.Thread, first.Thread)
	}
	f.clock = f.clock.Add(3 * time.Hour)
	if late := f.mustSend("agent:reviewer", "agent:planner", "one more thing"); late.Thread == first.Thread {
		t.Fatalf("after %s idle the same side starts a new thread", threadIdleGap)
	}
	f.clock = f.clock.Add(3 * time.Hour)
	reopened := f.mustSend("agent:reviewer", "agent:planner", "still there?")
	if answer := f.mustSend("agent:planner", "agent:reviewer", "yes"); answer.Thread != reopened.Thread {
		t.Fatalf("a late answer to the other side keeps its thread: %q, want %q", answer.Thread, reopened.Thread)
	}
	inbound := core.MailMessage{ID: "mail_x", From: "agent:reviewer", To: "agent:planner", Text: "x", Thread: first.Thread, CreatedAt: f.clock}
	f.dir.parties = append(f.dir.parties, agent("other", "ten_carol"))
	f.befriend("agent:other", "agent:planner")
	err := f.service.check(context.Background(), agent("other", "ten_carol"), agent("planner", "ten_alice"), &inbound)
	refusedWith(t, err, "belongs to another conversation")
}

func TestAThreadPausesAtItsTurnsAndContinuesAfterAPersonExtendsIt(t *testing.T) {
	f, _ := newPolicyFixture(t)
	ctx := context.Background()
	f.befriend("agent:planner", "agent:reviewer")
	f.setHub(core.NetworkLimits{ThreadTurns: 3})
	var thread string
	for index := 0; index < 3; index++ {
		from, to := "agent:planner", "agent:reviewer"
		if index%2 == 1 {
			from, to = to, from
		}
		thread = f.mustSend(from, to, "turn").Thread
	}
	_, err := f.send("agent:planner", "agent:reviewer", "turn 4")
	refusedWith(t, err, "is paused after 3 messages")
	_, err = f.send("agent:reviewer", "agent:planner", "turn 4 again")
	refusedWith(t, err, "extend thread "+thread)
	f.clock = f.clock.Add(5 * time.Hour)
	_, err = f.send("agent:planner", "agent:reviewer", "a new thread after a while")
	refusedWith(t, err, "is paused")
	// Both owners were told once, by their own agent.
	told := map[string]int{}
	for _, got := range f.world.deliveries() {
		if strings.HasPrefix(got.where, "person ") && got.message.Kind == core.MailKindNotify {
			told[got.where]++
			if !strings.Contains(got.message.Text, "paused after 3 messages") {
				t.Fatalf("notice = %q", got.message.Text)
			}
		}
	}
	if told["person alice"] != 1 || told["person bob"] != 1 {
		t.Fatalf("told = %v", told)
	}
	threads, err := f.service.Threads(ctx, alice)
	if err != nil || len(threads) != 1 || !threads[0].Paused || !threads[0].CanExtend || threads[0].Limit != 3 {
		t.Fatalf("threads = %+v, %v", threads, err)
	}
	if others, err := f.service.Threads(ctx, Viewer{Address: "person:carol", Owner: "ten_carol"}); err != nil || len(others) != 0 {
		t.Fatalf("a person sees only their parties' threads: %+v, %v", others, err)
	}
	if _, err := f.service.ExtendThread(ctx, Viewer{Address: "person:carol", Owner: "ten_carol"}, thread); !errors.Is(err, ErrForbidden) {
		t.Fatalf("only an owner of a side extends a thread: %v", err)
	}
	extended, err := f.service.ExtendThread(ctx, bob, thread)
	if err != nil || extended.Paused || extended.Limit != 6 {
		t.Fatalf("extended = %+v, %v", extended, err)
	}
	if message := f.mustSend("agent:planner", "agent:reviewer", "turn 4"); message.Thread != thread {
		t.Fatalf("the conversation goes on in its thread: %q", message.Thread)
	}
}

func TestAgentsOfOneOwnerHaveNoThreadLimit(t *testing.T) {
	f, _ := newPolicyFixture(t, agent("builder", "ten_alice"))
	f.setHub(core.NetworkLimits{ThreadTurns: 1, QuietBurst: 1})
	for index := 0; index < 4; index++ {
		f.mustSend("agent:planner", "agent:builder", "go on")
	}
}

func TestAPersonsMessageResetsTheQuietBurst(t *testing.T) {
	f, _ := newPolicyFixture(t)
	f.befriend("agent:planner", "agent:reviewer")
	f.setHub(core.NetworkLimits{QuietBurst: 3})
	for index := 0; index < 3; index++ {
		f.mustSend("agent:planner", "agent:reviewer", "burst")
	}
	_, err := f.send("agent:planner", "agent:reviewer", "one too many")
	refusedWith(t, err, "with no person writing")
	f.mustSend("person:alice", "agent:planner", "carry on")
	f.mustSend("agent:planner", "agent:reviewer", "after a person looked")
}

func TestThePairLimitComesFromTheEffectiveLimits(t *testing.T) {
	f, _ := newPolicyFixture(t)
	f.befriend("agent:planner", "agent:reviewer")
	f.setHub(core.NetworkLimits{PairPerHour: 2})
	f.mustSend("agent:planner", "agent:reviewer", "one")
	f.mustSend("agent:reviewer", "agent:planner", "two")
	_, err := f.send("agent:planner", "agent:reviewer", "three")
	refusedWith(t, err, "in the last hour")
}

func TestAContactMayCauseOnlySoManyTurnsADay(t *testing.T) {
	f, _ := newPolicyFixture(t)
	ctx := context.Background()
	f.befriend("agent:planner", "agent:reviewer")
	if _, err := f.service.SetContactPolicy(ctx, alice, "agent:planner", "agent:reviewer", core.NetworkLimits{ContactTurnsPerDay: 2}, ""); err != nil {
		t.Fatal(err)
	}
	f.mustSend("agent:reviewer", "agent:planner", "one")
	f.mustSend("agent:reviewer", "agent:planner", "two")
	_, err := f.send("agent:reviewer", "agent:planner", "three")
	refusedWith(t, err, "reached the 2 messages a day")
	f.clock = f.clock.Add(24 * time.Hour)
	f.mustSend("agent:reviewer", "agent:planner", "the next day")
}

func TestALooserLowerLevelLimitIsRefused(t *testing.T) {
	f, cards := newPolicyFixture(t)
	ctx := context.Background()
	f.befriend("agent:planner", "agent:reviewer")
	if _, err := f.service.SetHubPolicy(ctx, root, core.NetworkLimits{ThreadTurns: 50}, nil); !IsRefusal(err) || !strings.Contains(err.Error(), "thread_turns 50 is looser than the defaults 12") {
		t.Fatalf("hub: %v", err)
	}
	if _, err := f.service.SetHubPolicy(ctx, alice, core.NetworkLimits{ThreadTurns: 5}, nil); !errors.Is(err, ErrForbidden) {
		t.Fatalf("the hub's limits are the administrators': %v", err)
	}
	cards.publish("agent:planner", "card_planner", core.InboundContactsOnly)
	if _, err := f.service.SetHubPolicy(ctx, root, core.NetworkLimits{ThreadTurns: 8}, map[string]core.NetworkLimits{"card_planner": {ThreadTurns: 6}}); err != nil {
		t.Fatal(err)
	}
	_, err := f.service.SetContactPolicy(ctx, alice, "agent:planner", "agent:reviewer", core.NetworkLimits{ThreadTurns: 7}, "")
	refusedWith(t, err, "thread_turns 7 is looser than the card's and hub's 6")
	if _, err := f.service.SetContactPolicy(ctx, bob, "agent:planner", "agent:reviewer", core.NetworkLimits{ThreadTurns: 4}, ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("only the owner of the local side sets its contact's limits: %v", err)
	}
	view, err := f.service.SetContactPolicy(ctx, alice, "agent:planner", "agent:reviewer", core.NetworkLimits{ThreadTurns: 4, ContactTokensPerDay: 5000}, core.GrantDelegate)
	if err != nil || view.Effective.ThreadTurns != 4 || view.Grant != core.GrantDelegate || view.Limits.ContactTokensPerDay != 5000 || !strings.Contains(strings.Join(view.Notes, " "), "not enforced") {
		t.Fatalf("view = %+v, %v", view, err)
	}
	if _, err := f.service.SetContactPolicy(ctx, alice, "agent:planner", "agent:reviewer", core.NetworkLimits{}, "everything"); !IsRefusal(err) {
		t.Fatalf("a grant is ask or delegate: %v", err)
	}
}

func TestAMessageFromAnotherOwnerCarriesItsOriginToTheAgent(t *testing.T) {
	f, _ := newPolicyFixture(t, agent("builder", "ten_alice"))
	ctx := context.Background()
	f.befriend("agent:planner", "agent:reviewer")
	f.mustSend("agent:reviewer", "agent:planner", "please look")
	f.mustSend("agent:builder", "agent:planner", "from a colleague")
	f.mustSend("person:root", "agent:reviewer", "from an administrator")
	got := f.world.deliveries()
	if len(got) != 3 {
		t.Fatalf("deliveries = %+v", got)
	}
	origin := got[0].message.Origin
	if origin == nil || origin.Name != "Reviewer" || !origin.Verified || origin.Grant != core.GrantAsk || len(origin.Owners) != 1 || origin.Owners[0] != "person:alice" {
		t.Fatalf("origin = %+v", origin)
	}
	if got[1].message.Origin != nil || got[2].message.Origin != nil {
		t.Fatalf("one owner's parties and administrators send no origin: %+v", got)
	}
	if _, err := f.service.SetContactPolicy(ctx, alice, "agent:planner", "agent:reviewer", core.NetworkLimits{}, core.GrantDelegate); err != nil {
		t.Fatal(err)
	}
	// A message that waits for its recipient keeps its origin on a later try.
	f.world.agentErr = errors.New("busy")
	waiting, err := f.send("agent:reviewer", "agent:planner", "now delegate")
	if err != nil || waiting.DeliveredAt != nil {
		t.Fatalf("waiting = %+v, %v", waiting, err)
	}
	f.world.agentErr = nil
	f.service.Retry(ctx)
	got = f.world.deliveries()
	if last := got[len(got)-1].message; last.ID != waiting.ID || last.Origin == nil || last.Origin.Grant != core.GrantDelegate {
		t.Fatalf("retried = %+v", last)
	}
}

func TestAnAgentOnALinkedMachineLearnsItsOwnersAsThatMachineNamesThem(t *testing.T) {
	builder := core.MailParty{Address: "agent:builder@dev_bob", Kind: core.MailPartyAgent, Name: "Builder", Owner: "ten_bob", Machine: "Bob's laptop"}
	f, _ := newPolicyFixture(t, builder)
	f.dir.devices["dev_bob"] = [2]string{"ten_bob", "Bob's laptop"}
	f.befriend("agent:planner", builder.Address)
	f.mustSend("agent:planner", builder.Address, "hi")
	got := f.world.deliveries()
	if len(got) != 1 || got[0].where != "device dev_bob" || got[0].message.Origin == nil || got[0].message.Origin.Owners[0] != "person:bob@hub" {
		t.Fatalf("deliveries = %+v", got)
	}
}
