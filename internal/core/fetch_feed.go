package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"pushrss/internal/db"
	"pushrss/internal/notifier"
)

const (
	DefaultFetchTimeout   = 15 * time.Second
	DefaultPreviewTimeout = 12 * time.Second
	DefaultMaxFeedBytes   = 2 * 1024 * 1024 // 2 MiB
	maxFeedRedirects      = 5

	FetchStatusSkipped     = "skipped"
	FetchStatusFailed      = "failed"
	FetchStatusNotModified = "not_modified"
	FetchStatusUpdated     = "updated"
)

// FetchOptions configures feed fetching behavior.
type FetchOptions struct {
	Client   *http.Client
	Now      func() int64
	Timeout  time.Duration
	MaxBytes int64
}

// FetchResult summarizes a single FetchFeed execution.
type FetchResult struct {
	Status            string
	Error             string
	Initial           bool
	Added             []db.FeedItem
	NotificationItems []db.FeedItem
}

// FeedPreview summarizes a feed for the preview endpoint.
type FeedPreview struct {
	Title     string            `json:"title"`
	SiteURL   string            `json:"siteUrl"`
	ItemCount int               `json:"itemCount"`
	Items     []FeedPreviewItem `json:"items"`
}

// FeedPreviewItem is a single item preview entry.
type FeedPreviewItem struct {
	Title string `json:"title"`
}

// FeedError represents a safe, user-facing feed fetch or parse error.
type FeedError struct {
	Message string
}

func (e *FeedError) Error() string {
	return e.Message
}

var (
	htmlTagRe    = regexp.MustCompile(`<[^>]*>`)
	whitespaceRe = regexp.MustCompile(`\s+`)
)

// ReadBody reads up to maxBytes from r. If the body exceeds maxBytes, it returns
// a *FeedError("Feed 响应超过大小限制").
func ReadBody(r io.Reader, maxBytes int64) (string, error) {
	if r == nil {
		return "", nil
	}
	if maxBytes <= 0 {
		return "", errors.New("抓取限制参数无效")
	}
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > maxBytes {
		return "", &FeedError{Message: "Feed 响应超过大小限制"}
	}
	return string(data), nil
}

// FetchPublicFeed performs an HTTP GET request validating PublicURL before the
// initial request and before every redirect hop (max 5 redirects).
func FetchPublicFeed(
	ctx context.Context,
	rawURL string,
	headers http.Header,
	client *http.Client,
) (*http.Response, string, error) {
	target, err := notifier.PublicURL(rawURL)
	if err != nil {
		return nil, "", err
	}

	var transport http.RoundTripper
	if client != nil {
		transport = client.Transport
	}
	httpClient := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	for attempt := 0; attempt <= maxFeedRedirects; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, "", err
		}
		for k, vals := range headers {
			for _, v := range vals {
				req.Header.Add(k, v)
			}
		}

		resp, err := httpClient.Do(req)
		if err != nil {
			return nil, "", err
		}

		switch resp.StatusCode {
		case http.StatusMovedPermanently,
			http.StatusFound,
			http.StatusSeeOther,
			http.StatusTemporaryRedirect,
			http.StatusPermanentRedirect:
			location := strings.TrimSpace(resp.Header.Get("Location"))
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if location == "" {
				return nil, "", &FeedError{Message: "Feed 重定向地址缺失"}
			}
			base, err := url.Parse(target)
			if err != nil {
				return nil, "", err
			}
			locURL, err := url.Parse(location)
			if err != nil {
				return nil, "", &FeedError{Message: "Feed 重定向地址无效"}
			}
			nextTarget, err := notifier.PublicURL(base.ResolveReference(locURL).String())
			if err != nil {
				return nil, "", err
			}
			target = nextTarget
			continue
		default:
			return resp, target, nil
		}
	}
	return nil, "", &FeedError{Message: "Feed 重定向次数超过限制"}
}

// PreviewFeed fetches and parses a public feed URL for previewing before creation.
func PreviewFeed(ctx context.Context, rawURL string, opts FetchOptions) (*FeedPreview, error) {
	timeout := opts.Timeout
	if timeout == 0 {
		timeout = DefaultPreviewTimeout
	}
	maxBytes := opts.MaxBytes
	if maxBytes == 0 {
		maxBytes = DefaultMaxFeedBytes
	}
	if timeout < 0 || maxBytes <= 0 {
		return nil, errors.New("抓取限制参数无效")
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	headers := http.Header{
		"Accept": []string{"application/rss+xml, application/atom+xml, application/xml, text/xml"},
	}
	resp, finalURL, err := FetchPublicFeed(reqCtx, rawURL, headers, opts.Client)
	if err != nil {
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return nil, &FeedError{Message: "检测超时"}
		}
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, &FeedError{Message: fmt.Sprintf("Feed HTTP %d，请使用订阅源的最终地址", resp.StatusCode)}
	}

	body, err := ReadBody(resp.Body, maxBytes)
	if err != nil {
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return nil, &FeedError{Message: "检测超时"}
		}
		return nil, err
	}

	parsed, err := ParseFeed(body, finalURL)
	if err != nil {
		return nil, err
	}

	limit := min(3, len(parsed.Items))
	previewItems := make([]FeedPreviewItem, 0, limit)
	for i := 0; i < limit; i++ {
		previewItems = append(previewItems, FeedPreviewItem{Title: parsed.Items[i].Title})
	}
	return &FeedPreview{
		Title:     parsed.Title,
		SiteURL:   parsed.SiteURL,
		ItemCount: len(parsed.Items),
		Items:     previewItems,
	}, nil
}

// FetchFeed executes a single feed fetch cycle: conditional GET, parsing,
// baseline establishment vs keyword/exclude-keyword filtering with notification
// limit (latest 1..10 items sorted by publishedAt DESC, undated preserving order
// after dated), deduplicated storage, and feed state update.
func FetchFeed(
	ctx context.Context,
	repos *db.Repositories,
	feedID string,
	opts FetchOptions,
) (FetchResult, error) {
	feed, err := repos.Feeds.Get(ctx, feedID)
	if err != nil {
		return FetchResult{}, err
	}
	if feed == nil || !feed.Enabled {
		return FetchResult{Status: FetchStatusSkipped}, nil
	}

	timeout := opts.Timeout
	if timeout == 0 {
		timeout = DefaultFetchTimeout
	}
	maxBytes := opts.MaxBytes
	if maxBytes == 0 {
		maxBytes = DefaultMaxFeedBytes
	}
	if timeout < 0 || maxBytes <= 0 {
		return FetchResult{}, errors.New("抓取限制参数无效")
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() int64 { return time.Now().UnixMilli() }
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var (
		result       FetchResult
		etag         = feed.ETag
		lastModified = feed.LastModified
		fetchErr     error
	)

	func() {
		headers := http.Header{
			"Accept": []string{"application/atom+xml, application/rss+xml, application/xml, text/xml"},
		}
		if feed.LastFetchedAt != nil {
			if feed.ETag != nil && *feed.ETag != "" {
				headers.Set("If-None-Match", *feed.ETag)
			}
			if feed.LastModified != nil && *feed.LastModified != "" {
				headers.Set("If-Modified-Since", *feed.LastModified)
			}
		}

		resp, finalURL, err := FetchPublicFeed(reqCtx, feed.URL, headers, opts.Client)
		if err != nil {
			fetchErr = err
			return
		}
		defer resp.Body.Close()

		latest, err := repos.Feeds.Get(ctx, feedID)
		if err != nil {
			fetchErr = err
			return
		}
		if latest == nil || latest.URL != feed.URL {
			result = FetchResult{Status: FetchStatusSkipped}
			return
		}

		if resp.StatusCode == http.StatusNotModified {
			if feed.LastFetchedAt == nil {
				fetchErr = &FeedError{Message: "首次抓取收到 304，请返回完整 Feed 内容"}
				return
			}
			if h := resp.Header.Get("ETag"); h != "" {
				etag = &h
			}
			if h := resp.Header.Get("Last-Modified"); h != "" {
				lastModified = &h
			}
			result = FetchResult{Status: FetchStatusNotModified}
			return
		}

		if resp.StatusCode != http.StatusOK {
			fetchErr = &FeedError{Message: fmt.Sprintf("Feed HTTP 错误：%d", resp.StatusCode)}
			return
		}

		body, err := ReadBody(resp.Body, maxBytes)
		if err != nil {
			fetchErr = err
			return
		}

		baseURL := finalURL
		if baseURL == "" {
			baseURL = feed.URL
		}
		parsed, err := ParseFeed(body, baseURL)
		if err != nil {
			fetchErr = &FeedError{Message: "Feed XML 无效或格式暂未支持"}
			return
		}

		if parsed.SiteURL != "" {
			if err := repos.Feeds.UpdateFetch(ctx, feedID, db.FeedFetchPatch{
				SiteURL: db.Some(parsed.SiteURL),
			}, &feed.URL); err != nil {
				fetchErr = err
				return
			}
		}

		if parsed.Title != "" && strings.TrimSpace(feed.Title) == "" {
			if err := repos.Feeds.FillTitleIfBlank(ctx, feedID, truncateRunes(parsed.Title, 500), feed.URL); err != nil {
				fetchErr = err
				return
			}
		}

		added := make([]db.FeedItem, 0)
		notificationItems := make([]db.FeedItem, 0)
		initial := feed.LastFetchedAt == nil

		// Stable sort by PublishedAt DESC; undated items stay in source order after dated items.
		sortedItems := make([]FeedItem, len(parsed.Items))
		copy(sortedItems, parsed.Items)
		slices.SortStableFunc(sortedItems, func(a, b FeedItem) int {
			switch {
			case a.PublishedAt == nil && b.PublishedAt == nil:
				return 0
			case a.PublishedAt == nil:
				return 1
			case b.PublishedAt == nil:
				return -1
			case *b.PublishedAt > *a.PublishedAt:
				return 1
			case *b.PublishedAt < *a.PublishedAt:
				return -1
			default:
				return 0
			}
		})

		for _, item := range sortedItems {
			matches := matchesKeywords(item, feed.Keywords, feed.ExcludeKeywords)
			notify := !initial && matches && len(notificationItems) < feed.NotificationLimit

			saved, err := repos.Items.Insert(ctx, db.FeedItem{
				ID:          db.NewUUID(),
				FeedID:      feedID,
				Fingerprint: Fingerprint(item),
				GUID:        item.GUID,
				Title:       item.Title,
				Link:        item.Link,
				Content:     item.Content,
				Summary:     item.Summary,
				Author:      item.Author,
				PublishedAt: item.PublishedAt,
				Notify:      notify,
				CreatedAt:   nowFn(),
			}, &feed.URL)
			if err != nil {
				fetchErr = err
				return
			}
			if saved != nil {
				added = append(added, *saved)
				if notify {
					notificationItems = append(notificationItems, *saved)
				}
			}
		}

		if h := resp.Header.Get("ETag"); h != "" {
			etag = &h
		} else {
			etag = nil
		}
		if h := resp.Header.Get("Last-Modified"); h != "" {
			lastModified = &h
		} else {
			lastModified = nil
		}

		result = FetchResult{
			Status:            FetchStatusUpdated,
			Initial:           initial,
			Added:             added,
			NotificationItems: notificationItems,
		}
	}()

	if fetchErr != nil {
		msg := "Feed 抓取或保存失败"
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			msg = "Feed 抓取超时"
		} else {
			var fe *FeedError
			if errors.As(fetchErr, &fe) {
				msg = fe.Message
			}
		}
		at := nowFn()
		errCopy := msg
		if err := repos.Feeds.UpdateFetch(ctx, feedID, db.FeedFetchPatch{
			FailureCount: db.Some(feed.FailureCount + 1),
			LastError:    db.Some(&errCopy),
			NextFetchAt:  db.Some(at + int64(feed.IntervalSeconds)*1000),
			UpdatedAt:    db.Some(at),
		}, &feed.URL); err != nil {
			return FetchResult{}, err
		}
		return FetchResult{Status: FetchStatusFailed, Error: msg}, nil
	}

	if result.Status == FetchStatusSkipped {
		return result, nil
	}

	at := nowFn()
	atPtr := at
	if err := repos.Feeds.UpdateFetch(ctx, feedID, db.FeedFetchPatch{
		LastFetchedAt: db.Some(&atPtr),
		NextFetchAt:   db.Some(at + int64(feed.IntervalSeconds)*1000),
		ETag:          db.Some(etag),
		LastModified:  db.Some(lastModified),
		FailureCount:  db.Some(0),
		LastError:     db.Some[*string](nil),
		UpdatedAt:     db.Some(at),
	}, &feed.URL); err != nil {
		return FetchResult{}, err
	}

	return result, nil
}

func matchesKeywords(item FeedItem, keywords, excludeKeywords []string) bool {
	rawSummary := ""
	if item.Summary != nil {
		rawSummary = *item.Summary
	} else if item.Content != nil {
		rawSummary = *item.Content
	}
	cleanedSummary := htmlTagRe.ReplaceAllString(rawSummary, " ")
	cleanedSummary = strings.ReplaceAll(cleanedSummary, "&nbsp;", " ")
	cleanedSummary = strings.TrimSpace(whitespaceRe.ReplaceAllString(cleanedSummary, " "))
	cleanedSummary = truncateRunes(cleanedSummary, 280)

	haystack := strings.ToLower(item.Title + " " + cleanedSummary)

	matches := len(keywords) == 0
	if !matches {
		for _, kw := range keywords {
			if strings.Contains(haystack, strings.ToLower(kw)) {
				matches = true
				break
			}
		}
	}
	if matches && len(excludeKeywords) > 0 {
		for _, ex := range excludeKeywords {
			if strings.Contains(haystack, strings.ToLower(ex)) {
				return false
			}
		}
	}
	return matches
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}
