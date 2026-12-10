package api

import (
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"

	"github.com/gin-gonic/gin"
)

// RegisterWeb serves the built web UI from dir: hashed files under assets/
// are cached for a year, every other GET that is not an API path gets
// index.html (the UI's router takes it from there). A missing dir serves
// nothing.
func RegisterWeb(srv *Server, dir string) {
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		srv.s.d.Log.Warn("web UI not served: no built UI", "dir", dir)
		srv.Engine.NoRoute(apiNotFound)
		return
	}
	files := os.DirFS(dir)
	fileServer := http.FileServer(http.FS(files))
	srv.Engine.NoRoute(func(c *gin.Context) {
		p := c.Request.URL.Path
		if strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/internal/") || strings.HasPrefix(p, "/.well-known/") ||
			(c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead) {
			apiNotFound(c)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+p), "/")
		isFile := false
		if name != "" && fs.ValidPath(name) {
			if st, err := fs.Stat(files, name); err == nil && !st.IsDir() {
				isFile = true
			}
		}
		switch {
		case isFile && strings.HasPrefix(name, "assets/"):
			c.Header("Cache-Control", "public, max-age=31536000, immutable")
		case isFile:
			c.Header("Cache-Control", "no-cache")
		case strings.HasPrefix(name, "assets/"):
			apiNotFound(c)
			return
		default:
			name = "index.html"
			c.Header("Cache-Control", "no-cache")
			c.Header("Content-Security-Policy", "frame-ancestors 'none'")
		}
		req := c.Request.Clone(c.Request.Context())
		req.URL.Path = "/" + name
		if name == "index.html" {
			// FileServer redirects /index.html to /; serve the bytes directly.
			b, err := fs.ReadFile(files, name)
			if err != nil {
				apiNotFound(c)
				return
			}
			c.Data(http.StatusOK, "text/html; charset=utf-8", b)
			return
		}
		fileServer.ServeHTTP(c.Writer, req)
	})
}

func apiNotFound(c *gin.Context) {
	abort(c, http.StatusNotFound, "NOT_FOUND", "not found")
}
