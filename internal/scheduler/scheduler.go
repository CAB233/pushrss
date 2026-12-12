package scheduler

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"pushrss/internal/core"
	"pushrss/internal/db"
)

const (
	DefaultWorkers         = 4
	DefaultRecoverInterval = time.Second
	DefaultCheckInterval   = time.Minute
)

// Options configures a Scheduler instance.
type Options struct {
	Queue                *db.Queue
	Services             core.NotificationServices
	FetchOptions         core.FetchOptions
	Workers              int
	CheckInterval        time.Duration
	RecoverInterval      time.Duration
	FetchIntervalSeconds *int
	Now                  func() int64
	OnError              func(error)
}

// Scheduler coordinates periodic feed scanning, crash/lease/outbox recovery,
// and a bounded pool of job-consuming workers woken by events or ticks.
type Scheduler struct {
	queue                *db.Queue
	services             core.NotificationServices
	fetchOptions         core.FetchOptions
	workers              int
	checkIntervalMs      int64
	recoverInterval      time.Duration
	fetchIntervalSeconds *int
	now                  func() int64
	onError              func(error)

	wakeCh chan struct{}

	mu      sync.Mutex
	started bool
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// New constructs a Scheduler. Call Start to run it and Close to stop it gracefully.
func New(opts Options) *Scheduler {
	workers := opts.Workers
	if workers <= 0 {
		workers = DefaultWorkers
	}
	checkInterval := opts.CheckInterval
	if checkInterval <= 0 {
		checkInterval = DefaultCheckInterval
	}
	recoverInterval := opts.RecoverInterval
	if recoverInterval <= 0 {
		recoverInterval = DefaultRecoverInterval
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() int64 { return time.Now().UnixMilli() }
	}
	onError := opts.OnError
	if onError == nil {
		onError = func(err error) {
			slog.Error("后台任务执行失败，将在下一轮继续", "error", err)
		}
	}

	return &Scheduler{
		queue:                opts.Queue,
		services:             opts.Services,
		fetchOptions:         opts.FetchOptions,
		workers:              workers,
		checkIntervalMs:      checkInterval.Milliseconds(),
		recoverInterval:      recoverInterval,
		fetchIntervalSeconds: opts.FetchIntervalSeconds,
		now:                  nowFn,
		onError:              onError,
		wakeCh:               make(chan struct{}, workers),
	}
}

// Notify wakes idle workers so newly enqueued jobs execute immediately.
func (s *Scheduler) Notify() {
	for i := 0; i < s.workers; i++ {
		select {
		case s.wakeCh <- struct{}{}:
		default:
			return
		}
	}
}

// Start runs an immediate initial recovery/feed scan and launches the periodic
// recovery loop and bounded worker pool. Calling Start more than once is a no-op.
func (s *Scheduler) Start(parent context.Context) {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	s.cancel = cancel
	s.started = true
	s.mu.Unlock()

	// Immediate startup scan + recovery before entering periodic loop.
	lastCheckedAt := s.now()
	scanTrue := true
	if err := s.queue.Recover(ctx, db.FeedScanOptions{
		ScanFeeds:            &scanTrue,
		FetchIntervalSeconds: s.fetchIntervalSeconds,
	}); err != nil && ctx.Err() == nil {
		s.onError(err)
	}
	s.Notify()

	// Periodic recovery & due-feed scan loop.
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.runRecoveryLoop(ctx, lastCheckedAt)
	}()

	// Bounded worker pool.
	for i := 0; i < s.workers; i++ {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.runWorker(ctx)
		}()
	}
}

func (s *Scheduler) runRecoveryLoop(ctx context.Context, lastCheckedAt int64) {
	timer := time.NewTimer(s.recoverInterval)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			at := s.now()
			scanFeeds := at-lastCheckedAt >= s.checkIntervalMs
			if err := s.queue.Recover(ctx, db.FeedScanOptions{
				ScanFeeds:            &scanFeeds,
				FetchIntervalSeconds: s.fetchIntervalSeconds,
			}); err != nil {
				if ctx.Err() != nil {
					return
				}
				s.onError(err)
			} else if scanFeeds {
				lastCheckedAt = at
			}
			s.Notify()
			timer.Reset(s.recoverInterval)
		}
	}
}

func (s *Scheduler) runWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wakeCh:
			for ctx.Err() == nil {
				consumed, err := core.ConsumeJob(ctx, s.queue, s.services, s.fetchOptions)
				if err != nil {
					if ctx.Err() != nil {
						return
					}
					s.onError(err)
					break
				}
				if !consumed {
					break
				}
			}
		}
	}
}

// Close cancels the scheduler context and waits for all workers and the recovery loop to exit.
func (s *Scheduler) Close() {
	s.mu.Lock()
	cancel := s.cancel
	started := s.started
	s.mu.Unlock()

	if !started {
		return
	}
	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
}
