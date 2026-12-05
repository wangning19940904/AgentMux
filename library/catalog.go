package library

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// What a brain is shown of the library with every event, and what one
// Ticket's worker is given, are bounded: the library may grow, a prompt
// should not.
const (
	maxCatalogInstructionsRunes = 6000
	maxCatalogEntries           = 80
	maxCatalogDescriptionRunes  = 160

	// MaxSelection is how many skills, and how many memory topics, one
	// Ticket may be given.
	MaxSelection        = 8
	maxSelectedRunes    = 8000
	instructionsCutNote = "\n… (cut short; the whole file is %s)"
)

// Catalog is the library as a brain sees it: the shared instructions, and
// the names and descriptions it chooses a Ticket's context from.
type Catalog struct {
	// InstructionsPath is the shared AGENTS.md on this machine.
	InstructionsPath string
	Instructions     string
	// MemoryDir holds the topic files, for a brain that reads one itself.
	MemoryDir string
	Topics    []Entry
	Skills    []Entry
}

// Entry is one thing a brain can give a worker: a skill by name, a memory
// topic by file.
type Entry struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// Empty reports whether the library holds nothing a brain could use.
func (c Catalog) Empty() bool {
	return c.Instructions == "" && len(c.Topics) == 0 && len(c.Skills) == 0
}

// catalogTTL is how long a catalog is reused. A brain is shown it with every
// event, and reading it walks the skill library. A change made through the
// library shows at once; a skill installed or turned off elsewhere, or a file
// edited by hand, shows within this time.
const catalogTTL = 20 * time.Second

// Catalog reads the library for a brain. What cannot be read is left out.
func (l *Library) Catalog(ctx context.Context) Catalog {
	l.cache.Lock()
	defer l.cache.Unlock()
	if !l.cache.at.IsZero() && time.Since(l.cache.at) < catalogTTL {
		return l.cache.catalog
	}
	l.cache.catalog, l.cache.at = l.readCatalog(ctx), time.Now()
	return l.cache.catalog
}

func (l *Library) readCatalog(ctx context.Context) Catalog {
	catalog := Catalog{InstructionsPath: l.InstructionsPath(), Instructions: l.promptInstructions(), MemoryDir: filepath.Join(l.dir, memoryDir)}
	topics, _ := l.Topics()
	for _, topic := range topics {
		catalog.Topics = append(catalog.Topics, Entry{Name: topic.File, Description: truncate(joinTitle(topic.Title, topic.Description), maxCatalogDescriptionRunes)})
	}
	if l.skills != nil {
		installed, _ := l.skills.List(ctx)
		for _, skill := range installed {
			if skill.Enabled {
				catalog.Skills = append(catalog.Skills, Entry{Name: skill.Name, Description: truncate(oneLine(skill.Description), maxCatalogDescriptionRunes)})
			}
		}
	}
	if len(catalog.Topics) > maxCatalogEntries {
		catalog.Topics = catalog.Topics[:maxCatalogEntries]
	}
	if len(catalog.Skills) > maxCatalogEntries {
		catalog.Skills = catalog.Skills[:maxCatalogEntries]
	}
	return catalog
}

func joinTitle(title, description string) string {
	if description == "" || description == title {
		return title
	}
	return title + ": " + description
}

// promptInstructions is the shared AGENTS.md as a prompt carries it: without
// the marks of its imports, and cut short when it is long.
func (l *Library) promptInstructions() string {
	text, err := l.Instructions()
	if err != nil {
		return ""
	}
	text = originLine.ReplaceAllString(text, "")
	text = strings.TrimSpace(strings.ReplaceAll(text, originClose, ""))
	for strings.Contains(text, "\n\n\n") {
		text = strings.ReplaceAll(text, "\n\n\n", "\n\n")
	}
	if runes := []rune(text); len(runes) > maxCatalogInstructionsRunes {
		text = string(runes[:maxCatalogInstructionsRunes]) + strings.Replace(instructionsCutNote, "%s", l.InstructionsPath(), 1)
	}
	return text
}

// Selection is what a brain chose for one Ticket.
type Selection struct {
	Skills []string
	Topics []string
}

// SelectedSkill is a skill given to a Ticket's worker.
type SelectedSkill struct {
	Name        string
	Description string
	// Path is the skill's SKILL.md on this machine; its other files are
	// beside it.
	Path string
	// Body is the text of SKILL.md, set when the caller asked for it because
	// the worker cannot read Path.
	Body string
}

// Selected is a Selection as the library resolved it.
type Selected struct {
	// Instructions is the shared AGENTS.md, which every worker gets.
	Instructions string
	Topics       []Topic
	Skills       []SelectedSkill
	// Unknown are the names the library does not hold, or holds turned off.
	Unknown []string
}

// Select resolves what a brain chose for a Ticket. inline also reads each
// skill's SKILL.md, for a worker on another machine. Names are matched as
// written; a memory topic may be named with or without ".md".
func (l *Library) Select(ctx context.Context, selection Selection, inline bool) Selected {
	selected := Selected{Instructions: l.promptInstructions()}
	for _, name := range unique(selection.Topics, MaxSelection) {
		file := name
		if !strings.HasSuffix(file, ".md") {
			file += ".md"
		}
		topic, err := l.Topic(file)
		if err != nil {
			selected.Unknown = append(selected.Unknown, "memory topic "+name)
			continue
		}
		topic.Content = truncate(strings.TrimSpace(topic.Content), maxSelectedRunes)
		selected.Topics = append(selected.Topics, topic)
	}
	wanted := unique(selection.Skills, MaxSelection)
	if len(wanted) == 0 {
		return selected
	}
	paths := map[string]SelectedSkill{}
	if l.skills != nil {
		installed, _ := l.skills.List(ctx)
		for _, skill := range installed {
			if skill.Enabled {
				paths[skill.Name] = SelectedSkill{Name: skill.Name, Description: oneLine(skill.Description), Path: skill.Path}
			}
		}
	}
	for _, name := range wanted {
		skill, ok := paths[name]
		if !ok {
			selected.Unknown = append(selected.Unknown, "skill "+name)
			continue
		}
		if inline {
			data, err := os.ReadFile(skill.Path)
			if err != nil {
				selected.Unknown = append(selected.Unknown, "skill "+name)
				continue
			}
			skill.Body = truncate(strings.TrimSpace(string(data)), maxSelectedRunes)
		}
		selected.Skills = append(selected.Skills, skill)
	}
	return selected
}

// unique trims names, drops empty and repeated ones and keeps the first limit.
func unique(names []string, limit int) []string {
	var out []string
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" || slices.Contains(out, name) {
			continue
		}
		if out = append(out, name); len(out) == limit {
			break
		}
	}
	return out
}
