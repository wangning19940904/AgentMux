package server

import "testing"

// A hub's public Console page carries the hosted mark on <html>; a page
// without an <html> element is served as it is.
func TestMarkHostedPage(t *testing.T) {
	for in, want := range map[string]string{
		`<!doctype html><html lang="en"><head></head></html>`: `<!doctype html><html data-hosted="true" lang="en"><head></head></html>`,
		`<html><body></body></html>`:                          `<html data-hosted="true"><body></body></html>`,
		`<body>no root element</body>`:                        `<body>no root element</body>`,
	} {
		if got := string(markHostedPage([]byte(in))); got != want {
			t.Errorf("markHostedPage(%q) = %q, want %q", in, got, want)
		}
	}
}
