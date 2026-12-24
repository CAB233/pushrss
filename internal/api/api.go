package api

import (
	"net/http"
	"strings"
	"time"

	"pushrss/internal/core"
	"pushrss/internal/db"
	"pushrss/internal/notifier"
)

const RuntimeName = "go"

// Services wires all runtime dependencies into the HTTP API handler.
// Passing nil or an empty AdminPassword returns 503 for /api/* while keeping /health available.
type Services struct {
	Repos                *db.Repositories
	Secrets              core.SecretStore
	Queue                db.JobQueue
	Notifiers            map[string]notifier.Notifier
	HTTPClient           *http.Client
	FetchIntervalSeconds *int
	AdminPassword        string
	SessionSecret        string
	Now                  func() int64
	// Notify wakes background workers immediately after enqueuing a job.
	Notify func()
}

type server struct {
	runtime  string
	services *Services
	apiMux   *http.ServeMux
}

func (s *server) now() int64 {
	if s.services != nil && s.services.Now != nil {
		return s.services.Now()
	}
	return time.Now().UnixMilli()
}

func (s *server) isConfigured() bool {
	return s.services != nil &&
		strings.TrimSpace(s.services.AdminPassword) != "" &&
		s.services.Repos != nil &&
		s.services.Secrets != nil &&
		s.services.Queue != nil
}

// NewHandler creates the PushRSS HTTP API handler serving /health and /api/*.
// If services is nil or unconfigured, /api/* responds with 503 NOT_CONFIGURED.
func NewHandler(services *Services) http.Handler {
	s := &server{
		runtime:  RuntimeName,
		services: services,
		apiMux:   http.NewServeMux(),
	}

	s.apiMux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"name":    "PushRSS",
			"runtime": s.runtime,
		})
	})

	if services != nil {
		s.apiMux.HandleFunc("GET /api/stats", s.handleStats)
		s.apiMux.HandleFunc("GET /api/logs", s.handleListLogs)
		s.apiMux.HandleFunc("DELETE /api/logs", s.handleClearLogs)
		s.apiMux.HandleFunc("POST /api/logs/{id}/retry", s.handleRetryLog)

		s.apiMux.HandleFunc("GET /api/feeds", s.handleListFeeds)
		s.apiMux.HandleFunc("GET /api/feeds/opml", s.handleExportOPML)
		s.apiMux.HandleFunc("POST /api/feeds/opml", s.handleImportOPML)
		s.apiMux.HandleFunc("POST /api/feeds/preview", s.handlePreviewFeed)
		s.apiMux.HandleFunc("POST /api/feeds", s.handleCreateFeed)
		s.apiMux.HandleFunc("POST /api/feeds/refresh-all", s.handleRefreshAllFeeds)
		s.apiMux.HandleFunc("POST /api/feeds/{id}/refresh", s.handleRefreshFeed)
		s.apiMux.HandleFunc("PATCH /api/feeds/{id}", s.handleUpdateFeed)
		s.apiMux.HandleFunc("DELETE /api/feeds/{id}", s.handleDeleteFeed)

		s.apiMux.HandleFunc("GET /api/channels", s.handleListChannels)
		s.apiMux.HandleFunc("POST /api/channels", s.handleCreateChannel)
		s.apiMux.HandleFunc("PATCH /api/channels/{id}", s.handleUpdateChannel)
		s.apiMux.HandleFunc("DELETE /api/channels/{id}", s.handleDeleteChannel)
		s.apiMux.HandleFunc("POST /api/channels/{id}/test", s.handleTestChannel)
	}

	// Catch-all for unknown /api/* routes returns structured 404 JSON.
	s.apiMux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeAPIError(w, errNotFound())
	})

	root := http.NewServeMux()
	root.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"name":    "PushRSS",
			"runtime": s.runtime,
			"stage":   "api",
		})
	})
	root.HandleFunc("/api", s.serveAPI)
	root.HandleFunc("/api/", s.serveAPI)
	root.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeAPIError(w, errNotFound())
	})
	return root
}

func setAPISecurityHeaders(h http.Header) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("X-Frame-Options", "DENY")
}

func (s *server) serveAPI(w http.ResponseWriter, r *http.Request) {
	setAPISecurityHeaders(w.Header())
	w.Header().Set("Cache-Control", "no-store")

	if r.URL.Path == "/api/session" {
		switch r.Method {
		case http.MethodPost:
			s.handleLogin(w, r)
			return
		case http.MethodDelete:
			s.handleLogout(w, r)
			return
		default:
			writeAPIError(w, errNotFound())
			return
		}
	}

	if !s.isConfigured() {
		writeAPIError(w, &APIError{Status: http.StatusServiceUnavailable, Code: "NOT_CONFIGURED", Message: "管理服务待配置"})
		return
	}

	supplied := r.Header.Get("Authorization")
	if supplied != "" {
		if !validAuthorization(supplied, s.services.AdminPassword) {
			writeAPIError(w, &APIError{Status: http.StatusUnauthorized, Code: "UNAUTHORIZED", Message: "管理密码错误"})
			return
		}
		s.apiMux.ServeHTTP(w, r)
		return
	}

	cookie, err := r.Cookie(SessionCookieName)
	if err != nil || !verifySignedSession(cookie.Value, s.services.SessionSecret, s.now()) {
		writeAPIError(w, &APIError{Status: http.StatusUnauthorized, Code: "UNAUTHORIZED", Message: "登录已过期，请重新输入管理密码"})
		return
	}

	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
		if !sameOrigin(r) {
			writeAPIError(w, &APIError{Status: http.StatusForbidden, Code: "FORBIDDEN", Message: "请求来源校验失败"})
			return
		}
	}

	s.apiMux.ServeHTTP(w, r)
}

func (s *server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !s.isConfigured() {
		writeAPIError(w, &APIError{Status: http.StatusServiceUnavailable, Code: "NOT_CONFIGURED", Message: "管理服务待配置"})
		return
	}
	supplied := r.Header.Get("Authorization")
	if !strings.HasPrefix(supplied, "Basic ") || !validAuthorization(supplied, s.services.AdminPassword) {
		writeAPIError(w, &APIError{Status: http.StatusUnauthorized, Code: "UNAUTHORIZED", Message: "管理密码错误"})
		return
	}
	expiresAt := s.now() + SessionMaxAgeMillis
	signed := SignSessionValue(expiresAt, s.services.SessionSecret)
	http.SetCookie(w, sessionCookie(r, signed))
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": true})
}

func (s *server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		writeAPIError(w, &APIError{Status: http.StatusForbidden, Code: "FORBIDDEN", Message: "请求来源校验失败"})
		return
	}
	http.SetCookie(w, clearSessionCookie())
	w.Header().Set("Clear-Site-Data", `"cookies", "cache"`)
	w.WriteHeader(http.StatusNoContent)
}
