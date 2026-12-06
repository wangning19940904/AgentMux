package wechat

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// maxContextTokens bounds the per-peer reply tokens kept on disk; the oldest
// are dropped first.
const maxContextTokens = 512

// state is what the adapter keeps across restarts: the getupdates cursor, so
// a restart neither replays nor skips messages, and the latest context_token
// per peer, without which iLink refuses to deliver a message to that peer.
type state struct {
	mu   sync.Mutex
	path string
	data stateData
}

type stateData struct {
	Cursor        string                  `json:"get_updates_buf,omitempty"`
	ContextTokens map[string]contextToken `json:"context_tokens,omitempty"`
}

type contextToken struct {
	Token     string    `json:"token"`
	UpdatedAt time.Time `json:"updated_at"`
}

// defaultStatePath is ~/.agentmux/channels/wechat/<key>.json. An empty path
// keeps state in memory only.
func defaultStatePath(key string) string {
	key = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			return r
		}
		return '_'
	}, key)
	home, err := os.UserHomeDir()
	if err != nil || key == "" {
		return ""
	}
	return filepath.Join(home, ".agentmux", "channels", "wechat", key+".json")
}

func loadState(path string) *state {
	s := &state{path: path, data: stateData{ContextTokens: map[string]contextToken{}}}
	if path == "" {
		return s
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	var data stateData
	if json.Unmarshal(raw, &data) == nil {
		if data.ContextTokens == nil {
			data.ContextTokens = map[string]contextToken{}
		}
		s.data = data
	}
	return s
}

func (s *state) cursor() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Cursor
}

func (s *state) setCursor(cursor string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cursor == s.data.Cursor {
		return nil
	}
	s.data.Cursor = cursor
	return s.saveLocked()
}

func (s *state) contextToken(peer string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.ContextTokens[peer].Token
}

func (s *state) setContextToken(peer, token string, now time.Time) error {
	if peer == "" || token == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.ContextTokens[peer].Token == token {
		return nil
	}
	s.data.ContextTokens[peer] = contextToken{Token: token, UpdatedAt: now}
	for len(s.data.ContextTokens) > maxContextTokens {
		oldest := ""
		for key, value := range s.data.ContextTokens {
			if oldest == "" || value.UpdatedAt.Before(s.data.ContextTokens[oldest].UpdatedAt) {
				oldest = key
			}
		}
		delete(s.data.ContextTokens, oldest)
	}
	return s.saveLocked()
}

func (s *state) saveLocked() error {
	if s.path == "" {
		return nil
	}
	raw, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return errors.Join(err, os.Remove(tmp))
	}
	return nil
}
