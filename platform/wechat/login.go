package wechat

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// QR login: get_bot_qrcode hands out a code to render, then get_qrcode_status
// is long-polled until the person scanning confirms on their phone.

// qrPollTimeout bounds one status poll. iLink holds the request for up to
// 35s; a shorter wait keeps the Console's HTTP request well inside its own
// timeouts, and a timeout simply means "still waiting".
const qrPollTimeout = 25 * time.Second

// Overridden by tests, which serve iLink from a local httptest server.
var (
	loginBaseURL  = DefaultBaseURL
	checkLoginURL = checkTencentURL
)

// LoginQR is a QR code to show the person who will own the bot.
type LoginQR struct {
	// Code identifies the login when polling.
	Code string
	// Content is what the QR image encodes.
	Content string
}

// LoginStatus values reported by PollLogin.
const (
	LoginWaiting       = "pending"
	LoginScanned       = "scanned"
	LoginNeedPIN       = "need_verify_code"
	LoginPINBlocked    = "verify_code_blocked"
	LoginExpired       = "expired"
	LoginAlreadyBound  = "already_bound"
	LoginConfirmed     = "completed"
	loginRedirected    = "redirected"
	allowedHostSuffix  = ".qq.com"
	allowedHostExactly = "qq.com"
)

// LoginResult is one poll of a QR login.
type LoginResult struct {
	Status string
	// PollBaseURL is where the next poll must go; iLink may move a login to
	// another data centre after the scan.
	PollBaseURL string
	// Set when Status is LoginConfirmed.
	BotToken  string
	BaseURL   string
	AccountID string
	// UserID is the WeChat user who scanned: the bot's owner.
	UserID string
}

// BeginLogin asks iLink for a new login QR code.
func BeginLogin(ctx context.Context, httpClient *http.Client) (LoginQR, error) {
	c := &client{http: httpClient, baseURL: loginBaseURL}
	var out struct {
		Ret              int    `json:"ret"`
		ErrMsg           string `json:"errmsg"`
		QRCode           string `json:"qrcode"`
		QRCodeImgContent string `json:"qrcode_img_content"`
	}
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	if err := c.post(ctx, "ilink/bot/get_bot_qrcode?bot_type="+botType, map[string]any{"local_token_list": []string{}}, &out); err != nil {
		return LoginQR{}, err
	}
	if out.Ret != 0 {
		return LoginQR{}, &apiError{Op: "get_bot_qrcode", Code: out.Ret, Message: out.ErrMsg}
	}
	if out.QRCode == "" || out.QRCodeImgContent == "" {
		return LoginQR{}, errors.New("wechat get_bot_qrcode: incomplete response")
	}
	return LoginQR{Code: out.QRCode, Content: out.QRCodeImgContent}, nil
}

// PollLogin checks a QR login once. pollBaseURL is empty for the first poll,
// then the PollBaseURL of the previous result. verifyCode is the PIN shown on
// the phone, sent only after a LoginNeedPIN result.
func PollLogin(ctx context.Context, httpClient *http.Client, pollBaseURL, code, verifyCode string) (LoginResult, error) {
	if strings.TrimSpace(code) == "" {
		return LoginResult{}, errors.New("wechat: qrcode required")
	}
	if pollBaseURL == "" {
		pollBaseURL = loginBaseURL
	}
	if err := checkLoginURL(pollBaseURL); err != nil {
		return LoginResult{}, err
	}
	query := url.Values{"qrcode": {code}}
	if verifyCode = strings.TrimSpace(verifyCode); verifyCode != "" {
		query.Set("verify_code", verifyCode)
	}
	endpoint, err := joinURL(pollBaseURL, "ilink/bot/get_qrcode_status?"+query.Encode())
	if err != nil {
		return LoginResult{}, err
	}
	pollCtx, cancel := context.WithTimeout(ctx, qrPollTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(pollCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return LoginResult{}, err
	}
	setAppHeaders(req)
	waiting := LoginResult{Status: LoginWaiting, PollBaseURL: pollBaseURL}
	resp, err := httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return LoginResult{}, ctx.Err()
		}
		// The plugin treats a timed-out or failed long poll as "wait".
		return waiting, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		return waiting, nil
	}
	var out struct {
		Status       string `json:"status"`
		BotToken     string `json:"bot_token"`
		ILinkBotID   string `json:"ilink_bot_id"`
		BaseURL      string `json:"baseurl"`
		ILinkUserID  string `json:"ilink_user_id"`
		RedirectHost string `json:"redirect_host"`
	}
	if err := decodeLoginStatus(resp, &out); err != nil {
		return LoginResult{}, err
	}
	result := interpretLoginStatus(out.Status, out.RedirectHost)
	if result.Status == "" {
		return LoginResult{}, fmt.Errorf("wechat: unknown QR status %q", out.Status)
	}
	switch result.Status {
	case loginRedirected:
		next := "https://" + strings.TrimSpace(out.RedirectHost)
		if err := checkLoginURL(next); err != nil {
			return LoginResult{}, err
		}
		return LoginResult{Status: LoginScanned, PollBaseURL: next}, nil
	case LoginConfirmed:
		if out.ILinkBotID == "" || out.BotToken == "" {
			return LoginResult{}, errors.New("wechat: login confirmed without bot credentials")
		}
		base := strings.TrimSpace(out.BaseURL)
		if base == "" {
			base = DefaultBaseURL
		}
		if err := checkLoginURL(base); err != nil {
			return LoginResult{}, err
		}
		return LoginResult{
			Status: LoginConfirmed, PollBaseURL: pollBaseURL,
			BotToken: out.BotToken, BaseURL: base, AccountID: out.ILinkBotID, UserID: out.ILinkUserID,
		}, nil
	}
	result.PollBaseURL = pollBaseURL
	return result, nil
}

func decodeLoginStatus(resp *http.Response, out any) error {
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("wechat get_qrcode_status: http %d", resp.StatusCode)
	}
	return decodeJSON(resp.Body, out)
}

func interpretLoginStatus(status, redirectHost string) LoginResult {
	switch {
	case status == "wait":
		return LoginResult{Status: LoginWaiting}
	case status == "scaned":
		return LoginResult{Status: LoginScanned}
	case strings.Contains(status, "need_verifycode"):
		return LoginResult{Status: LoginNeedPIN}
	case status == "verify_code_blocked":
		return LoginResult{Status: LoginPINBlocked}
	case status == "expired":
		return LoginResult{Status: LoginExpired}
	case status == "scaned_but_redirect" && redirectHost != "":
		return LoginResult{Status: loginRedirected}
	case status == "scaned_but_redirect":
		return LoginResult{Status: LoginScanned}
	case status == "binded_redirect":
		return LoginResult{Status: LoginAlreadyBound}
	case status == "confirmed":
		return LoginResult{Status: LoginConfirmed}
	}
	return LoginResult{}
}

// checkTencentURL keeps login polls and account base URLs on Tencent hosts,
// since both come back from the network or the browser.
func checkTencentURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return fmt.Errorf("wechat: refusing non-Tencent URL %q", raw)
	}
	host := strings.ToLower(u.Hostname())
	if host != allowedHostExactly && !strings.HasSuffix(host, allowedHostSuffix) {
		return fmt.Errorf("wechat: refusing non-Tencent URL %q", raw)
	}
	return nil
}
