package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

func TestDeleteAccountKeepingData(t *testing.T) {
	testDeleteAccount(t, newAccountStore(t), false)
}

func TestDeleteAccountWithData(t *testing.T) {
	testDeleteAccount(t, newAccountStore(t), true)
}

func TestDeleteAccountOnPostgres(t *testing.T) {
	st := openPostgresIntegrationStore(t)
	testDeleteAccount(t, st, true)
}

// accountFixture is a member with one of each thing an account owns, beside
// an administrator who owns the same kinds of things.
type accountFixture struct {
	root, bob          *core.Account
	bobDevice, rootDev *core.Device
	bobCard, rootCard  string
	bobContact         string
	bobToken           string
}

func newAccountFixture(t *testing.T, st *Store) accountFixture {
	t.Helper()
	ctx := context.Background()
	var f accountFixture
	var err error
	if f.root, err = st.CreateFirstAdmin(ctx, NewAccount{Login: "root", Password: "root-password-1"}); err != nil {
		t.Fatal(err)
	}
	if f.bob, err = st.CreateAccount(ctx, NewAccount{Login: "bob", Password: "bob-password-1"}); err != nil {
		t.Fatal(err)
	}
	pair := func(owner, name string) *core.Device {
		code, err := st.CreateOwnedDevicePairingCode(ctx, name, owner)
		if err != nil {
			t.Fatal(err)
		}
		device, _, err := st.RedeemDevicePairingCode(ctx, code.Code, core.DeviceInfo{Hostname: name})
		if err != nil {
			t.Fatal(err)
		}
		return device
	}
	f.bobDevice, f.rootDev = pair(f.bob.ID, "bob-laptop"), pair(f.root.ID, "root-server")
	if _, err := st.CreateOwnedDevicePairingCode(ctx, "bob-spare", f.bob.ID); err != nil {
		t.Fatal(err)
	}
	if f.bobToken, _, err = st.CreateAccountSession(ctx, f.bob.ID, core.SignInMethodPassword, "test", "127.0.0.1", time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertPushSubscription(ctx, core.PushSubscription{ID: "push_bob", Subscriber: "account:" + f.bob.ID,
		Endpoint: "https://push.example/bob", P256dh: "k", Auth: "a"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	card := func(id, handle, owner string) string {
		if err := st.InsertNetworkCard(ctx, core.Card{PublicCard: core.PublicCard{Handle: handle, Kind: core.CardKindPerson},
			ID: id, OwnerAccountID: owner, Visibility: "private"}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	f.bobCard, f.rootCard = card("card_bob", "bob", f.bob.ID), card("card_root", "root", "")
	f.bobContact = "contact_bob"
	if err := st.SaveNetworkContact(ctx, core.NetworkContact{ID: f.bobContact, RequestID: "req1", Direction: "outgoing",
		Status: core.NetworkContactAccepted, LocalCardID: f.bobCard, LocalHandle: "bob", LocalAddress: "person:bob",
		OwnerAccountID: f.bob.ID, RemoteHubID: "hub_other", RemoteHandle: "x", RemoteAddress: "agent:x@hub_other",
		RequestedAt: now, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for _, message := range []core.MailMessage{
		{ID: "m1", From: "agent:a1", To: "person:bob", Text: "hi bob", CreatedAt: now},
		{ID: "m2", From: "person:bob", To: "agent:a1", Text: "hi", CreatedAt: now},
		{ID: "m3", From: "agent:a1", To: "person:root", Text: "hi root", CreatedAt: now},
	} {
		if _, err := st.InsertMailMessage(ctx, message); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.UpsertMailContact(ctx, core.MailContact{ID: "mc_bob", A: "agent:a1", B: "person:bob",
		Status: core.MailContactAccepted, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	return f
}

func testDeleteAccount(t *testing.T, st *Store, deleteData bool) {
	ctx := context.Background()
	f := newAccountFixture(t, st)

	data, err := st.AccountData(ctx, f.bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if *data != (AccountData{Devices: 1, PairingCodes: 1, NetworkCards: 1, Messages: 2}) {
		t.Fatalf("data = %+v", *data)
	}
	if _, err := st.AccountData(ctx, "acct_missing"); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("data of missing = %v", err)
	}
	// The only active administrator stays.
	if _, err := st.DeleteAccount(ctx, f.root.ID, deleteData); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("delete last admin = %v", err)
	}
	if _, err := st.DeleteAccount(ctx, "acct_missing", deleteData); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("delete missing = %v", err)
	}

	deleted, err := st.DeleteAccount(ctx, f.bob.ID, deleteData)
	if err != nil {
		t.Fatal(err)
	}
	if deleted.Account.Login != "bob" {
		t.Fatalf("deleted = %+v", deleted.Account)
	}
	if account, _ := st.GetAccount(ctx, f.bob.ID); account != nil {
		t.Fatal("the account is still there")
	}
	if state, _ := st.AccountLoginState(ctx, "bob"); state != LoginUnregistered {
		t.Fatalf("login state = %s", state)
	}
	if account, _ := st.AuthenticateAccountSession(ctx, f.bobToken); account != nil {
		t.Fatal("the session still resolves")
	}
	if subs, _ := st.ListPushSubscriptions(ctx, "account:"+f.bob.ID); len(subs) != 0 {
		t.Fatalf("push subscriptions = %+v", subs)
	}

	device, _ := st.GetDevice(ctx, f.bobDevice.ID)
	card, _ := st.GetNetworkCard(ctx, f.bobCard)
	contact, _ := st.GetNetworkContact(ctx, f.bobContact)
	messages, _ := st.ListMailConversation(ctx, "agent:a1", "person:bob", 10)
	mailContact, _ := st.GetMailContact(ctx, "agent:a1", "person:bob")
	if deleteData {
		if device != nil || card != nil || contact != nil || len(messages) != 0 || mailContact != nil {
			t.Fatalf("data left: device %+v card %+v contact %+v messages %d mail contact %+v",
				device, card, contact, len(messages), mailContact)
		}
		if len(deleted.RemovedDevices) != 1 || deleted.RemovedDevices[0] != f.bobDevice.ID {
			t.Fatalf("removed devices = %v", deleted.RemovedDevices)
		}
	} else {
		if device == nil || device.OwnerAccountID != "" {
			t.Fatalf("kept device = %+v", device)
		}
		if card == nil || card.OwnerAccountID != "" {
			t.Fatalf("kept card = %+v", card)
		}
		if contact == nil || contact.OwnerAccountID != "" {
			t.Fatalf("kept contact = %+v", contact)
		}
		if len(messages) != 2 || mailContact == nil {
			t.Fatalf("kept messages %d, mail contact %+v", len(messages), mailContact)
		}
		if len(deleted.RemovedDevices) != 0 {
			t.Fatalf("removed devices = %v", deleted.RemovedDevices)
		}
	}
	// What the administrator owns is untouched either way.
	if device, _ := st.GetDevice(ctx, f.rootDev.ID); device == nil || device.OwnerAccountID != f.root.ID {
		t.Fatalf("administrator's device = %+v", device)
	}
	if card, _ := st.GetNetworkCard(ctx, f.rootCard); card == nil {
		t.Fatal("administrator's card is gone")
	}
	if messages, _ := st.ListMailConversation(ctx, "agent:a1", "person:root", 10); len(messages) != 1 {
		t.Fatalf("administrator's messages = %d", len(messages))
	}
}
