package wechat

import (
	"regexp"
	"strings"
)

var (
	mdHeading   = regexp.MustCompile(`(?m)^#{1,6}[ \t]+`)
	mdFence     = regexp.MustCompile("(?m)^[ \t]*```[^\n]*\n?")
	mdImage     = regexp.MustCompile(`!\[([^\]]*)\]\(([^)\s]+)[^)]*\)`)
	mdLink      = regexp.MustCompile(`\[([^\]]+)\]\(([^)\s]+)[^)]*\)`)
	mdBold      = regexp.MustCompile(`(\*\*|__)([^\n]+?)(\*\*|__)`)
	mdStrike    = regexp.MustCompile(`~~([^\n]+?)~~`)
	mdCode      = regexp.MustCompile("`([^`\n]+)`")
	mdRule      = regexp.MustCompile(`(?m)^[ \t]*([-*_])([ \t]*([-*_])){2,}[ \t]*$`)
	mdBlankRuns = regexp.MustCompile(`\n{3,}`)
)

// plainText strips the markdown WeChat would show literally, keeping the
// words: headings, emphasis, inline code, fences and link syntax. Lists and
// quotes read fine as plain text and stay.
func plainText(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = mdFence.ReplaceAllString(text, "")
	text = mdHeading.ReplaceAllString(text, "")
	text = mdImage.ReplaceAllString(text, "$1 $2")
	text = mdLink.ReplaceAllStringFunc(text, func(match string) string {
		parts := mdLink.FindStringSubmatch(match)
		if parts[1] == parts[2] {
			return parts[2]
		}
		return parts[1] + " (" + parts[2] + ")"
	})
	text = mdBold.ReplaceAllString(text, "$2")
	text = mdStrike.ReplaceAllString(text, "$1")
	text = mdCode.ReplaceAllString(text, "$1")
	text = mdRule.ReplaceAllString(text, "")
	text = mdBlankRuns.ReplaceAllString(text, "\n\n")
	return strings.TrimSpace(text)
}

// chunkText splits text into pieces of at most limit runes, breaking at a
// paragraph or line end when one is in the second half of the piece.
func chunkText(text string, limit int) []string {
	runes := []rune(text)
	if len(runes) == 0 {
		return []string{"(empty)"}
	}
	var chunks []string
	for len(runes) > limit {
		cut := limit
		for _, sep := range []string{"\n\n", "\n"} {
			if i := lastIndexRunes(runes[:limit], []rune(sep)); i >= limit/2 {
				cut = i + len([]rune(sep))
				break
			}
		}
		if piece := strings.TrimSpace(string(runes[:cut])); piece != "" {
			chunks = append(chunks, piece)
		}
		runes = runes[cut:]
	}
	if piece := strings.TrimSpace(string(runes)); piece != "" {
		chunks = append(chunks, piece)
	}
	return chunks
}

func lastIndexRunes(haystack, needle []rune) int {
	for i := len(haystack) - len(needle); i >= 0; i-- {
		match := true
		for j := range needle {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}
