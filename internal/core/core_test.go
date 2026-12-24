package core_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"pushrss/internal/core"
	"pushrss/internal/db"
	"pushrss/internal/notifier"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func readFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "tests", "fixtures", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return string(raw)
}

func openMigratedDB(t *testing.T) (*db.DB, *db.Repositories) {
	t.Helper()
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if err := d.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return d, db.NewRepositories(d)
}

func TestSecretsAndTypeScriptInterop(t *testing.T) {
	// Vector generated directly by packages/core/secrets.ts (WebCrypto AES-256-GCM).
	const (
		tsMasterKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
		tsEnvelope  = "v1.5L3U4wRLL6LOpA/h.jKoDNYDeXJ+edcCUdq8Xaqm+8CSaJc2bqQZx4knJV8CeHhioIXl4OhAWwtU4pOv59kjigtQB"
		tsContext   = "chan-interop-1"
		tsPlaintext = `{"botToken":"123:abc","chatId":"-100"}`
	)

	store, err := core.NewSecretStore(tsMasterKey)
	if err != nil {
		t.Fatalf("NewSecretStore failed: %v", err)
	}
	got, err := store.Decrypt(tsEnvelope, tsContext)
	if err != nil || got != tsPlaintext {
		t.Fatalf("TS->Go AES-GCM interop failed: got=%q err=%v", got, err)
	}

	// Encrypt round-trip, uniqueness, AAD context isolation, wrong key, tampering.
	secret := `{"token":"测试凭据"}`
	a, err := store.Encrypt(secret, "channel")
	if err != nil {
		t.Fatal(err)
	}
	b, err := store.Encrypt(secret, "channel")
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("expected distinct random IVs for repeated encryption")
	}
	if pt, err := store.Decrypt(a, "channel"); err != nil || pt != secret {
		t.Fatalf("Decrypt failed: pt=%q err=%v", pt, err)
	}
	if _, err := store.Decrypt(a, "other"); err == nil {
		t.Fatal("expected AAD mismatch failure for wrong context")
	}

	wrongKey := base64.StdEncoding.EncodeToString(make([]byte, 32))
	wrongStore, _ := core.NewSecretStore(wrongKey)
	if _, err := wrongStore.Decrypt(a, "channel"); err == nil {
		t.Fatal("expected decryption failure with wrong master key")
	}

	parts := strings.Split(a, ".")
	if parts[2][0] == 'A' {
		parts[2] = "B" + parts[2][1:]
	} else {
		parts[2] = "A" + parts[2][1:]
	}
	if _, err := store.Decrypt(strings.Join(parts, "."), "channel"); err == nil {
		t.Fatal("expected decryption failure on tampered ciphertext")
	}

	for _, badKey := range []string{"", "abc", tsMasterKey + "\n", strings.TrimRight(tsMasterKey, "=")} {
		if _, err := core.NewSecretStore(badKey); err == nil {
			t.Fatalf("expected invalid key error for %q", badKey)
		}
	}
	if _, err := store.Decrypt("v2.invalid.envelope", "channel"); err == nil {
		t.Fatal("expected failure on unsupported envelope version")
	}
}

func TestParseFeedAndFingerprintContract(t *testing.T) {
	rssFull := readFixture(t, "rss-full.xml")
	atomFull := readFixture(t, "atom-full.xml")
	rssSimple := readFixture(t, "rss.xml")
	atomSimple := readFixture(t, "atom.xml")

	inspRSS, err := core.InspectFeed(rssSimple)
	if err != nil || inspRSS.Format != "rss" || inspRSS.Title != "示例 RSS" || inspRSS.Count != 2 {
		t.Fatalf("unexpected rss inspection: %+v, err=%v", inspRSS, err)
	}
	inspAtom, err := core.InspectFeed(atomSimple)
	if err != nil || inspAtom.Format != "atom" || inspAtom.Title != "示例 Atom" || inspAtom.Count != 1 {
		t.Fatalf("unexpected atom inspection: %+v, err=%v", inspAtom, err)
	}

	a, err := core.ParseFeed(rssFull, "https://example.com/feed.xml")
	if err != nil {
		t.Fatalf("ParseFeed(rss-full): %v", err)
	}
	if a.Title != "新闻 & 技术" || len(a.Items) != 5 {
		t.Fatalf("unexpected rss-full header: title=%q items=%d", a.Title, len(a.Items))
	}
	it0 := a.Items[0]
	if it0.GUID == nil || *it0.GUID != "001" ||
		it0.Title != "标题 & 测试" ||
		it0.Link == nil || *it0.Link != "https://example.com/posts/1" ||
		it0.Content == nil || *it0.Content != "<p>正文</p>" ||
		it0.Summary == nil || *it0.Summary != "<p>摘要</p>" ||
		it0.Author == nil || *it0.Author != "作者" ||
		it0.PublishedAt == nil || *it0.PublishedAt != 1790294400000 {
		t.Fatalf("unexpected rss-full item[0]: %+v", it0)
	}
	if a.Items[2].PublishedAt != nil {
		t.Fatalf("expected nil publishedAt for bad-date, got %d", *a.Items[2].PublishedAt)
	}
	if a.Items[2].Link == nil || *a.Items[2].Link != "https://example.com/posts/2" {
		t.Fatalf("unexpected rss-full item[2].Link: %v", a.Items[2].Link)
	}
	if a.Items[4].Title != "无标题" {
		t.Fatalf("expected missing title fallback to 无标题, got %q", a.Items[4].Title)
	}

	b, err := core.ParseFeed(atomFull, "")
	if err != nil {
		t.Fatalf("ParseFeed(atom-full): %v", err)
	}
	if len(b.Items) != 2 {
		t.Fatalf("expected 2 atom items, got %d", len(b.Items))
	}
	if b.Items[0].GUID == nil || *b.Items[0].GUID != "001" {
		t.Fatalf("expected raw Atom id 001 (not xml:base resolved), got %v", b.Items[0].GUID)
	}
	if b.Items[0].Title != "文章 & 标题" {
		t.Fatalf("expected decoded Atom HTML title 文章 & 标题, got %q", b.Items[0].Title)
	}
	if b.Items[0].Link == nil || *b.Items[0].Link != "https://example.com/blog/posts/1" {
		t.Fatalf("expected xml:base resolved link, got %v", b.Items[0].Link)
	}
	if b.Items[0].Author == nil || *b.Items[0].Author != "默认作者" {
		t.Fatalf("expected inherited author 默认作者, got %v", b.Items[0].Author)
	}
	if b.Items[0].Content == nil || *b.Items[0].Content != "<p>正文</p>" {
		t.Fatalf("unexpected atom item[0].Content: %v", b.Items[0].Content)
	}
	if b.Items[0].PublishedAt == nil || *b.Items[0].PublishedAt != 1790294400000 {
		t.Fatalf("unexpected atom item[0].PublishedAt: %v", b.Items[0].PublishedAt)
	}
	if b.Items[1].Author == nil || *b.Items[1].Author != "甲, 乙" {
		t.Fatalf("expected joined authors 甲, 乙, got %v", b.Items[1].Author)
	}
	if b.Items[1].Content == nil || !strings.Contains(*b.Items[1].Content, "<p>内容</p>") {
		t.Fatalf("expected XHTML content containing <p>内容</p>, got %v", b.Items[1].Content)
	}

	// Prefixed Atom namespace without feed-level title.
	prefixed, err := core.ParseFeed(`<a:feed xmlns:a="http://www.w3.org/2005/Atom"><a:entry><a:id>001</a:id><a:title>前缀</a:title></a:entry></a:feed>`, "")
	if err != nil || len(prefixed.Items) != 1 || prefixed.Items[0].GUID == nil || *prefixed.Items[0].GUID != "001" {
		t.Fatalf("prefixed Atom parse failed: %+v, err=%v", prefixed, err)
	}

	// Fingerprints including exact TypeScript SHA-256 interop vectors.
	if fp := core.Fingerprint(a.Items[0]); fp != "guid:001" {
		t.Fatalf("expected guid:001, got %q", fp)
	}
	if fp := core.Fingerprint(a.Items[2]); fp != "link:https://example.com/posts/2" {
		t.Fatalf("expected link fingerprint, got %q", fp)
	}
	if fp := core.Fingerprint(a.Items[3]); fp != "hash:c0a7e4228bc11e3696c49623bd69a22d6192ceafb1f05b97b2b42903c986879e" {
		t.Fatalf("TS fingerprint interop mismatch (null pubDate): got %q", fp)
	}
	fpSpecial := core.Fingerprint(core.FeedItem{Title: "a & <b>", PublishedAt: new(int64(1790294400000))})
	if fpSpecial != "hash:9e941b86fdc062d970f758712b7dfdcc2f8ca12e39f764d940888d9a3ee69207" {
		t.Fatalf("TS fingerprint interop mismatch (HTML chars): got %q", fpSpecial)
	}
	modified := a.Items[3]
	modified.Content = new("修改正文")
	if core.Fingerprint(a.Items[3]) != core.Fingerprint(modified) {
		t.Fatal("fingerprint must ignore content changes")
	}

	// Invalid XML, DOCTYPE, HTML, JSON Feed rejections.
	for _, bad := range []string{
		"<rss>",
		"<html/>",
		`<!DOCTYPE rss [<!ENTITY x "test">]><rss><channel/></rss>`,
		`{"version":"https://jsonfeed.org/version/1","title":"JSON","items":[]}`,
	} {
		if _, err := core.ParseFeed(bad, ""); err == nil {
			t.Fatalf("expected ParseFeed error for %q", bad)
		}
	}
}

func TestFetchFeedFullContract(t *testing.T) {
	ctx := t.Context()
	_, repos := openMigratedDB(t)
	rssFull := readFixture(t, "rss-full.xml")
	atomFull := readFixture(t, "atom-full.xml")

	id := db.NewUUID()
	other := db.NewUUID()
	now := int64(1000)
	nowFn := func() int64 { return now }

	createFeed := func(fid, title string) {
		if _, err := repos.Feeds.Save(ctx, db.Feed{
			ID:                fid,
			URL:               "https://example.com/" + fid,
			Title:             title,
			NotificationLimit: 10,
			Enabled:           true,
			IntervalSeconds:   60,
			NextFetchAt:       0,
			CreatedAt:         0,
			UpdatedAt:         0,
		}); err != nil {
			t.Fatal(err)
		}
	}
	createFeed(id, "自定义标题")
	createFeed(other, "")

	var (
		lastHeaders http.Header
		respFactory func(*http.Request) (*http.Response, error)
	)
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		lastHeaders = r.Header.Clone()
		return respFactory(r)
	})}
	xmlResp := func(status int, body string, hdrs map[string]string) *http.Response {
		h := make(http.Header)
		for k, v := range hdrs {
			h.Set(k, v)
		}
		return &http.Response{
			StatusCode: status,
			Header:     h,
			Body:       io.NopCloser(strings.NewReader(body)),
		}
	}

	// 1. First fetch establishes baseline: 4 unique items saved, 0 notifications, no conditional headers.
	respFactory = func(*http.Request) (*http.Response, error) {
		return xmlResp(200, rssFull, map[string]string{
			"ETag":          `"v1"`,
			"Last-Modified": "Fri, 25 Sep 2026 00:00:00 GMT",
		}), nil
	}
	first, err := core.FetchFeed(ctx, repos, id, core.FetchOptions{Client: client, Now: nowFn})
	if err != nil || first.Status != core.FetchStatusUpdated || !first.Initial || len(first.Added) != 4 || len(first.NotificationItems) != 0 {
		t.Fatalf("unexpected first fetch: %+v, err=%v", first, err)
	}
	if lastHeaders.Get("If-None-Match") != "" {
		t.Fatalf("first fetch must not send If-None-Match")
	}

	// 2. Repeat fetch sends conditional headers and deduplicates all items.
	repeat, err := core.FetchFeed(ctx, repos, id, core.FetchOptions{Client: client, Now: nowFn})
	if err != nil || repeat.Status != core.FetchStatusUpdated || len(repeat.Added) != 0 {
		t.Fatalf("unexpected repeat fetch: %+v, err=%v", repeat, err)
	}
	if lastHeaders.Get("If-None-Match") != `"v1"` || lastHeaders.Get("If-Modified-Since") != "Fri, 25 Sep 2026 00:00:00 GMT" {
		t.Fatalf("missing conditional headers: %+v", lastHeaders)
	}

	// 3. 304 Not Modified updates nextFetchAt and ETag.
	now = 2000
	respFactory = func(*http.Request) (*http.Response, error) {
		return xmlResp(304, "", map[string]string{"ETag": `"v2"`}), nil
	}
	notMod, err := core.FetchFeed(ctx, repos, id, core.FetchOptions{Client: client, Now: nowFn})
	if err != nil || notMod.Status != core.FetchStatusNotModified {
		t.Fatalf("expected not_modified, got %+v, err=%v", notMod, err)
	}
	gotID, _ := repos.Feeds.Get(ctx, id)
	if gotID.NextFetchAt != 62000 || gotID.ETag == nil || *gotID.ETag != `"v2"` {
		t.Fatalf("unexpected state after 304: %+v", gotID)
	}

	// 4. 304 on initial fetch fails.
	init304, _ := core.FetchFeed(ctx, repos, other, core.FetchOptions{Client: client, Now: nowFn})
	if init304.Status != core.FetchStatusFailed {
		t.Fatalf("expected failed on initial 304, got %+v", init304)
	}

	// 5. HTTP 404/429/500 & broken XML increment failureCount.
	for _, st := range []int{404, 429, 500} {
		respFactory = func(*http.Request) (*http.Response, error) {
			return xmlResp(st, "私密响应内容", nil), nil
		}
		res, _ := core.FetchFeed(ctx, repos, id, core.FetchOptions{Client: client, Now: nowFn})
		if res.Status != core.FetchStatusFailed || strings.Contains(res.Error, "私密") {
			t.Fatalf("unexpected error for HTTP %d: %+v", st, res)
		}
	}
	respFactory = func(*http.Request) (*http.Response, error) { return xmlResp(200, "<broken>", nil), nil }
	_, _ = core.FetchFeed(ctx, repos, id, core.FetchOptions{Client: client, Now: nowFn})
	gotID, _ = repos.Feeds.Get(ctx, id)
	if gotID.FailureCount != 4 || gotID.LastFetchedAt == nil || *gotID.LastFetchedAt != 2000 {
		t.Fatalf("unexpected failure tracking: %+v", gotID)
	}

	// 6. Recovery resets failureCount=0, lastError=nil, etag=nil.
	respFactory = func(*http.Request) (*http.Response, error) { return xmlResp(200, atomFull, nil), nil }
	rec, _ := core.FetchFeed(ctx, repos, id, core.FetchOptions{Client: client, Now: nowFn})
	if rec.Status != core.FetchStatusUpdated || len(rec.NotificationItems) != 1 {
		t.Fatalf("unexpected recovery: %+v", rec)
	}
	gotID, _ = repos.Feeds.Get(ctx, id)
	if gotID.FailureCount != 0 || gotID.LastError != nil || gotID.ETag != nil {
		t.Fatalf("expected clean state after recovery: %+v", gotID)
	}

	// 7. Blank title auto-filled from Atom title on baseline fetch.
	second, _ := core.FetchFeed(ctx, repos, other, core.FetchOptions{Client: client, Now: nowFn})
	if second.Status != core.FetchStatusUpdated || !second.Initial || len(second.Added) != 2 || len(second.NotificationItems) != 0 {
		t.Fatalf("unexpected second feed baseline: %+v", second)
	}
	gotOther, _ := repos.Feeds.Get(ctx, other)
	if gotOther.Title != "Atom 示例" {
		t.Fatalf("expected auto-filled title Atom 示例, got %q", gotOther.Title)
	}

	// 8. Notification limit (1) + keyword filter + publishedAt DESC ordering + undated order preservation.
	if _, err := repos.Feeds.Edit(ctx, other, db.FeedEditPatch{
		NotificationLimit: new(1),
		Keywords:          new([]string{"匹配"}),
	}); err != nil {
		t.Fatal(err)
	}
	respFactory = func(*http.Request) (*http.Response, error) {
		return xmlResp(200, `<rss version="2.0"><channel><title>测试</title>
			<item><guid>limited-old</guid><title>匹配较早</title><pubDate>Sun, 27 Sep 2026 00:00:00 GMT</pubDate></item>
			<item><guid>limited-new</guid><title>匹配最新</title><pubDate>Mon, 28 Sep 2026 00:00:00 GMT</pubDate></item>
			<item><guid>limited-new</guid><title>匹配重复</title><pubDate>Mon, 28 Sep 2026 00:00:00 GMT</pubDate></item>
			<item><guid>limited-filtered</guid><title>过滤</title><pubDate>Tue, 29 Sep 2026 00:00:00 GMT</pubDate></item>
			<item><guid>limited-undated</guid><title>匹配无时间</title></item>
		</channel></rss>`, nil), nil
	}
	limited, _ := core.FetchFeed(ctx, repos, other, core.FetchOptions{Client: client, Now: nowFn})
	if len(limited.Added) != 4 || len(limited.NotificationItems) != 1 || limited.NotificationItems[0].Title != "匹配最新" {
		t.Fatalf("unexpected limited fetch: added=%d notify=%+v", len(limited.Added), limited.NotificationItems)
	}

	// Undated items preserve source order when limit=2.
	if _, err := repos.Feeds.Edit(ctx, other, db.FeedEditPatch{NotificationLimit: new(2)}); err != nil {
		t.Fatal(err)
	}
	respFactory = func(*http.Request) (*http.Response, error) {
		return xmlResp(200, `<rss version="2.0"><channel><title>测试</title>
			<item><guid>limited-new</guid><title>匹配已抓取</title><pubDate>Mon, 28 Sep 2026 00:00:00 GMT</pubDate></item>
			<item><guid>undated-a</guid><title>匹配第一条</title></item>
			<item><guid>undated-a</guid><title>匹配重复条目</title></item>
			<item><guid>undated-b</guid><title>匹配第二条</title></item>
			<item><guid>undated-c</guid><title>匹配第三条</title></item>
		</channel></rss>`, nil), nil
	}
	undated, _ := core.FetchFeed(ctx, repos, other, core.FetchOptions{Client: client, Now: nowFn})
	if len(undated.NotificationItems) != 2 || undated.NotificationItems[0].Title != "匹配第一条" || undated.NotificationItems[1].Title != "匹配第二条" {
		t.Fatalf("unexpected undated order: %+v", undated.NotificationItems)
	}

	// 9. Exclude keywords match title & summary case-insensitively while saving excluded items for dedup.
	if _, err := repos.Feeds.Edit(ctx, other, db.FeedEditPatch{
		NotificationLimit: new(10),
		Keywords:          new([]string{"发布"}),
		ExcludeKeywords:   new([]string{"广告", "SPAM"}),
	}); err != nil {
		t.Fatal(err)
	}
	respFactory = func(*http.Request) (*http.Response, error) {
		return xmlResp(200, `<rss version="2.0"><channel><title>测试</title>
			<item><guid>ex-1</guid><title>新版本发布</title><description>正常更新说明</description></item>
			<item><guid>ex-2</guid><title>新版本发布 广告推广</title><description>普通内容</description></item>
			<item><guid>ex-3</guid><title>功能发布</title><description>包含 spam 推广</description></item>
			<item><guid>ex-4</guid><title>无关新闻</title><description>普通内容</description></item>
		</channel></rss>`, nil), nil
	}
	exRes, _ := core.FetchFeed(ctx, repos, other, core.FetchOptions{Client: client, Now: nowFn})
	if len(exRes.Added) != 4 || len(exRes.NotificationItems) != 1 || exRes.NotificationItems[0].Title != "新版本发布" {
		t.Fatalf("unexpected exclude keywords result: added=%d notify=%+v", len(exRes.Added), exRes.NotificationItems)
	}

	// 10. MaxBytes limit & Timeout & Redirect SSRF block.
	if res, _ := core.FetchFeed(ctx, repos, id, core.FetchOptions{Client: client, Now: nowFn, MaxBytes: 10}); res.Status != core.FetchStatusFailed || res.Error != "Feed 响应超过大小限制" {
		t.Fatalf("expected maxBytes failure, got %+v", res)
	}
	t.Run("timeout", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			tCtx := t.Context()
			td, err := db.Open(":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer td.Close()
			if err := td.Migrate(tCtx); err != nil {
				t.Fatal(err)
			}
			tRepos := db.NewRepositories(td)
			tID := db.NewUUID()
			if _, err := tRepos.Feeds.Save(tCtx, db.Feed{
				ID: tID, URL: "https://example.com/" + tID, Title: "超时测试", NotificationLimit: 10,
				Enabled: true, IntervalSeconds: 60, NextFetchAt: 0, CreatedAt: 0, UpdatedAt: 0,
			}); err != nil {
				t.Fatal(err)
			}
			slowClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				<-r.Context().Done()
				return nil, r.Context().Err()
			})}
			if res, _ := core.FetchFeed(tCtx, tRepos, tID, core.FetchOptions{Client: slowClient, Now: nowFn, Timeout: core.DefaultFetchTimeout}); res.Status != core.FetchStatusFailed || res.Error != "Feed 抓取超时" {
				t.Fatalf("expected timeout failure, got %+v", res)
			}
		})
	})

	// Redirect to private IP blocked by SSRF check.
	ssrfClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return xmlResp(302, "", map[string]string{"Location": "http://127.0.0.1/secret"}), nil
	})}
	if _, _, err := core.FetchPublicFeed(ctx, "https://example.com/start", nil, ssrfClient); err == nil {
		t.Fatal("expected SSRF redirect to 127.0.0.1 to fail")
	}

	// Concurrent URL change during fetch causes skip.
	respFactory = func(*http.Request) (*http.Response, error) {
		_, _ = repos.Feeds.Edit(ctx, id, db.FeedEditPatch{URL: new("https://moved.example/rss")})
		return xmlResp(200, rssFull, nil), nil
	}
	if res, _ := core.FetchFeed(ctx, repos, id, core.FetchOptions{Client: client, Now: nowFn}); res.Status != core.FetchStatusSkipped {
		t.Fatalf("expected skipped when URL changed mid-fetch, got %+v", res)
	}

	// PreviewFeed works cleanly.
	respFactory = func(*http.Request) (*http.Response, error) { return xmlResp(200, rssFull, nil), nil }
	preview, err := core.PreviewFeed(ctx, "https://example.com/feed.xml", core.FetchOptions{Client: client})
	if err != nil || preview.Title != "新闻 & 技术" || preview.ItemCount != 5 || len(preview.Items) != 3 {
		t.Fatalf("unexpected preview: %+v, err=%v", preview, err)
	}
}

func TestNotificationsDispatchRetryAndJobConsumer(t *testing.T) {
	ctx := t.Context()
	d, repos := openMigratedDB(t)
	secrets, err := core.NewSecretStore(base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", 32))))
	if err != nil {
		t.Fatal(err)
	}

	now := int64(1000)
	nowFn := func() int64 { return now }

	var (
		mu       sync.Mutex
		calls    int
		mode     = "limit"
		lastText string
	)
	notifiers, _ := notifier.NewRegistry(notifier.Options{
		Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			mu.Lock()
			calls++
			curMode := mode
			mu.Unlock()

			if strings.Contains(r.URL.Host, "ft07.com") {
				b, _ := json.Marshal(map[string]any{"pushid": "401", "message_id": "401"})
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
			}
			raw, _ := io.ReadAll(r.Body)
			var payload map[string]any
			_ = json.Unmarshal(raw, &payload)
			mu.Lock()
			lastText, _ = payload["text"].(string)
			mu.Unlock()

			if strings.Contains(lastText, "<b>") {
				t.Errorf("HTML mode should escape <b>: %q", lastText)
			}
			if curMode == "limit" {
				b, _ := json.Marshal(map[string]any{
					"ok":          false,
					"error_code":  429,
					"parameters":  map[string]any{"retry_after": 90},
					"description": "secret",
				})
				return &http.Response{StatusCode: 429, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
			}
			if curMode == "unknown" {
				return nil, errors.New("secret token")
			}
			b, _ := json.Marshal(map[string]any{"ok": true, "result": map[string]any{"message_id": 42}})
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
		})},
		Log: func(string, string, string, string) {},
	})

	queue := db.NewQueue(d, nowFn)
	services := &core.NotificationServices{
		Repos:     repos,
		Secrets:   secrets,
		Queue:     queue,
		Notifiers: notifiers.Map(),
		Now:       nowFn,
	}

	fID, chA, chB := db.NewUUID(), db.NewUUID(), db.NewUUID()
	if _, err := repos.Feeds.Save(ctx, db.Feed{
		ID: fID, URL: "https://example.com/" + fID, Title: "测试", NotificationLimit: 10,
		Enabled: true, IntervalSeconds: 1800, NextFetchAt: 0, CreatedAt: 0, UpdatedAt: 0,
	}); err != nil {
		t.Fatal(err)
	}

	scEnc, _ := secrets.Encrypt(`{"sendKey":"scx-123-abc"}`, chA)
	tgEnc, _ := secrets.Encrypt(`{"botToken":"123:abc","chatId":"-123","threadId":7,"parseMode":"HTML"}`, chB)
	for _, ch := range []db.Channel{
		{ID: chA, Name: "serverchan", Type: "serverchan", EncryptedConfig: scEnc, Enabled: true},
		{ID: chB, Name: "telegram", Type: "telegram", EncryptedConfig: tgEnc, Enabled: true},
	} {
		if _, err := repos.Channels.Save(ctx, ch); err != nil {
			t.Fatal(err)
		}
		if err := repos.Subscriptions.Add(ctx, db.Subscription{FeedID: fID, ChannelID: ch.ID}); err != nil {
			t.Fatal(err)
		}
	}

	item, err := repos.Items.Insert(ctx, db.FeedItem{
		ID: db.NewUUID(), FeedID: fID, Fingerprint: "a",
		Title: "<b>测试</b>", Summary: new("<p>正文</p>"), Notify: true, CreatedAt: 0,
	}, nil)
	if err != nil || item == nil {
		t.Fatalf("insert item failed: %v", err)
	}

	ids, err := core.DispatchItems(ctx, services, []db.FeedItem{*item})
	if err != nil || len(ids) != 2 {
		t.Fatalf("expected 2 dispatched deliveries, got %d, err=%v", len(ids), err)
	}
	// Idempotent dispatch produces 0 new deliveries.
	if ids2, err := core.DispatchItems(ctx, services, []db.FeedItem{*item}); err != nil || len(ids2) != 0 {
		t.Fatalf("expected 0 duplicate deliveries, got %d, err=%v", len(ids2), err)
	}

	var aid, bid string
	for _, id := range ids {
		row, _ := repos.Deliveries.Get(ctx, id)
		if row.ChannelID == chA {
			aid = row.ID
		} else {
			bid = row.ID
		}
	}

	// Concurrent SendDelivery: only one sends, the other skips.
	resCh := make(chan string, 2)
	for range 2 {
		go func() {
			r, _ := core.SendDelivery(ctx, services, aid)
			resCh <- r
		}()
	}
	pair := []string{<-resCh, <-resCh}
	slices.Sort(pair)
	if pair[0] != core.SendResultSent || pair[1] != core.SendResultSkipped {
		t.Fatalf("expected [sent, skipped], got %v", pair)
	}
	if row, _ := repos.Deliveries.Get(ctx, aid); row.ExternalMessageID == nil || *row.ExternalMessageID != "401" {
		t.Fatalf("expected externalMessageId 401, got %+v", row)
	}

	// Rate limited channel respects Retry-After=90s (> 30s base backoff).
	if st, err := core.SendDelivery(ctx, services, bid); err != nil || st != core.SendResultPending {
		t.Fatalf("expected pending on 429, got %q, err=%v", st, err)
	}
	rowB, _ := repos.Deliveries.Get(ctx, bid)
	if rowB.NextAttemptAt == nil || *rowB.NextAttemptAt != 91_000 {
		t.Fatalf("expected nextAttemptAt=91000, got %+v", rowB.NextAttemptAt)
	}
	if st, _ := core.SendDelivery(ctx, services, bid); st != core.SendResultSkipped {
		t.Fatalf("expected skipped before nextAttemptAt, got %q", st)
	}

	now = 91_000
	mode = "ok"
	if st, err := core.SendDelivery(ctx, services, bid); err != nil || st != core.SendResultSent {
		t.Fatalf("expected sent after backoff, got %q, err=%v", st, err)
	}
	if ok, _ := core.RetryDelivery(ctx, services, bid); ok {
		t.Fatal("sent delivery must not be retryable")
	}

	// Channel test & recording.
	testRes, err := core.TestChannelAndRecord(ctx, services, chB)
	if err != nil || !testRes.OK || !strings.HasPrefix(lastText, "PushRSS测试通知") {
		t.Fatalf("unexpected TestChannelAndRecord: res=%+v err=%v text=%q", testRes, err, lastText)
	}

	// 5-attempt cap -> failed -> manual RetryDelivery -> unknown error -> manual RetryDelivery -> sent.
	item2, _ := repos.Items.Insert(ctx, db.FeedItem{
		ID: db.NewUUID(), FeedID: fID, Fingerprint: "b", Title: "测试",
		PublishedAt: new(int64(1790380800000)), Notify: true, CreatedAt: 0,
	}, nil)
	ids2, _ := core.DispatchItems(ctx, services, []db.FeedItem{*item2})
	var targetID string
	for _, id := range ids2 {
		row, _ := repos.Deliveries.Get(ctx, id)
		if row.ChannelID == chB {
			targetID = row.ID
		}
	}

	mode = "limit"
	for n := 1; n <= 5; n++ {
		want := core.SendResultPending
		if n == 5 {
			want = core.SendResultFailed
		}
		got, err := core.SendDelivery(ctx, services, targetID)
		if err != nil || got != want {
			t.Fatalf("attempt %d: got %q want %q err=%v", n, got, want, err)
		}
		row, _ := repos.Deliveries.Get(ctx, targetID)
		if row.Attempts != n {
			t.Fatalf("expected attempts=%d, got %d", n, row.Attempts)
		}
		if row.NextAttemptAt != nil {
			now = *row.NextAttemptAt
		}
	}

	if ok, err := core.RetryDelivery(ctx, services, targetID); err != nil || !ok {
		t.Fatalf("expected RetryDelivery=true, got %v, err=%v", ok, err)
	}
	mode = "unknown"
	if got, _ := core.SendDelivery(ctx, services, targetID); got != core.SendResultFailed {
		t.Fatalf("expected unknown outcome to fail immediately, got %q", got)
	}
	unkRow, _ := repos.Deliveries.Get(ctx, targetID)
	if unkRow.NextAttemptAt != nil || unkRow.LastError == nil || !strings.Contains(*unkRow.LastError, "未知") || strings.Contains(*unkRow.LastError, "secret") {
		t.Fatalf("unexpected unknown failure row: %+v", unkRow)
	}

	if ok, _ := core.RetryDelivery(ctx, services, targetID); !ok {
		t.Fatal("expected second RetryDelivery=true")
	}
	mode = "ok"
	if got, _ := core.SendDelivery(ctx, services, targetID); got != core.SendResultSent {
		t.Fatalf("expected sent after manual retry, got %q", got)
	}
}

func TestConsumeJobEndToEnd(t *testing.T) {
	ctx := t.Context()
	d, repos := openMigratedDB(t)
	secrets, _ := core.NewSecretStore(base64.StdEncoding.EncodeToString([]byte(strings.Repeat("a", 32))))

	now := int64(5000)
	nowFn := func() int64 { return now }
	queue := db.NewQueue(d, nowFn)

	tgEnc, _ := secrets.Encrypt(`{"botToken":"123:abc","chatId":"-123"}`, "ch1")
	_, _ = repos.Channels.Save(ctx, db.Channel{
		ID: "ch1", Name: "ch1", Type: "telegram", EncryptedConfig: tgEnc, Enabled: true, CreatedAt: now, UpdatedAt: now,
	})
	_, _ = repos.Feeds.Save(ctx, db.Feed{
		ID: "f1", URL: "https://feed.example/rss", Title: "f1", NotificationLimit: 10,
		Enabled: true, IntervalSeconds: 60, NextFetchAt: now, CreatedAt: now, UpdatedAt: now,
	})
	_ = repos.Subscriptions.Add(ctx, db.Subscription{FeedID: "f1", ChannelID: "ch1"})

	version := "1"
	sends := 0
	baseServices := core.NotificationServices{
		Secrets: secrets,
		Notifiers: map[string]notifier.Notifier{
			"telegram": notifier.NotifierFunc(func(context.Context, any, notifier.NotificationMessage) notifier.DeliveryResult {
				sends++
				return notifier.DeliveryResult{OK: true, ExternalMessageID: "99"}
			}),
		},
		Now: nowFn,
	}
	fetchOpts := core.FetchOptions{
		Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			xml := `<rss version="2.0"><channel><title>测试</title><item><guid>` + version + `</guid><title>文章` + version + `</title></item></channel></rss>`
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(xml))}, nil
		})},
		Now: nowFn,
	}

	// First scan + consume: baseline fetch, 0 notifications sent.
	if err := queue.Recover(ctx, db.FeedScanOptions{}); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		ok, err := core.ConsumeJob(ctx, queue, baseServices, fetchOpts)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
	}
	if sends != 0 {
		t.Fatalf("expected 0 sends on baseline fetch, got %d", sends)
	}

	// Second fetch with new item -> dispatches and sends notification.
	version = "2"
	if err := queue.Enqueue(ctx, db.Job{Type: db.JobTypeFetchFeed, FeedID: "f1"}, &now); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		ok, err := core.ConsumeJob(ctx, queue, baseServices, fetchOpts)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
	}
	if sends != 1 {
		t.Fatalf("expected 1 send for new item, got %d", sends)
	}
	deliveries, _ := repos.Deliveries.List(ctx, "", 50, 0)
	if len(deliveries) != 1 || deliveries[0].Status != db.DeliveryStatusSent {
		t.Fatalf("expected 1 sent delivery, got %+v", deliveries)
	}
}

func TestOPMLExportAndParse(t *testing.T) {
	created := time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC)
	exported := core.ExportOPML([]core.OpmlFeedInput{
		{URL: "https://example.com/a", Title: "源 A & 博客", Category: "技术", SiteURL: "https://example.com"},
		{URL: "https://example.com/b", Title: "", Category: ""},
		{URL: "https://example.com/c", Title: "控制\x01字符", Category: "技术"},
	}, created)

	if !strings.Contains(exported, "<dateCreated>Fri, 25 Sep 2026 00:00:00 GMT</dateCreated>") {
		t.Fatalf("unexpected dateCreated in exported OPML:\n%s", exported)
	}
	if !strings.Contains(exported, `xmlUrl="https://example.com/a" htmlUrl="https://example.com"`) {
		t.Fatalf("missing htmlUrl in exported OPML:\n%s", exported)
	}
	if strings.Contains(exported, "\x01") {
		t.Fatal("control character was not stripped")
	}

	entries, err := core.ParseOPML(exported)
	if err != nil {
		t.Fatalf("ParseOPML round-trip failed: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(entries))
	}
	if entries[0] != (core.OpmlEntry{URL: "https://example.com/a", Title: "源 A & 博客", Category: "技术"}) {
		t.Fatalf("unexpected entry[0]: %+v", entries[0])
	}
	if entries[1] != (core.OpmlEntry{URL: "https://example.com/c", Title: "控制字符", Category: "技术"}) {
		t.Fatalf("unexpected entry[1]: %+v", entries[1])
	}
	if entries[2] != (core.OpmlEntry{URL: "https://example.com/b", Title: "https://example.com/b", Category: "未分类"}) {
		t.Fatalf("unexpected entry[2]: %+v", entries[2])
	}

	// Flat + nested + comments + >16KiB payload.
	padding := "<!-- " + strings.Repeat("p", 20_000) + " -->"
	xmlInput := `<?xml version="1.0" encoding="UTF-8"?>
<opml version="2.0">` + padding + `<body>
  <outline text="技术">
    <outline type="rss" text="导入源A &amp; 博客" xmlUrl="https://relay.example/opml-a"/>
  </outline>
  <outline type="rss" text="未分类源" xmlUrl="https://relay.example/opml-b"/>
</body></opml>`
	parsed, err := core.ParseOPML(xmlInput)
	if err != nil || len(parsed) != 2 {
		t.Fatalf("ParseOPML failed: %+v, err=%v", parsed, err)
	}
	if parsed[0].Title != "导入源A & 博客" || parsed[0].Category != "技术" {
		t.Fatalf("unexpected parsed[0]: %+v", parsed[0])
	}
	if parsed[1].Title != "未分类源" || parsed[1].Category != "未分类" {
		t.Fatalf("unexpected parsed[1]: %+v", parsed[1])
	}

	// Invalid OPML rejected.
	if _, err := core.ParseOPML("<html><body>not opml</body></html>"); err == nil {
		t.Fatal("expected error for non-OPML XML")
	}
}
