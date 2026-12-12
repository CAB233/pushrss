package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type sqlQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// execFn runs a single repository SQL operation against a querier (either *sql.DB
// directly, or a lease-verified *sql.Conn inside a BEGIN IMMEDIATE transaction).
type execFn func(ctx context.Context, fn func(q sqlQuerier) error) error

// Repositories exposes all data access methods aligned with packages/db/repositories.ts.
type Repositories struct {
	run           execFn
	Logs          *LogsRepo
	Dashboard     *DashboardRepo
	Feeds         *FeedsRepo
	Items         *ItemsRepo
	Channels      *ChannelsRepo
	Subscriptions *SubscriptionsRepo
	Deliveries    *DeliveriesRepo
}

// NewRepositories creates a Repositories instance backed directly by db.
func NewRepositories(d *DB) *Repositories {
	return newRepositoriesWithRunner(func(ctx context.Context, fn func(q sqlQuerier) error) error {
		return fn(d.sqlDB)
	})
}

// NewRepositoriesFromSQL creates a Repositories instance backed directly by a *sql.DB.
func NewRepositoriesFromSQL(sqlDB *sql.DB) *Repositories {
	return newRepositoriesWithRunner(func(ctx context.Context, fn func(q sqlQuerier) error) error {
		return fn(sqlDB)
	})
}

func newRepositoriesWithRunner(run execFn) *Repositories {
	r := &Repositories{run: run}
	r.Logs = &LogsRepo{run: run}
	r.Dashboard = &DashboardRepo{run: run}
	r.Feeds = &FeedsRepo{run: run}
	r.Items = &ItemsRepo{run: run}
	r.Channels = &ChannelsRepo{run: run}
	r.Subscriptions = &SubscriptionsRepo{run: run}
	r.Deliveries = &DeliveriesRepo{run: run}
	return r
}

func validatePage(limit, offset int) (int, int, error) {
	if limit < 1 || limit > 500 || offset < 0 {
		return 0, 0, ErrInvalidPagination
	}
	return limit, offset, nil
}

// Stats returns the count of sent deliveries in [start, end).
func (r *Repositories) Stats(ctx context.Context, start, end int64) (int, error) {
	var sentToday int
	err := r.run(ctx, func(q sqlQuerier) error {
		return q.QueryRowContext(
			ctx,
			`SELECT count(*) FROM deliveries WHERE status = 'sent' AND sent_at >= ? AND sent_at < ?`,
			start, end,
		).Scan(&sentToday)
	})
	return sentToday, err
}

// --- LogsRepo ---

type LogsRepo struct {
	run execFn
}

// List returns the latest 100 visible sent/failed delivery logs.
func (r *LogsRepo) List(ctx context.Context) ([]DeliveryLogRow, error) {
	var out []DeliveryLogRow
	err := r.run(ctx, func(q sqlQuerier) error {
		rows, err := q.QueryContext(ctx, `
			SELECT
				d.id,
				coalesce(d.sent_at, d.updated_at) AS at,
				coalesce(nullif(f.title, ''), f.url, '渠道测试') AS feed_title,
				d.channel_id,
				c.name AS channel_name,
				c.type AS channel_type,
				d.item_id,
				coalesce(i.title, 'PushRSS测试通知') AS item_title,
				i.link AS item_link,
				d.status,
				d.last_error
			FROM deliveries d
			INNER JOIN notification_channels c ON c.id = d.channel_id
			LEFT JOIN feed_items i ON i.id = d.item_id
			LEFT JOIN feeds f ON f.id = i.feed_id
			WHERE d.log_visible = 1 AND (d.status = 'sent' OR d.status = 'failed')
			ORDER BY coalesce(d.sent_at, d.updated_at) DESC, d.id ASC
			LIMIT 100
		`)
		if err != nil {
			return err
		}
		defer rows.Close()

		out = make([]DeliveryLogRow, 0)
		for rows.Next() {
			var (
				row      DeliveryLogRow
				itemID   sql.NullString
				itemLink sql.NullString
				status   string
				lastErr  sql.NullString
			)
			if err := rows.Scan(
				&row.ID,
				&row.At,
				&row.FeedTitle,
				&row.ChannelID,
				&row.ChannelName,
				&row.ChannelType,
				&itemID,
				&row.ItemTitle,
				&itemLink,
				&status,
				&lastErr,
			); err != nil {
				return err
			}
			row.ItemLink = nullStrPtr(itemLink)
			row.Error = nullStrPtr(lastErr)
			row.OK = status == DeliveryStatusSent
			row.Retryable = status == DeliveryStatusFailed && itemID.Valid
			out = append(out, row)
		}
		return rows.Err()
	})
	return out, err
}

// Clear hides all sent/failed deliveries from the log list while preserving rows.
func (r *LogsRepo) Clear(ctx context.Context) error {
	return r.run(ctx, func(q sqlQuerier) error {
		_, err := q.ExecContext(
			ctx,
			`UPDATE deliveries SET log_visible = 0 WHERE status = 'sent' OR status = 'failed'`,
		)
		return err
	})
}

// --- DashboardRepo ---

type DashboardRepo struct {
	run execFn
}

// Feeds returns all feeds with item counts, subscribed channel IDs, and up to 5 latest items.
func (r *DashboardRepo) Feeds(ctx context.Context) ([]FeedWithDetails, error) {
	var out []FeedWithDetails
	err := r.run(ctx, func(q sqlQuerier) error {
		rows, err := q.QueryContext(ctx, `
			SELECT
				id, url, title, category, keywords, exclude_keywords, notification_limit,
				site_url, enabled, interval_seconds, custom_interval, last_fetched_at,
				next_fetch_at, etag, last_modified, failure_count, last_error, created_at, updated_at,
				(SELECT count(*) FROM feed_items WHERE feed_id = feeds.id) AS item_count,
				(SELECT json_group_array(channel_id) FROM subscriptions WHERE feed_id = feeds.id) AS channel_ids,
				(SELECT json_group_array(json_object('id', id, 'title', title, 'link', link, 'summary', summary, 'content', content, 'publishedAt', published_at))
				 FROM (SELECT id, title, link, summary, content, published_at FROM feed_items WHERE feed_id = feeds.id ORDER BY coalesce(published_at, created_at) DESC, created_at DESC, id ASC LIMIT 5)) AS latest_items
			FROM feeds
			ORDER BY created_at DESC, id ASC
		`)
		if err != nil {
			return err
		}
		defer rows.Close()

		out = make([]FeedWithDetails, 0)
		for rows.Next() {
			var (
				row             FeedWithDetails
				keywordsJSON    string
				excludeJSON     string
				enabledInt      int
				customInt       int
				lastFetchedAt   sql.NullInt64
				etag            sql.NullString
				lastModified    sql.NullString
				lastError       sql.NullString
				channelIDsJSON  string
				latestItemsJSON string
			)
			if err := rows.Scan(
				&row.ID, &row.URL, &row.Title, &row.Category, &keywordsJSON, &excludeJSON, &row.NotificationLimit,
				&row.SiteURL, &enabledInt, &row.IntervalSeconds, &customInt, &lastFetchedAt,
				&row.NextFetchAt, &etag, &lastModified, &row.FailureCount, &lastError, &row.CreatedAt, &row.UpdatedAt,
				&row.ItemCount, &channelIDsJSON, &latestItemsJSON,
			); err != nil {
				return err
			}
			row.Enabled = enabledInt != 0
			row.CustomInterval = customInt != 0
			row.LastFetchedAt = nullInt64Ptr(lastFetchedAt)
			row.ETag = nullStrPtr(etag)
			row.LastModified = nullStrPtr(lastModified)
			row.LastError = nullStrPtr(lastError)
			row.Keywords = unmarshalStringSlice(keywordsJSON)
			row.ExcludeKeywords = unmarshalStringSlice(excludeJSON)
			row.ChannelIDs = unmarshalStringSlice(channelIDsJSON)
			row.LatestItems = make([]LatestItemSummary, 0)
			if latestItemsJSON != "" && latestItemsJSON != "[]" {
				if err := json.Unmarshal([]byte(latestItemsJSON), &row.LatestItems); err != nil {
					return err
				}
			}
			out = append(out, row)
		}
		return rows.Err()
	})
	return out, err
}

// Channels returns all channels with delivery stats.
func (r *DashboardRepo) Channels(ctx context.Context) ([]ChannelWithStats, error) {
	var out []ChannelWithStats
	err := r.run(ctx, func(q sqlQuerier) error {
		rows, err := q.QueryContext(ctx, `
			SELECT
				id, name, type, encrypted_config, enabled, created_at, updated_at,
				(SELECT count(*) FROM deliveries WHERE channel_id = notification_channels.id AND status = 'sent') AS delivered_count,
				(SELECT max(sent_at) FROM deliveries WHERE channel_id = notification_channels.id AND status = 'sent') AS last_delivery_at
			FROM notification_channels
			ORDER BY created_at DESC, id ASC
		`)
		if err != nil {
			return err
		}
		defer rows.Close()

		out = make([]ChannelWithStats, 0)
		for rows.Next() {
			var (
				row            ChannelWithStats
				enabledInt     int
				lastDeliveryAt sql.NullInt64
			)
			if err := rows.Scan(
				&row.ID, &row.Name, &row.Type, &row.EncryptedConfig, &enabledInt, &row.CreatedAt, &row.UpdatedAt,
				&row.DeliveredCount, &lastDeliveryAt,
			); err != nil {
				return err
			}
			row.Enabled = enabledInt != 0
			row.LastDeliveryAt = nullInt64Ptr(lastDeliveryAt)
			out = append(out, row)
		}
		return rows.Err()
	})
	return out, err
}

// --- FeedsRepo ---

type FeedsRepo struct {
	run execFn
}

const feedColumns = `id, url, title, category, keywords, exclude_keywords, notification_limit, site_url, enabled, interval_seconds, custom_interval, last_fetched_at, next_fetch_at, etag, last_modified, failure_count, last_error, created_at, updated_at`

func scanFeed(scanner interface{ Scan(...any) error }) (Feed, error) {
	var (
		f             Feed
		keywordsJSON  string
		excludeJSON   string
		enabledInt    int
		customInt     int
		lastFetchedAt sql.NullInt64
		etag          sql.NullString
		lastModified  sql.NullString
		lastError     sql.NullString
	)
	err := scanner.Scan(
		&f.ID, &f.URL, &f.Title, &f.Category, &keywordsJSON, &excludeJSON, &f.NotificationLimit,
		&f.SiteURL, &enabledInt, &f.IntervalSeconds, &customInt, &lastFetchedAt,
		&f.NextFetchAt, &etag, &lastModified, &f.FailureCount, &lastError, &f.CreatedAt, &f.UpdatedAt,
	)
	if err != nil {
		return Feed{}, err
	}
	f.Enabled = enabledInt != 0
	f.CustomInterval = customInt != 0
	f.LastFetchedAt = nullInt64Ptr(lastFetchedAt)
	f.ETag = nullStrPtr(etag)
	f.LastModified = nullStrPtr(lastModified)
	f.LastError = nullStrPtr(lastError)
	f.Keywords = unmarshalStringSlice(keywordsJSON)
	f.ExcludeKeywords = unmarshalStringSlice(excludeJSON)
	return f, nil
}

// FillTitleIfBlank sets feed.title when the current title is blank and URL matches expectedURL.
func (r *FeedsRepo) FillTitleIfBlank(ctx context.Context, id, title, expectedURL string) error {
	return r.run(ctx, func(q sqlQuerier) error {
		_, err := q.ExecContext(
			ctx,
			`UPDATE feeds SET title = ? WHERE id = ? AND url = ? AND trim(title) = ''`,
			title, id, expectedURL,
		)
		return err
	})
}

// Edit updates specified fields on a feed. If URL changes, etag, last_modified,
// last_fetched_at, last_error, and failure_count are atomically reset.
func (r *FeedsRepo) Edit(ctx context.Context, id string, patch FeedEditPatch) (*Feed, error) {
	sets := make([]string, 0, 16)
	args := make([]any, 0, 16)

	if patch.Category != nil {
		sets = append(sets, "category = ?")
		args = append(args, *patch.Category)
	}
	if patch.Keywords != nil {
		sets = append(sets, "keywords = ?")
		args = append(args, marshalStringSlice(*patch.Keywords))
	}
	if patch.ExcludeKeywords != nil {
		sets = append(sets, "exclude_keywords = ?")
		args = append(args, marshalStringSlice(*patch.ExcludeKeywords))
	}
	if patch.NotificationLimit != nil {
		sets = append(sets, "notification_limit = ?")
		args = append(args, *patch.NotificationLimit)
	}
	if patch.URL != nil {
		sets = append(sets,
			"url = ?",
			"etag = CASE WHEN url <> ? THEN NULL ELSE etag END",
			"last_modified = CASE WHEN url <> ? THEN NULL ELSE last_modified END",
			"last_fetched_at = CASE WHEN url <> ? THEN NULL ELSE last_fetched_at END",
			"last_error = CASE WHEN url <> ? THEN NULL ELSE last_error END",
			"failure_count = CASE WHEN url <> ? THEN 0 ELSE failure_count END",
		)
		args = append(args, *patch.URL, *patch.URL, *patch.URL, *patch.URL, *patch.URL, *patch.URL)
	}
	if patch.Title != nil {
		sets = append(sets, "title = ?")
		args = append(args, *patch.Title)
	}
	if patch.Enabled != nil {
		sets = append(sets, "enabled = ?")
		args = append(args, boolToInt(*patch.Enabled))
	}
	if patch.IntervalSeconds != nil {
		sets = append(sets, "interval_seconds = ?")
		args = append(args, *patch.IntervalSeconds)
	}
	if patch.CustomInterval != nil {
		sets = append(sets, "custom_interval = ?")
		args = append(args, boolToInt(*patch.CustomInterval))
	}
	if patch.NextFetchAt != nil {
		sets = append(sets, "next_fetch_at = ?")
		args = append(args, *patch.NextFetchAt)
	}
	if patch.UpdatedAt != nil {
		sets = append(sets, "updated_at = ?")
		args = append(args, *patch.UpdatedAt)
	}

	if len(sets) == 0 {
		return r.Get(ctx, id)
	}

	args = append(args, id)
	query := fmt.Sprintf("UPDATE feeds SET %s WHERE id = ? RETURNING %s", strings.Join(sets, ", "), feedColumns)

	var out *Feed
	err := r.run(ctx, func(q sqlQuerier) error {
		f, err := scanFeed(q.QueryRowContext(ctx, query, args...))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		out = &f
		return nil
	})
	return out, err
}

// UpdateFetch updates fetch-related fields on a feed. If both NextFetchAt and UpdatedAt
// are set, next_fetch_at is computed from updated_at + interval_seconds * 1000 in SQL
// so concurrent interval edits are preserved.
func (r *FeedsRepo) UpdateFetch(ctx context.Context, id string, patch FeedFetchPatch, expectedURL *string) error {
	sets := make([]string, 0, 8)
	args := make([]any, 0, 10)

	if patch.SiteURL.Set {
		sets = append(sets, "site_url = ?")
		args = append(args, patch.SiteURL.Value)
	}
	if patch.LastFetchedAt.Set {
		sets = append(sets, "last_fetched_at = ?")
		args = append(args, ptrInt64Arg(patch.LastFetchedAt.Value))
	}
	if patch.NextFetchAt.Set {
		if patch.UpdatedAt.Set {
			sets = append(sets, "next_fetch_at = ? + interval_seconds * 1000")
			args = append(args, patch.UpdatedAt.Value)
		} else {
			sets = append(sets, "next_fetch_at = ?")
			args = append(args, patch.NextFetchAt.Value)
		}
	}
	if patch.ETag.Set {
		sets = append(sets, "etag = ?")
		args = append(args, ptrStrArg(patch.ETag.Value))
	}
	if patch.LastModified.Set {
		sets = append(sets, "last_modified = ?")
		args = append(args, ptrStrArg(patch.LastModified.Value))
	}
	if patch.FailureCount.Set {
		sets = append(sets, "failure_count = ?")
		args = append(args, patch.FailureCount.Value)
	}
	if patch.LastError.Set {
		sets = append(sets, "last_error = ?")
		args = append(args, ptrStrArg(patch.LastError.Value))
	}
	if patch.UpdatedAt.Set {
		sets = append(sets, "updated_at = ?")
		args = append(args, patch.UpdatedAt.Value)
	}

	if len(sets) == 0 {
		return nil
	}

	where := "id = ?"
	args = append(args, id)
	if expectedURL != nil {
		where += " AND url = ?"
		args = append(args, *expectedURL)
	}

	query := fmt.Sprintf("UPDATE feeds SET %s WHERE %s", strings.Join(sets, ", "), where)
	return r.run(ctx, func(q sqlQuerier) error {
		_, err := q.ExecContext(ctx, query, args...)
		return err
	})
}

// Save upserts a feed by ID while preserving created_at on conflict.
func (r *FeedsRepo) Save(ctx context.Context, value Feed) (Feed, error) {
	category := value.Category
	if category == "" {
		category = "未分类"
	}
	var out Feed
	err := r.run(ctx, func(q sqlQuerier) error {
		f, err := scanFeed(q.QueryRowContext(
			ctx,
			`INSERT INTO feeds (
				id, url, title, category, keywords, exclude_keywords, notification_limit,
				site_url, enabled, interval_seconds, custom_interval, last_fetched_at,
				next_fetch_at, etag, last_modified, failure_count, last_error, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				url = excluded.url,
				title = excluded.title,
				category = excluded.category,
				keywords = excluded.keywords,
				exclude_keywords = excluded.exclude_keywords,
				notification_limit = excluded.notification_limit,
				site_url = excluded.site_url,
				enabled = excluded.enabled,
				interval_seconds = excluded.interval_seconds,
				custom_interval = excluded.custom_interval,
				last_fetched_at = excluded.last_fetched_at,
				next_fetch_at = excluded.next_fetch_at,
				etag = excluded.etag,
				last_modified = excluded.last_modified,
				failure_count = excluded.failure_count,
				last_error = excluded.last_error,
				updated_at = excluded.updated_at
			RETURNING `+feedColumns,
			value.ID,
			value.URL,
			value.Title,
			category,
			marshalStringSlice(value.Keywords),
			marshalStringSlice(value.ExcludeKeywords),
			value.NotificationLimit,
			value.SiteURL,
			boolToInt(value.Enabled),
			value.IntervalSeconds,
			boolToInt(value.CustomInterval),
			ptrInt64Arg(value.LastFetchedAt),
			value.NextFetchAt,
			ptrStrArg(value.ETag),
			ptrStrArg(value.LastModified),
			value.FailureCount,
			ptrStrArg(value.LastError),
			value.CreatedAt,
			value.UpdatedAt,
		))
		if err != nil {
			return err
		}
		out = f
		return nil
	})
	return out, err
}

// Get fetches a feed by ID. Returns (nil, nil) if not found.
func (r *FeedsRepo) Get(ctx context.Context, id string) (*Feed, error) {
	var out *Feed
	err := r.run(ctx, func(q sqlQuerier) error {
		f, err := scanFeed(q.QueryRowContext(
			ctx,
			`SELECT `+feedColumns+` FROM feeds WHERE id = ? LIMIT 1`,
			id,
		))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		out = &f
		return nil
	})
	return out, err
}

// List returns paginated feeds ordered by id ASC.
func (r *FeedsRepo) List(ctx context.Context, limit, offset int) ([]Feed, error) {
	limit, offset, err := validatePage(limit, offset)
	if err != nil {
		return nil, err
	}
	var out []Feed
	err = r.run(ctx, func(q sqlQuerier) error {
		rows, err := q.QueryContext(
			ctx,
			`SELECT `+feedColumns+` FROM feeds ORDER BY id ASC LIMIT ? OFFSET ?`,
			limit, offset,
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = make([]Feed, 0)
		for rows.Next() {
			f, err := scanFeed(rows)
			if err != nil {
				return err
			}
			out = append(out, f)
		}
		return rows.Err()
	})
	return out, err
}

// Due returns enabled feeds with next_fetch_at <= now ordered by next_fetch_at ASC, id ASC.
func (r *FeedsRepo) Due(ctx context.Context, now int64, limit int) ([]Feed, error) {
	limit, _, err := validatePage(limit, 0)
	if err != nil {
		return nil, err
	}
	var out []Feed
	err = r.run(ctx, func(q sqlQuerier) error {
		rows, err := q.QueryContext(
			ctx,
			`SELECT `+feedColumns+` FROM feeds WHERE enabled = 1 AND next_fetch_at <= ? ORDER BY next_fetch_at ASC, id ASC LIMIT ?`,
			now, limit,
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = make([]Feed, 0)
		for rows.Next() {
			f, err := scanFeed(rows)
			if err != nil {
				return err
			}
			out = append(out, f)
		}
		return rows.Err()
	})
	return out, err
}

// Remove deletes a feed by ID (cascading items, subscriptions, deliveries).
func (r *FeedsRepo) Remove(ctx context.Context, id string) error {
	return r.run(ctx, func(q sqlQuerier) error {
		_, err := q.ExecContext(ctx, `DELETE FROM feeds WHERE id = ?`, id)
		return err
	})
}

// --- ItemsRepo ---

type ItemsRepo struct {
	run execFn
}

const itemColumns = `id, feed_id, fingerprint, guid, title, link, content, summary, author, published_at, notify, created_at`

func scanItem(scanner interface{ Scan(...any) error }) (FeedItem, error) {
	var (
		item        FeedItem
		guid        sql.NullString
		link        sql.NullString
		content     sql.NullString
		summary     sql.NullString
		author      sql.NullString
		publishedAt sql.NullInt64
		notifyInt   int
	)
	err := scanner.Scan(
		&item.ID, &item.FeedID, &item.Fingerprint, &guid, &item.Title,
		&link, &content, &summary, &author, &publishedAt, &notifyInt, &item.CreatedAt,
	)
	if err != nil {
		return FeedItem{}, err
	}
	item.GUID = nullStrPtr(guid)
	item.Link = nullStrPtr(link)
	item.Content = nullStrPtr(content)
	item.Summary = nullStrPtr(summary)
	item.Author = nullStrPtr(author)
	item.PublishedAt = nullInt64Ptr(publishedAt)
	item.Notify = notifyInt != 0
	return item, nil
}

// Get fetches a feed item by ID. Returns (nil, nil) if not found.
func (r *ItemsRepo) Get(ctx context.Context, id string) (*FeedItem, error) {
	var out *FeedItem
	err := r.run(ctx, func(q sqlQuerier) error {
		item, err := scanItem(q.QueryRowContext(
			ctx,
			`SELECT `+itemColumns+` FROM feed_items WHERE id = ? LIMIT 1`,
			id,
		))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		out = &item
		return nil
	})
	return out, err
}

// CountForFeed returns the total number of saved items for a feed.
func (r *ItemsRepo) CountForFeed(ctx context.Context, feedID string) (int, error) {
	var total int
	err := r.run(ctx, func(q sqlQuerier) error {
		return q.QueryRowContext(
			ctx,
			`SELECT count(*) FROM feed_items WHERE feed_id = ?`,
			feedID,
		).Scan(&total)
	})
	return total, err
}

// Insert inserts a feed item ignoring duplicates on (feed_id, fingerprint).
// When expectedURL is non-nil, the insert is guarded so it only happens if the
// feed still has that exact URL. Returns (nil, nil) when ignored.
func (r *ItemsRepo) Insert(ctx context.Context, value FeedItem, expectedURL *string) (*FeedItem, error) {
	var out *FeedItem
	err := r.run(ctx, func(q sqlQuerier) error {
		var row *sql.Row
		if expectedURL != nil {
			row = q.QueryRowContext(
				ctx,
				`INSERT INTO feed_items (`+itemColumns+`)
				 SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
				 FROM feeds WHERE id = ? AND url = ?
				 ON CONFLICT(feed_id, fingerprint) DO NOTHING
				 RETURNING `+itemColumns,
				value.ID, value.FeedID, value.Fingerprint, ptrStrArg(value.GUID), value.Title,
				ptrStrArg(value.Link), ptrStrArg(value.Content), ptrStrArg(value.Summary),
				ptrStrArg(value.Author), ptrInt64Arg(value.PublishedAt), boolToInt(value.Notify), value.CreatedAt,
				value.FeedID, *expectedURL,
			)
		} else {
			row = q.QueryRowContext(
				ctx,
				`INSERT INTO feed_items (`+itemColumns+`)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				 ON CONFLICT(feed_id, fingerprint) DO NOTHING
				 RETURNING `+itemColumns,
				value.ID, value.FeedID, value.Fingerprint, ptrStrArg(value.GUID), value.Title,
				ptrStrArg(value.Link), ptrStrArg(value.Content), ptrStrArg(value.Summary),
				ptrStrArg(value.Author), ptrInt64Arg(value.PublishedAt), boolToInt(value.Notify), value.CreatedAt,
			)
		}
		item, err := scanItem(row)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		out = &item
		return nil
	})
	return out, err
}

// List returns paginated feed items for a feed ordered by coalesce(published_at, created_at) DESC, created_at DESC, id ASC.
func (r *ItemsRepo) List(ctx context.Context, feedID string, limit, offset int) ([]FeedItem, error) {
	limit, offset, err := validatePage(limit, offset)
	if err != nil {
		return nil, err
	}
	var out []FeedItem
	err = r.run(ctx, func(q sqlQuerier) error {
		rows, err := q.QueryContext(
			ctx,
			`SELECT `+itemColumns+` FROM feed_items WHERE feed_id = ?
			 ORDER BY coalesce(published_at, created_at) DESC, created_at DESC, id ASC
			 LIMIT ? OFFSET ?`,
			feedID, limit, offset,
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = make([]FeedItem, 0)
		for rows.Next() {
			item, err := scanItem(rows)
			if err != nil {
				return err
			}
			out = append(out, item)
		}
		return rows.Err()
	})
	return out, err
}

// --- ChannelsRepo ---

type ChannelsRepo struct {
	run execFn
}

const channelColumns = `id, name, type, encrypted_config, enabled, created_at, updated_at`

func scanChannel(scanner interface{ Scan(...any) error }) (Channel, error) {
	var (
		c          Channel
		enabledInt int
	)
	err := scanner.Scan(&c.ID, &c.Name, &c.Type, &c.EncryptedConfig, &enabledInt, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return Channel{}, err
	}
	c.Enabled = enabledInt != 0
	return c, nil
}

// RecordTest persists a channel test result in the deliveries table with item_id = NULL.
func (r *ChannelsRepo) RecordTest(ctx context.Context, channelID string, at int64, testError *string) error {
	status := DeliveryStatusSent
	var sentAt any = at
	if testError != nil {
		status = DeliveryStatusFailed
		sentAt = nil
	}
	return r.run(ctx, func(q sqlQuerier) error {
		_, err := q.ExecContext(
			ctx,
			`INSERT INTO deliveries (id, item_id, channel_id, status, attempts, last_error, log_visible, sent_at, created_at, updated_at)
			 VALUES (?, NULL, ?, ?, 1, ?, 1, ?, ?, ?)`,
			NewUUID(), channelID, status, ptrStrArg(testError), sentAt, at, at,
		)
		return err
	})
}

// Stats returns deliveredCount and lastDeliveryAt for a channel.
func (r *ChannelsRepo) Stats(ctx context.Context, channelID string) (ChannelStats, error) {
	var stats ChannelStats
	err := r.run(ctx, func(q sqlQuerier) error {
		var lastDelivery sql.NullInt64
		err := q.QueryRowContext(
			ctx,
			`SELECT
				(SELECT count(*) FROM deliveries WHERE channel_id = ? AND status = 'sent'),
				(SELECT max(sent_at) FROM deliveries WHERE channel_id = ? AND status = 'sent')`,
			channelID, channelID,
		).Scan(&stats.DeliveredCount, &lastDelivery)
		if err != nil {
			return err
		}
		stats.LastDeliveryAt = nullInt64Ptr(lastDelivery)
		return nil
	})
	return stats, err
}

// Save upserts a notification channel by ID while preserving created_at on conflict.
func (r *ChannelsRepo) Save(ctx context.Context, value Channel) (Channel, error) {
	var out Channel
	err := r.run(ctx, func(q sqlQuerier) error {
		c, err := scanChannel(q.QueryRowContext(
			ctx,
			`INSERT INTO notification_channels (`+channelColumns+`)
			 VALUES (?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(id) DO UPDATE SET
				name = excluded.name,
				type = excluded.type,
				encrypted_config = excluded.encrypted_config,
				enabled = excluded.enabled,
				updated_at = excluded.updated_at
			 RETURNING `+channelColumns,
			value.ID, value.Name, value.Type, value.EncryptedConfig,
			boolToInt(value.Enabled), value.CreatedAt, value.UpdatedAt,
		))
		if err != nil {
			return err
		}
		out = c
		return nil
	})
	return out, err
}

// Get fetches a notification channel by ID. Returns (nil, nil) if not found.
func (r *ChannelsRepo) Get(ctx context.Context, id string) (*Channel, error) {
	var out *Channel
	err := r.run(ctx, func(q sqlQuerier) error {
		c, err := scanChannel(q.QueryRowContext(
			ctx,
			`SELECT `+channelColumns+` FROM notification_channels WHERE id = ? LIMIT 1`,
			id,
		))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		out = &c
		return nil
	})
	return out, err
}

// Remove deletes a notification channel by ID (cascading subscriptions and deliveries).
func (r *ChannelsRepo) Remove(ctx context.Context, id string) error {
	return r.run(ctx, func(q sqlQuerier) error {
		_, err := q.ExecContext(ctx, `DELETE FROM notification_channels WHERE id = ?`, id)
		return err
	})
}

// --- SubscriptionsRepo ---

type SubscriptionsRepo struct {
	run execFn
}

// List returns paginated subscriptions, optionally filtered by feedID (empty string means all).
func (r *SubscriptionsRepo) List(ctx context.Context, feedID string, limit, offset int) ([]Subscription, error) {
	limit, offset, err := validatePage(limit, offset)
	if err != nil {
		return nil, err
	}
	var out []Subscription
	err = r.run(ctx, func(q sqlQuerier) error {
		var (
			rows *sql.Rows
			err  error
		)
		if feedID != "" {
			rows, err = q.QueryContext(
				ctx,
				`SELECT feed_id, channel_id FROM subscriptions WHERE feed_id = ? ORDER BY feed_id ASC, channel_id ASC LIMIT ? OFFSET ?`,
				feedID, limit, offset,
			)
		} else {
			rows, err = q.QueryContext(
				ctx,
				`SELECT feed_id, channel_id FROM subscriptions ORDER BY feed_id ASC, channel_id ASC LIMIT ? OFFSET ?`,
				limit, offset,
			)
		}
		if err != nil {
			return err
		}
		defer rows.Close()
		out = make([]Subscription, 0)
		for rows.Next() {
			var sub Subscription
			if err := rows.Scan(&sub.FeedID, &sub.ChannelID); err != nil {
				return err
			}
			out = append(out, sub)
		}
		return rows.Err()
	})
	return out, err
}

// Add inserts a feed-channel subscription, ignoring duplicates.
func (r *SubscriptionsRepo) Add(ctx context.Context, sub Subscription) error {
	return r.run(ctx, func(q sqlQuerier) error {
		_, err := q.ExecContext(
			ctx,
			`INSERT INTO subscriptions (feed_id, channel_id) VALUES (?, ?) ON CONFLICT(feed_id, channel_id) DO NOTHING`,
			sub.FeedID, sub.ChannelID,
		)
		return err
	})
}

// Remove deletes a feed-channel subscription.
func (r *SubscriptionsRepo) Remove(ctx context.Context, feedID, channelID string) error {
	return r.run(ctx, func(q sqlQuerier) error {
		_, err := q.ExecContext(
			ctx,
			`DELETE FROM subscriptions WHERE feed_id = ? AND channel_id = ?`,
			feedID, channelID,
		)
		return err
	})
}

// ChannelsForFeed returns enabled notification channels subscribed to feedID.
func (r *SubscriptionsRepo) ChannelsForFeed(ctx context.Context, feedID string) ([]Channel, error) {
	var out []Channel
	err := r.run(ctx, func(q sqlQuerier) error {
		rows, err := q.QueryContext(
			ctx,
			`SELECT c.id, c.name, c.type, c.encrypted_config, c.enabled, c.created_at, c.updated_at
			 FROM notification_channels c
			 INNER JOIN subscriptions s ON s.channel_id = c.id
			 WHERE s.feed_id = ? AND c.enabled = 1
			 ORDER BY c.id ASC`,
			feedID,
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = make([]Channel, 0)
		for rows.Next() {
			c, err := scanChannel(rows)
			if err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

// --- DeliveriesRepo ---

type DeliveriesRepo struct {
	run execFn
}

const deliveryColumns = `id, item_id, channel_id, status, attempts, last_error, external_message_id, log_visible, sent_at, next_attempt_at, created_at, updated_at`

func scanDelivery(scanner interface{ Scan(...any) error }) (Delivery, error) {
	var (
		d             Delivery
		itemID        sql.NullString
		lastError     sql.NullString
		extMsgID      sql.NullString
		logVisibleInt int
		sentAt        sql.NullInt64
		nextAttemptAt sql.NullInt64
	)
	err := scanner.Scan(
		&d.ID, &itemID, &d.ChannelID, &d.Status, &d.Attempts, &lastError,
		&extMsgID, &logVisibleInt, &sentAt, &nextAttemptAt, &d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		return Delivery{}, err
	}
	d.ItemID = nullStrPtr(itemID)
	d.LastError = nullStrPtr(lastError)
	d.ExternalMessageID = nullStrPtr(extMsgID)
	d.LogVisible = logVisibleInt != 0
	d.SentAt = nullInt64Ptr(sentAt)
	d.NextAttemptAt = nullInt64Ptr(nextAttemptAt)
	return d, nil
}

// List returns paginated deliveries optionally filtered by status (empty means all).
func (r *DeliveriesRepo) List(ctx context.Context, status string, limit, offset int) ([]Delivery, error) {
	limit, offset, err := validatePage(limit, offset)
	if err != nil {
		return nil, err
	}
	var out []Delivery
	err = r.run(ctx, func(q sqlQuerier) error {
		var (
			rows *sql.Rows
			err  error
		)
		if status != "" {
			rows, err = q.QueryContext(
				ctx,
				`SELECT `+deliveryColumns+` FROM deliveries WHERE status = ? ORDER BY created_at DESC, id ASC LIMIT ? OFFSET ?`,
				status, limit, offset,
			)
		} else {
			rows, err = q.QueryContext(
				ctx,
				`SELECT `+deliveryColumns+` FROM deliveries ORDER BY created_at DESC, id ASC LIMIT ? OFFSET ?`,
				limit, offset,
			)
		}
		if err != nil {
			return err
		}
		defer rows.Close()
		out = make([]Delivery, 0)
		for rows.Next() {
			d, err := scanDelivery(rows)
			if err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

// Claim atomically transitions a due pending delivery to sending and increments attempts.
func (r *DeliveriesRepo) Claim(ctx context.Context, id string, now int64) (*Delivery, error) {
	var out *Delivery
	err := r.run(ctx, func(q sqlQuerier) error {
		d, err := scanDelivery(q.QueryRowContext(
			ctx,
			`UPDATE deliveries
			 SET status = 'sending', attempts = attempts + 1, updated_at = ?
			 WHERE id = ? AND status = 'pending' AND (next_attempt_at IS NULL OR next_attempt_at <= ?)
			 RETURNING `+deliveryColumns,
			now, id, now,
		))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		out = &d
		return nil
	})
	return out, err
}

// Retry resets a failed item delivery back to pending with attempts=0 for a fresh retry round.
func (r *DeliveriesRepo) Retry(ctx context.Context, id string, now int64) (*Delivery, error) {
	var out *Delivery
	err := r.run(ctx, func(q sqlQuerier) error {
		d, err := scanDelivery(q.QueryRowContext(
			ctx,
			`UPDATE deliveries
			 SET status = 'pending', attempts = 0, log_visible = 1, next_attempt_at = ?, updated_at = ?
			 WHERE id = ? AND status = 'failed' AND item_id IS NOT NULL
			 RETURNING `+deliveryColumns,
			now, now, id,
		))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		out = &d
		return nil
	})
	return out, err
}

// Insert inserts a delivery ignoring duplicates on (item_id, channel_id). Returns (nil, nil) on conflict.
func (r *DeliveriesRepo) Insert(ctx context.Context, value Delivery) (*Delivery, error) {
	status := value.Status
	if status == "" {
		status = DeliveryStatusPending
	}
	var out *Delivery
	err := r.run(ctx, func(q sqlQuerier) error {
		d, err := scanDelivery(q.QueryRowContext(
			ctx,
			`INSERT INTO deliveries (`+deliveryColumns+`)
			 VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?)
			 ON CONFLICT(item_id, channel_id) DO NOTHING
			 RETURNING `+deliveryColumns,
			value.ID, ptrStrArg(value.ItemID), value.ChannelID, status, value.Attempts,
			ptrStrArg(value.LastError), ptrStrArg(value.ExternalMessageID),
			ptrInt64Arg(value.SentAt), ptrInt64Arg(value.NextAttemptAt),
			value.CreatedAt, value.UpdatedAt,
		))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		out = &d
		return nil
	})
	return out, err
}

// Get fetches a delivery by ID. Returns (nil, nil) if not found.
func (r *DeliveriesRepo) Get(ctx context.Context, id string) (*Delivery, error) {
	var out *Delivery
	err := r.run(ctx, func(q sqlQuerier) error {
		d, err := scanDelivery(q.QueryRowContext(
			ctx,
			`SELECT `+deliveryColumns+` FROM deliveries WHERE id = ? LIMIT 1`,
			id,
		))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		out = &d
		return nil
	})
	return out, err
}

// Update updates specified fields on a delivery by ID.
func (r *DeliveriesRepo) Update(ctx context.Context, id string, patch DeliveryUpdatePatch) error {
	sets := make([]string, 0, 7)
	args := make([]any, 0, 8)

	if patch.Status.Set {
		sets = append(sets, "status = ?")
		args = append(args, patch.Status.Value)
	}
	if patch.Attempts.Set {
		sets = append(sets, "attempts = ?")
		args = append(args, patch.Attempts.Value)
	}
	if patch.LastError.Set {
		sets = append(sets, "last_error = ?")
		args = append(args, ptrStrArg(patch.LastError.Value))
	}
	if patch.ExternalMessageID.Set {
		sets = append(sets, "external_message_id = ?")
		args = append(args, ptrStrArg(patch.ExternalMessageID.Value))
	}
	if patch.SentAt.Set {
		sets = append(sets, "sent_at = ?")
		args = append(args, ptrInt64Arg(patch.SentAt.Value))
	}
	if patch.NextAttemptAt.Set {
		sets = append(sets, "next_attempt_at = ?")
		args = append(args, ptrInt64Arg(patch.NextAttemptAt.Value))
	}
	if patch.UpdatedAt.Set {
		sets = append(sets, "updated_at = ?")
		args = append(args, patch.UpdatedAt.Value)
	}
	if len(sets) == 0 {
		return nil
	}

	args = append(args, id)
	query := fmt.Sprintf("UPDATE deliveries SET %s WHERE id = ?", strings.Join(sets, ", "))
	return r.run(ctx, func(q sqlQuerier) error {
		_, err := q.ExecContext(ctx, query, args...)
		return err
	})
}

// --- SQLite conversion helpers ---

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func ptrStrArg(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

func ptrInt64Arg(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func nullStrPtr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	v := ns.String
	return &v
}

func nullInt64Ptr(ni sql.NullInt64) *int64 {
	if !ni.Valid {
		return nil
	}
	v := ni.Int64
	return &v
}

func marshalStringSlice(s []string) string {
	if len(s) == 0 {
		return "[]"
	}
	b, err := json.Marshal(s)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func unmarshalStringSlice(raw string) []string {
	if raw == "" || raw == "[]" {
		return []string{}
	}
	var res []string
	if err := json.Unmarshal([]byte(raw), &res); err != nil || res == nil {
		return []string{}
	}
	return res
}
