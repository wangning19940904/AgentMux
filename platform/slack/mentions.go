package slack

import (
	"context"
	"regexp"
	"strings"
	"time"
)

const (
	slackUserNameTTL     = time.Hour
	slackUserNameMissTTL = 10 * time.Minute
	slackUserInfoTimeout = 2 * time.Second
)

var slackUserMentionRe = regexp.MustCompile(`<@([UW][A-Z0-9_]+)(?:\|([^>]+))?>`)

type cachedSlackUserName struct {
	name string
	at   time.Time
}

func (platform *Platform) resolveUserDisplayName(ctx context.Context, userID string) string {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return ""
	}
	now := platform.now()
	if raw, ok := platform.userNames.Load(userID); ok {
		entry := raw.(cachedSlackUserName)
		ttl := slackUserNameTTL
		if entry.name == "" {
			ttl = slackUserNameMissTTL
		}
		if now.Sub(entry.at) < ttl {
			return entry.name
		}
	}
	platform.mu.Lock()
	hasAPI := platform.api != nil
	platform.mu.Unlock()
	if !hasAPI {
		return ""
	}
	lookupCtx, cancel := context.WithTimeout(ctx, slackUserInfoTimeout)
	defer cancel()
	user, err := platform.slackAPI().GetUserInfoContext(lookupCtx, userID)
	name := ""
	if err == nil && user != nil {
		name = firstNonEmpty(
			strings.TrimSpace(user.Profile.DisplayNameNormalized),
			strings.TrimSpace(user.Profile.DisplayName),
			strings.TrimSpace(user.Profile.RealNameNormalized),
			strings.TrimSpace(user.Profile.RealName),
			strings.TrimSpace(user.RealName),
			strings.TrimSpace(user.Name),
		)
	}
	platform.userNames.Store(userID, cachedSlackUserName{name: name, at: now})
	return name
}

func (platform *Platform) resolveMentionNames(ctx context.Context, text string) string {
	if text == "" || !strings.Contains(text, "<@") {
		return text
	}
	return slackUserMentionRe.ReplaceAllStringFunc(text, func(match string) string {
		parts := slackUserMentionRe.FindStringSubmatch(match)
		if len(parts) < 2 {
			return match
		}
		if len(parts) >= 3 && strings.TrimSpace(parts[2]) != "" {
			return "@" + strings.TrimSpace(parts[2])
		}
		if name := platform.resolveUserDisplayName(ctx, parts[1]); name != "" {
			return "@" + name
		}
		return match
	})
}
