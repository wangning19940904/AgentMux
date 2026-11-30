package network

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

func TestASignedRequestVerifiesWithItsHubsKeyOnly(t *testing.T) {
	alice, _ := GenerateIdentity()
	mallory, _ := GenerateIdentity()
	request, header, err := alice.NewSignedRequest(http.MethodPut, DirectoryCardsPath+"/reviewer",
		DirectoryReportBody{HubID: alice.HubID, Reason: "x"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifySignedRequest(alice.SignPublic, request, header); err != nil {
		t.Fatalf("alice's own request does not verify: %v", err)
	}
	if err := VerifySignedRequest(mallory.SignPublic, request, header); err == nil {
		t.Fatal("a request verified against another hub's key")
	}
	changed := request
	changed.Path = DirectoryCardsPath + "/other"
	if err := VerifySignedRequest(alice.SignPublic, changed, header); err == nil {
		t.Fatal("a request pointed at another route still verified")
	}
	changed = request
	changed.Payload = json.RawMessage(`{"hub_id":"` + alice.HubID + `","reason":"y"}`)
	if err := VerifySignedRequest(alice.SignPublic, changed, header); err == nil {
		t.Fatal("a request with another payload still verified")
	}
}

func TestReadSignedRequestRefusesARequestMeantForAnotherRoute(t *testing.T) {
	alice, _ := GenerateIdentity()
	signed, _, _ := alice.NewSignedRequest(http.MethodDelete, DirectoryCardsPath+"/reviewer", struct{}{}, time.Now())
	body, _ := json.Marshal(signed)

	r := httptest.NewRequest(http.MethodDelete, DirectoryCardsPath+"/reviewer", bytes.NewReader(body))
	if _, present, err := ReadSignedRequest(r); err != nil || !present {
		t.Fatalf("the request for its own route was refused: %v", err)
	}
	r = httptest.NewRequest(http.MethodPut, DirectoryCardsPath+"/reviewer", bytes.NewReader(body))
	if _, _, err := ReadSignedRequest(r); err == nil {
		t.Fatal("a DELETE's signature was taken for a PUT")
	}
	r = httptest.NewRequest(http.MethodDelete, DirectoryCardsPath+"/someone-else", bytes.NewReader(body))
	if _, _, err := ReadSignedRequest(r); err == nil {
		t.Fatal("a signature for one card was taken for another")
	}
	// A directory behind a proxy that adds a prefix still matches.
	r = httptest.NewRequest(http.MethodDelete, "/dir"+DirectoryCardsPath+"/reviewer", bytes.NewReader(body))
	if _, _, err := ReadSignedRequest(r); err != nil {
		t.Fatalf("a prefixed path was refused: %v", err)
	}
}

func TestAGetCarriesItsSignedRequestInAHeader(t *testing.T) {
	alice, _ := GenerateIdentity()
	signed, _, _ := alice.NewSignedRequest(http.MethodGet, DirectoryCardsPath, DirectoryQuery{Skill: "review"}, time.Now())
	header, err := encodeSignedRequestHeader(signed)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, DirectoryCardsPath+"?skill=review", nil)
	if _, present, _ := ReadSignedRequest(r); present {
		t.Fatal("a GET without the header was read as signed")
	}
	r.Header.Set(DirectoryRequestHeader, header)
	read, present, err := ReadSignedRequest(r)
	if err != nil || !present || read.RequestID != signed.RequestID {
		t.Fatalf("the GET's header was not read: %v %v %+v", present, err, read)
	}
	r.Header.Set(DirectoryRequestHeader, base64.StdEncoding.EncodeToString([]byte("{")))
	if _, _, err := ReadSignedRequest(r); err == nil {
		t.Fatal("a damaged header was read")
	}
}

func TestCardSearchTextCoversNameDescriptionSkillsAndTags(t *testing.T) {
	search, skills := cardSearchText(core.PublicCard{
		Name: "Code Reviewer", Description: "Reads Go",
		Skills: []core.CardSkill{{ID: "review", Name: "Pull Request Review", Tags: []string{"GoLang"}}},
	})
	for _, want := range []string{"code reviewer", "reads go", "pull request review", "golang"} {
		if !bytes.Contains([]byte(search), []byte(want)) {
			t.Errorf("search text %q lacks %q", search, want)
		}
	}
	if bytes.Contains([]byte(skills), []byte("reads go")) || !bytes.Contains([]byte(skills), []byte("review")) {
		t.Errorf("skill text %q is not the skills alone", skills)
	}
}

func TestDocumentDigestIgnoresWhenTheCardWasSigned(t *testing.T) {
	alice, _ := GenerateIdentity()
	card := core.PublicCard{Handle: "reviewer", Name: "Reviewer", Version: 1}
	first, _ := alice.SignCard(alice.Descriptor("Alice", nil, time.Now()), card)
	later, _ := alice.SignCard(alice.Descriptor("Alice", nil, time.Now().Add(time.Hour)), card)
	a, _ := documentDigest(first)
	b, _ := documentDigest(later)
	if a != b {
		t.Fatal("signing the same card again changed its digest")
	}
	moved, _ := alice.SignCard(alice.Descriptor("Alice", []string{"https://alice.example"}, time.Now()), card)
	if c, _ := documentDigest(moved); c == a {
		t.Fatal("a new address did not change the digest")
	}
}
