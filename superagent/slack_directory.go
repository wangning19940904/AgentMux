package superagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultSlackAPIBase = "https://slack.com/api"
	slackUsersCacheTTL  = 5 * time.Minute
	slackPageLimit      = 200
)

var slackRequiredScopes = []string{
	"chat:write",
	"app_mentions:read",
	"im:history",
	"channels:read",
	"channels:history",
	"groups:read",
	"groups:history",
	"reactions:write",
	"users:read",
}

// SlackChat is a Slack public or private channel visible to the channel's bot.
type SlackChat struct {
	ChatID      string `json:"chat_id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	IsPrivate   bool   `json:"is_private,omitempty"`
	BotIn       *bool  `json:"bot_in,omitempty"`
}

// SlackUser is a Slack workspace member known to the channel's bot.
type SlackUser struct {
	UserID      string   `json:"user_id"`
	Name        string   `json:"name,omitempty"`
	DisplayName string   `json:"display_name,omitempty"`
	Email       string   `json:"email,omitempty"`
	Avatar      string   `json:"avatar,omitempty"`
	ChatIDs     []string `json:"chat_ids,omitempty"`
}

type SlackChatList struct {
	Items     []SlackChat `json:"items"`
	Truncated bool        `json:"truncated,omitempty"`
}

type SlackUserList struct {
	Items     []SlackUser `json:"items"`
	Truncated bool        `json:"truncated,omitempty"`
	Warnings  []string    `json:"warnings,omitempty"`
}

// SlackScopeStatus reports which bot scopes the Slack token carries and which
// scopes Super Agent still needs.
type SlackScopeStatus struct {
	Granted []string `json:"granted,omitempty"`
	Missing []string `json:"missing,omitempty"`
	BotName string   `json:"bot_name,omitempty"`
	Team    string   `json:"team,omitempty"`
}

// SlackScopeError reports a missing_scope failure returned by the Slack API.
type SlackScopeError struct {
	Method   string
	Needed   string
	Provided string
}

func (e *SlackScopeError) Error() string {
	if e.Needed != "" {
		return fmt.Sprintf("slack %s: missing scope %s", e.Method, e.Needed)
	}
	return fmt.Sprintf("slack %s: missing_scope", e.Method)
}

// SlackDirectory lists channels, members, users and granted scopes for a Slack
// channel's bot token.
type SlackDirectory interface {
	Chats(ctx context.Context, channelID string) (SlackChatList, error)
	Members(ctx context.Context, channelID string, chatIDs []string) (SlackUserList, error)
	Users(ctx context.Context, channelID string, userIDs, emails []string) ([]SlackUser, error)
	ScopeStatus(ctx context.Context, channelID string) (SlackScopeStatus, error)
}

// SlackScopeChecker inspects the bot scopes granted to a Slack channel.
type SlackScopeChecker interface {
	ScopeStatus(ctx context.Context, channelID string) (SlackScopeStatus, error)
}

type slackUsersCache struct {
	at      time.Time
	byID    map[string]SlackUser
	bots    map[string]bool
	ordered []SlackUser
}

// SlackAPI calls the Slack Web API using a Slack channel's bot_token.
type SlackAPI struct {
	Channels ChannelLookup
	HTTP     *http.Client
	Base     string
	Now      func() time.Time

	mu    sync.Mutex
	users map[string]slackUsersCache
}

func (api *SlackAPI) client() *http.Client {
	if api.HTTP != nil {
		return api.HTTP
	}
	return &http.Client{Timeout: 20 * time.Second}
}

func (api *SlackAPI) now() time.Time {
	if api.Now != nil {
		return api.Now()
	}
	return time.Now()
}

func (api *SlackAPI) baseURL() string {
	if base := strings.TrimRight(strings.TrimSpace(api.Base), "/"); base != "" {
		return base
	}
	return defaultSlackAPIBase
}

func (api *SlackAPI) botToken(ctx context.Context, channelID string) (string, error) {
	if api.Channels == nil {
		return "", errors.New("slack channel lookup unavailable")
	}
	channel, err := api.Channels(ctx, channelID)
	if err != nil {
		return "", err
	}
	if channel == nil {
		return "", fmt.Errorf("channel %q not found", channelID)
	}
	if channel.Type != "slack" {
		return "", fmt.Errorf("channel %q is not a Slack channel", channelID)
	}
	token := strings.TrimSpace(channel.Config["bot_token"])
	if token == "" {
		return "", fmt.Errorf("slack channel %q has no bot_token", channelID)
	}
	return token, nil
}

type slackBaseResponse struct {
	OK       bool   `json:"ok"`
	Error    string `json:"error"`
	Needed   string `json:"needed"`
	Provided string `json:"provided"`
}

func (api *SlackAPI) call(ctx context.Context, method, endpoint, token string, query url.Values, out any) (http.Header, error) {
	target := api.baseURL() + "/" + strings.TrimLeft(endpoint, "/")
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	request, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := api.client().Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return response.Header, err
	}
	if response.StatusCode == http.StatusTooManyRequests {
		return response.Header, fmt.Errorf("slack %s: rate limited (%s)", endpoint, response.Status)
	}
	var status slackBaseResponse
	if err := json.Unmarshal(body, &status); err != nil {
		return response.Header, fmt.Errorf("slack %s: %s: %s", endpoint, response.Status, strconv.Quote(string(body)))
	}
	if !status.OK {
		if status.Error == "missing_scope" {
			return response.Header, &SlackScopeError{Method: endpoint, Needed: strings.TrimSpace(status.Needed), Provided: strings.TrimSpace(status.Provided)}
		}
		return response.Header, fmt.Errorf("slack %s: %s", endpoint, firstNonEmpty(status.Error, response.Status))
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return response.Header, fmt.Errorf("slack %s decode: %w", endpoint, err)
		}
	}
	return response.Header, nil
}

func (api *SlackAPI) Chats(ctx context.Context, channelID string) (SlackChatList, error) {
	token, err := api.botToken(ctx, channelID)
	if err != nil {
		return SlackChatList{}, err
	}
	list, err := api.listConversations(ctx, token, "public_channel,private_channel")
	if err != nil {
		var scopeErr *SlackScopeError
		if errors.As(err, &scopeErr) && scopeErr.Needed == "groups:read" {
			// Still list public channels when only private-channel scope is missing.
			return api.listConversations(ctx, token, "public_channel")
		}
		return SlackChatList{}, err
	}
	return list, nil
}

func (api *SlackAPI) listConversations(ctx context.Context, token, types string) (SlackChatList, error) {
	items := make([]SlackChat, 0)
	cursor := ""
	truncated := false
	for page := range maxDirectoryPages {
		query := url.Values{
			"types":            {types},
			"exclude_archived": {"true"},
			"limit":            {strconv.Itoa(slackPageLimit)},
		}
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		var result struct {
			Channels []struct {
				ID        string `json:"id"`
				Name      string `json:"name"`
				IsPrivate bool   `json:"is_private"`
				IsMember  bool   `json:"is_member"`
				Purpose   struct {
					Value string `json:"value"`
				} `json:"purpose"`
				Topic struct {
					Value string `json:"value"`
				} `json:"topic"`
			} `json:"channels"`
			ResponseMetadata struct {
				NextCursor string `json:"next_cursor"`
			} `json:"response_metadata"`
		}
		if _, err := api.call(ctx, http.MethodGet, "conversations.list", token, query, &result); err != nil {
			return SlackChatList{}, err
		}
		for _, ch := range result.Channels {
			if ch.ID == "" {
				continue
			}
			botIn := ch.IsMember
			items = append(items, SlackChat{
				ChatID:      ch.ID,
				Name:        ch.Name,
				Description: firstNonEmpty(strings.TrimSpace(ch.Purpose.Value), strings.TrimSpace(ch.Topic.Value)),
				IsPrivate:   ch.IsPrivate,
				BotIn:       &botIn,
			})
		}
		cursor = strings.TrimSpace(result.ResponseMetadata.NextCursor)
		if cursor == "" {
			break
		}
		if page == maxDirectoryPages-1 {
			truncated = true
		}
	}
	slices.SortStableFunc(items, func(a, b SlackChat) int {
		aIn := a.BotIn != nil && *a.BotIn
		bIn := b.BotIn != nil && *b.BotIn
		if aIn != bIn {
			if aIn {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return SlackChatList{Items: items, Truncated: truncated}, nil
}

func (api *SlackAPI) workspaceUsers(ctx context.Context, channelID, token string) (slackUsersCache, error) {
	now := api.now()
	api.mu.Lock()
	if cached, ok := api.users[channelID]; ok && now.Sub(cached.at) < slackUsersCacheTTL {
		api.mu.Unlock()
		return cached, nil
	}
	api.mu.Unlock()

	cache := slackUsersCache{
		at:   now,
		byID: map[string]SlackUser{},
		bots: map[string]bool{},
	}
	cursor := ""
	for range maxDirectoryPages {
		query := url.Values{"limit": {strconv.Itoa(slackPageLimit)}}
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		var result struct {
			Members          []slackRawUser `json:"members"`
			ResponseMetadata struct {
				NextCursor string `json:"next_cursor"`
			} `json:"response_metadata"`
		}
		if _, err := api.call(ctx, http.MethodGet, "users.list", token, query, &result); err != nil {
			return slackUsersCache{}, err
		}
		for _, member := range result.Members {
			if member.ID == "" {
				continue
			}
			if member.Deleted || member.IsBot || member.ID == "USLACKBOT" {
				cache.bots[member.ID] = true
				continue
			}
			user := member.toSlackUser()
			cache.byID[user.UserID] = user
			if len(cache.ordered) < maxDirectoryUsers {
				cache.ordered = append(cache.ordered, user)
			}
		}
		cursor = strings.TrimSpace(result.ResponseMetadata.NextCursor)
		if cursor == "" || len(cache.ordered) >= maxDirectoryUsers {
			break
		}
	}
	api.mu.Lock()
	if api.users == nil {
		api.users = map[string]slackUsersCache{}
	}
	api.users[channelID] = cache
	api.mu.Unlock()
	return cache, nil
}

type slackRawUser struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	RealName string `json:"real_name"`
	Deleted  bool   `json:"deleted"`
	IsBot    bool   `json:"is_bot"`
	Profile  struct {
		RealName              string `json:"real_name"`
		RealNameNormalized    string `json:"real_name_normalized"`
		DisplayName           string `json:"display_name"`
		DisplayNameNormalized string `json:"display_name_normalized"`
		Email                 string `json:"email"`
		Image72               string `json:"image_72"`
		Image192              string `json:"image_192"`
	} `json:"profile"`
}

func (raw slackRawUser) toSlackUser() SlackUser {
	display := firstNonEmpty(
		strings.TrimSpace(raw.Profile.DisplayNameNormalized),
		strings.TrimSpace(raw.Profile.DisplayName),
		strings.TrimSpace(raw.Profile.RealNameNormalized),
		strings.TrimSpace(raw.Profile.RealName),
		strings.TrimSpace(raw.RealName),
		strings.TrimSpace(raw.Name),
	)
	name := firstNonEmpty(
		strings.TrimSpace(raw.Profile.RealNameNormalized),
		strings.TrimSpace(raw.Profile.RealName),
		strings.TrimSpace(raw.RealName),
		display,
	)
	return SlackUser{
		UserID:      raw.ID,
		Name:        name,
		DisplayName: display,
		Email:       strings.TrimSpace(raw.Profile.Email),
		Avatar:      firstNonEmpty(strings.TrimSpace(raw.Profile.Image192), strings.TrimSpace(raw.Profile.Image72)),
	}
}

func (api *SlackAPI) Members(ctx context.Context, channelID string, chatIDs []string) (SlackUserList, error) {
	token, err := api.botToken(ctx, channelID)
	if err != nil {
		return SlackUserList{}, err
	}
	list := SlackUserList{Items: []SlackUser{}}
	usersCache, usersErr := api.workspaceUsers(ctx, channelID, token)
	unscoped := len(chatIDs) == 0
	if unscoped {
		chats, err := api.Chats(ctx, channelID)
		if err != nil {
			if usersErr == nil && len(usersCache.ordered) > 0 {
				list.Items = slices.Clone(usersCache.ordered)
				return list, nil
			}
			return SlackUserList{}, err
		}
		for _, chat := range chats.Items {
			if chat.BotIn != nil && *chat.BotIn {
				chatIDs = append(chatIDs, chat.ChatID)
			}
		}
		if len(chatIDs) == 0 {
			if usersErr == nil && len(usersCache.ordered) > 0 {
				list.Items = slices.Clone(usersCache.ordered)
				return list, nil
			}
			for _, chat := range chats.Items {
				chatIDs = append(chatIDs, chat.ChatID)
			}
		}
		list.Truncated = chats.Truncated
	}
	if len(chatIDs) > maxMemberChats {
		chatIDs, list.Truncated = chatIDs[:maxMemberChats], true
	}
	if len(chatIDs) == 0 {
		return list, nil
	}

	type memberResult struct {
		memberIDs []string
		truncated bool
		err       error
	}
	results := make([]memberResult, len(chatIDs))
	limit := make(chan struct{}, directoryFetchers)
	var wg sync.WaitGroup
	for index, chatID := range chatIDs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			limit <- struct{}{}
			defer func() { <-limit }()
			ids, truncated, err := api.conversationMembers(ctx, token, chatID)
			results[index] = memberResult{memberIDs: ids, truncated: truncated, err: err}
		}()
	}
	wg.Wait()

	var firstErr error
	position := map[string]int{}
	for index, result := range results {
		chatID := chatIDs[index]
		if result.err != nil {
			if firstErr == nil {
				firstErr = result.err
			}
			list.Warnings = append(list.Warnings, fmt.Sprintf("%s: %v", chatID, result.err))
			continue
		}
		list.Truncated = list.Truncated || result.truncated
		for _, memberID := range result.memberIDs {
			if memberID == "" || memberID == "USLACKBOT" || usersCache.bots[memberID] {
				continue
			}
			if at, seen := position[memberID]; seen {
				list.Items[at].ChatIDs = append(list.Items[at].ChatIDs, chatID)
				continue
			}
			if len(list.Items) >= maxDirectoryUsers {
				list.Truncated = true
				continue
			}
			user, known := usersCache.byID[memberID]
			if !known {
				user = SlackUser{UserID: memberID}
			}
			user.ChatIDs = []string{chatID}
			position[memberID] = len(list.Items)
			list.Items = append(list.Items, user)
		}
	}
	if firstErr != nil && len(list.Warnings) == len(chatIDs) {
		if unscoped && usersErr == nil && len(usersCache.ordered) > 0 {
			list.Items = slices.Clone(usersCache.ordered)
			return list, nil
		}
		return SlackUserList{}, firstErr
	}
	return list, nil
}

func (api *SlackAPI) conversationMembers(ctx context.Context, token, chatID string) ([]string, bool, error) {
	var memberIDs []string
	cursor := ""
	truncated := false
	for page := range maxDirectoryPages {
		query := url.Values{
			"channel": {chatID},
			"limit":   {strconv.Itoa(slackPageLimit)},
		}
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		var result struct {
			Members          []string `json:"members"`
			ResponseMetadata struct {
				NextCursor string `json:"next_cursor"`
			} `json:"response_metadata"`
		}
		if _, err := api.call(ctx, http.MethodGet, "conversations.members", token, query, &result); err != nil {
			return nil, false, err
		}
		memberIDs = append(memberIDs, result.Members...)
		cursor = strings.TrimSpace(result.ResponseMetadata.NextCursor)
		if cursor == "" {
			break
		}
		if page == maxDirectoryPages-1 {
			truncated = true
		}
	}
	return memberIDs, truncated, nil
}

func (api *SlackAPI) Users(ctx context.Context, channelID string, userIDs, emails []string) ([]SlackUser, error) {
	userIDs, emails = normalizeActors(userIDs), normalizeActors(emails)
	if len(userIDs) > maxUserLookup || len(emails) > maxUserLookup {
		return nil, fmt.Errorf("look up at most %d people at a time", maxUserLookup)
	}
	users := []SlackUser{}
	if len(userIDs)+len(emails) == 0 {
		return users, nil
	}
	token, err := api.botToken(ctx, channelID)
	if err != nil {
		return nil, err
	}
	cache, _ := api.workspaceUsers(ctx, channelID, token)
	seen := map[string]bool{}
	appendUser := func(user SlackUser) {
		if user.UserID == "" || seen[user.UserID] {
			return
		}
		seen[user.UserID] = true
		users = append(users, user)
	}

	for _, userID := range userIDs {
		if cached, ok := cache.byID[userID]; ok {
			appendUser(cached)
			continue
		}
		var result struct {
			User slackRawUser `json:"user"`
		}
		if _, err := api.call(ctx, http.MethodGet, "users.info", token, url.Values{"user": {userID}}, &result); err != nil {
			var scopeErr *SlackScopeError
			if errors.As(err, &scopeErr) {
				return nil, err
			}
			continue
		}
		if result.User.ID != "" {
			appendUser(result.User.toSlackUser())
		}
	}

	emailIndex := map[string]SlackUser{}
	for _, cached := range cache.byID {
		if cached.Email != "" {
			emailIndex[strings.ToLower(cached.Email)] = cached
		}
	}
	for _, email := range emails {
		if cached, ok := emailIndex[strings.ToLower(email)]; ok {
			appendUser(cached)
			continue
		}
		var result struct {
			User slackRawUser `json:"user"`
		}
		if _, err := api.call(ctx, http.MethodGet, "users.lookupByEmail", token, url.Values{"email": {email}}, &result); err != nil {
			var scopeErr *SlackScopeError
			if errors.As(err, &scopeErr) {
				return nil, err
			}
			continue
		}
		if result.User.ID != "" {
			user := result.User.toSlackUser()
			if user.Email == "" {
				user.Email = email
			}
			appendUser(user)
		}
	}
	return users, nil
}

func (api *SlackAPI) ScopeStatus(ctx context.Context, channelID string) (SlackScopeStatus, error) {
	token, err := api.botToken(ctx, channelID)
	if err != nil {
		return SlackScopeStatus{}, err
	}
	var result struct {
		User string `json:"user"`
		Team string `json:"team"`
	}
	headers, err := api.call(ctx, http.MethodPost, "auth.test", token, nil, &result)
	if err != nil {
		return SlackScopeStatus{}, err
	}
	grantedSet := map[string]bool{}
	var granted []string
	for _, raw := range strings.Split(headers.Get("X-OAuth-Scopes"), ",") {
		scope := strings.TrimSpace(raw)
		if scope == "" || grantedSet[scope] {
			continue
		}
		grantedSet[scope] = true
		granted = append(granted, scope)
	}
	slices.Sort(granted)
	var missing []string
	for _, scope := range slackRequiredScopes {
		if !grantedSet[scope] {
			missing = append(missing, scope)
		}
	}
	return SlackScopeStatus{
		Granted: granted,
		Missing: missing,
		BotName: strings.TrimSpace(result.User),
		Team:    strings.TrimSpace(result.Team),
	}, nil
}

// ChatDirectory dispatches directory and person lookups by channel type so
// Super Agent routing, people naming and coordination stay platform-agnostic.
type ChatDirectory struct {
	Channels ChannelLookup
	Feishu   FeishuDirectory
	Slack    SlackDirectory
}

func (d *ChatDirectory) channelType(ctx context.Context, channelID string) (string, error) {
	if d.Channels == nil {
		return "", errors.New("channel lookup unavailable")
	}
	channel, err := d.Channels(ctx, channelID)
	if err != nil {
		return "", err
	}
	if channel == nil {
		return "", fmt.Errorf("channel %q not found", channelID)
	}
	return channel.Type, nil
}

func (d *ChatDirectory) Chats(ctx context.Context, channelID string) (FeishuChatList, error) {
	typ, err := d.channelType(ctx, channelID)
	if err != nil {
		return FeishuChatList{}, err
	}
	if typ == "slack" {
		if d.Slack == nil {
			return FeishuChatList{}, errors.New("slack directory unavailable")
		}
		list, err := d.Slack.Chats(ctx, channelID)
		if err != nil {
			return FeishuChatList{}, err
		}
		out := FeishuChatList{Items: make([]FeishuChat, 0, len(list.Items)), Truncated: list.Truncated}
		for _, item := range list.Items {
			out.Items = append(out.Items, FeishuChat{
				ChatID:      item.ChatID,
				Name:        item.Name,
				Description: item.Description,
				BotIn:       item.BotIn,
			})
		}
		return out, nil
	}
	if d.Feishu == nil {
		return FeishuChatList{}, errors.New("feishu directory unavailable")
	}
	return d.Feishu.Chats(ctx, channelID)
}

func (d *ChatDirectory) Members(ctx context.Context, channelID string, chatIDs []string) (FeishuUserList, error) {
	typ, err := d.channelType(ctx, channelID)
	if err != nil {
		return FeishuUserList{}, err
	}
	if typ == "slack" {
		if d.Slack == nil {
			return FeishuUserList{}, errors.New("slack directory unavailable")
		}
		list, err := d.Slack.Members(ctx, channelID, chatIDs)
		if err != nil {
			return FeishuUserList{}, err
		}
		out := FeishuUserList{Items: make([]FeishuUser, 0, len(list.Items)), Truncated: list.Truncated, Warnings: list.Warnings}
		for _, user := range list.Items {
			out.Items = append(out.Items, slackUserToDirectoryUser(user))
		}
		return out, nil
	}
	if d.Feishu == nil {
		return FeishuUserList{}, errors.New("feishu directory unavailable")
	}
	return d.Feishu.Members(ctx, channelID, chatIDs)
}

func (d *ChatDirectory) Users(ctx context.Context, channelID string, userIDs, emails []string) ([]FeishuUser, error) {
	typ, err := d.channelType(ctx, channelID)
	if err != nil {
		return nil, err
	}
	if typ == "slack" {
		if d.Slack == nil {
			return nil, errors.New("slack directory unavailable")
		}
		list, err := d.Slack.Users(ctx, channelID, userIDs, emails)
		if err != nil {
			return nil, err
		}
		out := make([]FeishuUser, 0, len(list))
		for _, user := range list {
			out = append(out, slackUserToDirectoryUser(user))
		}
		return out, nil
	}
	if d.Feishu == nil {
		return nil, errors.New("feishu directory unavailable")
	}
	return d.Feishu.Users(ctx, channelID, userIDs, emails)
}

func slackUserToDirectoryUser(user SlackUser) FeishuUser {
	return FeishuUser{
		OpenID:  user.UserID,
		Name:    firstNonEmpty(user.DisplayName, user.Name),
		Email:   user.Email,
		Avatar:  user.Avatar,
		ChatIDs: user.ChatIDs,
	}
}
