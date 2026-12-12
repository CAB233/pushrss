package api

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"pushrss/internal/config"
	"pushrss/internal/core"
	"pushrss/internal/db"
	"pushrss/internal/notifier"
)

var apiHTMLTagRe = regexp.MustCompile(`<[^>]*>`)

func formatISOPtr(ms *int64) *string {
	if ms == nil {
		return nil
	}
	s := formatISO(*ms)
	return &s
}

func formatISO(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}

func truncateRunesAPI(s string, maxRunes int) string {
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}

func (s *server) fetchIntervalSeconds() int {
	if s.services.FetchIntervalSeconds != nil && *s.services.FetchIntervalSeconds > 0 {
		return *s.services.FetchIntervalSeconds
	}
	return config.DefaultFetchIntervalSeconds
}

func (s *server) notificationServices() *core.NotificationServices {
	return &core.NotificationServices{
		Repos:     s.services.Repos,
		Secrets:   s.services.Secrets,
		Queue:     s.services.Queue,
		Notifiers: s.services.Notifiers,
		Now:       s.now,
	}
}

func (s *server) notifyWorkers() {
	if s.services.Notify != nil {
		s.services.Notify()
	}
}

func (s *server) allFeeds(ctx context.Context) ([]db.Feed, error) {
	all := make([]db.Feed, 0)
	for offset := 0; ; offset += 500 {
		page, err := s.services.Repos.Feeds.List(ctx, 500, offset)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(page) < 500 {
			return all, nil
		}
	}
}

func (s *server) allFeedSubscriptions(ctx context.Context, feedID string) ([]db.Subscription, error) {
	all := make([]db.Subscription, 0)
	for offset := 0; ; offset += 500 {
		page, err := s.services.Repos.Subscriptions.List(ctx, feedID, 500, offset)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(page) < 500 {
			return all, nil
		}
	}
}

func (s *server) validChannelIDs(ctx context.Context, raw any) ([]string, error) {
	arr, ok := raw.([]any)
	if !ok || len(arr) > 500 {
		return nil, errInvalidInput()
	}
	seen := make(map[string]struct{}, len(arr))
	ids := make([]string, 0, len(arr))
	for _, item := range arr {
		id, ok := item.(string)
		if !ok {
			return nil, errInvalidInput()
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	for _, id := range ids {
		ch, err := s.services.Repos.Channels.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		if ch == nil {
			return nil, errNotFound()
		}
	}
	return ids, nil
}

func (s *server) syncBindings(ctx context.Context, feedID string, ids []string) error {
	current, err := s.allFeedSubscriptions(ctx, feedID)
	if err != nil {
		return err
	}
	wanted := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		wanted[id] = struct{}{}
		if err := s.services.Repos.Subscriptions.Add(ctx, db.Subscription{FeedID: feedID, ChannelID: id}); err != nil {
			return err
		}
	}
	for _, row := range current {
		if _, keep := wanted[row.ChannelID]; !keep {
			if err := s.services.Repos.Subscriptions.Remove(ctx, feedID, row.ChannelID); err != nil {
				return err
			}
		}
	}
	return nil
}

type publicLatestItem struct {
	ID          string  `json:"id"`
	Title       string  `json:"title"`
	Link        string  `json:"link"`
	Summary     string  `json:"summary"`
	PublishedAt *string `json:"publishedAt"`
}

type publicFeedResponse struct {
	ID                string             `json:"id"`
	Title             string             `json:"title"`
	URL               string             `json:"url"`
	SiteURL           string             `json:"siteUrl"`
	Category          string             `json:"category"`
	Enabled           bool               `json:"enabled"`
	Keywords          []string           `json:"keywords"`
	ExcludeKeywords   []string           `json:"excludeKeywords"`
	NotificationLimit int                `json:"notificationLimit"`
	IntervalMinutes   int                `json:"intervalMinutes"`
	CustomInterval    bool               `json:"customInterval"`
	ChannelIDs        []string           `json:"channelIds"`
	Status            string             `json:"status"`
	LastError         *string            `json:"lastError"`
	LastFetchedAt     *string            `json:"lastFetchedAt"`
	ItemCount         int                `json:"itemCount"`
	LatestItems       []publicLatestItem `json:"latestItems"`
	CreatedAt         string             `json:"createdAt"`
}

func (s *server) buildPublicFeed(ctx context.Context, feed db.Feed, details *db.FeedWithDetails) (publicFeedResponse, error) {
	var (
		channelIDs  []string
		itemCount   int
		latestItems []publicLatestItem
	)

	if details != nil {
		channelIDs = details.ChannelIDs
		if channelIDs == nil {
			channelIDs = []string{}
		}
		itemCount = details.ItemCount
		latestItems = make([]publicLatestItem, 0, len(details.LatestItems))
		for _, it := range details.LatestItems {
			latestItems = append(latestItems, formatLatestItem(it.ID, it.Title, it.Link, it.Summary, it.Content, it.PublishedAt))
		}
	} else {
		subs, err := s.allFeedSubscriptions(ctx, feed.ID)
		if err != nil {
			return publicFeedResponse{}, err
		}
		channelIDs = make([]string, 0, len(subs))
		for _, sub := range subs {
			channelIDs = append(channelIDs, sub.ChannelID)
		}
		items, err := s.services.Repos.Items.List(ctx, feed.ID, 5, 0)
		if err != nil {
			return publicFeedResponse{}, err
		}
		count, err := s.services.Repos.Items.CountForFeed(ctx, feed.ID)
		if err != nil {
			return publicFeedResponse{}, err
		}
		itemCount = count
		latestItems = make([]publicLatestItem, 0, len(items))
		for _, it := range items {
			latestItems = append(latestItems, formatLatestItem(it.ID, it.Title, it.Link, it.Summary, it.Content, it.PublishedAt))
		}
	}

	title := feed.Title
	if title == "" {
		title = "未命名订阅"
	}
	status := "ok"
	if feed.LastError != nil && *feed.LastError != "" {
		status = "error"
	} else if feed.LastFetchedAt == nil {
		status = "pending"
	}
	keywords := feed.Keywords
	if keywords == nil {
		keywords = []string{}
	}
	excludeKeywords := feed.ExcludeKeywords
	if excludeKeywords == nil {
		excludeKeywords = []string{}
	}
	intervalMinutes := int(math.Round(float64(feed.IntervalSeconds) / 60.0))
	if intervalMinutes < 1 {
		intervalMinutes = 1
	}

	return publicFeedResponse{
		ID:                feed.ID,
		Title:             title,
		URL:               feed.URL,
		SiteURL:           feed.SiteURL,
		Category:          feed.Category,
		Enabled:           feed.Enabled,
		Keywords:          keywords,
		ExcludeKeywords:   excludeKeywords,
		NotificationLimit: feed.NotificationLimit,
		IntervalMinutes:   intervalMinutes,
		CustomInterval:    feed.CustomInterval,
		ChannelIDs:        channelIDs,
		Status:            status,
		LastError:         feed.LastError,
		LastFetchedAt:     formatISOPtr(feed.LastFetchedAt),
		ItemCount:         itemCount,
		LatestItems:       latestItems,
		CreatedAt:         formatISO(feed.CreatedAt),
	}, nil
}

func formatLatestItem(id, title string, link, summary, content *string, publishedAt *int64) publicLatestItem {
	linkStr := ""
	if link != nil {
		linkStr = *link
	}
	rawSummary := ""
	if summary != nil {
		rawSummary = *summary
	} else if content != nil {
		rawSummary = *content
	}
	cleanSummary := truncateRunesAPI(apiHTMLTagRe.ReplaceAllString(rawSummary, " "), 280)
	return publicLatestItem{
		ID:          id,
		Title:       title,
		Link:        linkStr,
		Summary:     cleanSummary,
		PublishedAt: formatISOPtr(publishedAt),
	}
}

func (s *server) buildPublicChannel(ctx context.Context, ch db.Channel, stats *db.ChannelStats) (map[string]any, error) {
	targetPreview := "凭据待恢复"
	var (
		hasTGOptions  bool
		tgThreadID    *int64
		tgParseMode   *string
		tgDisablePrev bool
	)

	if plaintext, err := s.services.Secrets.Decrypt(ch.EncryptedConfig, ch.ID); err == nil {
		if cfg, err := notifier.ValidateConfigJSON(ch.Type, []byte(plaintext)); err == nil {
			switch c := cfg.(type) {
			case notifier.TelegramConfig:
				targetPreview = c.ChatID
				hasTGOptions = true
				tgThreadID = c.ThreadID
				tgParseMode = c.ParseMode
				if c.DisablePreview != nil {
					tgDisablePrev = *c.DisablePreview
				}
			case notifier.ServerchanConfig:
				targetPreview = "SendKey ••••"
			}
		}
	}

	var st db.ChannelStats
	if stats != nil {
		st = *stats
	} else {
		var err error
		st, err = s.services.Repos.Channels.Stats(ctx, ch.ID)
		if err != nil {
			return nil, err
		}
	}

	resp := map[string]any{
		"id":             ch.ID,
		"name":           ch.Name,
		"type":           ch.Type,
		"targetPreview":  targetPreview,
		"hasToken":       true,
		"enabled":        ch.Enabled,
		"deliveredCount": st.DeliveredCount,
		"lastDeliveryAt": formatISOPtr(st.LastDeliveryAt),
		"createdAt":      formatISO(ch.CreatedAt),
	}
	if ch.Type == notifier.ChannelTypeTelegram {
		if hasTGOptions {
			resp["threadId"] = tgThreadID
			resp["parseMode"] = tgParseMode
			resp["disablePreview"] = tgDisablePrev
		} else {
			resp["threadId"] = nil
			resp["parseMode"] = nil
			resp["disablePreview"] = false
		}
	}
	return resp, nil
}

// --- Resource Handlers ---

func (s *server) handleStats(w http.ResponseWriter, r *http.Request) {
	nowMs := s.now()
	utcNow := time.UnixMilli(nowMs).UTC()
	dayStart := time.Date(utcNow.Year(), utcNow.Month(), utcNow.Day(), 0, 0, 0, 0, time.UTC).UnixMilli()

	q := r.URL.Query()
	start := dayStart
	end := dayStart + 86_400_000
	if q.Has("start") {
		v, err := strconv.ParseInt(q.Get("start"), 10, 64)
		if err != nil {
			writeAPIError(w, errInvalidInput())
			return
		}
		start = v
	}
	if q.Has("end") {
		v, err := strconv.ParseInt(q.Get("end"), 10, 64)
		if err != nil {
			writeAPIError(w, errInvalidInput())
			return
		}
		end = v
	}
	if start < 0 || start > maxSafeInt || end > maxSafeInt || end <= start || end-start > 90_000_000 {
		writeAPIError(w, errInvalidInput())
		return
	}
	sentToday, err := s.services.Repos.Stats(r.Context(), start, end)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"sentToday": sentToday})
}

func (s *server) handleListLogs(w http.ResponseWriter, r *http.Request) {
	rows, err := s.services.Repos.Logs.List(r.Context())
	if err != nil {
		writeAPIError(w, err)
		return
	}
	type logJSON struct {
		ID          string  `json:"id"`
		At          string  `json:"at"`
		FeedTitle   string  `json:"feedTitle"`
		ChannelID   string  `json:"channelId"`
		ChannelName string  `json:"channelName"`
		ChannelType string  `json:"channelType"`
		ItemTitle   string  `json:"itemTitle"`
		ItemLink    string  `json:"itemLink"`
		OK          bool    `json:"ok"`
		Retryable   bool    `json:"retryable"`
		Error       *string `json:"error"`
	}
	out := make([]logJSON, 0, len(rows))
	for _, row := range rows {
		link := ""
		if row.ItemLink != nil {
			link = *row.ItemLink
		}
		out = append(out, logJSON{
			ID:          row.ID,
			At:          formatISO(row.At),
			FeedTitle:   row.FeedTitle,
			ChannelID:   row.ChannelID,
			ChannelName: row.ChannelName,
			ChannelType: row.ChannelType,
			ItemTitle:   row.ItemTitle,
			ItemLink:    link,
			OK:          row.OK,
			Retryable:   row.Retryable,
			Error:       row.Error,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) handleClearLogs(w http.ResponseWriter, r *http.Request) {
	if err := s.services.Repos.Logs.Clear(r.Context()); err != nil {
		writeAPIError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleRetryLog(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	delivery, err := s.services.Repos.Deliveries.Get(r.Context(), id)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	if delivery == nil {
		writeAPIError(w, errNotFound())
		return
	}
	if delivery.Status != db.DeliveryStatusFailed || delivery.ItemID == nil {
		writeAPIError(w, &APIError{Status: http.StatusConflict, Code: "DELIVERY_NOT_RETRYABLE", Message: "仅支持重试失败的文章推送"})
		return
	}
	retried, err := core.RetryDelivery(r.Context(), s.notificationServices(), id)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	if !retried {
		writeAPIError(w, &APIError{Status: http.StatusConflict, Code: "DELIVERY_NOT_RETRYABLE", Message: "仅支持重试失败的文章推送"})
		return
	}
	s.notifyWorkers()
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "id": id})
}

func (s *server) handleListFeeds(w http.ResponseWriter, r *http.Request) {
	rows, err := s.services.Repos.Dashboard.Feeds(r.Context())
	if err != nil {
		writeAPIError(w, err)
		return
	}
	out := make([]publicFeedResponse, 0, len(rows))
	for i := range rows {
		pf, err := s.buildPublicFeed(r.Context(), rows[i].Feed, &rows[i])
		if err != nil {
			writeAPIError(w, err)
			return
		}
		out = append(out, pf)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) handleExportOPML(w http.ResponseWriter, r *http.Request) {
	feeds, err := s.allFeeds(r.Context())
	if err != nil {
		writeAPIError(w, err)
		return
	}
	inputs := make([]core.OpmlFeedInput, 0, len(feeds))
	for _, f := range feeds {
		inputs = append(inputs, core.OpmlFeedInput{
			URL:      f.URL,
			Title:    f.Title,
			Category: f.Category,
			SiteURL:  f.SiteURL,
		})
	}
	xmlText := core.ExportOPML(inputs, time.UnixMilli(s.now()).UTC())
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="pushrss-feeds.opml"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(xmlText))
}

func (s *server) handleImportOPML(w http.ResponseWriter, r *http.Request) {
	body, err := readJSONBody(r, []string{"xml", "channelIds"}, opmlMaxBodyBytes)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	rawXML, ok := body["xml"].(string)
	if !ok || strings.TrimSpace(rawXML) == "" {
		writeAPIError(w, errInvalidInput())
		return
	}
	var channelIDs []string
	if rawCh, exists := body["channelIds"]; exists {
		channelIDs, err = s.validChannelIDs(r.Context(), rawCh)
		if err != nil {
			writeAPIError(w, err)
			return
		}
	}
	entries, err := core.ParseOPML(rawXML)
	if err != nil {
		writeAPIError(w, &APIError{Status: http.StatusBadRequest, Code: "INVALID_OPML", Message: "请提供有效的 OPML 文件内容"})
		return
	}
	existingFeeds, err := s.allFeeds(r.Context())
	if err != nil {
		writeAPIError(w, err)
		return
	}
	existing := make(map[string]struct{}, len(existingFeeds))
	for _, f := range existingFeeds {
		existing[f.URL] = struct{}{}
	}

	type failedEntry struct {
		URL    string `json:"url"`
		Reason string `json:"reason"`
	}
	imported := 0
	skipped := 0
	failed := make([]failedEntry, 0)
	intervalSec := s.fetchIntervalSeconds()

	for _, entry := range entries {
		checkedURL, err := parseCheckedFeedURL(entry.URL)
		if err != nil {
			reason := "订阅地址无效"
			var apiErr *APIError
			if errors.As(err, &apiErr) {
				reason = apiErr.Message
			}
			failed = append(failed, failedEntry{URL: entry.URL, Reason: reason})
			continue
		}
		if _, dup := existing[checkedURL]; dup {
			skipped++
			continue
		}
		ts := s.now()
		cat := truncateRunesAPI(entry.Category, 500)
		if cat == "" {
			cat = "未分类"
		}
		feed, err := s.services.Repos.Feeds.Save(r.Context(), db.Feed{
			ID:                db.NewUUID(),
			URL:               checkedURL,
			Title:             truncateRunesAPI(entry.Title, 500),
			Category:          cat,
			Keywords:          []string{},
			ExcludeKeywords:   []string{},
			NotificationLimit: 10,
			Enabled:           false,
			IntervalSeconds:   intervalSec,
			CustomInterval:    false,
			NextFetchAt:       ts + int64(intervalSec)*1000,
			CreatedAt:         ts,
			UpdatedAt:         ts,
		})
		if err != nil {
			if db.IsUniqueError(err) {
				existing[checkedURL] = struct{}{}
				skipped++
			} else {
				failed = append(failed, failedEntry{URL: checkedURL, Reason: "保存订阅源失败"})
			}
			continue
		}

		initErr := func() error {
			if err := s.syncBindings(r.Context(), feed.ID, channelIDs); err != nil {
				return err
			}
			enabled := true
			upd := s.now()
			if _, err := s.services.Repos.Feeds.Edit(r.Context(), feed.ID, db.FeedEditPatch{
				Enabled:   &enabled,
				UpdatedAt: &upd,
			}); err != nil {
				return err
			}
			enqAt := s.now()
			return s.services.Queue.Enqueue(r.Context(), db.Job{Type: db.JobTypeFetchFeed, FeedID: feed.ID}, &enqAt)
		}()
		if initErr != nil {
			_ = s.services.Repos.Feeds.Remove(r.Context(), feed.ID)
			failed = append(failed, failedEntry{URL: checkedURL, Reason: "初始化订阅源失败"})
			continue
		}
		existing[checkedURL] = struct{}{}
		imported++
	}

	if imported > 0 {
		s.notifyWorkers()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"imported": imported,
		"skipped":  skipped,
		"failed":   failed,
	})
}

func (s *server) handlePreviewFeed(w http.ResponseWriter, r *http.Request) {
	body, err := readJSONBody(r, []string{"url"}, defaultMaxBodyBytes)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	checkedURL, err := parseCheckedFeedURL(body["url"])
	if err != nil {
		writeAPIError(w, err)
		return
	}
	preview, err := core.PreviewFeed(r.Context(), checkedURL, core.FetchOptions{
		Client: s.services.HTTPClient,
		Now:    s.now,
	})
	if err != nil {
		msg := "订阅源检测失败，请检查地址与 Feed 格式"
		var fe *core.FeedError
		if errors.As(err, &fe) {
			msg = fe.Message
		}
		writeAPIError(w, &APIError{Status: http.StatusUnprocessableEntity, Code: "FEED_PREVIEW_FAILED", Message: msg})
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *server) handleCreateFeed(w http.ResponseWriter, r *http.Request) {
	body, err := readJSONBody(r, []string{
		"url", "title", "category", "keywords", "excludeKeywords",
		"notificationLimit", "intervalMinutes", "channelIds",
	}, defaultMaxBodyBytes)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	checkedURL, err := parseCheckedFeedURL(body["url"])
	if err != nil {
		writeAPIError(w, err)
		return
	}
	var channelIDs []string
	if rawCh, exists := body["channelIds"]; exists {
		channelIDs, err = s.validChannelIDs(r.Context(), rawCh)
		if err != nil {
			writeAPIError(w, err)
			return
		}
	}
	title := ""
	if rawTitle, exists := body["title"]; exists {
		title, err = optTitle(rawTitle)
		if err != nil {
			writeAPIError(w, err)
			return
		}
	}
	category := "未分类"
	if rawCat, exists := body["category"]; exists {
		c, err := optTitle(rawCat)
		if err != nil {
			writeAPIError(w, err)
			return
		}
		if c != "" {
			category = c
		}
	}
	kws := []string{}
	if rawKw, exists := body["keywords"]; exists {
		kws, err = parseKeywords(rawKw)
		if err != nil {
			writeAPIError(w, err)
			return
		}
	}
	exKws := []string{}
	if rawEx, exists := body["excludeKeywords"]; exists {
		exKws, err = parseKeywords(rawEx)
		if err != nil {
			writeAPIError(w, err)
			return
		}
	}
	limit := 10
	if rawLim, exists := body["notificationLimit"]; exists {
		limit, err = parseNotificationLimit(rawLim)
		if err != nil {
			writeAPIError(w, err)
			return
		}
	}
	var customMinutes *int
	if rawInt, exists := body["intervalMinutes"]; exists {
		customMinutes, err = parseIntervalMinutes(rawInt)
		if err != nil {
			writeAPIError(w, err)
			return
		}
	}
	intervalSec := s.fetchIntervalSeconds()
	customInterval := false
	if customMinutes != nil {
		intervalSec = *customMinutes * 60
		customInterval = true
	}

	ts := s.now()
	feed, err := s.services.Repos.Feeds.Save(r.Context(), db.Feed{
		ID:                db.NewUUID(),
		URL:               checkedURL,
		Title:             title,
		Category:          category,
		Keywords:          kws,
		ExcludeKeywords:   exKws,
		NotificationLimit: limit,
		Enabled:           false,
		IntervalSeconds:   intervalSec,
		CustomInterval:    customInterval,
		NextFetchAt:       ts + int64(intervalSec)*1000,
		CreatedAt:         ts,
		UpdatedAt:         ts,
	})
	if err != nil {
		writeAPIError(w, err)
		return
	}

	if err := func() error {
		if err := s.syncBindings(r.Context(), feed.ID, channelIDs); err != nil {
			return err
		}
		enabled := true
		upd := s.now()
		_, err := s.services.Repos.Feeds.Edit(r.Context(), feed.ID, db.FeedEditPatch{
			Enabled:   &enabled,
			UpdatedAt: &upd,
		})
		return err
	}(); err != nil {
		_ = s.services.Repos.Feeds.Remove(r.Context(), feed.ID)
		writeAPIError(w, err)
		return
	}

	_, _ = core.FetchFeed(r.Context(), s.services.Repos, feed.ID, core.FetchOptions{
		Client: s.services.HTTPClient,
		Now:    s.now,
	})
	fresh, err := s.services.Repos.Feeds.Get(r.Context(), feed.ID)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	if fresh == nil {
		writeAPIError(w, errNotFound())
		return
	}
	resp, err := s.buildPublicFeed(r.Context(), *fresh, nil)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (s *server) handleUpdateFeed(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	old, err := s.services.Repos.Feeds.Get(r.Context(), id)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	if old == nil {
		writeAPIError(w, errNotFound())
		return
	}

	body, err := readJSONBody(r, []string{
		"url", "title", "category", "keywords", "excludeKeywords",
		"notificationLimit", "intervalMinutes", "channelIds", "enabled",
	}, defaultMaxBodyBytes)
	if err != nil {
		writeAPIError(w, err)
		return
	}

	upd := s.now()
	patch := db.FeedEditPatch{
		Title:             &old.Title,
		Category:          &old.Category,
		Keywords:          &old.Keywords,
		ExcludeKeywords:   &old.ExcludeKeywords,
		NotificationLimit: &old.NotificationLimit,
		Enabled:           &old.Enabled,
		UpdatedAt:         &upd,
	}

	if rawURL, exists := body["url"]; exists {
		checkedURL, err := parseCheckedFeedURL(rawURL)
		if err != nil {
			writeAPIError(w, err)
			return
		}
		patch.URL = &checkedURL
	}
	if rawTitle, exists := body["title"]; exists {
		t, err := reqString(rawTitle, 500)
		if err != nil {
			writeAPIError(w, err)
			return
		}
		patch.Title = &t
	}
	if rawCat, exists := body["category"]; exists {
		c, err := optTitle(rawCat)
		if err != nil {
			writeAPIError(w, err)
			return
		}
		if c == "" {
			c = "未分类"
		}
		patch.Category = &c
	}
	if rawKw, exists := body["keywords"]; exists {
		kws, err := parseKeywords(rawKw)
		if err != nil {
			writeAPIError(w, err)
			return
		}
		patch.Keywords = &kws
	}
	if rawEx, exists := body["excludeKeywords"]; exists {
		exKws, err := parseKeywords(rawEx)
		if err != nil {
			writeAPIError(w, err)
			return
		}
		patch.ExcludeKeywords = &exKws
	}
	if rawLim, exists := body["notificationLimit"]; exists {
		lim, err := parseNotificationLimit(rawLim)
		if err != nil {
			writeAPIError(w, err)
			return
		}
		patch.NotificationLimit = &lim
	}
	if rawEnabled, exists := body["enabled"]; exists {
		en, err := reqBool(rawEnabled)
		if err != nil {
			writeAPIError(w, err)
			return
		}
		patch.Enabled = &en
	}
	if rawInt, exists := body["intervalMinutes"]; exists {
		nextInt, err := parseIntervalMinutes(rawInt)
		if err != nil {
			writeAPIError(w, err)
			return
		}
		nextSec := s.fetchIntervalSeconds()
		custom := false
		if nextInt != nil {
			nextSec = *nextInt * 60
			custom = true
		}
		nextFetchAt := old.NextFetchAt + int64(nextSec-old.IntervalSeconds)*1000
		patch.IntervalSeconds = &nextSec
		patch.CustomInterval = &custom
		patch.NextFetchAt = &nextFetchAt
	}

	if rawCh, exists := body["channelIds"]; exists {
		ids, err := s.validChannelIDs(r.Context(), rawCh)
		if err != nil {
			writeAPIError(w, err)
			return
		}
		if err := s.syncBindings(r.Context(), id, ids); err != nil {
			writeAPIError(w, err)
			return
		}
	}

	updated, err := s.services.Repos.Feeds.Edit(r.Context(), id, patch)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	if updated == nil {
		writeAPIError(w, errNotFound())
		return
	}
	resp, err := s.buildPublicFeed(r.Context(), *updated, nil)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *server) handleDeleteFeed(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	existing, err := s.services.Repos.Feeds.Get(r.Context(), id)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	if existing == nil {
		writeAPIError(w, errNotFound())
		return
	}
	if err := s.services.Repos.Feeds.Remove(r.Context(), id); err != nil {
		writeAPIError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type refreshFeedResult struct {
	FeedID    string `json:"feedId"`
	OK        bool   `json:"ok"`
	Accepted  bool   `json:"accepted"`
	NewItems  int    `json:"newItems"`
	Delivered int    `json:"delivered"`
	Failed    int    `json:"failed"`
}

func (s *server) enqueueFeedRefresh(ctx context.Context, feed db.Feed) (refreshFeedResult, error) {
	if !feed.Enabled {
		return refreshFeedResult{}, &APIError{Status: http.StatusConflict, Code: "FEED_DISABLED", Message: "请先启用订阅源"}
	}
	ts := s.now()
	if err := s.services.Queue.Enqueue(ctx, db.Job{Type: db.JobTypeFetchFeed, FeedID: feed.ID}, &ts); err != nil {
		return refreshFeedResult{}, err
	}
	return refreshFeedResult{
		FeedID:   feed.ID,
		OK:       true,
		Accepted: true,
	}, nil
}

func (s *server) handleRefreshFeed(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	feed, err := s.services.Repos.Feeds.Get(r.Context(), id)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	if feed == nil {
		writeAPIError(w, errNotFound())
		return
	}
	res, err := s.enqueueFeedRefresh(r.Context(), *feed)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	s.notifyWorkers()
	writeJSON(w, http.StatusAccepted, res)
}

func (s *server) handleRefreshAllFeeds(w http.ResponseWriter, r *http.Request) {
	feeds, err := s.allFeeds(r.Context())
	if err != nil {
		writeAPIError(w, err)
		return
	}
	results := make([]refreshFeedResult, 0)
	for _, feed := range feeds {
		if !feed.Enabled {
			continue
		}
		res, err := s.enqueueFeedRefresh(r.Context(), feed)
		if err != nil {
			writeAPIError(w, err)
			return
		}
		results = append(results, res)
	}
	if len(results) > 0 {
		s.notifyWorkers()
	}
	writeJSON(w, http.StatusAccepted, results)
}

func (s *server) handleListChannels(w http.ResponseWriter, r *http.Request) {
	rows, err := s.services.Repos.Dashboard.Channels(r.Context())
	if err != nil {
		writeAPIError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(rows))
	for i := range rows {
		st := rows[i].ChannelStats
		pc, err := s.buildPublicChannel(r.Context(), rows[i].Channel, &st)
		if err != nil {
			writeAPIError(w, err)
			return
		}
		out = append(out, pc)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) handleCreateChannel(w http.ResponseWriter, r *http.Request) {
	body, err := readJSONBody(r, []string{
		"type", "name", "target", "token", "threadId", "parseMode", "disablePreview",
	}, defaultMaxBodyBytes)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	channelType, ok := body["type"].(string)
	if !ok || !notifier.IsValidChannelType(channelType) {
		writeAPIError(w, errInvalidInput())
		return
	}
	name, err := reqString(body["name"], 500)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	cfg, err := parseChannelConfig(channelType, body, nil)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	cfgJSON, err := json.Marshal(cfg)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	id := db.NewUUID()
	encrypted, err := s.services.Secrets.Encrypt(string(cfgJSON), id)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	ts := s.now()
	ch, err := s.services.Repos.Channels.Save(r.Context(), db.Channel{
		ID:              id,
		Name:            name,
		Type:            channelType,
		EncryptedConfig: encrypted,
		Enabled:         true,
		CreatedAt:       ts,
		UpdatedAt:       ts,
	})
	if err != nil {
		writeAPIError(w, err)
		return
	}
	pc, err := s.buildPublicChannel(r.Context(), ch, nil)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, pc)
}

func (s *server) handleUpdateChannel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	old, err := s.services.Repos.Channels.Get(r.Context(), id)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	if old == nil {
		writeAPIError(w, errNotFound())
		return
	}

	body, err := readJSONBody(r, []string{
		"name", "enabled", "type", "target", "token", "threadId", "parseMode", "disablePreview",
	}, defaultMaxBodyBytes)
	if err != nil {
		writeAPIError(w, err)
		return
	}

	channelType := old.Type
	if rawType, exists := body["type"]; exists {
		t, ok := rawType.(string)
		if !ok || !notifier.IsValidChannelType(t) {
			writeAPIError(w, errInvalidInput())
			return
		}
		channelType = t
	}

	name := old.Name
	if rawName, exists := body["name"]; exists {
		name, err = reqString(rawName, 500)
		if err != nil {
			writeAPIError(w, err)
			return
		}
	}

	enabled := old.Enabled
	if rawEnabled, exists := body["enabled"]; exists {
		enabled, err = reqBool(rawEnabled)
		if err != nil {
			writeAPIError(w, err)
			return
		}
	}

	encryptedConfig := old.EncryptedConfig
	_, hasTarget := body["target"]
	_, hasToken := body["token"]
	_, hasThread := body["threadId"]
	_, hasParseMode := body["parseMode"]
	_, hasDisable := body["disablePreview"]
	if channelType != old.Type || hasTarget || hasToken || hasThread || hasParseMode || hasDisable {
		var previous any
		if channelType == old.Type {
			if pt, err := s.services.Secrets.Decrypt(old.EncryptedConfig, old.ID); err == nil {
				if prevCfg, err := notifier.ValidateConfigJSON(old.Type, []byte(pt)); err == nil {
					previous = prevCfg
				}
			}
		}
		cfg, err := parseChannelConfig(channelType, body, previous)
		if err != nil {
			writeAPIError(w, err)
			return
		}
		cfgJSON, err := json.Marshal(cfg)
		if err != nil {
			writeAPIError(w, err)
			return
		}
		encryptedConfig, err = s.services.Secrets.Encrypt(string(cfgJSON), old.ID)
		if err != nil {
			writeAPIError(w, err)
			return
		}
	}

	saved, err := s.services.Repos.Channels.Save(r.Context(), db.Channel{
		ID:              old.ID,
		Name:            name,
		Type:            channelType,
		EncryptedConfig: encryptedConfig,
		Enabled:         enabled,
		CreatedAt:       old.CreatedAt,
		UpdatedAt:       s.now(),
	})
	if err != nil {
		writeAPIError(w, err)
		return
	}
	pc, err := s.buildPublicChannel(r.Context(), saved, nil)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pc)
}

func (s *server) handleDeleteChannel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	existing, err := s.services.Repos.Channels.Get(r.Context(), id)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	if existing == nil {
		writeAPIError(w, errNotFound())
		return
	}
	if err := s.services.Repos.Channels.Remove(r.Context(), id); err != nil {
		writeAPIError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleTestChannel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	existing, err := s.services.Repos.Channels.Get(r.Context(), id)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	if existing == nil {
		writeAPIError(w, errNotFound())
		return
	}
	res, err := core.TestChannelAndRecord(r.Context(), s.notificationServices(), id)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	if !res.OK {
		writeAPIError(w, &APIError{Status: http.StatusBadGateway, Code: "NOTIFICATION_FAILED", Message: res.Error})
		return
	}
	writeJSON(w, http.StatusOK, res)
}
