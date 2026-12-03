package claudecode

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

// A byte cut through a CJK character used to render as "��" in chat cards.
func TestSummarizeToolInputKeepsMultiByteTextValid(t *testing.T) {
	raw, _ := json.Marshal(map[string]string{"task": "请写一首中文古诗（体裁、题材自选，如五言/七言绝句或律诗），直接给出诗题和正文"})
	got := summarizeToolInput(raw)
	if !utf8.ValidString(got) || strings.ContainsRune(got, utf8.RuneError) {
		t.Fatalf("summary is not valid UTF-8: %q", got)
	}
	if !strings.HasSuffix(got, "…") || len(got) > toolSummaryMax+len("…") {
		t.Fatalf("summary = %q (%d bytes), want a clipped summary within %d bytes", got, len(got), toolSummaryMax)
	}
}

func TestClipBacksOffToRuneBoundary(t *testing.T) {
	for n := 0; n <= 7; n++ {
		got := clip("中文字", n)
		if !utf8.ValidString(got) {
			t.Fatalf("clip(%d) = %q, not valid UTF-8", n, got)
		}
	}
	if got := clip("中文字", 4); got != "中…" {
		t.Fatalf("clip(4) = %q, want %q", got, "中…")
	}
}
