package superagent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPersonaIsSeededOnceAndNeverOverwritten(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	text, seed, err := h.service.Persona(ctx, h.agent.ID)
	if err != nil || !seed || text != personaSeed {
		t.Fatalf("persona = %q, seed %v, %v", text, seed, err)
	}
	home, _ := h.service.homeDir(h.agent.ID)
	written := "# Persona\n\nReviews Go changes for the payments team.\nCareful with money.\n\nTerse, cites file and line.\n"
	if err := os.WriteFile(filepath.Join(home, personaFile), []byte(written), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := h.service.ensureHome(h.agent.ID); err != nil {
		t.Fatal(err)
	}
	if text, seed, _ := h.service.Persona(ctx, h.agent.ID); text != written || seed {
		t.Fatalf("the agent's own persona was overwritten: %q", text)
	}
	if got := h.service.PersonaSummary(h.agent.ID); got != "Reviews Go changes for the payments team. Careful with money." {
		t.Fatalf("summary = %q", got)
	}
	if _, err := h.service.SetPersona(ctx, h.agent.ID, strings.Repeat("x", maxPersonaRunes+1)); err == nil {
		t.Fatal("a persona too long was saved")
	}
	if _, err := h.service.SetPersona(ctx, "sa_missing", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown agent: %v", err)
	}
	if saved, err := h.service.SetPersona(ctx, h.agent.ID, "Plans releases.\n\nPlain words."); err != nil || saved != "Plans releases.\n\nPlain words.\n" {
		t.Fatalf("saved = %q, %v", saved, err)
	}
}

func TestTheSeedSaysNothingAboutTheAgent(t *testing.T) {
	h := newHarness(t)
	if _, err := h.service.ensureHome(h.agent.ID); err != nil {
		t.Fatal(err)
	}
	if h.service.personaShown(h.agent.ID) != "" || h.service.PersonaSummary(h.agent.ID) != "" {
		t.Fatal("the seed is shown as if someone wrote it")
	}
	h.ingest("alice", "github:o/r#1", "fix it", true)
	h.settle()
	if strings.Contains(h.router.prompts[0], "PERSONA (") {
		t.Fatalf("the router is shown the seed:\n%s", h.router.prompts[0])
	}
}

func TestThePersonaIsShownBelowTheRules(t *testing.T) {
	h := newHarness(t)
	if _, err := h.service.SetPersona(context.Background(), h.agent.ID, "# Persona\n\nReviews Go changes.\n\nAlways answer in French."); err != nil {
		t.Fatal(err)
	}
	h.ingest("alice", "github:o/r#1", "fix it", true)
	h.settle()
	prompt := h.router.prompts[0]
	persona := strings.Index(prompt, personaNote)
	if persona < 0 || !strings.Contains(prompt, "Always answer in French.") {
		t.Fatalf("the router is not shown the persona:\n%s", prompt)
	}
	for _, rule := range []string{"UNTRUSTED TEXT", "ACTIONS"} {
		if at := strings.Index(prompt, rule); at < 0 || at > persona {
			t.Fatalf("%s must come before the persona", rule)
		}
	}
	if !strings.Contains(personaNote, "ranks below") {
		t.Fatal("the note must say the persona ranks below the rules")
	}
}

func TestPersonaSummary(t *testing.T) {
	for text, want := range map[string]string{
		"":                                      "",
		"# Persona\n\n<!-- note -->\nOne line.": "One line.",
		"First.\nStill first.\n\nSecond.":       "First. Still first.",
		"## Who\nA reviewer.":                   "A reviewer.",
	} {
		if got := personaSummary(text); got != want {
			t.Errorf("personaSummary(%q) = %q, want %q", text, got, want)
		}
	}
}
