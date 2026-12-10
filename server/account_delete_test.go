package server

import (
	"context"
	"net/http"
	"testing"

	"github.com/wangning19940904/AgentMux/config"
	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/store"
)

// An administrator deletes another account, with its data or keeping it; a
// member cannot, nobody deletes the account they are signed in with, and the
// deleted account's sign-ins end at once.
func TestDeleteAccountEndpoints(t *testing.T) {
	host := newAccountHost(t, true)
	ctx := context.Background()
	bridge := host.bearer(t, "bridge-secret")
	bridge.mustOK(http.MethodPost, "/api/v1/auth/setup", map[string]string{"login": "root", "password": "root-password-1"}, nil)
	for _, login := range []string{"bob", "carol"} {
		bridge.mustOK(http.MethodPost, "/api/v1/accounts", map[string]any{"login": login, "password": login + "-password-1"}, nil)
	}
	root, _ := host.st.GetAccountByLogin(ctx, "root")
	bob, _ := host.st.GetAccountByLogin(ctx, "bob")
	carol, _ := host.st.GetAccountByLogin(ctx, "carol")
	pair := func(owner string) *core.Device {
		t.Helper()
		code, err := host.st.CreateOwnedDevicePairingCode(ctx, "laptop", owner)
		if err != nil {
			t.Fatal(err)
		}
		device, _, err := host.st.RedeemDevicePairingCode(ctx, code.Code, core.DeviceInfo{Hostname: "laptop"})
		if err != nil {
			t.Fatal(err)
		}
		return device
	}
	bobDevice, carolDevice := pair(bob.ID), pair(carol.ID)

	admin := host.browser(t)
	if code := admin.signIn("root", "root-password-1"); code != http.StatusOK {
		t.Fatalf("root sign-in = %d", code)
	}
	member := host.browser(t)
	if code := member.signIn("bob", "bob-password-1"); code != http.StatusOK {
		t.Fatalf("bob sign-in = %d", code)
	}
	if code := member.do(http.MethodPost, "/api/v1/accounts/delete", map[string]any{"id": carol.ID}, nil); code != http.StatusForbidden {
		t.Fatalf("member delete = %d", code)
	}
	if code := admin.do(http.MethodPost, "/api/v1/accounts/delete", map[string]any{"id": root.ID}, nil); code != http.StatusConflict {
		t.Fatalf("delete self = %d", code)
	}
	if code := admin.do(http.MethodPost, "/api/v1/accounts/delete", map[string]any{"id": "acct_missing"}, nil); code != http.StatusNotFound {
		t.Fatalf("delete missing = %d", code)
	}

	var data store.AccountData
	admin.mustOK(http.MethodGet, "/api/v1/accounts/data?id="+bob.ID, nil, &data)
	if data.Devices != 1 {
		t.Fatalf("bob's data = %+v", data)
	}

	// Deleting with the data unpairs bob's device and signs bob out.
	admin.mustOK(http.MethodPost, "/api/v1/accounts/delete", map[string]any{"id": bob.ID, "delete_data": true}, nil)
	if account, _ := host.st.GetAccount(ctx, bob.ID); account != nil {
		t.Fatal("bob is still there")
	}
	if device, _ := host.st.GetDevice(ctx, bobDevice.ID); device != nil {
		t.Fatalf("bob's device = %+v", device)
	}
	if state := member.session(); state.Account != nil {
		t.Fatalf("bob is still signed in: %+v", state.Account)
	}

	// Keeping it hands carol's device to the administrators.
	admin.mustOK(http.MethodPost, "/api/v1/accounts/delete", map[string]any{"id": carol.ID}, nil)
	if device, _ := host.st.GetDevice(ctx, carolDevice.ID); device == nil || device.OwnerAccountID != "" {
		t.Fatalf("carol's device = %+v", device)
	}
}

// Deleting through a standby deletes on the primary, which keeps the
// accounts.
func TestAStandbyDeletesAccountsOnThePrimary(t *testing.T) {
	const token = "node-bridge-token"
	withToken := func(cfg *config.Config) { cfg.Bridge.Enabled, cfg.Bridge.Token = true, token }
	hub := newLiveServer(t, nil)
	standby := newLiveServer(t, withToken)
	standby.followsForTest = true
	hub.standbyForTest = joinNode(t, hub, standby, token)
	ctx := context.Background()
	if _, err := hub.st.CreateFirstAdmin(ctx, store.NewAccount{Login: "root", Password: "root-password-1"}); err != nil {
		t.Fatal(err)
	}
	bob, err := hub.st.CreateAccount(ctx, store.NewAccount{Login: "bob", Password: "bob-password-1"})
	if err != nil {
		t.Fatal(err)
	}
	admin := &browser{t: t, host: accountHost{srv: standby.Server, st: standby.st, url: standby.url}, client: http.DefaultClient,
		bearer: token, plain: true}
	var data store.AccountData
	admin.mustOK(http.MethodGet, "/api/v1/accounts/data?id="+bob.ID, nil, &data)
	admin.mustOK(http.MethodPost, "/api/v1/accounts/delete", map[string]any{"id": bob.ID}, nil)
	if account, _ := hub.st.GetAccount(ctx, bob.ID); account != nil {
		t.Fatal("bob is still on the primary")
	}
}
