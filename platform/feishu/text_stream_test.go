package feishu

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

type exhaustedTextClient struct {
	clientAPI
	edits int
	posts []string
}

func (c *exhaustedTextClient) UpdateText(context.Context, string, string) error {
	c.edits++
	return errors.New("The message has reached the number of times it can be edited.")
}
func (c *exhaustedTextClient) SendText(_ context.Context, _ string, text string) (string, error) {
	c.posts = append(c.posts, text)
	return "replacement", nil
}
func TestTextEditQuotaPostsFullFinalReply(t *testing.T) {
	c := &exhaustedTextClient{}
	s := textStream{client: c, messageID: "original"}
	for _, partial := range []string{"a", "ab"} {
		if err := s.Update(context.Background(), partial, false, false); err != nil {
			t.Fatal(err)
		}
	}
	full := strings.Repeat("诗", 1800)
	if err := s.Update(context.Background(), full, true, false); err != nil {
		t.Fatal(err)
	}
	if c.edits != 1 || len(c.posts) != 2 || strings.Join(c.posts, "") != full || !utf8.ValidString(c.posts[0]) {
		t.Fatalf("edits=%d posts=%q", c.edits, c.posts)
	}
}
