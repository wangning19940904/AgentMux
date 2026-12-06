package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/platform/wechat"
)

// WeChat QR login for the channel editor. The browser renders the QR content
// and polls; each poll is one bounded long-poll to iLink, so the handlers keep
// no login state of their own.

func (s *Server) handleWeChatSetupBegin(w http.ResponseWriter, r *http.Request) {
	qr, err := wechat.BeginLogin(r.Context(), &http.Client{Timeout: 20 * time.Second})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"qrcode": qr.Code, "qr_url": qr.Content})
}

func (s *Server) handleWeChatSetupPoll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		QRCode     string `json:"qrcode"`
		PollBase   string `json:"poll_base_url"`
		VerifyCode string `json:"verify_code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if strings.TrimSpace(req.QRCode) == "" {
		writeErr(w, http.StatusBadRequest, "qrcode required")
		return
	}
	res, err := wechat.PollLogin(r.Context(), &http.Client{Timeout: 40 * time.Second}, strings.TrimSpace(req.PollBase), req.QRCode, req.VerifyCode)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"status": "error", "error": err.Error()})
		return
	}
	out := map[string]any{"status": res.Status, "poll_base_url": res.PollBaseURL}
	if res.Status == wechat.LoginConfirmed {
		out["bot_token"] = res.BotToken
		out["base_url"] = res.BaseURL
		out["account_id"] = res.AccountID
		out["owner_user_id"] = res.UserID
	}
	writeJSON(w, http.StatusOK, out)
}
