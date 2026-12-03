package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

func TestADirectoryInviteAdmitsOneHubOnce(t *testing.T) {
	pushStores(t, func(t *testing.T, st *Store) {
		ctx := context.Background()
		now := time.Now().UTC()
		if err := st.CreateDirectoryInvite(ctx, DirectoryInvite{ID: "inv-1", CreatedAt: now}, "hash-1"); err != nil {
			t.Fatal(err)
		}
		past := now.Add(-time.Hour)
		if err := st.CreateDirectoryInvite(ctx, DirectoryInvite{ID: "inv-2", CreatedAt: now, ExpiresAt: &past}, "hash-2"); err != nil {
			t.Fatal(err)
		}
		alice := DirectoryHub{HubID: "hxaaaaaaaaaaaaaaaa", Name: "Alice", Endpoints: []string{"https://a"}, SignKey: "s", BoxKey: "b"}
		if err := st.JoinDirectoryHub(ctx, alice, "hash-1", now); err != nil {
			t.Fatal(err)
		}
		bob := alice
		bob.HubID = "hxbbbbbbbbbbbbbbbb"
		for _, hash := range []string{"hash-1", "hash-2", "hash-none"} {
			if err := st.JoinDirectoryHub(ctx, bob, hash, now); !errors.Is(err, ErrInviteNotUsable) {
				t.Fatalf("%s: %v", hash, err)
			}
		}
		if hub, _ := st.GetDirectoryHub(ctx, bob.HubID); hub != nil {
			t.Fatalf("a refused hub was kept: %+v", hub)
		}
		hub, err := st.GetDirectoryHub(ctx, alice.HubID)
		if err != nil || hub == nil || hub.InviteID != "inv-1" || hub.Endpoints[0] != "https://a" {
			t.Fatalf("alice: %+v %v", hub, err)
		}
		invites, _ := st.ListDirectoryInvites(ctx)
		if len(invites) != 2 {
			t.Fatalf("invites: %+v", invites)
		}
		for _, invite := range invites {
			if invite.ID == "inv-1" && (invite.UsedAt == nil || invite.UsedBy != alice.HubID) {
				t.Fatalf("the spent invite: %+v", invite)
			}
			if invite.ID == "inv-2" && (invite.ExpiresAt == nil || invite.UsedAt != nil) {
				t.Fatalf("the expired invite: %+v", invite)
			}
		}
	})
}

func TestDirectorySearchMatchesWordsLiterallyAndSkipsBannedHubs(t *testing.T) {
	pushStores(t, func(t *testing.T, st *Store) {
		ctx := context.Background()
		now := time.Now().UTC()
		for i, id := range []string{"hxaaaaaaaaaaaaaaaa", "hxbbbbbbbbbbbbbbbb"} {
			hash := "hash-" + id
			_ = st.CreateDirectoryInvite(ctx, DirectoryInvite{ID: id, CreatedAt: now}, hash)
			if err := st.JoinDirectoryHub(ctx, DirectoryHub{HubID: id, SignKey: "s", BoxKey: "b"}, hash, now); err != nil {
				t.Fatal(err)
			}
			if err := st.PutDirectoryCard(ctx, DirectoryCard{HubID: id, Handle: "card", Version: i + 1, Document: []byte(`{}`),
				SearchText: "100% go reviewer", SkillText: "review", UpdatedAt: now}); err != nil {
				t.Fatal(err)
			}
		}
		_ = st.PutDirectoryCard(ctx, DirectoryCard{HubID: "hxaaaaaaaaaaaaaaaa", Handle: "other", Version: 1, Document: []byte(`{}`),
			SearchText: "1000 python", SkillText: "write_docs", UpdatedAt: now})

		search := func(s DirectorySearch) []DirectoryCard {
			cards, err := st.SearchDirectoryCards(ctx, s)
			if err != nil {
				t.Fatal(err)
			}
			return cards
		}
		if got := search(DirectorySearch{Words: []string{"100%"}}); len(got) != 2 {
			t.Fatalf("100%%: %+v", got)
		}
		if got := search(DirectorySearch{Skill: "write_"}); len(got) != 1 || got[0].Handle != "other" {
			t.Fatalf("write_: %+v", got)
		}
		if got := search(DirectorySearch{Skill: "write%"}); len(got) != 0 {
			t.Fatalf("a %% is a wildcard: %+v", got)
		}
		if got := search(DirectorySearch{Words: []string{"go", "reviewer"}, Limit: 1}); len(got) != 1 || got[0].HubID != "hxaaaaaaaaaaaaaaaa" {
			t.Fatalf("first page: %+v", got)
		}
		if got := search(DirectorySearch{Words: []string{"go"}, AfterHub: "hxaaaaaaaaaaaaaaaa", AfterHandle: "card"}); len(got) != 1 ||
			got[0].HubID != "hxbbbbbbbbbbbbbbbb" {
			t.Fatalf("second page: %+v", got)
		}
		if found, err := st.SetDirectoryHubBan(ctx, "hxaaaaaaaaaaaaaaaa", true, "spam", now); !found || err != nil {
			t.Fatalf("ban: %v %v", found, err)
		}
		if got := search(DirectorySearch{}); len(got) != 1 || got[0].HubID != "hxbbbbbbbbbbbbbbbb" {
			t.Fatalf("after the ban: %+v", got)
		}
		hubs, _ := st.ListDirectoryHubs(ctx)
		if len(hubs) != 2 || hubs[0].BannedAt == nil || hubs[0].BanReason != "spam" || hubs[0].Cards != 2 {
			t.Fatalf("hubs: %+v", hubs)
		}
	})
}

func TestADirectorySeesEachRequestIDOnce(t *testing.T) {
	pushStores(t, func(t *testing.T, st *Store) {
		ctx := context.Background()
		now := time.Now()
		if fresh, err := st.SeeDirectoryRequest(ctx, "hxa", "req-1", now, now.Add(-time.Hour)); !fresh || err != nil {
			t.Fatalf("first: %v %v", fresh, err)
		}
		if fresh, _ := st.SeeDirectoryRequest(ctx, "hxa", "req-1", now, now.Add(-time.Hour)); fresh {
			t.Fatal("a request id was taken twice")
		}
		if fresh, _ := st.SeeDirectoryRequest(ctx, "hxb", "req-1", now, now.Add(-time.Hour)); !fresh {
			t.Fatal("another hub's request id was refused")
		}
	})
}

func TestAHubRemembersWhatItPublishedWhereUntilItLeaves(t *testing.T) {
	pushStores(t, func(t *testing.T, st *Store) {
		ctx := context.Background()
		now := time.Now().UTC()
		directory := JoinedDirectory{ID: "dir-1", URL: "https://dir", HubID: "hxdddddddddddddddd", SignKey: "s", BoxKey: "b", JoinedAt: now}
		if err := st.SaveJoinedDirectory(ctx, directory); err != nil {
			t.Fatal(err)
		}
		again := directory
		again.ID = "dir-2"
		if err := st.SaveJoinedDirectory(ctx, again); err == nil {
			t.Fatal("the same directory was joined twice")
		}
		if err := st.SaveDirectoryPublication(ctx, DirectoryPublication{DirectoryID: "dir-1", Handle: "reviewer", CardID: "c1",
			Version: 1, Digest: "d1", PublishedAt: now}); err != nil {
			t.Fatal(err)
		}
		_ = st.SaveDirectoryPublication(ctx, DirectoryPublication{DirectoryID: "dir-1", Handle: "reviewer", CardID: "c1",
			Version: 2, Digest: "d2", PublishedAt: now})
		publications, _ := st.ListDirectoryPublications(ctx, "dir-1")
		if len(publications) != 1 || publications[0].Version != 2 || publications[0].Digest != "d2" {
			t.Fatalf("publications: %+v", publications)
		}
		if err := st.SetJoinedDirectorySync(ctx, "dir-1", now, "unreachable"); err != nil {
			t.Fatal(err)
		}
		got, _ := st.GetJoinedDirectoryByHub(ctx, directory.HubID)
		if got == nil || got.LastSyncAt == nil || got.LastError != "unreachable" {
			t.Fatalf("joined: %+v", got)
		}
		if found, err := st.DeleteJoinedDirectory(ctx, "dir-1"); !found || err != nil {
			t.Fatalf("leave: %v %v", found, err)
		}
		if publications, _ := st.ListDirectoryPublications(ctx, "dir-1"); len(publications) != 0 {
			t.Fatalf("publications after leaving: %+v", publications)
		}
	})
}

// Seen in the network test of 2026-11-28: a card imported from a directory
// kept the source of the link it had come by earlier. Automatic saves keep
// the source; an import from a directory names the directory.
func TestADirectoryImportNamesTheDirectoryAsTheCardsSource(t *testing.T) {
	pushStores(t, func(t *testing.T, st *Store) {
		ctx := context.Background()
		now := time.Now().UTC()
		card := core.RemoteCard{ID: "rcard_1", HubID: "hxaaaaaaaaaaaaaaaa", Handle: "reviewer", Source: core.RemoteCardFromLink, CreatedAt: now, UpdatedAt: now}
		if _, err := st.UpsertNetworkRemoteCard(ctx, card); err != nil {
			t.Fatal(err)
		}
		card.ID, card.Source = "rcard_2", core.RemoteCardFromRequest
		if saved, err := st.UpsertNetworkRemoteCard(ctx, card); err != nil || saved.Source != core.RemoteCardFromLink {
			t.Fatalf("an automatic save changed the source: %+v %v", saved, err)
		}
		card.ID, card.Source = "rcard_3", core.RemoteCardFromDirectory+":dir_1"
		if saved, err := st.UpsertNetworkRemoteCard(ctx, card); err != nil || saved.Source != card.Source || saved.ID != "rcard_1" {
			t.Fatalf("a directory import keeps the old source: %+v %v", saved, err)
		}
	})
}
