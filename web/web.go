// Package web serves the admin UI, a React app built by Vite into web/dist and
// embedded in the server program (PLAN T2). The UI talks to the server only
// through the public REST API.
package web

import (
	"embed"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
)

// dist is the Vite build. Only .gitkeep is committed, so a program built
// without running the UI build still compiles and says how to build it.
//
//go:embed all:dist
var dist embed.FS

// Built is the embedded Vite build.
func Built() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // "dist" is a valid path; fs.Sub cannot fail
	}
	return sub
}

const (
	cacheForever = "public, max-age=31536000, immutable"
	// Pages and unhashed files are revalidated on every load, so a new
	// release is picked up at once.
	cacheRevalidate = "no-cache"
	// The UI loads only its own scripts and styles and calls only this
	// server's API.
	contentSecurityPolicy = "default-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'; object-src 'none'"
)

// notBuilt is served in place of index.html when the program was built
// without the UI.
const notBuilt = `<!doctype html>
<meta charset="utf-8">
<title>Toggler</title>
<p>The admin UI is not built into this program. Build it with
<code>npm --prefix web ci &amp;&amp; npm --prefix web run build</code>, then build the
server again. (<code>npm --prefix web run build</code> alone is enough once
dependencies are installed.) The REST API under /api/v1 works without it.</p>
`

// Handler serves files from site, a Vite build. Paths with no matching file
// are client routes and get index.html, except paths that look like files or
// sit under /assets/, /api/ or /sdk/, which get 404: a missing script
// answered with a page would fail confusingly.
func Handler(site fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")

		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name != "" && name != "index.html" {
			if data, err := fs.ReadFile(site, name); err == nil {
				if strings.HasPrefix(name, "assets/") {
					h.Set("Cache-Control", cacheForever)
				} else {
					h.Set("Cache-Control", cacheRevalidate)
				}
				serve(w, r, name, data)
				return
			}
			// An embedded build fails only for a missing file or a
			// directory; both mean there is no file to serve.
			if !isClientRoute(name) {
				http.NotFound(w, r)
				return
			}
		}
		h.Set("Cache-Control", cacheRevalidate)
		index, err := fs.ReadFile(site, "index.html")
		if err != nil {
			index = []byte(notBuilt)
		}
		serve(w, r, "index.html", index)
	})
}

// isClientRoute reports whether name, which matched no file, is a path the
// UI's own router handles.
func isClientRoute(name string) bool {
	for _, prefix := range []string{"assets/", "api/", "sdk/"} {
		if strings.HasPrefix(name, prefix) {
			return false
		}
	}
	return path.Ext(name) == ""
}

func serve(w http.ResponseWriter, r *http.Request, name string, data []byte) {
	ct := mime.TypeByExtension(path.Ext(name))
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}
