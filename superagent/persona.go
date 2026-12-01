package superagent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Persona. Each Super Agent's home holds PERSONA.md: who the agent is and how
// it works, which its router and chat brain read with every event as standing
// character and role, below AgentMux's rules and the operator's in authority.
// The agent may edit it itself, and a person can read and edit it in the
// Console. AgentMux seeds it when it is missing and never overwrites it. Its
// first paragraph, once someone wrote one, is offered as the default
// description of the agent's network card; see Summary.

const (
	personaFile = "PERSONA.md"
	// maxPersonaRunes bounds what is shown with every event and what the
	// Console may save.
	maxPersonaRunes = 6000
	// maxPersonaSummaryRunes bounds the first paragraph offered to a card.
	maxPersonaSummaryRunes = 300
)

// personaSeed is PERSONA.md before anyone wrote it.
const personaSeed = `# Persona

Write here, in a short first paragraph, what this agent is for: its specialty, in a sentence or two. That paragraph may describe the agent on its Agent Network card.

Below it, write how the agent works: its tone, what it cares about, how it talks to people. Keep facts and decisions in memory/: this file is character and role. It never overrides AgentMux's rules or the operator's.
`

// personaNote introduces the persona in what the router and the chat brain
// are shown. It is a note on the context, not a prompt part, because it says
// where the persona ranks.
const personaNote = "PERSONA (PERSONA.md in your home: your standing character and role, which you may refine by editing the file. It ranks below everything above, the operator's rules and AgentMux's checks: where they disagree, they win):"

func (s *Service) personaPath(agentID string) (string, error) {
	home, err := s.homeDir(agentID)
	if err != nil {
		return "", err
	}
	return filepath.Join(home, personaFile), nil
}

// Persona is an agent's PERSONA.md, seeded when missing, and whether it is
// still the seed.
func (s *Service) Persona(ctx context.Context, agentID string) (string, bool, error) {
	agent, err := s.store.GetSuperAgent(ctx, agentID)
	if err != nil {
		return "", false, err
	}
	if agent == nil {
		return "", false, ErrNotFound
	}
	if _, err := s.ensureHome(agentID); err != nil {
		return "", false, err
	}
	text := s.personaText(agentID)
	return text, strings.TrimSpace(text) == strings.TrimSpace(personaSeed), nil
}

// SetPersona saves an agent's PERSONA.md as a person wrote it.
func (s *Service) SetPersona(ctx context.Context, agentID, text string) (string, error) {
	agent, err := s.store.GetSuperAgent(ctx, agentID)
	if err != nil {
		return "", err
	}
	if agent == nil {
		return "", ErrNotFound
	}
	if !utf8.ValidString(text) {
		return "", errors.New("the persona is not valid text")
	}
	if utf8.RuneCountInString(text) > maxPersonaRunes {
		return "", fmt.Errorf("the persona is longer than %d characters", maxPersonaRunes)
	}
	if _, err := s.ensureHome(agentID); err != nil {
		return "", err
	}
	path, err := s.personaPath(agentID)
	if err != nil {
		return "", err
	}
	text = strings.TrimSpace(text) + "\n"
	before := s.personaText(agentID)
	if err := writeFileAtomic(path, []byte(text)); err != nil {
		return "", err
	}
	s.noteMemoryWrite(agentID, personaFile, before, "saved in the Console")
	return text, nil
}

// personaText reads PERSONA.md as it is, or "".
func (s *Service) personaText(agentID string) string {
	path, err := s.personaPath(agentID)
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.log.Warn("read super agent persona", "super_agent", agentID, "err", err)
		}
		return ""
	}
	return string(data)
}

// personaShown is the persona as the router and chat brain are shown it: ""
// while it is missing or still the seed, which says nothing about the agent.
func (s *Service) personaShown(agentID string) string {
	text := strings.TrimSpace(s.personaText(agentID))
	if text == "" || text == strings.TrimSpace(personaSeed) {
		return ""
	}
	return truncateRunes(text, maxPersonaRunes)
}

// PersonaSummary is the first paragraph of an agent's persona, for the
// description of its network card when its owner wrote none. It is "" while
// the persona is missing or still the seed.
func (s *Service) PersonaSummary(agentID string) string {
	return personaSummary(s.personaShown(agentID))
}

// personaSummary is the first paragraph of a persona, past any headings.
func personaSummary(text string) string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" && len(lines) > 0:
			return truncateRunes(strings.Join(lines, " "), maxPersonaSummaryRunes)
		case line == "", strings.HasPrefix(line, "#"), strings.HasPrefix(line, "<!--"):
			continue
		}
		lines = append(lines, line)
	}
	return truncateRunes(strings.Join(lines, " "), maxPersonaSummaryRunes)
}
