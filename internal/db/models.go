package db

import (
	"context"
	"errors"
)

const (
	JobTypeFetchFeed        = "fetch_feed"
	JobTypeSendNotification = "send_notification"

	DeliveryStatusPending = "pending"
	DeliveryStatusSending = "sending"
	DeliveryStatusSent    = "sent"
	DeliveryStatusFailed  = "failed"

	JobStatusPending   = "pending"
	JobStatusRunning   = "running"
	JobStatusCompleted = "completed"
	JobStatusFailed    = "failed"
)

// ErrLeaseExpired is returned when a job worker attempts to write or finish
// after its lease has expired or been reclaimed.
var ErrLeaseExpired = errors.New("任务租约已失效")

// ErrInvalidPagination is returned when limit or offset is out of allowed bounds.
var ErrInvalidPagination = errors.New("分页参数无效")

// Optional represents a field that may be omitted (Set=false) or explicitly set (Set=true).
type Optional[T any] struct {
	Set   bool
	Value T
}

// Some creates a set Optional[T] with the given value.
func Some[T any](v T) Optional[T] {
	return Optional[T]{Set: true, Value: v}
}

// Feed corresponds to a row in the feeds table.
type Feed struct {
	ID                string
	URL               string
	Title             string
	Category          string
	Keywords          []string
	ExcludeKeywords   []string
	NotificationLimit int
	SiteURL           string
	Enabled           bool
	IntervalSeconds   int
	CustomInterval    bool
	LastFetchedAt     *int64
	NextFetchAt       int64
	ETag              *string
	LastModified      *string
	FailureCount      int
	LastError         *string
	CreatedAt         int64
	UpdatedAt         int64
}

// FeedEditPatch specifies optional fields to update on a feed via Feeds.Edit.
type FeedEditPatch struct {
	Category          *string
	Keywords          *[]string
	ExcludeKeywords   *[]string
	NotificationLimit *int
	URL               *string
	Title             *string
	Enabled           *bool
	IntervalSeconds   *int
	CustomInterval    *bool
	NextFetchAt       *int64
	UpdatedAt         *int64
}

// FeedFetchPatch specifies optional fetch-state fields updated by Feeds.UpdateFetch.
type FeedFetchPatch struct {
	SiteURL       Optional[string]
	LastFetchedAt Optional[*int64]
	NextFetchAt   Optional[int64]
	ETag          Optional[*string]
	LastModified  Optional[*string]
	FailureCount  Optional[int]
	LastError     Optional[*string]
	UpdatedAt     Optional[int64]
}

// FeedItem corresponds to a row in the feed_items table.
type FeedItem struct {
	ID          string
	FeedID      string
	Fingerprint string
	GUID        *string
	Title       string
	Link        *string
	Content     *string
	Summary     *string
	Author      *string
	PublishedAt *int64
	Notify      bool
	CreatedAt   int64
}

// LatestItemSummary is the projection returned inside FeedWithDetails.
type LatestItemSummary struct {
	ID          string  `json:"id"`
	Title       string  `json:"title"`
	Link        *string `json:"link"`
	Summary     *string `json:"summary"`
	Content     *string `json:"content"`
	PublishedAt *int64  `json:"publishedAt"`
}

// FeedWithDetails combines Feed with dashboard aggregations.
type FeedWithDetails struct {
	Feed
	ChannelIDs  []string
	ItemCount   int
	LatestItems []LatestItemSummary
}

// Channel corresponds to a row in the notification_channels table.
type Channel struct {
	ID              string
	Name            string
	Type            string
	EncryptedConfig string
	Enabled         bool
	CreatedAt       int64
	UpdatedAt       int64
}

// ChannelStats holds aggregate delivery stats for a channel.
type ChannelStats struct {
	DeliveredCount int
	LastDeliveryAt *int64
}

// ChannelWithStats combines Channel with ChannelStats.
type ChannelWithStats struct {
	Channel
	ChannelStats
}

// Subscription corresponds to a row in the subscriptions table.
type Subscription struct {
	FeedID    string
	ChannelID string
}

// Delivery corresponds to a row in the deliveries table.
type Delivery struct {
	ID                string
	ItemID            *string
	ChannelID         string
	Status            string
	Attempts          int
	LastError         *string
	ExternalMessageID *string
	LogVisible        bool
	SentAt            *int64
	NextAttemptAt     *int64
	CreatedAt         int64
	UpdatedAt         int64
}

// DeliveryUpdatePatch specifies optional fields to update on a delivery via Deliveries.Update.
type DeliveryUpdatePatch struct {
	Status            Optional[string]
	Attempts          Optional[int]
	LastError         Optional[*string]
	ExternalMessageID Optional[*string]
	SentAt            Optional[*int64]
	NextAttemptAt     Optional[*int64]
	UpdatedAt         Optional[int64]
}

// DeliveryLogRow is a row returned by Logs.List.
type DeliveryLogRow struct {
	ID          string
	At          int64
	FeedTitle   string
	ChannelID   string
	ChannelName string
	ChannelType string
	ItemTitle   string
	ItemLink    *string
	OK          bool
	Retryable   bool
	Error       *string
}

// Job is the persisted payload in the jobs table.
// JSON field names intentionally match the TypeScript schema because the SQLite
// partial unique index uses json_extract(payload, '$.feedId') and '$.deliveryId'.
type Job struct {
	Type       string `json:"type"`
	FeedID     string `json:"feedId,omitempty"`
	DeliveryID string `json:"deliveryId,omitempty"`
}

// TargetID returns the deduplication target key for the job.
func (j Job) TargetID() string {
	if j.Type == JobTypeFetchFeed {
		return j.FeedID
	}
	return j.DeliveryID
}

// JobQueue persists jobs for asynchronous execution.
type JobQueue interface {
	Enqueue(ctx context.Context, job Job, availableAt *int64) error
}

// FeedScanOptions controls feed scanning during Queue.Recover.
type FeedScanOptions struct {
	// ScanFeeds defaults to true when nil.
	ScanFeeds *bool
	// FetchIntervalSeconds, when non-nil, syncs feeds with custom_interval = 0.
	FetchIntervalSeconds *int
}

// ClaimedJob represents a currently leased running job.
type ClaimedJob struct {
	ID       string
	Token    string
	Job      Job
	Attempts int
}
