package server

import (
	"bytes"
	"io/fs"
	"net/http"
	"strings"
	"time"

	webdist "github.com/wangning19940904/AgentMux/web"
)

// registerWeb mounts the embedded WebUI when present (release builds with the
// `embedweb` tag); otherwise it serves a minimal placeholder so the server is
// usable standalone during development. hosted marks the page as a hub's
// public Console (hub listener with console = true), which greets people
// who are not signed in with its own homepage and sign-in page.
func (s *Server) registerWeb(mux *http.ServeMux, hosted bool) {
	if dist, ok := webdist.FS(); ok {
		s.serveSPA(mux, dist, hosted)
		return
	}
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		if devBase, ok := detectDevWebServer(); ok {
			http.Redirect(w, r, devBase+r.URL.RequestURI(), http.StatusTemporaryRedirect)
			return
		}
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(placeholderHTML))
	})
}

func detectDevWebServer() (string, bool) {
	const devBase = "http://127.0.0.1:5173"
	client := http.Client{Timeout: 200 * time.Millisecond}
	res, err := client.Head(devBase + "/")
	if err != nil {
		return "", false
	}
	defer res.Body.Close()
	return devBase, res.StatusCode >= 200 && res.StatusCode < 500
}

// serveSPA serves static assets from dist and falls back to index.html for
// client-side routes.
func (s *Server) serveSPA(mux *http.ServeMux, dist fs.FS, hosted bool) {
	fileServer := http.FileServer(http.FS(dist))
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if _, err := fs.Stat(dist, trimLeadingSlash(r.URL.Path)); err == nil && r.URL.Path != "/" {
			setStaticHeaders(w.Header(), r.URL.Path)
			fileServer.ServeHTTP(w, r)
			return
		}
		// SPA fallback: serve index.html for unknown routes.
		index, err := fs.ReadFile(dist, "index.html")
		if err != nil {
			http.Error(w, "index.html missing", http.StatusInternalServerError)
			return
		}
		if hosted {
			index = markHostedPage(index)
		}
		setStaticHeaders(w.Header(), "/index.html")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(index)
	})
}

// setStaticHeaders lets browsers keep the build's hashed assets for good and
// makes them revalidate everything else. The service worker and the page that
// loads it must always be fresh so a new build is noticed; the manifest needs
// its own media type for install checks.
func setStaticHeaders(h http.Header, path string) {
	switch {
	case strings.HasPrefix(path, "/assets/"):
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	case path == "/sw.js":
		h.Set("Cache-Control", "no-cache")
		h.Set("Content-Type", "text/javascript; charset=utf-8")
	case strings.HasSuffix(path, ".webmanifest"):
		h.Set("Cache-Control", "no-cache")
		h.Set("Content-Type", "application/manifest+json")
	default:
		h.Set("Cache-Control", "no-cache")
	}
}

// markHostedPage sets data-hosted on the page's <html> element. The Console
// reads it before its first render, so a hosted page never flashes the
// local Console's look while it asks who is signed in.
func markHostedPage(index []byte) []byte {
	const tag = "<html"
	at := bytes.Index(index, []byte(tag))
	if at < 0 {
		return index
	}
	marked := make([]byte, 0, len(index)+len(hostedPageAttr))
	marked = append(marked, index[:at+len(tag)]...)
	marked = append(marked, hostedPageAttr...)
	return append(marked, index[at+len(tag):]...)
}

const hostedPageAttr = ` data-hosted="true"`

func trimLeadingSlash(p string) string {
	if len(p) > 0 && p[0] == '/' {
		return p[1:]
	}
	return p
}

const placeholderHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>AgentMux</title>
<style>body{font-family:system-ui,sans-serif;background:#0d1117;color:#c9d1d9;margin:0;display:grid;place-items:center;height:100vh}
.card{max-width:560px;padding:2rem;border:1px solid #30363d;border-radius:12px;background:#161b22}
h1{margin:0 0 .5rem;font-size:1.4rem}code{background:#0d1117;padding:.1rem .35rem;border-radius:4px}</style>
</head><body><div class="card">
<h1>AgentMux</h1>
<p>Daemon is running. The React WebUI is bundled in release builds (built with <code>-tags embedweb</code>); in dev run the Vite dev server with <code>npm run dev</code>.</p>
<p>API base: <code>/api/v1</code> &middot; status: <code>/api/v1/status</code></p>
</div></body></html>`
