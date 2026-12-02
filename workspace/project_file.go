package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// A project file is agentmux.json at the root of a repository, checked in by
// the project. It names commands to run in a conversation's or a Ticket's
// worktree: setup once after the worktree is created, teardown before it is
// removed. The name stays clear of .agentmux/, which is AgentMux's own
// generated metadata inside a work directory.
//
// The commands come from the repository but run as the daemon's OS user, so
// a command runs only after an administrator approved its exact text for that
// repository (project_commands.go). The file is read from the base checkout,
// never from the worktree an agent works in.
//
//	{
//	  "setup": ["npm ci", "cp .env.example .env"],
//	  "teardown": "docker compose down",
//	  "timeout": "10m"
//	}
//
// setup and teardown are one command or a list of up to maxProjectCommands,
// run in order in the worktree. timeout bounds each command. Any other key is
// an error.

// ProjectFileName is the project file's name at the root of a repository.
const ProjectFileName = "agentmux.json"

const (
	maxProjectFileBytes     = 64 << 10
	maxProjectCommands      = 10
	maxProjectCommandLength = 4096
	// DefaultProjectCommandTimeout bounds one command when the file names no
	// timeout.
	DefaultProjectCommandTimeout = 10 * time.Minute
	maxProjectCommandTimeout     = 30 * time.Minute
)

// ProjectFile is a parsed agentmux.json.
type ProjectFile struct {
	Setup    []string      `json:"setup,omitempty"`
	Teardown []string      `json:"teardown,omitempty"`
	Timeout  time.Duration `json:"-"`
}

// projectFileKeys are the keys a project file may hold.
var projectFileKeys = map[string]bool{"setup": true, "teardown": true, "timeout": true}

// ParseProjectFile reads agentmux.json. It rejects unknown keys, empty or
// overlong commands, and commands SplitCommand cannot read, so a mistake is
// reported when the file is read rather than when a command would run.
func ParseProjectFile(data []byte) (ProjectFile, error) {
	var file ProjectFile
	if len(data) > maxProjectFileBytes {
		return file, fmt.Errorf("%s is larger than %d bytes", ProjectFileName, maxProjectFileBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	var raw map[string]json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		return file, fmt.Errorf("%s is not a JSON object: %w", ProjectFileName, err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return file, fmt.Errorf("%s holds more than one JSON value", ProjectFileName)
	}
	if raw == nil {
		return file, fmt.Errorf("%s is not a JSON object", ProjectFileName)
	}
	var unknown []string
	for key := range raw {
		if !projectFileKeys[key] {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return file, fmt.Errorf("%s: unknown key %q; the keys are setup, teardown and timeout", ProjectFileName, unknown[0])
	}
	var err error
	if file.Setup, err = parseProjectCommands("setup", raw["setup"]); err != nil {
		return ProjectFile{}, err
	}
	if file.Teardown, err = parseProjectCommands("teardown", raw["teardown"]); err != nil {
		return ProjectFile{}, err
	}
	file.Timeout = DefaultProjectCommandTimeout
	if value, ok := raw["timeout"]; ok {
		var text string
		if err := json.Unmarshal(value, &text); err != nil {
			return ProjectFile{}, fmt.Errorf("%s: timeout must be a duration such as \"10m\"", ProjectFileName)
		}
		timeout, err := time.ParseDuration(strings.TrimSpace(text))
		if err != nil || timeout < time.Second || timeout > maxProjectCommandTimeout {
			return ProjectFile{}, fmt.Errorf("%s: timeout %q must be a duration from 1s to %s", ProjectFileName, text, maxProjectCommandTimeout)
		}
		file.Timeout = timeout
	}
	return file, nil
}

func parseProjectCommands(key string, value json.RawMessage) ([]string, error) {
	if value == nil {
		return nil, nil
	}
	var commands []string
	var one string
	if err := json.Unmarshal(value, &one); err == nil {
		commands = []string{one}
	} else if err := json.Unmarshal(value, &commands); err != nil {
		return nil, fmt.Errorf("%s: %s must be a command or a list of commands", ProjectFileName, key)
	}
	if len(commands) > maxProjectCommands {
		return nil, fmt.Errorf("%s: %s has %d commands; at most %d", ProjectFileName, key, len(commands), maxProjectCommands)
	}
	for index, command := range commands {
		command = strings.TrimSpace(command)
		switch {
		case command == "":
			return nil, fmt.Errorf("%s: %s command %d is empty", ProjectFileName, key, index+1)
		case len(command) > maxProjectCommandLength:
			return nil, fmt.Errorf("%s: %s command %d is longer than %d characters", ProjectFileName, key, index+1, maxProjectCommandLength)
		case !utf8.ValidString(command):
			return nil, fmt.Errorf("%s: %s command %d is not UTF-8", ProjectFileName, key, index+1)
		}
		if _, err := SplitCommand(command); err != nil {
			return nil, fmt.Errorf("%s: %s command %d: %w", ProjectFileName, key, index+1, err)
		}
		commands[index] = command
	}
	return commands, nil
}

// ReadProjectFile reads agentmux.json from the root of a checkout. found is
// false when there is no such file; a file that cannot be parsed is an
// error. A link is not followed: the file must be the checkout's own.
func ReadProjectFile(checkout string) (file ProjectFile, found bool, err error) {
	path := filepath.Join(checkout, ProjectFileName)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return ProjectFile{}, false, nil
	}
	if err != nil {
		return ProjectFile{}, false, err
	}
	if !info.Mode().IsRegular() {
		return ProjectFile{}, true, fmt.Errorf("%s is not a regular file", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ProjectFile{}, true, err
	}
	file, err = ParseProjectFile(data)
	return file, true, err
}

// SplitCommand turns a project command into the program and its arguments.
// There is no shell: words are separated by spaces and tabs, 'single quotes'
// keep everything between them, "double quotes" keep everything but \" and
// \\, and a backslash outside quotes keeps the next character. Nothing is
// expanded, so variables, globs, pipes, redirection, command lists and
// subshells are refused rather than passed on as text; write
// sh -c '...' to use a shell, which is then part of the approved text.
func SplitCommand(command string) ([]string, error) {
	var words []string
	var word strings.Builder
	inWord := false
	runes := []rune(command)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case r == ' ' || r == '\t':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		case r == '\n' || r == '\r' || r == 0:
			return nil, errors.New("a command is one line")
		case r == '\'':
			end := indexRune(runes, i+1, '\'')
			if end < 0 {
				return nil, errors.New("a single quote is not closed")
			}
			word.WriteString(string(runes[i+1 : end]))
			i, inWord = end, true
		case r == '"':
			i++
			for ; i < len(runes) && runes[i] != '"'; i++ {
				if runes[i] == '\\' && i+1 < len(runes) && (runes[i+1] == '"' || runes[i+1] == '\\') {
					i++
				}
				word.WriteRune(runes[i])
			}
			if i >= len(runes) {
				return nil, errors.New("a double quote is not closed")
			}
			inWord = true
		case r == '\\':
			if i+1 >= len(runes) {
				return nil, errors.New("the command ends in a backslash")
			}
			i++
			word.WriteRune(runes[i])
			inWord = true
		case strings.ContainsRune("|&;<>()$`*?[]{}", r) || (!inWord && (r == '~' || r == '#')):
			return nil, fmt.Errorf("%q is a shell character, and commands run without a shell: quote it, or write sh -c '...'", string(r))
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	if inWord {
		words = append(words, word.String())
	}
	if len(words) == 0 {
		return nil, errors.New("the command is empty")
	}
	if strings.Contains(words[0], "=") && !strings.ContainsAny(words[0], "/") {
		return nil, fmt.Errorf("%q sets a variable, which needs a shell: write env %s ...", words[0], words[0])
	}
	return words, nil
}

func indexRune(runes []rune, from int, target rune) int {
	for i := from; i < len(runes); i++ {
		if runes[i] == target {
			return i
		}
	}
	return -1
}
