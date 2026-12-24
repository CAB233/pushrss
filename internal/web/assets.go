package web

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"

	webassets "pushrss/web"
)

// ErrIndexMissing is returned when the asset root does not contain index.html.
var ErrIndexMissing = errors.New("前端构建目录缺少 index.html")

var contentTypes = map[string]string{
	".css":         "text/css; charset=utf-8",
	".html":        "text/html; charset=utf-8",
	".ico":         "image/x-icon",
	".js":          "text/javascript; charset=utf-8",
	".json":        "application/json; charset=utf-8",
	".png":         "image/png",
	".svg":         "image/svg+xml",
	".txt":         "text/plain; charset=utf-8",
	".webp":        "image/webp",
	".webmanifest": "application/manifest+json; charset=utf-8",
	".woff2":       "font/woff2",
}

// NewHandler creates a static asset handler from webDir if non-empty,
// otherwise from the embedded pushrss/web DistFS ("dist" subdirectory).
func NewHandler(webDir string) (http.Handler, error) {
	if strings.TrimSpace(webDir) != "" {
		return NewDirHandler(webDir)
	}
	return NewEmbeddedHandler()
}

// NewEmbeddedHandler creates a static asset handler backed by the embedded web/dist FS.
func NewEmbeddedHandler() (http.Handler, error) {
	sub, err := fs.Sub(webassets.DistFS, "dist")
	if err != nil {
		return nil, fmt.Errorf("加载内嵌前端资源失败: %w", err)
	}
	return NewFSHandler(sub)
}

// NewDirHandler creates a static asset handler backed by an external directory on disk.
func NewDirHandler(directory string) (http.Handler, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, fmt.Errorf("前端构建目录无效：%s: %w", directory, err)
	}
	h, err := NewFSHandler(root.FS())
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	h.(*assetHandler).closer = root
	return h, nil
}

// NewFSHandler creates a static asset handler backed by any fs.FS containing index.html.
func NewFSHandler(fsys fs.FS) (http.Handler, error) {
	info, err := fs.Stat(fsys, "index.html")
	if err != nil || info.IsDir() {
		return nil, ErrIndexMissing
	}
	return &assetHandler{fsys: fsys}, nil
}

// Combine routes /health, /api, and /api/* to apiHandler, and all other paths
// to assetHandler (falling back to apiHandler when assetHandler is nil).
func Combine(apiHandler, assetHandler http.Handler) http.Handler {
	if assetHandler == nil {
		return apiHandler
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/health" || p == "/api" || strings.HasPrefix(p, "/api/") {
			apiHandler.ServeHTTP(w, r)
			return
		}
		assetHandler.ServeHTTP(w, r)
	})
}

type assetHandler struct {
	fsys   fs.FS
	closer io.Closer
}

// Close releases any underlying directory handle owned by the handler.
func (h *assetHandler) Close() error {
	if h.closer != nil {
		return h.closer.Close()
	}
	return nil
}

func setStaticSecurityHeaders(h http.Header) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Permissions-Policy", "camera=(), geolocation=(), microphone=()")
}

func (h *assetHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setStaticSecurityHeaders(w.Header())

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	rawPath := r.URL.Path
	if strings.ContainsRune(rawPath, '\x00') {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	for seg := range strings.SplitSeq(rawPath, "/") {
		if seg == ".." {
			w.WriteHeader(http.StatusNotFound)
			return
		}
	}

	cleaned := path.Clean("/" + rawPath)
	rel := strings.TrimPrefix(cleaned, "/")

	target := rel
	if target == "" {
		target = "index.html"
	} else {
		info, err := fs.Stat(h.fsys, target)
		if err != nil {
			if path.Ext(cleaned) != "" || !strings.Contains(r.Header.Get("Accept"), "text/html") {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			target = "index.html"
		} else if info.IsDir() {
			target = "index.html"
		}
	}

	data, err := fs.ReadFile(h.fsys, target)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	ext := strings.ToLower(path.Ext(target))
	ct := cmp.Or(contentTypes[ext], "application/octet-stream")
	cacheControl := "no-cache"
	if strings.HasPrefix(target, "assets/") {
		cacheControl = "public, max-age=31536000, immutable"
	}

	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", cacheControl)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}
