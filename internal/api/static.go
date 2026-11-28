package api

import (
	"bytes"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

// handleStatic serves the embedded web app below the base path. A GET for a
// path that is not a file gets index.html (SPA routing); /api paths never do.
func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if s.isAPI(r.URL.Path) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rel := strings.TrimPrefix(path.Clean("/"+strings.TrimPrefix(r.URL.Path, s.base)), "/")
	if rel != "" && rel != "index.html" && fs.ValidPath(rel) && !hidden(rel) {
		if b, err := fs.ReadFile(s.static, rel); err == nil {
			http.ServeContent(w, r, rel, time.Time{}, bytes.NewReader(b))
			return
		}
	}
	b, err := fs.ReadFile(s.static, "index.html")
	if err != nil {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write(notBuiltPage)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(b))
}

// hidden reports a path with a dot-file segment (web/dist/.gitkeep); those are
// never served.
func hidden(rel string) bool {
	for _, seg := range strings.Split(rel, "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

// notBuiltPage is served when the embedded web/dist has no index.html: build
// output is never committed, so a binary built without the web build has no UI.
// Plain HTML only (the CSP forbids inline scripts and styles).
var notBuiltPage = []byte(`<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Aquarea: UI not built</title></head>
<body>
<h1>UI not built</h1>
<p>This server binary was built without the web app. Run the web build and rebuild the server:</p>
<pre>cd web &amp;&amp; npm ci &amp;&amp; npm run build
go build ./cmd/server</pre>
<p>The API is available under <code>api/</code>.</p>
</body>
</html>
`)
