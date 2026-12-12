package core

import (
	"context"
	"regexp"
	"strings"
	"time"

	"pushrss/internal/db"
	"pushrss/internal/notifier"
)

const (
	RetryMaxAttempts = 5
	RetryBaseSeconds = 30

	SendResultSkipped = "skipped"
	SendResultSent    = "sent"
	SendResultPending = "pending"
	SendResultFailed  = "failed"
)

// NotificationServices wires repositories, secret store, job queue, and notifiers.
type NotificationServices struct {
	Repos        *db.Repositories
	Secrets      SecretStore
	Queue        db.JobQueue
	Notifiers    map[string]notifier.Notifier
	Now          func() int64
	AssertActive func(ctx context.Context) error
}

func (s *NotificationServices) now() int64 {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now().UnixMilli()
}

func (s *NotificationServices) notifierFor(channelType string) notifier.Notifier {
	if s.Notifiers != nil {
		if n, ok := s.Notifiers[channelType]; ok && n != nil {
			return n
		}
	}
	return notifier.DefaultRegistry().Map()[channelType]
}

var (
	scriptTagRe = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script>`)
	styleTagRe  = regexp.MustCompile(`(?is)<style\b[^>]*>.*?</style>`)
)

// DispatchItems creates pending deliveries for each item across all enabled
// subscribed channels and enqueues send_notification jobs.
func DispatchItems(ctx context.Context, services *NotificationServices, items []db.FeedItem) ([]string, error) {
	ids := make([]string, 0)
	for _, item := range items {
		channels, err := services.Repos.Subscriptions.ChannelsForFeed(ctx, item.FeedID)
		if err != nil {
			return ids, err
		}
		for _, ch := range channels {
			ts := services.now()
			itemID := item.ID
			nextAttempt := ts
			row, err := services.Repos.Deliveries.Insert(ctx, db.Delivery{
				ID:            db.NewUUID(),
				ItemID:        &itemID,
				ChannelID:     ch.ID,
				Status:        db.DeliveryStatusPending,
				CreatedAt:     ts,
				UpdatedAt:     ts,
				NextAttemptAt: &nextAttempt,
			})
			if err != nil {
				return ids, err
			}
			if row != nil {
				ids = append(ids, row.ID)
				if err := services.Queue.Enqueue(ctx, db.Job{
					Type:       db.JobTypeSendNotification,
					DeliveryID: row.ID,
				}, &ts); err != nil {
					return ids, err
				}
			}
		}
	}
	return ids, nil
}

func buildItemMessage(item db.FeedItem) notifier.NotificationMessage {
	raw := ""
	if item.Summary != nil {
		raw = *item.Summary
	} else if item.Content != nil {
		raw = *item.Content
	}
	cleaned := scriptTagRe.ReplaceAllString(raw, "")
	cleaned = styleTagRe.ReplaceAllString(cleaned, "")
	cleaned = htmlTagRe.ReplaceAllString(cleaned, " ")
	cleaned = strings.TrimSpace(cleaned)
	body := truncateRunes(cleaned, 2500)

	msg := notifier.NotificationMessage{
		Title: truncateRunes(item.Title, 200),
		Body:  body,
	}
	if item.Link != nil {
		msg.URL = *item.Link
	}
	return msg
}

func sendToChannel(
	ctx context.Context,
	services *NotificationServices,
	channelID string,
	message notifier.NotificationMessage,
) notifier.DeliveryResult {
	ch, err := services.Repos.Channels.Get(ctx, channelID)
	if err != nil || ch == nil || !ch.Enabled {
		return notifier.Failure("通知渠道已停用或删除", false, notifier.OutcomeRejected, nil)
	}
	plaintext, err := services.Secrets.Decrypt(ch.EncryptedConfig, ch.ID)
	if err != nil {
		return notifier.Failure("渠道凭据解密或解析失败", false, notifier.OutcomeRejected, nil)
	}
	cfg, err := notifier.ValidateConfigJSON(ch.Type, []byte(plaintext))
	if err != nil {
		return notifier.Failure("渠道凭据解密或解析失败", false, notifier.OutcomeRejected, nil)
	}
	if services.AssertActive != nil {
		if err := services.AssertActive(ctx); err != nil {
			return notifier.Failure("通知执行异常，发送结果未知", false, notifier.OutcomeUnknown, nil)
		}
	}
	n := services.notifierFor(ch.Type)
	if n == nil {
		return notifier.Failure("通知渠道类型不支持", false, notifier.OutcomeRejected, nil)
	}
	return n.Send(ctx, cfg, message)
}

// SendDelivery claims a pending delivery, sends the notification, and updates
// delivery state with exponential backoff (starting at 30s, max 5 attempts per
// round, respecting longer Retry-After) or unknown-outcome failure handling.
func SendDelivery(ctx context.Context, services *NotificationServices, deliveryID string) (string, error) {
	row, err := services.Repos.Deliveries.Claim(ctx, deliveryID, services.now())
	if err != nil {
		return "", err
	}
	if row == nil {
		return SendResultSkipped, nil
	}

	var item *db.FeedItem
	if row.ItemID != nil {
		item, err = services.Repos.Items.Get(ctx, *row.ItemID)
		if err != nil {
			return "", err
		}
	}

	var result notifier.DeliveryResult
	if item != nil {
		msg := buildItemMessage(*item)
		feed, err := services.Repos.Feeds.Get(ctx, item.FeedID)
		if err != nil {
			return "", err
		}
		if feed != nil {
			msg.FeedTitle = feed.Title
		}
		if item.PublishedAt != nil {
			iso := time.UnixMilli(*item.PublishedAt).UTC().Format("2006-01-02T15:04:05.000Z")
			msg.PublishedAt = &iso
		}
		result = sendToChannel(ctx, services, row.ChannelID, msg)
	} else {
		result = notifier.Failure("投递文章已删除", false, notifier.OutcomeRejected, nil)
	}

	completed := services.now()
	if result.OK {
		sentAt := completed
		var extID *string
		if result.ExternalMessageID != "" {
			v := result.ExternalMessageID
			extID = &v
		}
		if err := services.Repos.Deliveries.Update(ctx, row.ID, db.DeliveryUpdatePatch{
			Status:            db.Some(db.DeliveryStatusSent),
			SentAt:            db.Some(&sentAt),
			ExternalMessageID: db.Some(extID),
			LastError:         db.Some[*string](nil),
			NextAttemptAt:     db.Some[*int64](nil),
			UpdatedAt:         db.Some(completed),
		}); err != nil {
			return "", err
		}
		return SendResultSent, nil
	}

	retry := result.Retryable && result.Outcome == notifier.OutcomeRejected && row.Attempts < RetryMaxAttempts
	var nextAttempt *int64
	status := db.DeliveryStatusFailed
	if retry {
		status = db.DeliveryStatusPending
		shift := row.Attempts - 1
		if shift < 0 {
			shift = 0
		}
		backoffSec := RetryBaseSeconds * (1 << uint(shift))
		if result.RetryAfterSeconds != nil && *result.RetryAfterSeconds > backoffSec {
			backoffSec = *result.RetryAfterSeconds
		}
		next := completed + int64(backoffSec)*1000
		nextAttempt = &next
	}

	errText := result.Error
	if result.Outcome == notifier.OutcomeUnknown {
		errText = "发送结果未知；" + errText
	}
	if err := services.Repos.Deliveries.Update(ctx, row.ID, db.DeliveryUpdatePatch{
		Status:        db.Some(status),
		LastError:     db.Some(&errText),
		NextAttemptAt: db.Some(nextAttempt),
		UpdatedAt:     db.Some(completed),
	}); err != nil {
		return "", err
	}

	if nextAttempt != nil {
		if err := services.Queue.Enqueue(ctx, db.Job{
			Type:       db.JobTypeSendNotification,
			DeliveryID: row.ID,
		}, nextAttempt); err != nil {
			return "", err
		}
	}
	return status, nil
}

// RetryDelivery starts a new retry round (attempts=0) for a failed item delivery
// and enqueues a send_notification job.
func RetryDelivery(ctx context.Context, services *NotificationServices, deliveryID string) (bool, error) {
	ts := services.now()
	row, err := services.Repos.Deliveries.Retry(ctx, deliveryID, ts)
	if err != nil {
		return false, err
	}
	if row == nil {
		return false, nil
	}
	if err := services.Queue.Enqueue(ctx, db.Job{
		Type:       db.JobTypeSendNotification,
		DeliveryID: deliveryID,
	}, &ts); err != nil {
		return false, err
	}
	return true, nil
}

// TestChannel sends the fixed test notification to channelID without recording to deliveries.
func TestChannel(ctx context.Context, services *NotificationServices, channelID string) notifier.DeliveryResult {
	return sendToChannel(ctx, services, channelID, notifier.NotificationMessage{
		Title: "PushRSS测试通知",
		Body:  "收到此消息表示通知渠道配置成功。",
	})
}

// TestChannelAndRecord sends the fixed test notification and records the result
// (item_id = NULL) in the deliveries table.
func TestChannelAndRecord(ctx context.Context, services *NotificationServices, channelID string) (notifier.DeliveryResult, error) {
	result := TestChannel(ctx, services, channelID)
	var errPtr *string
	if !result.OK {
		e := result.Error
		errPtr = &e
	}
	if err := services.Repos.Channels.RecordTest(ctx, channelID, services.now(), errPtr); err != nil {
		return result, err
	}
	return result, nil
}
