package web_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"pushrss/internal/web"
)

func TestAssetHandlerStaticAndSPAFallback(t *testing.T) {
	fsys := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte(`<!doctype html><div id="root"></div>`)},
		"assets/app.js":    &fstest.MapFile{Data: []byte(`console.log("ok")`)},
		"assets/style.css": &fstest.MapFile{Data: []byte(`body{margin:0}`)},
		"site.webmanifest": &fstest.MapFile{Data: []byte(`{"name":"PushRSS"}`)},
		"favicon.svg":      &fstest.MapFile{Data: []byte(`<svg/>`)},
	}

	h, err := web.NewFSHandler(fsys)
	if err != nil {
		t.Fatalf("NewFSHandler failed: %v", err)
	}

	// Root returns index.html with no-cache.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "text/html; charset=utf-8" ||
		rec.Header().Get("Cache-Control") != "no-cache" || !strings.Contains(rec.Body.String(), `id="root"`) {
		t.Fatalf("unexpected / response: %d %+v %s", rec.Code, rec.Header(), rec.Body.String())
	}

	// Static JS asset has immutable cache header and proper Content-Type.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/assets/app.js", nil))
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "text/javascript; charset=utf-8" ||
		rec.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("unexpected /assets/app.js: %d %+v", rec.Code, rec.Header())
	}

	// Manifest Content-Type matches contract.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/site.webmanifest", nil))
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/manifest+json; charset=utf-8" {
		t.Fatalf("unexpected /site.webmanifest: %d %+v", rec.Code, rec.Header())
	}

	// SPA route with Accept: text/html falls back to index.html.
	req := httptest.NewRequest("GET", "/feeds", nil)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `id="root"`) || rec.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("unexpected SPA fallback: %d %s", rec.Code, rec.Body.String())
	}

	// Missing asset with extension returns 404 even with Accept: text/html.
	req = httptest.NewRequest("GET", "/assets/missing.js", nil)
	req.Header.Set("Accept", "text/html")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 404 {
		t.Fatalf("expected 404 for missing .js, got %d", rec.Code)
	}

	// Missing route without Accept: text/html returns 404.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/feeds", nil))
	if rec.Code != 404 {
		t.Fatalf("expected 404 without Accept: text/html, got %d", rec.Code)
	}

	// HEAD returns headers with empty body.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("HEAD", "/assets/app.js", nil))
	if rec.Code != 200 || rec.Body.Len() != 0 || rec.Header().Get("Content-Length") == "" {
		t.Fatalf("unexpected HEAD response: %d len=%d cl=%q", rec.Code, rec.Body.Len(), rec.Header().Get("Content-Length"))
	}

	// POST returns 405 Method Not Allowed.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/", nil))
	if rec.Code != 405 || rec.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("expected 405, got %d allow=%q", rec.Code, rec.Header().Get("Allow"))
	}

	// Path traversal returns 404.
	for _, p := range []string{"/../etc/passwd", "/assets/../../secret"} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
		if rec.Code != 404 {
			t.Fatalf("expected 404 for traversal %q, got %d", p, rec.Code)
		}
	}

	// Combine never intercepts /health or /api/*.
	apiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		_, _ = w.Write([]byte("api:" + r.URL.Path))
	})
	combined := web.Combine(apiHandler, h)
	for _, p := range []string{"/health", "/api", "/api/feeds"} {
		rec = httptest.NewRecorder()
		combined.ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
		if rec.Body.String() != "api:"+p {
			t.Fatalf("Combine intercepted %s: got %q", p, rec.Body.String())
		}
	}
	rec = httptest.NewRecorder()
	combined.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(rec.Body.String(), `id="root"`) {
		t.Fatalf("Combine did not route / to assets: %q", rec.Body.String())
	}
}

func TestDirAndEmbeddedHandlers(t *testing.T) {
	dir := t.TempDir()
	if _, err := web.NewDirHandler(dir); !errors.Is(err, web.ErrIndexMissing) {
		t.Fatalf("expected ErrIndexMissing for empty dir, got %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(`<div id="root"></div>`), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := web.NewDirHandler(dir)
	if err != nil {
		t.Fatalf("NewDirHandler failed: %v", err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `id="root"`) {
		t.Fatalf("unexpected dir handler response: %d %s", rec.Code, rec.Body.String())
	}

	// Embedded handler either serves built web/dist/index.html or cleanly returns ErrIndexMissing.
	if emb, err := web.NewEmbeddedHandler(); err == nil {
		rec = httptest.NewRecorder()
		emb.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `id="root"`) {
			t.Fatalf("embedded index.html invalid: %d", rec.Code)
		}
	} else if !errors.Is(err, web.ErrIndexMissing) {
		t.Fatalf("unexpected embedded handler error: %v", err)
	}
}
