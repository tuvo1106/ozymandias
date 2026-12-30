package api

import (
	"errors"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// notBuiltPage is served when the binary was built without the web UI (the
// embed directory held only its placeholder).
const notBuiltPage = `<!doctype html>
<meta charset="utf-8"><title>ozymandias</title>
<body style="font-family: system-ui; max-width: 40rem; margin: 4rem auto; line-height: 1.5">
<h1>ozymandias</h1>
<p>This ozyd binary was built without the web UI.</p>
<p>Run <code>make web &amp;&amp; make build</code>, or use <code>make dev</code> for the
Vite dev server on <a href="http://localhost:9401">:9401</a>.
The API and <a href="/healthz">/healthz</a> work either way.</p>
</body>`

// UI serves the web UI from fsys, a Vite build. Files under /assets/ are cached for a year, as
// their names carry a content hash. Any other path gets index.html with no-cache, so that
// client-side routes survive a reload. Without a build, every path explains how to make one.
func UI(fsys fs.FS) http.Handler {
	index, err := fs.ReadFile(fsys, "index.html")
	built := err == nil
	files := http.FileServerFS(fsys)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !built {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(notBuiltPage))
			return
		}
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name != "" && name != "index.html" && fileExists(fsys, name) {
			if strings.HasPrefix(name, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			files.ServeHTTP(w, r)
			return
		}
		// A stale page asking for an old hash must not get index.html as JavaScript.
		if strings.HasPrefix(name, "assets/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(index)
	})
}

func fileExists(fsys fs.FS, name string) bool {
	fi, err := fs.Stat(fsys, name)
	if errors.Is(err, fs.ErrNotExist) || err != nil {
		return false
	}
	return !fi.IsDir()
}
