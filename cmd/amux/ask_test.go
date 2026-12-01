package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/superagent"
)

func TestRunAskReadsUntilTheQuestionIsSettled(t *testing.T) {
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request superagent.WorkerAskRequest
		_ = json.NewDecoder(r.Body).Decode(&request)
		if request.Token != "amd1..tkt_1.s" {
			http.Error(w, `{"error":"bad token"}`, http.StatusUnauthorized)
			return
		}
		result := superagent.WorkerAskResult{ID: "ask_1", Status: "waiting", Deadline: time.Now().Add(time.Minute)}
		switch r.URL.Path {
		case superagent.WorkerAskStartPath:
			if request.Question != "which branch?" || request.WaitSeconds != 120 {
				t.Errorf("start = %+v", request)
			}
		case superagent.WorkerAskReadPath:
			if request.ID != "ask_1" || request.PollSeconds != 30 {
				t.Errorf("read = %+v", request)
			}
			if reads.Add(1) == 2 {
				result.Status, result.Message = "answered", "main"
			}
		}
		_ = json.NewEncoder(w).Encode(result)
	}))
	defer server.Close()
	result, err := runAsk(context.Background(), server.URL, "amd1..tkt_1.s", "which branch?", 2*time.Minute, time.Millisecond)
	if err != nil || result.Status != "answered" || result.Message != "main" || reads.Load() != 2 {
		t.Fatalf("result = %+v, %v after %d reads", result, err, reads.Load())
	}
	if _, err := runAsk(context.Background(), server.URL, "wrong", "x", time.Minute, time.Millisecond); err == nil || !strings.Contains(err.Error(), "bad token") {
		t.Fatalf("a refused ask: %v", err)
	}
}
