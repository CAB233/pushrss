package db_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"pushrss/internal/db"
)

func openTestDB(t *testing.T, path string) *db.DB {
	t.Helper()
	d, err := db.Open(path)
	if err != nil {
		t.Fatalf("Open(%q): %v", path, err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if err := d.Migrate(t.Context()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return d
}

func TestMigrationsIdempotentAndExistingDBCompatible(t *testing.T) {
	ctx := t.Context()
	d := openTestDB(t, ":memory:")

	// Re-running Migrate must be idempotent.
	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("second Migrate failed: %v", err)
	}

	var count int
	if err := d.SQLDB().QueryRowContext(ctx, "SELECT count(*) FROM pushrss_migrations").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 4 {
		t.Fatalf("expected 4 applied migrations, got %d", count)
	}

	// Verify existing repository pushrss.db (if present) opens and migrates cleanly without altering data.
	repoDB := filepath.Join("..", "..", "pushrss.db")
	if info, err := os.Stat(repoDB); err == nil && info.Mode().IsRegular() {
		raw, err := os.ReadFile(repoDB)
		if err != nil {
			t.Fatal(err)
		}
		copyPath := filepath.Join(t.TempDir(), "existing.db")
		if err := os.WriteFile(copyPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		existing := openTestDB(t, copyPath)
		repos := db.NewRepositories(existing)
		if _, err := repos.Dashboard.Feeds(ctx); err != nil {
			t.Fatalf("Dashboard.Feeds on existing DB failed: %v", err)
		}
		if _, err := repos.Dashboard.Channels(ctx); err != nil {
			t.Fatalf("Dashboard.Channels on existing DB failed: %v", err)
		}
		if _, err := repos.Logs.List(ctx); err != nil {
			t.Fatalf("Logs.List on existing DB failed: %v", err)
		}
	}
}

func TestRepositoriesContract(t *testing.T) {
	ctx := t.Context()
	d := openTestDB(t, ":memory:")
	r := db.NewRepositories(d)

	prefix := db.NewUUID()
	f, g, h := prefix+"f", prefix+"g", prefix+"h"
	c, ch2, itemID := prefix+"c", prefix+"d", prefix+"i"

	for _, id := range []string{f, g} {
		saved, err := r.Feeds.Save(ctx, db.Feed{
			ID:                id,
			URL:               "https://example.com/" + id,
			Title:             "中文 ' 标题",
			NotificationLimit: 10,
			Enabled:           true,
			IntervalSeconds:   1800,
			NextFetchAt:       0,
			CreatedAt:         1,
			UpdatedAt:         1,
		})
		if err != nil {
			t.Fatalf("Feeds.Save(%s): %v", id, err)
		}
		if saved.Category != "未分类" {
			t.Fatalf("expected default category, got %q", saved.Category)
		}
	}

	gotF, err := r.Feeds.Get(ctx, f)
	if err != nil || gotF == nil || gotF.IntervalSeconds != 1800 {
		t.Fatalf("unexpected feed f: %+v, err=%v", gotF, err)
	}

	// Upsert keeps original created_at.
	if _, err := r.Feeds.Save(ctx, db.Feed{
		ID:                f,
		URL:               "https://example.com/" + f,
		Title:             "更新",
		NotificationLimit: 10,
		Enabled:           true,
		IntervalSeconds:   1800,
		NextFetchAt:       0,
		CreatedAt:         9,
		UpdatedAt:         2,
	}); err != nil {
		t.Fatal(err)
	}
	gotF, _ = r.Feeds.Get(ctx, f)
	if gotF.CreatedAt != 1 || gotF.Title != "更新" {
		t.Fatalf("expected created_at=1 preserved, got %+v", gotF)
	}

	if _, err := r.Feeds.Save(ctx, db.Feed{
		ID:                h,
		URL:               "https://example.com/" + h,
		Title:             "待抓取",
		NotificationLimit: 10,
		Enabled:           true,
		IntervalSeconds:   1800,
		NextFetchAt:       0,
		CreatedAt:         1,
		UpdatedAt:         1,
	}); err != nil {
		t.Fatal(err)
	}

	if err := r.Feeds.UpdateFetch(ctx, f, db.FeedFetchPatch{
		LastFetchedAt: db.Some(new(int64(10))),
		LastError:     db.Some[*string](nil),
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.Feeds.UpdateFetch(ctx, g, db.FeedFetchPatch{
		LastError: db.Some(new("抓取失败")),
	}, nil); err != nil {
		t.Fatal(err)
	}

	// Pagination checks.
	if _, err := r.Feeds.List(ctx, 0, 0); !errors.Is(err, db.ErrInvalidPagination) {
		t.Fatalf("expected ErrInvalidPagination, got %v", err)
	}
	if _, err := r.Feeds.List(ctx, 501, 0); !errors.Is(err, db.ErrInvalidPagination) {
		t.Fatalf("expected ErrInvalidPagination for limit 501, got %v", err)
	}
	page1, err := r.Feeds.List(ctx, 2, 0)
	if err != nil || len(page1) != 2 || page1[0].ID != f || page1[1].ID != g {
		t.Fatalf("unexpected page1: %+v, err=%v", page1, err)
	}
	page2, err := r.Feeds.List(ctx, 1, 2)
	if err != nil || len(page2) != 1 || page2[0].ID != h {
		t.Fatalf("unexpected page2: %+v, err=%v", page2, err)
	}

	if err := r.Feeds.Remove(ctx, h); err != nil {
		t.Fatal(err)
	}
	due, err := r.Feeds.Due(ctx, 1, 50)
	if err != nil || len(due) != 2 {
		t.Fatalf("expected 2 due feeds, got %d, err=%v", len(due), err)
	}

	// CHECK constraint rejection for intervalSeconds = 0.
	if _, err := r.Feeds.Save(ctx, db.Feed{
		ID:                prefix + "bad",
		URL:               "bad",
		Title:             "错误",
		NotificationLimit: 10,
		Enabled:           true,
		IntervalSeconds:   0,
		NextFetchAt:       0,
		CreatedAt:         1,
		UpdatedAt:         1,
	}); err == nil {
		t.Fatal("expected CHECK constraint failure for interval_seconds=0")
	}

	// Duplicate feed URL triggers IsUniqueError.
	if _, err := r.Feeds.Save(ctx, db.Feed{
		ID:                prefix + "dupurl",
		URL:               "https://example.com/" + f,
		Title:             "重复地址",
		NotificationLimit: 10,
		Enabled:           true,
		IntervalSeconds:   1800,
		NextFetchAt:       0,
		CreatedAt:         1,
		UpdatedAt:         1,
	}); !db.IsUniqueError(err) {
		t.Fatalf("expected IsUniqueError, got %v", err)
	}

	// Channels & Subscriptions.
	for _, id := range []string{c, ch2} {
		if _, err := r.Channels.Save(ctx, db.Channel{
			ID:              id,
			Name:            id,
			Type:            "telegram",
			EncryptedConfig: "v1.test",
			Enabled:         true,
			CreatedAt:       1,
			UpdatedAt:       1,
		}); err != nil {
			t.Fatal(err)
		}
		if err := r.Subscriptions.Add(ctx, db.Subscription{FeedID: f, ChannelID: id}); err != nil {
			t.Fatal(err)
		}
	}
	// Duplicate subscription is ignored.
	if err := r.Subscriptions.Add(ctx, db.Subscription{FeedID: f, ChannelID: c}); err != nil {
		t.Fatal(err)
	}
	chList, err := r.Subscriptions.ChannelsForFeed(ctx, f)
	if err != nil || len(chList) != 2 {
		t.Fatalf("expected 2 channels for feed, got %d, err=%v", len(chList), err)
	}

	// Items insert, dedup, outbox trigger, and FK check.
	inserted, err := r.Items.Insert(ctx, db.FeedItem{
		ID:          itemID,
		FeedID:      f,
		Fingerprint: "same",
		Title:       "文章",
		Notify:      true,
		CreatedAt:   1,
	}, nil)
	if err != nil || inserted == nil || inserted.ID != itemID {
		t.Fatalf("expected inserted item, got %+v, err=%v", inserted, err)
	}
	// Trigger must have inserted into notification_outbox for notify=1.
	var outboxID string
	if err := d.SQLDB().QueryRowContext(ctx, "SELECT item_id FROM notification_outbox WHERE item_id = ?", itemID).Scan(&outboxID); err != nil {
		t.Fatalf("expected outbox row for notify=1 item: %v", err)
	}

	// Duplicate fingerprint in same feed returns (nil, nil).
	dup, err := r.Items.Insert(ctx, db.FeedItem{
		ID:          prefix + "dup",
		FeedID:      f,
		Fingerprint: "same",
		Title:       "文章",
		Notify:      true,
		CreatedAt:   1,
	}, nil)
	if err != nil || dup != nil {
		t.Fatalf("expected nil on duplicate fingerprint, got %+v, err=%v", dup, err)
	}

	// Same fingerprint in another feed succeeds; notify=false does not trigger outbox.
	otherItem, err := r.Items.Insert(ctx, db.FeedItem{
		ID:          prefix + "other",
		FeedID:      g,
		Fingerprint: "same",
		Title:       "文章",
		Notify:      false,
		CreatedAt:   1,
	}, nil)
	if err != nil || otherItem == nil || otherItem.FeedID != g {
		t.Fatalf("expected item in feed g, got %+v, err=%v", otherItem, err)
	}
	var otherOutboxCount int
	if err := d.SQLDB().QueryRowContext(ctx, "SELECT count(*) FROM notification_outbox WHERE item_id = ?", otherItem.ID).Scan(&otherOutboxCount); err != nil {
		t.Fatal(err)
	}
	if otherOutboxCount != 0 {
		t.Fatalf("expected no outbox row for notify=false item")
	}

	// Orphan item violates FK.
	if _, err := r.Items.Insert(ctx, db.FeedItem{
		ID:          prefix + "orphan",
		FeedID:      "missing",
		Fingerprint: "x",
		Title:       "文章",
		CreatedAt:   1,
	}, nil); err == nil {
		t.Fatal("expected foreign key failure for missing feed")
	}

	// Deliveries insert, dedup, update, channel test, logs, dashboard, stats.
	for _, cid := range []string{c, ch2} {
		if _, err := r.Deliveries.Insert(ctx, db.Delivery{
			ID:        prefix + "delivery" + cid,
			ItemID:    &itemID,
			ChannelID: cid,
			CreatedAt: 1,
			UpdatedAt: 1,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if dupDel, err := r.Deliveries.Insert(ctx, db.Delivery{
		ID:        prefix + "dupDelivery",
		ItemID:    &itemID,
		ChannelID: c,
		CreatedAt: 1,
		UpdatedAt: 1,
	}); err != nil || dupDel != nil {
		t.Fatalf("expected nil on duplicate delivery, got %+v, err=%v", dupDel, err)
	}

	if err := r.Deliveries.Update(ctx, prefix+"delivery"+c, db.DeliveryUpdatePatch{
		Status:    db.Some(db.DeliveryStatusSent),
		Attempts:  db.Some(1),
		SentAt:    db.Some(new(int64(100))),
		UpdatedAt: db.Some(int64(100)),
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.Channels.RecordTest(ctx, c, 150, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.Channels.RecordTest(ctx, ch2, 160, new("测试失败")); err != nil {
		t.Fatal(err)
	}

	sentToday, err := r.Stats(ctx, 50, 200)
	if err != nil || sentToday != 2 {
		t.Fatalf("expected sentToday=2 (1 delivery + 1 test), got %d, err=%v", sentToday, err)
	}

	logs, err := r.Logs.List(ctx)
	if err != nil || len(logs) != 3 {
		t.Fatalf("expected 3 logs, got %d, err=%v", len(logs), err)
	}
	// Latest log is ch2 failed test (not retryable because item_id IS NULL).
	if logs[0].OK || logs[0].Retryable || logs[0].FeedTitle != "渠道测试" {
		t.Fatalf("unexpected first log: %+v", logs[0])
	}

	// Clearing logs hides them from Logs.List while preserving Stats.
	if err := r.Logs.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	logsAfterClear, err := r.Logs.List(ctx)
	if err != nil || len(logsAfterClear) != 0 {
		t.Fatalf("expected 0 visible logs after clear, got %d", len(logsAfterClear))
	}
	sentAfterClear, _ := r.Stats(ctx, 50, 200)
	if sentAfterClear != 2 {
		t.Fatalf("expected stats preserved after clear, got %d", sentAfterClear)
	}

	// Dashboard aggregations.
	dashFeeds, err := r.Dashboard.Feeds(ctx)
	if err != nil || len(dashFeeds) != 2 {
		t.Fatalf("expected 2 dashboard feeds, got %d, err=%v", len(dashFeeds), err)
	}
	dashChans, err := r.Dashboard.Channels(ctx)
	if err != nil || len(dashChans) != 2 {
		t.Fatalf("expected 2 dashboard channels, got %d, err=%v", len(dashChans), err)
	}

	// Edit URL resets etag/lastModified/lastFetchedAt/lastError/failureCount.
	if err := r.Feeds.UpdateFetch(ctx, f, db.FeedFetchPatch{
		ETag:         db.Some(new(`"v1"`)),
		LastModified: db.Some(new("Mon")),
		FailureCount: db.Some(3),
		LastError:    db.Some(new("err")),
	}, nil); err != nil {
		t.Fatal(err)
	}
	edited, err := r.Feeds.Edit(ctx, f, db.FeedEditPatch{
		URL: new("https://moved.example/" + f),
	})
	if err != nil || edited == nil {
		t.Fatalf("Feeds.Edit failed: %v", err)
	}
	if edited.ETag != nil || edited.LastModified != nil || edited.LastFetchedAt != nil || edited.LastError != nil || edited.FailureCount != 0 {
		t.Fatalf("expected fetch cache/errors reset on URL change: %+v", edited)
	}

	// Remove feed cascades to items, subscriptions, deliveries.
	if err := r.Feeds.Remove(ctx, f); err != nil {
		t.Fatal(err)
	}
	remItems, _ := r.Items.List(ctx, f, 50, 0)
	if len(remItems) != 0 {
		t.Fatalf("expected cascade delete of items")
	}
	remDel, _ := r.Deliveries.Get(ctx, prefix+"delivery"+c)
	if remDel != nil {
		t.Fatalf("expected cascade delete of delivery")
	}
	remCh, _ := r.Subscriptions.ChannelsForFeed(ctx, f)
	if len(remCh) != 0 {
		t.Fatalf("expected cascade delete of subscriptions")
	}
}

func TestQueueDualConnectionLeaseRecoveryAndRetention(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "queue.db")

	a, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	b, err := db.Open(dbPath)
	if err != nil {
		_ = a.Close()
		t.Fatal(err)
	}
	defer func() {
		_ = b.Close()
		_ = a.Close()
	}()

	now := int64(100_000)
	nowFn := func() int64 { return now }
	qa := db.NewQueue(a, nowFn)
	qb := db.NewQueue(b, nowFn)

	// Deduplicated enqueue across two connections.
	at := now + 1000
	if err := qa.Enqueue(ctx, db.Job{Type: db.JobTypeFetchFeed, FeedID: "missing"}, &at); err != nil {
		t.Fatal(err)
	}
	if err := qb.Enqueue(ctx, db.Job{Type: db.JobTypeFetchFeed, FeedID: "missing"}, &at); err != nil {
		t.Fatal(err)
	}
	var jobCount int
	if err := a.SQLDB().QueryRowContext(ctx, "SELECT count(*) FROM jobs").Scan(&jobCount); err != nil {
		t.Fatal(err)
	}
	if jobCount != 1 {
		t.Fatalf("expected 1 deduplicated job, got %d", jobCount)
	}

	// Not ready yet.
	if c, err := qa.Claim(ctx); err != nil || c != nil {
		t.Fatalf("expected nil claim before available_at, got %+v, err=%v", c, err)
	}

	// Advance time and claim exclusively.
	now += 1000
	claimedA, err := qa.Claim(ctx)
	if err != nil || claimedA == nil {
		t.Fatalf("expected claim to succeed, got %+v, err=%v", claimedA, err)
	}
	if c, err := qb.Claim(ctx); err != nil || c != nil {
		t.Fatalf("expected second connection claim to return nil")
	}

	// Lease expires after 60s -> recover -> second connection reclaims.
	now += 60_001
	if err := qb.Recover(ctx, db.FeedScanOptions{}); err != nil {
		t.Fatal(err)
	}
	claimedB, err := qb.Claim(ctx)
	if err != nil || claimedB == nil || claimedB.Attempts != 2 || claimedB.Token == claimedA.Token {
		t.Fatalf("expected reclaimed job with attempts=2, got %+v, err=%v", claimedB, err)
	}

	// Stale worker A is isolated on both Repositories and Finish.
	if _, err := qa.Repositories(claimedA).Feeds.Get(ctx, "missing"); !errors.Is(err, db.ErrLeaseExpired) {
		t.Fatalf("expected ErrLeaseExpired from stale Repositories, got %v", err)
	}
	if err := qa.Finish(ctx, claimedA, false); !errors.Is(err, db.ErrLeaseExpired) {
		t.Fatalf("expected ErrLeaseExpired from stale Finish, got %v", err)
	}

	// Fail attempt 2 -> backoff 60s -> reopen DB -> fail attempts 3..5 -> status='failed'.
	if err := qb.Finish(ctx, claimedB, true); err != nil {
		t.Fatal(err)
	}
	if c, _ := qa.Claim(ctx); c != nil {
		t.Fatal("expected job to be delayed by backoff")
	}
	now += 60_000

	_ = a.Close()
	a, err = db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	qa = db.NewQueue(a, nowFn)

	for attempt := 3; attempt <= 5; attempt++ {
		c, err := qa.Claim(ctx)
		if err != nil || c == nil || c.Attempts != attempt {
			t.Fatalf("expected attempt %d, got %+v, err=%v", attempt, c, err)
		}
		if err := qa.Finish(ctx, c, true); err != nil {
			t.Fatal(err)
		}
		now += 30_000 * (int64(1) << uint(attempt-1))
	}

	var status string
	if err := a.SQLDB().QueryRowContext(ctx, "SELECT status FROM jobs").Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != db.JobStatusFailed {
		t.Fatalf("expected job status failed after 5 attempts, got %q", status)
	}

	// Manual enqueue pulls available_at forward.
	if err := qa.Enqueue(ctx, db.Job{Type: db.JobTypeFetchFeed, FeedID: "manual"}, new(now+10_000)); err != nil {
		t.Fatal(err)
	}
	if err := qa.Enqueue(ctx, db.Job{Type: db.JobTypeFetchFeed, FeedID: "manual"}, &now); err != nil {
		t.Fatal(err)
	}
	manual, err := qa.Claim(ctx)
	if err != nil || manual == nil || manual.Job.FeedID != "manual" {
		t.Fatalf("expected pulled-forward manual job, got %+v, err=%v", manual, err)
	}
	if err := qa.Finish(ctx, manual, false); err != nil {
		t.Fatal(err)
	}

	// 30-day retention cleanup.
	now += 31 * 86_400_000
	if err := qa.Recover(ctx, db.FeedScanOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := a.SQLDB().QueryRowContext(ctx, "SELECT count(*) FROM jobs").Scan(&jobCount); err != nil {
		t.Fatal(err)
	}
	if jobCount != 0 {
		t.Fatalf("expected 0 jobs after 30-day cleanup, got %d", jobCount)
	}
}

func TestQueueRecoverOutboxIntervalSyncAndRenew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		d, err := db.Open(":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		if err := d.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		r := db.NewRepositories(d)

		now := time.Now().UnixMilli()
		q := db.NewQueue(d, nil)

		if _, err := r.Channels.Save(ctx, db.Channel{
			ID: "ch1", Name: "ch1", Type: "telegram", EncryptedConfig: "v1.x", Enabled: true, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Feeds.Save(ctx, db.Feed{
			ID: "f_custom", URL: "https://custom.example/rss", Title: "c", NotificationLimit: 10,
			Enabled: true, IntervalSeconds: 600, CustomInterval: true, NextFetchAt: now + 600_000, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Feeds.Save(ctx, db.Feed{
			ID: "f_default", URL: "https://default.example/rss", Title: "d", NotificationLimit: 10,
			Enabled: true, IntervalSeconds: 1800, CustomInterval: false, NextFetchAt: now + 1_800_000, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
		if err := r.Subscriptions.Add(ctx, db.Subscription{FeedID: "f_custom", ChannelID: "ch1"}); err != nil {
			t.Fatal(err)
		}

		// Simulate item inserted before crash: trigger populates notification_outbox.
		if _, err := r.Items.Insert(ctx, db.FeedItem{
			ID: "orphan-item", FeedID: "f_custom", Fingerprint: "orphan", Title: "待恢复", Notify: true, CreatedAt: now,
		}, nil); err != nil {
			t.Fatal(err)
		}

		// Recover drains outbox, creates delivery + send_notification job, and syncs non-custom feed interval.
		if err := q.Recover(ctx, db.FeedScanOptions{FetchIntervalSeconds: new(3600)}); err != nil {
			t.Fatal(err)
		}

		fCustom, _ := r.Feeds.Get(ctx, "f_custom")
		fDefault, _ := r.Feeds.Get(ctx, "f_default")
		if fCustom.IntervalSeconds != 600 || !fCustom.CustomInterval {
			t.Fatalf("custom interval feed should not be synced: %+v", fCustom)
		}
		if fDefault.IntervalSeconds != 3600 || fDefault.CustomInterval || fDefault.NextFetchAt != now+3_600_000 {
			t.Fatalf("default interval feed should sync to 3600s: %+v", fDefault)
		}

		deliveries, _ := r.Deliveries.List(ctx, "", 50, 0)
		if len(deliveries) != 1 || deliveries[0].ItemID == nil || *deliveries[0].ItemID != "orphan-item" {
			t.Fatalf("expected 1 delivery recovered from outbox, got %+v", deliveries)
		}

		// Verify Consume triggers real 20s background lease renewal cleanly and completes the delivery.
		ran := false
		ok, err := q.Consume(ctx, func(c context.Context, claim *db.ClaimedJob, repos *db.Repositories, jq db.JobQueue, assertActive func(context.Context) error) error {
			ran = true
			var initialLockedUntil int64
			if err := d.SQLDB().QueryRowContext(c, "SELECT locked_until FROM jobs WHERE id = ?", claim.ID).Scan(&initialLockedUntil); err != nil {
				return err
			}
			synctest.Sleep(25 * time.Second)
			var renewedLockedUntil int64
			if err := d.SQLDB().QueryRowContext(c, "SELECT locked_until FROM jobs WHERE id = ?", claim.ID).Scan(&renewedLockedUntil); err != nil {
				return err
			}
			if renewedLockedUntil <= initialLockedUntil {
				t.Errorf("expected lease renewal to extend locked_until (%d -> %d)", initialLockedUntil, renewedLockedUntil)
			}
			if err := assertActive(c); err != nil {
				return err
			}
			if claim.Job.Type == db.JobTypeSendNotification {
				ts := time.Now().UnixMilli()
				return repos.Deliveries.Update(c, claim.Job.DeliveryID, db.DeliveryUpdatePatch{
					Status:    db.Some(db.DeliveryStatusSent),
					SentAt:    db.Some(new(ts)),
					UpdatedAt: db.Some(ts),
				})
			}
			return nil
		})
		if err != nil || !ok || !ran {
			t.Fatalf("expected Consume to run handler cleanly, ok=%v ran=%v err=%v", ok, ran, err)
		}

		// Verify scanFeeds=false skips due feeds.
		if _, err := r.Feeds.Edit(ctx, "f_custom", db.FeedEditPatch{NextFetchAt: new(time.Now().UnixMilli())}); err != nil {
			t.Fatal(err)
		}
		if err := q.Recover(ctx, db.FeedScanOptions{ScanFeeds: new(false)}); err != nil {
			t.Fatal(err)
		}
		if c, _ := q.Claim(ctx); c != nil {
			t.Fatalf("expected no fetch_feed job when scanFeeds=false, got %+v", c)
		}
	})
}

func TestOnlineBackupAndRestore(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "pushrss.db")
	snapPath := filepath.Join(dir, "snapshot.db")
	snap2Path := filepath.Join(dir, "snapshot-file.db")

	d := openTestDB(t, srcPath)
	r := db.NewRepositories(d)

	if _, err := r.Feeds.Save(ctx, db.Feed{
		ID: "f1", URL: "https://backup.example/rss", Title: "备份源", NotificationLimit: 5,
		Enabled: true, IntervalSeconds: 1800, NextFetchAt: 1000, CreatedAt: 100, UpdatedAt: 100,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Channels.Save(ctx, db.Channel{
		ID: "c1", Name: "渠道1", Type: "serverchan", EncryptedConfig: "v1.abc.def", Enabled: true, CreatedAt: 100, UpdatedAt: 100,
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.Subscriptions.Add(ctx, db.Subscription{FeedID: "f1", ChannelID: "c1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Items.Insert(ctx, db.FeedItem{
		ID: "i1", FeedID: "f1", Fingerprint: "guid:1", Title: "备份文章", Notify: false, CreatedAt: 100,
	}, nil); err != nil {
		t.Fatal(err)
	}

	// Online backup while DB is open in WAL mode.
	if err := d.Backup(ctx, snapPath); err != nil {
		t.Fatalf("online Backup failed: %v", err)
	}
	// Reject overwriting existing snapshot or backing up onto source.
	if err := d.Backup(ctx, snapPath); err == nil {
		t.Fatal("expected error when backup destination already exists")
	}
	if err := d.Backup(ctx, srcPath); err == nil {
		t.Fatal("expected error when backup destination equals source")
	}
	// Also test standalone BackupFile.
	if err := db.BackupFile(ctx, srcPath, snap2Path); err != nil {
		t.Fatalf("BackupFile failed: %v", err)
	}

	// Restore from snapshot and verify all rows survived intact.
	restored, err := db.Open(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()

	rr := db.NewRepositories(restored)
	feeds, err := rr.Dashboard.Feeds(ctx)
	if err != nil || len(feeds) != 1 || feeds[0].ItemCount != 1 || len(feeds[0].ChannelIDs) != 1 || feeds[0].ChannelIDs[0] != "c1" {
		t.Fatalf("restored snapshot mismatch: %+v, err=%v", feeds, err)
	}
	ch, err := rr.Channels.Get(ctx, "c1")
	if err != nil || ch == nil || ch.EncryptedConfig != "v1.abc.def" {
		t.Fatalf("restored channel mismatch: %+v, err=%v", ch, err)
	}
}
