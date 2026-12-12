package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const (
	// LeaseDuration is the job lease window (60 seconds).
	LeaseDuration = 60 * time.Second
	// LeaseRenewInterval is the lease renewal interval (20 seconds).
	LeaseRenewInterval = 20 * time.Second

	leaseMS              int64 = 60_000
	jobMaxAttempts             = 5
	jobRetryBaseMS       int64 = 30_000
	jobRetentionDuration int64 = 30 * 86_400_000
)

// Queue is a SQLite-backed persistent job queue with lease management and crash recovery.
type Queue struct {
	sqlDB         *sql.DB
	now           func() int64
	renewInterval time.Duration
}

// NewQueue creates a Queue backed by d. If now is nil, time.Now().UnixMilli is used.
func NewQueue(d *DB, now func() int64) *Queue {
	if now == nil {
		now = func() int64 { return time.Now().UnixMilli() }
	}
	return &Queue{
		sqlDB:         d.sqlDB,
		now:           now,
		renewInterval: LeaseRenewInterval,
	}
}

// SetRenewInterval overrides the lease renewal interval (useful in tests).
func (q *Queue) SetRenewInterval(d time.Duration) {
	if d > 0 {
		q.renewInterval = d
	}
}

func (q *Queue) insertJob(ctx context.Context, conn *sql.Conn, job Job, availableAt int64) error {
	payload, err := json.Marshal(job)
	if err != nil {
		return err
	}
	ts := q.now()
	_, err = conn.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO jobs(id, type, payload, available_at, created_at, updated_at) VALUES(?, ?, ?, ?, ?, ?)`,
		NewUUID(), job.Type, string(payload), availableAt, ts, ts,
	)
	return err
}

func (q *Queue) scheduleJob(ctx context.Context, conn *sql.Conn, job Job, availableAt int64) error {
	if err := q.insertJob(ctx, conn, job, availableAt); err != nil {
		return err
	}
	_, err := conn.ExecContext(
		ctx,
		`UPDATE jobs
		 SET available_at = min(available_at, ?), updated_at = ?
		 WHERE type = ? AND status = 'pending'
		   AND coalesce(json_extract(payload, '$.feedId'), json_extract(payload, '$.deliveryId')) = ?`,
		availableAt, q.now(), job.Type, job.TargetID(),
	)
	return err
}

// Enqueue persists a job (deduplicated on active target) and pulls forward available_at if earlier.
func (q *Queue) Enqueue(ctx context.Context, job Job, availableAt *int64) error {
	at := q.now()
	if availableAt != nil {
		at = *availableAt
	}
	return withImmediateTx(ctx, q.sqlDB, func(conn *sql.Conn) error {
		return q.scheduleJob(ctx, conn, job, at)
	})
}

func (q *Queue) owns(ctx context.Context, conn *sql.Conn, claim *ClaimedJob) error {
	var id string
	err := conn.QueryRowContext(
		ctx,
		`SELECT id FROM jobs WHERE id = ? AND status = 'running' AND lock_token = ? AND locked_until > ?`,
		claim.ID, claim.Token, q.now(),
	).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrLeaseExpired
	}
	return err
}

// AssertActive checks that claim still holds a valid lease.
func (q *Queue) AssertActive(ctx context.Context, claim *ClaimedJob) error {
	return withImmediateTx(ctx, q.sqlDB, func(conn *sql.Conn) error {
		return q.owns(ctx, conn, claim)
	})
}

// Recover recovers expired leases, drains notification_outbox into deliveries,
// ensures pending deliveries have send_notification jobs, optionally syncs non-custom
// feed intervals and enqueues due fetch_feed jobs, and purges jobs older than 30 days.
func (q *Queue) Recover(ctx context.Context, opts FeedScanOptions) error {
	return withImmediateTx(ctx, q.sqlDB, func(conn *sql.Conn) error {
		// 1. Recover expired running jobs.
		type expiredRow struct {
			id      string
			payload string
		}
		var expired []expiredRow
		rows, err := conn.QueryContext(
			ctx,
			`SELECT id, payload FROM jobs WHERE status = 'running' AND locked_until <= ?`,
			q.now(),
		)
		if err != nil {
			return err
		}
		for rows.Next() {
			var r expiredRow
			if err := rows.Scan(&r.id, &r.payload); err != nil {
				rows.Close()
				return err
			}
			expired = append(expired, r)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		for _, r := range expired {
			var job Job
			if err := json.Unmarshal([]byte(r.payload), &job); err != nil {
				return err
			}
			if job.Type == JobTypeSendNotification {
				if _, err := conn.ExecContext(
					ctx,
					`UPDATE deliveries
					 SET status = 'failed', last_error = '发送结果未知；任务执行中断，请手动重试', next_attempt_at = NULL, updated_at = ?
					 WHERE id = ? AND status = 'sending'`,
					q.now(), job.DeliveryID,
				); err != nil {
					return err
				}
			}
			ts := q.now()
			if _, err := conn.ExecContext(
				ctx,
				`UPDATE jobs
				 SET status = CASE WHEN attempts >= ? THEN 'failed' ELSE 'pending' END,
				     locked_until = NULL, lock_token = NULL, available_at = ?, updated_at = ?, last_error = '任务租约过期'
				 WHERE id = ?`,
				jobMaxAttempts, ts, ts, r.id,
			); err != nil {
				return err
			}
		}

		// 2. Drain notification_outbox -> deliveries atomically.
		var outboxItems []string
		rows, err = conn.QueryContext(ctx, `SELECT item_id FROM notification_outbox LIMIT 100`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var itemID string
			if err := rows.Scan(&itemID); err != nil {
				rows.Close()
				return err
			}
			outboxItems = append(outboxItems, itemID)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		for _, itemID := range outboxItems {
			var channelIDs []string
			cRows, err := conn.QueryContext(
				ctx,
				`SELECT c.id FROM notification_channels c
				 JOIN subscriptions s ON s.channel_id = c.id
				 JOIN feed_items i ON i.feed_id = s.feed_id
				 WHERE i.id = ? AND c.enabled = 1`,
				itemID,
			)
			if err != nil {
				return err
			}
			for cRows.Next() {
				var cid string
				if err := cRows.Scan(&cid); err != nil {
					cRows.Close()
					return err
				}
				channelIDs = append(channelIDs, cid)
			}
			if err := cRows.Err(); err != nil {
				cRows.Close()
				return err
			}
			cRows.Close()

			for _, cid := range channelIDs {
				ts := q.now()
				if _, err := conn.ExecContext(
					ctx,
					`INSERT OR IGNORE INTO deliveries(id, item_id, channel_id, created_at, updated_at, next_attempt_at)
					 VALUES(?, ?, ?, ?, ?, ?)`,
					NewUUID(), itemID, cid, ts, ts, ts,
				); err != nil {
					return err
				}
			}
			if _, err := conn.ExecContext(ctx, `DELETE FROM notification_outbox WHERE item_id = ?`, itemID); err != nil {
				return err
			}
		}

		// 3. Ensure pending deliveries without active jobs have send_notification jobs.
		type pendingDelivery struct {
			id            string
			nextAttemptAt sql.NullInt64
		}
		var pending []pendingDelivery
		rows, err = conn.QueryContext(
			ctx,
			`SELECT d.id, d.next_attempt_at FROM deliveries d
			 WHERE d.status = 'pending'
			   AND NOT EXISTS(
			     SELECT 1 FROM jobs j
			     WHERE j.type = 'send_notification'
			       AND json_extract(j.payload, '$.deliveryId') = d.id
			       AND j.status IN ('pending', 'running')
			   )
			 ORDER BY d.next_attempt_at LIMIT 100`,
		)
		if err != nil {
			return err
		}
		for rows.Next() {
			var p pendingDelivery
			if err := rows.Scan(&p.id, &p.nextAttemptAt); err != nil {
				rows.Close()
				return err
			}
			pending = append(pending, p)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		for _, p := range pending {
			at := q.now()
			if p.nextAttemptAt.Valid {
				at = p.nextAttemptAt.Int64
			}
			if err := q.insertJob(ctx, conn, Job{Type: JobTypeSendNotification, DeliveryID: p.id}, at); err != nil {
				return err
			}
		}

		// 4. Optional feed scan + non-custom interval sync.
		scanFeeds := opts.ScanFeeds == nil || *opts.ScanFeeds
		if scanFeeds {
			if opts.FetchIntervalSeconds != nil {
				sec := *opts.FetchIntervalSeconds
				if _, err := conn.ExecContext(
					ctx,
					`UPDATE feeds
					 SET next_fetch_at = next_fetch_at + (? - interval_seconds) * 1000,
					     interval_seconds = ?
					 WHERE interval_seconds <> ? AND custom_interval = 0`,
					sec, sec, sec,
				); err != nil {
					return err
				}
			}
			var dueFeedIDs []string
			rows, err = conn.QueryContext(
				ctx,
				`SELECT f.id FROM feeds f
				 WHERE f.enabled = 1 AND f.next_fetch_at <= ?
				   AND NOT EXISTS(
				     SELECT 1 FROM jobs j
				     WHERE j.type = 'fetch_feed'
				       AND json_extract(j.payload, '$.feedId') = f.id
				       AND j.status IN ('pending', 'running')
				   )
				 ORDER BY f.next_fetch_at LIMIT 100`,
				q.now(),
			)
			if err != nil {
				return err
			}
			for rows.Next() {
				var fid string
				if err := rows.Scan(&fid); err != nil {
					rows.Close()
					return err
				}
				dueFeedIDs = append(dueFeedIDs, fid)
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return err
			}
			rows.Close()

			for _, fid := range dueFeedIDs {
				if err := q.insertJob(ctx, conn, Job{Type: JobTypeFetchFeed, FeedID: fid}, q.now()); err != nil {
					return err
				}
			}
		}

		// 5. Purge completed/failed jobs older than 30 days.
		if _, err := conn.ExecContext(
			ctx,
			`DELETE FROM jobs WHERE status IN ('completed', 'failed') AND updated_at < ?`,
			q.now()-jobRetentionDuration,
		); err != nil {
			return err
		}
		return nil
	})
}

// Claim atomically claims the earliest due pending job with a 60s lease.
// Returns (nil, nil) if no job is ready.
func (q *Queue) Claim(ctx context.Context) (*ClaimedJob, error) {
	var claimed *ClaimedJob
	err := withImmediateTx(ctx, q.sqlDB, func(conn *sql.Conn) error {
		token := NewUUID()
		ts := q.now()
		var (
			id       string
			payload  string
			attempts int
		)
		err := conn.QueryRowContext(
			ctx,
			`UPDATE jobs
			 SET status = 'running', attempts = attempts + 1, lock_token = ?, locked_until = ?, updated_at = ?
			 WHERE id = (
			   SELECT id FROM jobs WHERE status = 'pending' AND available_at <= ? ORDER BY available_at, id LIMIT 1
			 )
			 RETURNING id, payload, attempts`,
			token, ts+leaseMS, ts, ts,
		).Scan(&id, &payload, &attempts)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var job Job
		if err := json.Unmarshal([]byte(payload), &job); err != nil {
			return err
		}
		claimed = &ClaimedJob{
			ID:       id,
			Token:    token,
			Job:      job,
			Attempts: attempts,
		}
		return nil
	})
	return claimed, err
}

// Renew extends a claimed job's lease by 60 seconds if still owned.
func (q *Queue) Renew(ctx context.Context, claim *ClaimedJob) error {
	return withImmediateTx(ctx, q.sqlDB, func(conn *sql.Conn) error {
		if err := q.owns(ctx, conn, claim); err != nil {
			return err
		}
		_, err := conn.ExecContext(
			ctx,
			`UPDATE jobs SET locked_until = ? WHERE id = ? AND lock_token = ?`,
			q.now()+leaseMS, claim.ID, claim.Token,
		)
		return err
	})
}

// Finish completes or fails a claimed job while verifying lease ownership.
func (q *Queue) Finish(ctx context.Context, claim *ClaimedJob, failed bool) error {
	return withImmediateTx(ctx, q.sqlDB, func(conn *sql.Conn) error {
		if err := q.owns(ctx, conn, claim); err != nil {
			return err
		}
		if failed && claim.Job.Type == JobTypeSendNotification {
			if _, err := conn.ExecContext(
				ctx,
				`UPDATE deliveries
				 SET status = 'failed', last_error = '发送结果未知；任务执行异常，请手动重试', next_attempt_at = NULL, updated_at = ?
				 WHERE id = ? AND status = 'sending'`,
				q.now(), claim.Job.DeliveryID,
			); err != nil {
				return err
			}
		}
		status := JobStatusCompleted
		var lastErr any
		if failed {
			if claim.Attempts >= jobMaxAttempts {
				status = JobStatusFailed
			} else {
				status = JobStatusPending
			}
			lastErr = "任务执行失败"
		}
		shift := claim.Attempts - 1
		if shift < 0 {
			shift = 0
		}
		ts := q.now()
		availableAt := ts + jobRetryBaseMS*(int64(1)<<uint(shift))
		_, err := conn.ExecContext(
			ctx,
			`UPDATE jobs
			 SET status = ?, available_at = ?, locked_until = NULL, lock_token = NULL, last_error = ?, updated_at = ?
			 WHERE id = ? AND lock_token = ?`,
			status, availableAt, lastErr, ts, claim.ID, claim.Token,
		)
		return err
	})
}

// Repositories returns a lease-checked Repositories whose every SQL operation
// verifies claim ownership inside a BEGIN IMMEDIATE transaction before running.
func (q *Queue) Repositories(claim *ClaimedJob) *Repositories {
	return newRepositoriesWithRunner(func(ctx context.Context, fn func(qr sqlQuerier) error) error {
		return withImmediateTx(ctx, q.sqlDB, func(conn *sql.Conn) error {
			if err := q.owns(ctx, conn, claim); err != nil {
				return err
			}
			return fn(conn)
		})
	})
}

// ClaimedQueue returns a JobQueue that verifies claim ownership before enqueuing.
func (q *Queue) ClaimedQueue(claim *ClaimedJob) JobQueue {
	return &claimedJobQueue{q: q, claim: claim}
}

type claimedJobQueue struct {
	q     *Queue
	claim *ClaimedJob
}

func (c *claimedJobQueue) Enqueue(ctx context.Context, job Job, availableAt *int64) error {
	at := c.q.now()
	if availableAt != nil {
		at = *availableAt
	}
	return withImmediateTx(ctx, c.q.sqlDB, func(conn *sql.Conn) error {
		if err := c.q.owns(ctx, conn, c.claim); err != nil {
			return err
		}
		return c.q.scheduleJob(ctx, conn, job, at)
	})
}

// JobHandler executes a claimed job with lease-checked repositories, queue, and assertActive callback.
type JobHandler func(
	ctx context.Context,
	claim *ClaimedJob,
	repos *Repositories,
	queue JobQueue,
	assertActive func(context.Context) error,
) error

// Consume claims one due job, runs periodic lease renewal until handler completes,
// and records completion or failure. Returns (true, nil) if a job was processed,
// (false, nil) if no job was due.
func (q *Queue) Consume(ctx context.Context, handler JobHandler) (bool, error) {
	claim, err := q.Claim(ctx)
	if err != nil {
		return false, err
	}
	if claim == nil {
		return false, nil
	}

	renewCtx, cancelRenew := context.WithCancel(context.Background())
	renewDone := make(chan struct{})
	go func() {
		defer close(renewDone)
		ticker := time.NewTicker(q.renewInterval)
		defer ticker.Stop()
		for {
			select {
			case <-renewCtx.Done():
				return
			case <-ticker.C:
				// Ignore errors: losing the lease will cause repositories/assertActive to reject writes.
				_ = q.Renew(renewCtx, claim)
			}
		}
	}()

	stopRenew := func() {
		cancelRenew()
		<-renewDone
	}

	handleErr := handler(
		ctx,
		claim,
		q.Repositories(claim),
		q.ClaimedQueue(claim),
		func(c context.Context) error { return q.AssertActive(c, claim) },
	)

	stopRenew()

	finishCtx := context.Background()
	if handleErr != nil {
		// Ignore finish error if lease was lost; next recovery handles expired leases.
		_ = q.Finish(finishCtx, claim, true)
	} else {
		if err := q.Finish(finishCtx, claim, false); err != nil {
			_ = q.Finish(finishCtx, claim, true)
		}
	}
	return true, nil
}
