package cliagents

import (
	"testing"
	"unicode/utf8"
)

func TestTruncateCodexKeepsMultiByteTextValid(t *testing.T) {
	value := "请写一首中文古诗，直接给出诗题和正文"
	for max := 0; max <= len(value)+1; max++ {
		if got := truncateCodex(value, max); !utf8.ValidString(got) {
			t.Fatalf("truncateCodex(%d) = %q, not valid UTF-8", max, got)
		}
	}
	if got := truncateCodex("中文字", 7); got != "中..." {
		t.Fatalf("truncateCodex(7) = %q, want %q", got, "中...")
	}
}
