package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

var slackSetupAPIBase = "https://slack.com/api"

var slackRecommendedScopes = []string{
	"app_mentions:read",
	"channels:history",
	"channels:read",
	"chat:write",
	"files:read",
	"files:write",
	"groups:history",
	"groups:read",
	"im:history",
	"reactions:write",
	"users:read",
}

type slackVerifyRequest struct {
	ChannelID string `json:"channel_id,omitempty"`
	BotToken  string `json:"bot_token,omitempty"`
	AppToken  string `json:"app_token,omitempty"`
}

type slackVerifyResponse struct {
	OK            bool     `json:"ok"`
	BotOK         bool     `json:"bot_ok"`
	SocketOK      bool     `json:"socket_ok"`
	BotName       string   `json:"bot_name,omitempty"`
	BotUserID     string   `json:"bot_user_id,omitempty"`
	Team          string   `json:"team,omitempty"`
	TeamURL       string   `json:"team_url,omitempty"`
	GrantedScopes []string `json:"granted_scopes,omitempty"`
	MissingScopes []string `json:"missing_scopes,omitempty"`
	BotError      string   `json:"bot_error,omitempty"`
	SocketError   string   `json:"socket_error,omitempty"`
}

type slackAuthTestResult struct {
	OK            bool
	Error         string
	User          string
	UserID        string
	Team          string
	URL           string
	GrantedScopes []string
}

func (s *Server) handleSlackSetupVerify(w http.ResponseWriter, r *http.Request) {
	var req slackVerifyRequest
	if !decodeJSONInto(w, r, &req) {
		return
	}
	botToken := strings.TrimSpace(req.BotToken)
	appToken := strings.TrimSpace(req.AppToken)
	if (botToken == "" || botToken == "<redacted>" || appToken == "" || appToken == "<redacted>") && strings.TrimSpace(req.ChannelID) != "" && s.st != nil {
		existing, authorized := s.lookupChannel(w, r, strings.TrimSpace(req.ChannelID))
		if !authorized {
			return
		}
		if existing != nil && existing.Type == "slack" {
			if botToken == "" || botToken == "<redacted>" {
				botToken = strings.TrimSpace(existing.Config["bot_token"])
			}
			if appToken == "" || appToken == "<redacted>" {
				appToken = strings.TrimSpace(existing.Config["app_token"])
			}
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 8 * time.Second}
	base := strings.TrimRight(slackSetupAPIBase, "/")
	result := verifySlackCredentials(ctx, client, base, botToken, appToken)
	writeJSON(w, http.StatusOK, result)
}

func verifySlackCredentials(ctx context.Context, client *http.Client, base, botToken, appToken string) slackVerifyResponse {
	var res slackVerifyResponse
	switch {
	case botToken == "":
		res.BotError = "Bot Token (xoxb-...) is required"
	case strings.HasPrefix(botToken, "xapp-"):
		res.BotError = "Received an App-Level Token (xapp-); Bot Token must start with xoxb-"
	case !strings.HasPrefix(botToken, "xoxb-"):
		res.BotError = "Bot Token must start with xoxb-"
	default:
		auth, err := callSlackAuthTest(ctx, client, base, botToken)
		if err != nil {
			res.BotError = err.Error()
		} else {
			res.BotOK = true
			res.BotName = auth.User
			res.BotUserID = auth.UserID
			res.Team = auth.Team
			res.TeamURL = auth.URL
			res.GrantedScopes = auth.GrantedScopes
			granted := map[string]bool{}
			for _, scope := range auth.GrantedScopes {
				granted[scope] = true
			}
			for _, required := range slackRecommendedScopes {
				if !granted[required] {
					res.MissingScopes = append(res.MissingScopes, required)
				}
			}
			if info, err := fetchSlackUserProfile(ctx, client, base, botToken, auth.UserID); err == nil && info.Name != "" {
				res.BotName = info.Name
			}
		}
	}

	switch {
	case appToken == "":
		res.SocketError = "App-Level Token (xapp-...) is required"
	case strings.HasPrefix(appToken, "xoxb-"):
		res.SocketError = "Received a Bot Token (xoxb-); App-Level Token must start with xapp-"
	case !strings.HasPrefix(appToken, "xapp-"):
		res.SocketError = "App-Level Token must start with xapp-"
	default:
		if err := probeSlackSocketMode(ctx, client, base, appToken); err != nil {
			res.SocketError = err.Error()
		} else {
			res.SocketOK = true
		}
	}
	res.OK = res.BotOK && res.SocketOK
	return res
}

func fetchSlackBotInfo(ctx context.Context, client *http.Client, base, botToken string) (*channelBotInfo, error) {
	base = strings.TrimRight(base, "/")
	auth, err := callSlackAuthTest(ctx, client, base, botToken)
	if err != nil {
		return nil, err
	}
	info := &channelBotInfo{
		Name:   auth.User,
		OpenID: auth.UserID,
	}
	if profile, err := fetchSlackUserProfile(ctx, client, base, botToken, auth.UserID); err == nil {
		if profile.Name != "" {
			info.Name = profile.Name
		}
		if profile.AvatarURL != "" {
			info.AvatarURL = profile.AvatarURL
		}
	}
	return info, nil
}

func callSlackAuthTest(ctx context.Context, client *http.Client, base, botToken string) (slackAuthTestResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/auth.test", nil)
	if err != nil {
		return slackAuthTestResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+botToken)
	resp, err := client.Do(req)
	if err != nil {
		return slackAuthTestResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return slackAuthTestResult{}, fmt.Errorf("auth.test failed: HTTP %d", resp.StatusCode)
	}
	var payload struct {
		OK     bool   `json:"ok"`
		Error  string `json:"error"`
		User   string `json:"user"`
		UserID string `json:"user_id"`
		Team   string `json:"team"`
		URL    string `json:"url"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return slackAuthTestResult{}, err
	}
	if !payload.OK {
		return slackAuthTestResult{}, fmt.Errorf("auth.test failed: %s", payload.Error)
	}
	seen := map[string]bool{}
	var scopes []string
	for _, raw := range strings.Split(resp.Header.Get("X-OAuth-Scopes"), ",") {
		scope := strings.TrimSpace(raw)
		if scope == "" || seen[scope] {
			continue
		}
		seen[scope] = true
		scopes = append(scopes, scope)
	}
	slices.Sort(scopes)
	return slackAuthTestResult{
		OK:            true,
		User:          strings.TrimSpace(payload.User),
		UserID:        strings.TrimSpace(payload.UserID),
		Team:          strings.TrimSpace(payload.Team),
		URL:           strings.TrimSpace(payload.URL),
		GrantedScopes: scopes,
	}, nil
}

func fetchSlackUserProfile(ctx context.Context, client *http.Client, base, botToken, userID string) (channelBotInfo, error) {
	if strings.TrimSpace(userID) == "" {
		return channelBotInfo{}, fmt.Errorf("empty user id")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/users.info?user="+url.QueryEscape(userID), nil)
	if err != nil {
		return channelBotInfo{}, err
	}
	req.Header.Set("Authorization", "Bearer "+botToken)
	resp, err := client.Do(req)
	if err != nil {
		return channelBotInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return channelBotInfo{}, fmt.Errorf("users.info failed: HTTP %d", resp.StatusCode)
	}
	var payload struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
		User  struct {
			Name     string `json:"name"`
			RealName string `json:"real_name"`
			Profile  struct {
				RealName    string `json:"real_name"`
				DisplayName string `json:"display_name"`
				Image72     string `json:"image_72"`
				Image192    string `json:"image_192"`
			} `json:"profile"`
		} `json:"user"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return channelBotInfo{}, err
	}
	if !payload.OK {
		return channelBotInfo{}, fmt.Errorf("users.info failed: %s", payload.Error)
	}
	name := strings.TrimSpace(payload.User.Profile.DisplayName)
	if name == "" {
		name = strings.TrimSpace(payload.User.Profile.RealName)
	}
	if name == "" {
		name = strings.TrimSpace(payload.User.RealName)
	}
	if name == "" {
		name = strings.TrimSpace(payload.User.Name)
	}
	avatar := strings.TrimSpace(payload.User.Profile.Image192)
	if avatar == "" {
		avatar = strings.TrimSpace(payload.User.Profile.Image72)
	}
	return channelBotInfo{Name: name, AvatarURL: avatar}, nil
}

func probeSlackSocketMode(ctx context.Context, client *http.Client, base, appToken string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/apps.connections.open", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+appToken)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("apps.connections.open failed: HTTP %d", resp.StatusCode)
	}
	var payload struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return err
	}
	if !payload.OK {
		return fmt.Errorf("Socket Mode check failed: %s", payload.Error)
	}
	return nil
}
