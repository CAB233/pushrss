package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"pushrss/internal/api"
	"pushrss/internal/core"
	"pushrss/internal/db"
	"pushrss/internal/notifier"
	"pushrss/internal/web"
)

const adminPassword = "样例登录密码"

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type e2eState struct {
	mu           sync.Mutex
	version      int
	failTelegram bool
	sent         int
	jobs         []db.Job
}

func (s *e2eState) Enqueue(_ context.Context, job db.Job, _ *int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jobs = append(s.jobs, job)
	return nil
}

func (s *e2eState) popJob() (db.Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.jobs) == 0 {
		return db.Job{}, false
	}
	job := s.jobs[0]
	s.jobs = s.jobs[1:]
	return job, true
}

func (s *e2eState) feedXML() string {
	s.mu.Lock()
	ver := s.version
	s.mu.Unlock()

	extra := ""
	if ver != 0 {
		extra = `<item><guid>new</guid><title>Deno 新文章</title><link>https://feed.example/new</link><description>更新摘要</description></item><item><guid>ad</guid><title>Deno 广告文章</title><link>https://feed.example/ad</link><description>推广内容</description></item>`
	}
	return `<rss version="2.0"><channel><title>示例技术源</title><link>https://feed.example/</link><item><guid>baseline</guid><title>Deno 基线文章</title><link>https://feed.example/first</link><description>基础摘要</description></item>` + extra + `</channel></rss>`
}

func (s *e2eState) snapshot() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return map[string]any{
		"version":      s.version,
		"failTelegram": s.failTelegram,
		"sent":         s.sent,
		"pendingJobs":  len(s.jobs),
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "e2e server error: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	database, err := db.Open(":memory:")
	if err != nil {
		return err
	}
	defer database.Close()

	if err := database.Migrate(ctx); err != nil {
		return err
	}
	repos := db.NewRepositories(database)

	masterKey := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("a", 32)))
	secrets, err := core.NewSecretStore(masterKey)
	if err != nil {
		return err
	}

	state := &e2eState{}
	mockClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/rss+xml; charset=utf-8"}},
				Body:       io.NopCloser(strings.NewReader(state.feedXML())),
			}, nil
		}),
	}
	mockNotifiers := map[string]notifier.Notifier{
		notifier.ChannelTypeServerchan: notifier.NotifierFunc(func(context.Context, any, notifier.NotificationMessage) notifier.DeliveryResult {
			state.mu.Lock()
			state.sent++
			state.mu.Unlock()
			return notifier.DeliveryResult{OK: true}
		}),
		notifier.ChannelTypeTelegram: notifier.NotifierFunc(func(context.Context, any, notifier.NotificationMessage) notifier.DeliveryResult {
			state.mu.Lock()
			shouldFail := state.failTelegram
			if !shouldFail {
				state.sent++
			}
			state.mu.Unlock()
			if shouldFail {
				return notifier.Failure("模拟 Telegram 推送失败", false, notifier.OutcomeRejected, nil)
			}
			return notifier.DeliveryResult{OK: true, ExternalMessageID: "7"}
		}),
	}

	apiHandler := api.NewHandler(&api.Services{
		Repos:         repos,
		Secrets:       secrets,
		Queue:         state,
		Notifiers:     mockNotifiers,
		HTTPClient:    mockClient,
		AdminPassword: adminPassword,
		SessionSecret: api.SessionSigningSecret(masterKey, adminPassword),
	})

	assetHandler, err := web.NewHandler(os.Getenv("PUSHRSS_WEB_DIR"))
	if err != nil {
		return err
	}
	if closer, ok := assetHandler.(io.Closer); ok {
		defer closer.Close()
	}
	appHandler := web.Combine(apiHandler, assetHandler)

	notifServices := &core.NotificationServices{
		Repos:     repos,
		Secrets:   secrets,
		Queue:     state,
		Notifiers: mockNotifiers,
	}
	fetchOpts := core.FetchOptions{
		Client: mockClient,
	}

	var drainMu sync.Mutex
	root := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/__e2e__/state":
			writeJSON(w, http.StatusOK, state.snapshot())
			return
		case r.Method == http.MethodPost && r.URL.Path == "/__e2e__/config":
			var req struct {
				Version      *int  `json:"version"`
				FailTelegram *bool `json:"failTelegram"`
				ClearJobs    *bool `json:"clearJobs"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
				return
			}
			state.mu.Lock()
			if req.Version != nil {
				state.version = *req.Version
			}
			if req.FailTelegram != nil {
				state.failTelegram = *req.FailTelegram
			}
			if req.ClearJobs != nil && *req.ClearJobs {
				state.jobs = nil
			}
			state.mu.Unlock()
			writeJSON(w, http.StatusOK, state.snapshot())
			return
		case r.Method == http.MethodPost && r.URL.Path == "/__e2e__/drain":
			drainMu.Lock()
			defer drainMu.Unlock()
			processed := 0
			for {
				job, ok := state.popJob()
				if !ok {
					break
				}
				if err := core.HandleJob(r.Context(), notifServices, job, fetchOpts); err != nil {
					writeJSON(w, http.StatusInternalServerError, map[string]any{
						"error":     err.Error(),
						"processed": processed,
					})
					return
				}
				processed++
			}
			state.mu.Lock()
			sentCount := state.sent
			state.mu.Unlock()
			writeJSON(w, http.StatusOK, map[string]int{
				"sent":      sentCount,
				"processed": processed,
			})
			return
		default:
			appHandler.ServeHTTP(w, r)
		}
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}

	srv := &http.Server{
		Handler:           root,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	readyLine, err := json.Marshal(map[string]string{
		"url": "http://" + ln.Addr().String(),
	})
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(os.Stdout, string(readyLine))

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		return <-errCh
	}
}
