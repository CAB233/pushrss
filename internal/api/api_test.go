package api_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"pushrss/internal/api"
	"pushrss/internal/core"
	"pushrss/internal/db"
	"pushrss/internal/notifier"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type recordingQueue struct {
	mu   sync.Mutex
	jobs []db.Job
}

func (q *recordingQueue) Enqueue(_ context.Context, job db.Job, _ *int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.jobs = append(q.jobs, job)
	return nil
}

func (q *recordingQueue) list() []db.Job {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]db.Job, len(q.jobs))
	copy(out, q.jobs)
	return out
}

func openTestRepos(t *testing.T) *db.Repositories {
	t.Helper()
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if err := d.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return db.NewRepositories(d)
}

func assertAPISecurityHeaders(t *testing.T, h http.Header) {
	t.Helper()
	want := map[string]string{
		"X-Content-Type-Options":       "nosniff",
		"Referrer-Policy":              "strict-origin-when-cross-origin",
		"Cross-Origin-Resource-Policy": "same-origin",
		"X-Frame-Options":              "DENY",
		"Cache-Control":                "no-store",
	}
	for k, v := range want {
		if got := h.Get(k); got != v {
			t.Errorf("header %s = %q, want %q", k, got, v)
		}
	}
}

func doReq(h http.Handler, method, target string, body any, headers map[string]string) *httptest.ResponseRecorder {
	var bodyReader io.Reader
	if body != nil {
		switch v := body.(type) {
		case string:
			bodyReader = strings.NewReader(v)
		default:
			b, _ := json.Marshal(v)
			bodyReader = bytes.NewReader(b)
		}
	}
	req := httptest.NewRequest(method, target, bodyReader)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAPIAuthSessionCSRFAndValidationContract(t *testing.T) {
	repos := openTestRepos(t)
	masterKey := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("a", 32)))
	secrets, err := core.NewSecretStore(masterKey)
	if err != nil {
		t.Fatal(err)
	}
	q := &recordingQueue{}

	services := &api.Services{
		Repos:         repos,
		Secrets:       secrets,
		Queue:         q,
		AdminPassword: "short",
		SessionSecret: api.SessionSigningSecret(masterKey, "short"),
		Notifiers: map[string]notifier.Notifier{
			"telegram": notifier.NotifierFunc(func(context.Context, any, notifier.NotificationMessage) notifier.DeliveryResult {
				return notifier.DeliveryResult{OK: true, ExternalMessageID: "42"}
			}),
			"serverchan": notifier.NotifierFunc(func(context.Context, any, notifier.NotificationMessage) notifier.DeliveryResult {
				return notifier.DeliveryResult{OK: true}
			}),
		},
	}
	h := api.NewHandler(services)

	// Public /health check.
	health := doReq(h, "GET", "http://localhost/health", nil, nil)
	if health.Code != 200 || !strings.Contains(health.Body.String(), `"runtime":"go"`) {
		t.Fatalf("unexpected /health: %d %s", health.Code, health.Body.String())
	}

	// UTF-8 Basic auth with spaces in password.
	pwSvc := *services
	pwSvc.AdminPassword = " 密码 "
	pwSvc.SessionSecret = api.SessionSigningSecret(masterKey, " 密码 ")
	pwH := api.NewHandler(&pwSvc)
	if r := doReq(pwH, "GET", "http://localhost/api/status", nil, map[string]string{
		"Authorization": api.PasswordAuthorization(" 密码 "),
	}); r.Code != 200 {
		t.Fatalf("expected 200 for UTF-8 spaced password, got %d", r.Code)
	}
	if r := doReq(pwH, "GET", "http://localhost/api/status", nil, map[string]string{
		"Authorization": api.PasswordAuthorization("密码"),
	}); r.Code != 401 {
		t.Fatalf("expected 401 for trimmed wrong password, got %d", r.Code)
	}

	// Unconfigured returns 503.
	emptySvc := *services
	emptySvc.AdminPassword = ""
	if r := doReq(api.NewHandler(&emptySvc), "GET", "http://localhost/api/status", nil, nil); r.Code != 503 {
		t.Fatalf("expected 503 for empty password, got %d", r.Code)
	}
	if r := doReq(api.NewHandler(nil), "GET", "http://localhost/api/status", nil, nil); r.Code != 503 {
		t.Fatalf("expected 503 for nil services, got %d", r.Code)
	}

	authReq := func(method, path string, body any, token string) *httptest.ResponseRecorder {
		hdrs := map[string]string{
			"Authorization": "Bearer " + token,
			"Content-Type":  "application/json",
		}
		return doReq(h, method, "http://localhost/api"+path, body, hdrs)
	}

	// Wrong Bearer token -> 401; Cache-Control: no-store & security headers.
	unauthRes := authReq("GET", "/status", nil, "wrong")
	if unauthRes.Code != 401 {
		t.Fatalf("expected 401, got %d", unauthRes.Code)
	}
	assertAPISecurityHeaders(t, unauthRes.Header())
	if r := authReq("POST", "/feeds", map[string]any{"url": "https://example.com"}, "wrong"); r.Code != 401 {
		t.Fatalf("expected 401, got %d", r.Code)
	}
	statusRes := authReq("GET", "/status", nil, "short")
	if statusRes.Code != 200 || statusRes.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected /api/status: %d cc=%q", statusRes.Code, statusRes.Header().Get("Cache-Control"))
	}
	assertAPISecurityHeaders(t, statusRes.Header())

	// Login failure sets no cookie.
	wrongLogin := doReq(h, "POST", "http://localhost/api/session", nil, map[string]string{
		"Authorization": api.PasswordAuthorization("wrong"),
	})
	if wrongLogin.Code != 401 || wrongLogin.Header().Get("Set-Cookie") != "" {
		t.Fatalf("unexpected wrong login: %d cookie=%q", wrongLogin.Code, wrongLogin.Header().Get("Set-Cookie"))
	}

	// Login success issues signed HttpOnly SameSite=Strict Path=/api Max-Age=604800 cookie.
	login := doReq(h, "POST", "http://localhost/api/session", nil, map[string]string{
		"Authorization": api.PasswordAuthorization("short"),
	})
	if login.Code != 200 {
		t.Fatalf("expected 200 login, got %d", login.Code)
	}
	setCookie := login.Header().Get("Set-Cookie")
	for _, want := range []string{"HttpOnly", "SameSite=Strict", "Path=/api", "Max-Age=604800"} {
		if !strings.Contains(setCookie, want) {
			t.Fatalf("Set-Cookie missing %q: %q", want, setCookie)
		}
	}
	if strings.Contains(setCookie, "short") {
		t.Fatalf("Set-Cookie leaked password: %q", setCookie)
	}
	cookiePair, _, _ := strings.Cut(setCookie, ";")

	// Valid cookie works for GET.
	if r := doReq(h, "GET", "http://localhost/api/status", nil, map[string]string{"Cookie": cookiePair}); r.Code != 200 {
		t.Fatalf("expected 200 with session cookie, got %d", r.Code)
	}

	// Expired signed cookie -> 401.
	expiredVal := api.SignSessionValue(time.Now().UnixMilli()-1000, services.SessionSecret)
	if r := doReq(h, "GET", "http://localhost/api/status", nil, map[string]string{
		"Cookie": api.SessionCookieName + "=" + expiredVal,
	}); r.Code != 401 {
		t.Fatalf("expected 401 for expired session cookie, got %d", r.Code)
	}

	// Cookie-auth PATCH with cross-origin -> 403; same-origin -> reaches handler (404 missing).
	if r := doReq(h, "PATCH", "http://localhost/api/channels/missing", map[string]any{"enabled": true}, map[string]string{
		"Cookie":       cookiePair,
		"Origin":       "http://evil.example",
		"Content-Type": "application/json",
	}); r.Code != 403 {
		t.Fatalf("expected 403 for cross-origin cookie PATCH, got %d", r.Code)
	}
	if r := doReq(h, "PATCH", "http://localhost/api/channels/missing", map[string]any{"enabled": true}, map[string]string{
		"Cookie":       cookiePair,
		"Origin":       "http://localhost",
		"Content-Type": "application/json",
	}); r.Code != 404 {
		t.Fatalf("expected 404 for same-origin cookie PATCH on missing channel, got %d", r.Code)
	}
	if r := doReq(h, "PATCH", "http://localhost/api/channels/missing", map[string]any{"enabled": true}, map[string]string{
		"Cookie":         cookiePair,
		"Sec-Fetch-Site": "same-origin",
		"Content-Type":   "application/json",
	}); r.Code != 404 {
		t.Fatalf("expected 404 for Sec-Fetch-Site=same-origin PATCH, got %d", r.Code)
	}

	// Rotating admin password invalidates old session cookie.
	rotSvc := *services
	rotSvc.AdminPassword = "changed"
	rotSvc.SessionSecret = api.SessionSigningSecret(masterKey, "changed")
	if r := doReq(api.NewHandler(&rotSvc), "GET", "http://localhost/api/status", nil, map[string]string{"Cookie": cookiePair}); r.Code != 401 {
		t.Fatalf("expected 401 after password rotation, got %d", r.Code)
	}

	// Logout clears cookie with Max-Age=0, sets Clear-Site-Data (without storage), and enforces same-origin.
	if r := doReq(h, "DELETE", "http://localhost/api/session", nil, map[string]string{
		"Cookie": cookiePair,
		"Origin": "http://evil.example",
	}); r.Code != 403 || r.Header().Get("Clear-Site-Data") != "" {
		t.Fatalf("expected 403 without Clear-Site-Data on cross-origin logout, got %d csd=%q", r.Code, r.Header().Get("Clear-Site-Data"))
	}
	logout := doReq(h, "DELETE", "http://localhost/api/session", nil, map[string]string{
		"Cookie": cookiePair,
		"Origin": "http://localhost",
	})
	if logout.Code != 204 || !strings.Contains(logout.Header().Get("Set-Cookie"), "Max-Age=0") {
		t.Fatalf("unexpected logout response: %d cookie=%q", logout.Code, logout.Header().Get("Set-Cookie"))
	}
	if got := logout.Header().Get("Clear-Site-Data"); got != `"cookies", "cache"` {
		t.Fatalf("expected Clear-Site-Data=%q, got %q", `"cookies", "cache"`, got)
	}
	assertAPISecurityHeaders(t, logout.Header())

	// HTTPS login sets Secure attribute.
	secLogin := doReq(h, "POST", "https://example.com/api/session", nil, map[string]string{
		"Authorization": api.PasswordAuthorization("short"),
	})
	if secLogin.Code != 200 || !strings.Contains(secLogin.Header().Get("Set-Cookie"), "Secure") {
		t.Fatalf("expected Secure cookie on HTTPS: %d %q", secLogin.Code, secLogin.Header().Get("Set-Cookie"))
	}

	// Unknown /api/* paths return 404.
	for _, p := range []string{"/overview", "/settings", "/deliveries", "/subscriptions", "/relay/feeds"} {
		if r := authReq("GET", p, nil, "short"); r.Code != 404 {
			t.Fatalf("expected 404 for %s, got %d", p, r.Code)
		}
	}

	// Validation checks matching tests/api-contract.ts.
	if r := authReq("GET", "/stats?start=-1&end=1", nil, "short"); r.Code != 400 {
		t.Fatalf("expected 400 for negative stats start, got %d", r.Code)
	}
	for _, chType := range []string{"invalid", "feishu", "dingtalk", "wecom", "webhook", "slack", "discord"} {
		if r := authReq("POST", "/channels", map[string]any{
			"type": chType, "name": "测试", "target": "https://hooks.example/",
		}, "short"); r.Code != 400 {
			t.Fatalf("expected 400 for unsupported channel type %s, got %d", chType, r.Code)
		}
	}
	if r := authReq("POST", "/channels", map[string]any{
		"type": "telegram", "name": "非法话题", "target": "-100123", "token": "123:abc", "threadId": 0,
	}, "short"); r.Code != 400 {
		t.Fatalf("expected 400 for threadId=0, got %d", r.Code)
	}
	if r := authReq("POST", "/channels", map[string]any{
		"type": "telegram", "name": "非法格式", "target": "-100123", "token": "123:abc", "parseMode": "Markdown",
	}, "short"); r.Code != 400 {
		t.Fatalf("expected 400 for parseMode=Markdown, got %d", r.Code)
	}
	for _, badURL := range []string{"file:///etc/passwd", "http://127.0.0.1/feed", "https://example.com/rss#frag"} {
		if r := authReq("POST", "/feeds", map[string]any{"url": badURL}, "short"); r.Code != 400 {
			t.Fatalf("expected 400 for url %q, got %d", badURL, r.Code)
		}
	}
	if r := authReq("POST", "/feeds", map[string]any{"url": "https://example.com/rss", "keywords": []any{123}}, "short"); r.Code != 400 {
		t.Fatalf("expected 400 for non-string keywords, got %d", r.Code)
	}
	if r := authReq("POST", "/feeds", map[string]any{"url": "https://example.com/rss", "excludeKeywords": []any{123}}, "short"); r.Code != 400 {
		t.Fatalf("expected 400 for non-string excludeKeywords, got %d", r.Code)
	}
	for _, badInt := range []any{0, -5, 10081, 1.5, "10"} {
		if r := authReq("POST", "/feeds", map[string]any{"url": "https://example.com/rss", "intervalMinutes": badInt}, "short"); r.Code != 400 {
			t.Fatalf("expected 400 for intervalMinutes=%v, got %d", badInt, r.Code)
		}
	}
	for _, badLim := range []any{0, 11, 1.5, "2"} {
		if r := authReq("POST", "/feeds", map[string]any{"url": "https://example.com/rss", "notificationLimit": badLim}, "short"); r.Code != 400 {
			t.Fatalf("expected 400 for notificationLimit=%v, got %d", badLim, r.Code)
		}
	}
	if r := authReq("POST", "/logs/missing/retry", nil, "short"); r.Code != 404 {
		t.Fatalf("expected 404 for retry missing log, got %d", r.Code)
	}
	if r := authReq("POST", "/feeds/opml", map[string]any{"xml": ""}, "short"); r.Code != 400 {
		t.Fatalf("expected 400 for empty OPML xml, got %d", r.Code)
	}
	if r := doReq(h, "POST", "http://localhost/api/channels", "{}", map[string]string{
		"Authorization": "Bearer short",
		"Content-Type":  "text/plain",
	}); r.Code != 415 {
		t.Fatalf("expected 415 for text/plain, got %d", r.Code)
	}
	if r := authReq("POST", "/channels", map[string]any{"name": strings.Repeat("x", 20000)}, "short"); r.Code != 413 {
		t.Fatalf("expected 413 for body > 16KiB, got %d", r.Code)
	}
}

func TestAPIRelayFullLifecycle(t *testing.T) {
	ctx := t.Context()
	repos := openTestRepos(t)
	masterKey := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("r", 32)))
	secrets, _ := core.NewSecretStore(masterKey)
	q := &recordingQueue{}

	version := 0
	sent := 0
	failTelegram := false
	notifyCount := 0

	buildDoc := func() string {
		n := 2
		if version > 0 {
			n = 16
		}
		var b strings.Builder
		b.WriteString(`<rss version="2.0"><channel><title>样例源</title><link>https://relay.example/</link>`)
		for i := range n {
			title := fmt.Sprintf("Deno %d", i)
			if i == 2 {
				title = "other 2"
			} else if i == 3 {
				title = "Deno 广告 3"
			}
			pub := time.UnixMilli(1700000000000 + int64(i)*1000).UTC().Format(http.TimeFormat)
			fmt.Fprintf(&b, `<item><guid>relay-%d</guid><title>%s</title><link>https://relay.example/%d</link><description>摘要</description><pubDate>%s</pubDate></item>`, i, title, i, pub)
		}
		b.WriteString(`</channel></rss>`)
		return b.String()
	}

	httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader(buildDoc())),
		}, nil
	})}

	services := &api.Services{
		Repos:         repos,
		Secrets:       secrets,
		Queue:         q,
		HTTPClient:    httpClient,
		AdminPassword: "relay-test",
		SessionSecret: "relay-session-test",
		Notify:        func() { notifyCount++ },
		Notifiers: map[string]notifier.Notifier{
			"serverchan": notifier.NotifierFunc(func(context.Context, any, notifier.NotificationMessage) notifier.DeliveryResult {
				sent++
				return notifier.DeliveryResult{OK: true}
			}),
			"telegram": notifier.NotifierFunc(func(context.Context, any, notifier.NotificationMessage) notifier.DeliveryResult {
				if failTelegram {
					return notifier.Failure("模拟推送失败", false, notifier.OutcomeRejected, nil)
				}
				sent++
				return notifier.DeliveryResult{OK: true, ExternalMessageID: "9"}
			}),
		},
	}
	h := api.NewHandler(services)

	callJSON := func(method, path string, body any, wantStatus int) any {
		t.Helper()
		rec := doReq(h, method, "http://localhost/api"+path, body, map[string]string{
			"Authorization": "Bearer relay-test",
			"Content-Type":  "application/json",
		})
		if rec.Code != wantStatus {
			t.Fatalf("%s %s: got %d want %d body=%s", method, path, rec.Code, wantStatus, rec.Body.String())
		}
		if wantStatus == 204 {
			return nil
		}
		var out any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s %s invalid json: %v (%s)", method, path, err, rec.Body.String())
		}
		return out
	}

	// Create both channels & edit telegram options (preserving token) & switch type.
	channels := make([]string, 0, 2)
	for _, chType := range notifier.ChannelTypes {
		payload := map[string]any{
			"type": chType,
			"name": "relay-" + chType,
		}
		if chType == "serverchan" {
			payload["target"] = "scx-1-RelaySecret"
		} else {
			payload["target"] = "-100123"
			payload["token"] = "123:RelaySecret"
			payload["threadId"] = 99
			payload["parseMode"] = "HTML"
			payload["disablePreview"] = true
		}
		ch := callJSON("POST", "/channels", payload, 201).(map[string]any)
		rawJSON, _ := json.Marshal(ch)
		if strings.Contains(string(rawJSON), "RelaySecret") {
			t.Fatalf("channel response leaked secret: %s", rawJSON)
		}
		id := ch["id"].(string)
		channels = append(channels, id)

		if chType == "telegram" {
			if ch["threadId"] != float64(99) || ch["parseMode"] != "HTML" || ch["disablePreview"] != true {
				t.Fatalf("unexpected telegram fields: %+v", ch)
			}
			edited := callJSON("PATCH", "/channels/"+id, map[string]any{
				"threadId":       nil,
				"parseMode":      "MarkdownV2",
				"disablePreview": false,
			}, 200).(map[string]any)
			if edited["threadId"] != nil || edited["parseMode"] != "MarkdownV2" || edited["disablePreview"] != false {
				t.Fatalf("unexpected edited telegram: %+v", edited)
			}
		}
		callJSON("POST", "/channels/"+id+"/test", nil, 200)
	}
	if sent != 2 {
		t.Fatalf("expected 2 test sends, got %d", sent)
	}

	// Preview feed.
	preview := callJSON("POST", "/feeds/preview", map[string]any{"url": "https://relay.example/feed"}, 200).(map[string]any)
	if preview["title"] != "样例源" || preview["itemCount"] != float64(2) {
		t.Fatalf("unexpected preview: %+v", preview)
	}

	// Create feed with baseline fetch.
	feed := callJSON("POST", "/feeds", map[string]any{
		"url":               "https://relay.example/feed",
		"title":             "",
		"category":          "技术",
		"keywords":          []string{"Deno"},
		"excludeKeywords":   []string{"广告"},
		"notificationLimit": 5,
		"intervalMinutes":   15,
		"channelIds":        channels,
	}, 201).(map[string]any)
	feedID := feed["id"].(string)
	if feed["title"] != "样例源" || feed["itemCount"] != float64(2) || feed["customInterval"] != true || feed["intervalMinutes"] != float64(15) {
		t.Fatalf("unexpected created feed: %+v", feed)
	}

	// Duplicate feed URL returns 409 CONFLICT.
	callJSON("POST", "/feeds", map[string]any{"url": "https://relay.example/feed"}, 409)

	// Second fetch with keywords + excludeKeywords + notificationLimit=5 -> dispatch & send.
	version = 1
	updated, err := core.FetchFeed(ctx, repos, feedID, core.FetchOptions{Client: httpClient})
	if err != nil || updated.Status != core.FetchStatusUpdated || len(updated.Added) != 14 || len(updated.NotificationItems) != 5 {
		t.Fatalf("unexpected second fetch: %+v, err=%v", updated, err)
	}

	notifSvc := &core.NotificationServices{
		Repos: repos, Secrets: secrets, Queue: q, Notifiers: services.Notifiers,
	}
	deliveries, err := core.DispatchItems(ctx, notifSvc, updated.NotificationItems)
	if err != nil || len(deliveries) != 10 {
		t.Fatalf("expected 10 deliveries, got %d, err=%v", len(deliveries), err)
	}

	telegramID := channels[1]
	var failedTargetID string
	for _, did := range deliveries {
		row, _ := repos.Deliveries.Get(ctx, did)
		if row.ChannelID == telegramID && failedTargetID == "" {
			failedTargetID = row.ID
		}
	}
	for _, did := range deliveries {
		failTelegram = did == failedTargetID
		want := core.SendResultSent
		if failTelegram {
			want = core.SendResultFailed
		}
		if got, _ := core.SendDelivery(ctx, notifSvc, did); got != want {
			t.Fatalf("delivery %s: got %q want %q", did, got, want)
		}
	}
	failTelegram = false

	// Logs & retry endpoint status codes (409 on sent, 409 on failed test, 202 on failed item).
	logs := callJSON("GET", "/logs", nil, 200).([]any)
	var sentLogID string
	foundFailed := false
	for _, raw := range logs {
		row := raw.(map[string]any)
		if row["id"] == failedTargetID {
			if row["ok"] != false || row["retryable"] != true {
				t.Fatalf("unexpected failed log row: %+v", row)
			}
			foundFailed = true
		}
		if row["ok"] == true && sentLogID == "" {
			sentLogID = row["id"].(string)
		}
	}
	if !foundFailed || sentLogID == "" {
		t.Fatal("missing expected failed/sent log rows")
	}
	callJSON("POST", "/logs/"+sentLogID+"/retry", nil, 409)

	failTelegram = true
	callJSON("POST", "/channels/"+telegramID+"/test", nil, 502)
	failTelegram = false
	logs2 := callJSON("GET", "/logs", nil, 200).([]any)
	var failedTestID string
	for _, raw := range logs2 {
		row := raw.(map[string]any)
		if row["ok"] == false && row["retryable"] == false {
			failedTestID = row["id"].(string)
			break
		}
	}
	if failedTestID == "" {
		t.Fatal("missing failed test log")
	}
	callJSON("POST", "/logs/"+failedTestID+"/retry", nil, 409)

	notifyBefore := notifyCount
	retryResp := callJSON("POST", "/logs/"+failedTargetID+"/retry", nil, 202).(map[string]any)
	if retryResp["ok"] != true || retryResp["id"] != failedTargetID || notifyCount <= notifyBefore {
		t.Fatalf("unexpected retry response: %+v notifyCount=%d", retryResp, notifyCount)
	}

	// OPML export & import (>16KiB payload, dedup, SSRF rejection).
	opmlRec := doReq(h, "GET", "http://localhost/api/feeds/opml", nil, map[string]string{
		"Authorization": "Bearer relay-test",
	})
	if opmlRec.Code != 200 || opmlRec.Header().Get("Content-Type") != "application/xml; charset=utf-8" ||
		opmlRec.Header().Get("Content-Disposition") != `attachment; filename="pushrss-feeds.opml"` {
		t.Fatalf("unexpected OPML export headers: %d %+v", opmlRec.Code, opmlRec.Header())
	}
	if !strings.Contains(opmlRec.Body.String(), `xmlUrl="https://relay.example/feed"`) {
		t.Fatalf("OPML missing feed URL")
	}

	padding := "<!-- " + strings.Repeat("a", 20*1024) + " -->"
	importXML := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><opml version="2.0">%s<body>
  <outline text="技术">
    <outline type="rss" text="重复源" xmlUrl="https://relay.example/feed"/>
    <outline type="rss" text="导入源A &amp; 博客" xmlUrl="https://relay.example/opml-a"/>
  </outline>
  <outline type="rss" text="未分类源" xmlUrl="https://relay.example/opml-b"/>
  <outline type="rss" text="内网源" xmlUrl="http://127.0.0.1/private.xml"/>
</body></opml>`, padding)
	jobsBefore := len(q.list())
	imp := callJSON("POST", "/feeds/opml", map[string]any{
		"xml":        importXML,
		"channelIds": []string{channels[0]},
	}, 200).(map[string]any)
	if imp["imported"] != float64(2) || imp["skipped"] != float64(1) || len(imp["failed"].([]any)) != 1 {
		t.Fatalf("unexpected OPML import result: %+v", imp)
	}
	if len(q.list())-jobsBefore != 2 {
		t.Fatalf("expected 2 fetch_feed jobs enqueued by OPML import")
	}

	// Manual refresh + refresh-all return 202 and wake workers.
	notifyBefore = notifyCount
	ref := callJSON("POST", "/feeds/"+feedID+"/refresh", nil, 202).(map[string]any)
	if ref["accepted"] != true || notifyCount <= notifyBefore {
		t.Fatalf("unexpected refresh: %+v", ref)
	}
	refAll := callJSON("POST", "/feeds/refresh-all", nil, 202).([]any)
	if len(refAll) != 3 {
		t.Fatalf("expected 3 enabled feeds refreshed, got %d", len(refAll))
	}

	// PATCH feed: URL change resets cache/errors, intervalMinutes=null resets customInterval.
	_ = repos.Feeds.UpdateFetch(ctx, feedID, db.FeedFetchPatch{
		ETag:         db.Some(new(`"v-old"`)),
		LastError:    db.Some(new("旧错误")),
		FailureCount: db.Some(3),
	}, nil)
	editedFeed := callJSON("PATCH", "/feeds/"+feedID, map[string]any{
		"url":               "https://relay.example/feed-moved",
		"notificationLimit": 1,
		"category":          "阅读",
		"keywords":          []string{},
		"excludeKeywords":   []string{"推广"},
		"intervalMinutes":   nil,
		"channelIds":        []string{channels[0]},
	}, 200).(map[string]any)
	if editedFeed["url"] != "https://relay.example/feed-moved" || editedFeed["customInterval"] != false ||
		editedFeed["intervalMinutes"] != float64(30) || editedFeed["notificationLimit"] != float64(1) {
		t.Fatalf("unexpected edited feed: %+v", editedFeed)
	}
	stored, _ := repos.Feeds.Get(ctx, feedID)
	if stored.ETag != nil || stored.LastError != nil || stored.FailureCount != 0 {
		t.Fatalf("expected cache/errors cleared on URL edit: %+v", stored)
	}

	// Disabled feed refresh returns 409.
	callJSON("PATCH", "/feeds/"+feedID, map[string]any{"enabled": false}, 200)
	callJSON("POST", "/feeds/"+feedID+"/refresh", nil, 409)

	// Switch channel type requires fresh config and preserves channel ID.
	switched := callJSON("PATCH", "/channels/"+channels[0], map[string]any{
		"type":   "telegram",
		"target": "-100999",
		"token":  "999:NewBotToken",
	}, 200).(map[string]any)
	if switched["id"] != channels[0] || switched["type"] != "telegram" || switched["targetPreview"] != "-100999" {
		t.Fatalf("unexpected switched channel: %+v", switched)
	}

	// Clear logs returns 204 and empties GET /logs.
	callJSON("DELETE", "/logs", nil, 204)
	if len(callJSON("GET", "/logs", nil, 200).([]any)) != 0 {
		t.Fatal("expected 0 logs after DELETE /logs")
	}

	// Delete channel and feed return 204.
	callJSON("DELETE", "/channels/"+channels[0], nil, 204)
	callJSON("DELETE", "/feeds/"+feedID, nil, 204)
}
