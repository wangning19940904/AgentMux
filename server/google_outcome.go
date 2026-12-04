package server

import (
	_ "embed"
	"encoding/base64"
	"html/template"
	"net/http"
	"strings"
)

// The page a browser shows when a Google sign-in an app started is done:
// go back to the app. It is styled like the Console's sign-in card, in the
// visitor's language (English or Chinese), and loads nothing: the logo is
// inline and the page has no script.

//go:embed google_outcome_logo.png
var googleOutcomeLogo []byte

var googleOutcomeLogoURL = template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(googleOutcomeLogo))

type googleOutcomeView struct {
	Lang    string
	Status  string // ok, pending or error
	Title   string
	Message string
	Hint    string
	Open    string
	AppURL  template.URL
	Logo    template.URL
}

// outcomeLanguage is "zh" when the browser prefers Chinese, else "en".
func outcomeLanguage(r *http.Request) string {
	for _, part := range strings.Split(r.Header.Get("Accept-Language"), ",") {
		tag := strings.ToLower(strings.TrimSpace(strings.SplitN(part, ";", 2)[0]))
		switch {
		case tag == "":
			continue
		case strings.HasPrefix(tag, "zh"):
			return "zh"
		default:
			return "en"
		}
	}
	return "en"
}

func googleOutcomeCopy(status, problem, lang string) googleOutcomeView {
	view := googleOutcomeView{Lang: lang, Status: status, Logo: googleOutcomeLogoURL}
	zh := lang == "zh"
	switch status {
	case "error":
		view.Title, view.Message = "Sign-in did not finish", problem
		view.Hint = "Go back to the AgentMux app and try again. You can close this tab."
		if zh {
			view.Title, view.Hint = "登录没有完成", "请回到 AgentMux 应用重试。现在可以关闭这个标签页。"
		}
	case "pending":
		view.Title = "Waiting for approval"
		view.Message = "Your account is waiting for an administrator's approval. The app will let you in once it is approved."
		view.Hint = "You can close this tab."
		if zh {
			view.Title, view.Message, view.Hint = "等待批准", "你的账号正在等待管理员批准。批准后，应用会自动让你进入。", "现在可以关闭这个标签页。"
		}
	default:
		view.Title = "You're signed in"
		view.Message = "Go back to the AgentMux app. It continues by itself."
		view.Hint = "You can close this tab."
		if zh {
			view.Title, view.Message, view.Hint = "已登录", "请回到 AgentMux 应用，它会自动继续。", "现在可以关闭这个标签页。"
		}
	}
	view.Open = "Open AgentMux"
	if zh {
		view.Open = "打开 AgentMux"
	}
	return view
}

var googleOutcomePage = template.Must(template.New("google").Parse(`<!doctype html>
<html lang="{{.Lang}}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} · AgentMux</title>
{{if .AppURL}}<meta http-equiv="refresh" content="0;url={{.AppURL}}">{{end}}
<style>
:root{--bg:#f4f4f5;--surface:#fff;--border:#e4e4e7;--text:#18181b;--muted:#71717a;--ok:#16a34a;--ok-bg:#ecfdf3;--wait:#b45309;--wait-bg:#fffbeb;--bad:#dc2626;--bad-bg:#fef2f2;--shadow:0 1px 2px rgba(20,20,22,.04),0 12px 32px rgba(20,20,22,.07);color-scheme:light dark}
@media (prefers-color-scheme:dark){:root{--bg:#141416;--surface:#1c1c1f;--border:#2e2e33;--text:#f4f4f5;--muted:#a1a1aa;--ok:#4ade80;--ok-bg:rgba(74,222,128,.1);--wait:#fbbf24;--wait-bg:rgba(251,191,36,.1);--bad:#f87171;--bad-bg:rgba(248,113,113,.1);--shadow:0 1px 2px rgba(0,0,0,.3),0 16px 40px rgba(0,0,0,.35)}}
*{box-sizing:border-box}
body{margin:0;min-height:100vh;display:grid;place-items:center;padding:48px 16px;font:15px/1.55 -apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Hiragino Sans GB","Microsoft YaHei",system-ui,sans-serif;color:var(--text);background:radial-gradient(1100px 480px at 50% -10%,var(--surface),transparent 70%),var(--bg);-webkit-font-smoothing:antialiased}
main{width:100%;max-width:400px;display:grid;gap:18px;justify-items:center;animation:rise .22s ease-out both}
.brand{display:inline-flex;align-items:center;gap:9px;font-weight:650;letter-spacing:-.01em}
.brand img{width:28px;height:28px;border-radius:7px}
.card{width:100%;padding:34px 28px 28px;text-align:center;background:var(--surface);border:1px solid var(--border);border-radius:14px;box-shadow:var(--shadow)}
.badge{display:grid;place-items:center;width:52px;height:52px;margin:0 auto 16px;border-radius:50%;color:var(--ok);background:var(--ok-bg)}
.pending .badge{color:var(--wait);background:var(--wait-bg)}
.error .badge{color:var(--bad);background:var(--bad-bg)}
h1{margin:0 0 8px;font-size:19px;font-weight:650;letter-spacing:-.015em}
p{margin:0;color:var(--muted);font-size:13.5px}
.message{color:var(--text);opacity:.82}
.error .message{color:var(--bad);opacity:1}
.hint{margin-top:18px;padding-top:16px;border-top:1px solid var(--border);font-size:12.5px}
.open{display:inline-flex;align-items:center;justify-content:center;margin-top:20px;min-height:38px;padding:0 18px;border-radius:9px;font-size:13.5px;font-weight:600;text-decoration:none;color:var(--surface);background:var(--text)}
@keyframes rise{from{opacity:0;transform:translateY(6px)}to{opacity:1;transform:none}}
@media (prefers-reduced-motion:reduce){main{animation:none}}
</style></head>
<body><main class="{{.Status}}">
<div class="brand"><img src="{{.Logo}}" alt=""><span>AgentMux</span></div>
<section class="card" role="{{if eq .Status "error"}}alert{{else}}status{{end}}">
<div class="badge" aria-hidden="true">{{if eq .Status "error"}}<svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><path d="M12 8v4.5M12 16h.01"/></svg>{{else if eq .Status "pending"}}<svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/></svg>{{else}}<svg width="26" height="26" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg>{{end}}</div>
<h1>{{.Title}}</h1>
<p class="message">{{.Message}}</p>
{{if .AppURL}}<a class="open" href="{{.AppURL}}">{{.Open}}</a>{{end}}
<p class="hint">{{.Hint}}</p>
</section>
</main></body></html>`))
