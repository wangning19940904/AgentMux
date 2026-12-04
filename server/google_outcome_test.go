package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGoogleOutcomePageForAnApp(t *testing.T) {
	cases := []struct {
		name, state, problem, language string
		want                           []string
	}{
		{name: "signed in", state: googleHandoff, want: []string{"You&#39;re signed in", "Go back to the AgentMux app", `class="ok"`, `role="status"`}},
		{name: "pending", state: googlePending, want: []string{"Waiting for approval", `class="pending"`}},
		{name: "failed", problem: "this Google account is not verified", want: []string{"Sign-in did not finish", "this Google account is not verified", `role="alert"`}},
		{name: "chinese", state: googleHandoff, language: "zh-CN,zh;q=0.9,en;q=0.8", want: []string{`lang="zh"`, "已登录"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/api/v1/auth/google/callback", nil)
			if tc.language != "" {
				request.Header.Set("Accept-Language", tc.language)
			}
			recorder := httptest.NewRecorder()
			(&Server{}).googleOutcome(recorder, request, googleFlow{AppChallenge: "challenge"}, tc.state, tc.problem)
			body := recorder.Body.String()
			for _, want := range tc.want {
				if !strings.Contains(body, want) {
					t.Errorf("page lacks %q", want)
				}
			}
			if !strings.Contains(body, `src="data:image/png;base64,`) {
				t.Error("logo is not inline")
			}
			if csp := recorder.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "script-src") {
				t.Errorf("CSP = %q", csp)
			}
		})
	}
}

func TestGoogleOutcomeAppLinkCarriesTheMessage(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/api/v1/auth/google/callback", nil)
	recorder := httptest.NewRecorder()
	(&Server{}).googleOutcome(recorder, request, googleFlow{AppChallenge: "challenge", AppReturn: "agentmux"}, googleHandoff, "")
	body := recorder.Body.String()
	if !strings.Contains(body, `href="agentmux://auth/google?`) || !strings.Contains(body, "Open AgentMux") {
		t.Fatalf("no link back to the app:\n%s", body)
	}
}
