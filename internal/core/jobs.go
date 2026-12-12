package core

import (
	"context"
	"errors"

	"pushrss/internal/db"
)

// HandleJob executes a single fetch_feed or send_notification job.
func HandleJob(ctx context.Context, services *NotificationServices, job db.Job, fetchOpts FetchOptions) error {
	if job.Type == db.JobTypeSendNotification {
		_, err := SendDelivery(ctx, services, job.DeliveryID)
		return err
	}
	if fetchOpts.Now == nil && services.Now != nil {
		fetchOpts.Now = services.Now
	}
	result, err := FetchFeed(ctx, services.Repos, job.FeedID, fetchOpts)
	if err != nil {
		return err
	}
	if result.Status == FetchStatusFailed {
		return errors.New("Feed 任务执行失败")
	}
	if result.Status == FetchStatusUpdated {
		if _, err := DispatchItems(ctx, services, result.NotificationItems); err != nil {
			return err
		}
	}
	return nil
}

// ConsumeJob claims one due job from queue, runs HandleJob with lease-checked
// repositories and queue, and finishes the job.
func ConsumeJob(
	ctx context.Context,
	queue *db.Queue,
	baseServices NotificationServices,
	fetchOpts FetchOptions,
) (bool, error) {
	return queue.Consume(ctx, func(
		c context.Context,
		claim *db.ClaimedJob,
		repos *db.Repositories,
		claimedQueue db.JobQueue,
		assertActive func(context.Context) error,
	) error {
		svc := baseServices
		svc.Repos = repos
		svc.Queue = claimedQueue
		svc.AssertActive = assertActive
		return HandleJob(c, &svc, claim.Job, fetchOpts)
	})
}
