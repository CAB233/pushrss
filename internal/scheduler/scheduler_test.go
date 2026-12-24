package scheduler_test

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"pushrss/internal/core"
	"pushrss/internal/db"
	"pushrss/internal/scheduler"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestSchedulerStartupNotifyBoundedWorkersAndGracefulShutdown(t *testing.T) {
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

		repos := db.NewRepositories(d)
		queue := db.NewQueue(d, nil)
		secrets, _ := core.NewSecretStore(base64.StdEncoding.EncodeToString([]byte(strings.Repeat("s", 32))))

		now := time.Now().UnixMilli()
		// Create 4 due feeds so startup scan enqueues all 4 and bounded pool (workers=2) processes them with max concurrency 2.
		for i := range 4 {
			if _, err := repos.Feeds.Save(ctx, db.Feed{
				ID:                fmt.Sprintf("f-%d", i),
				URL:               fmt.Sprintf("https://sched.example/feed-%d", i),
				Title:             fmt.Sprintf("Feed %d", i),
				NotificationLimit: 10,
				Enabled:           true,
				IntervalSeconds:   1800,
				NextFetchAt:       now - 1000,
				CreatedAt:         now - 2000,
				UpdatedAt:         now - 2000,
			}); err != nil {
				t.Fatal(err)
			}
		}

		var (
			inFlight      atomic.Int32
			maxConcurrent atomic.Int32
			totalFetches  atomic.Int32
		)
		client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			cur := inFlight.Add(1)
			for {
				prev := maxConcurrent.Load()
				if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(40 * time.Millisecond)
			inFlight.Add(-1)
			totalFetches.Add(1)
			xml := `<rss version="2.0"><channel><title>Sched</title><item><guid>1</guid><title>Item</title></item></channel></rss>`
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(xml))}, nil
		})}

		sched := scheduler.New(scheduler.Options{
			Queue: queue,
			Services: core.NotificationServices{
				Secrets: secrets,
			},
			FetchOptions: core.FetchOptions{
				Client: client,
			},
			Workers:              2,
			CheckInterval:        time.Hour,
			RecoverInterval:      time.Hour, // Long interval proves Notify() wakes workers immediately!
			FetchIntervalSeconds: new(900),
			OnError: func(err error) {
				t.Errorf("unexpected scheduler error: %v", err)
			},
		})

		sched.Start(ctx)
		defer sched.Close()

		// Advance fake clock past two 40ms batches (4 feeds / 2 workers = 80ms).
		synctest.Sleep(100 * time.Millisecond)
		if got := totalFetches.Load(); got != 4 {
			t.Fatalf("expected 4 startup fetches, got %d", got)
		}
		if maxC := maxConcurrent.Load(); maxC != 2 {
			t.Fatalf("expected bounded concurrency == 2, got %d", maxC)
		}

		// Verify startup scan synced non-custom feed interval to 900s.
		f0, _ := repos.Feeds.Get(ctx, "f-0")
		if f0.IntervalSeconds != 900 {
			t.Fatalf("expected synced interval 900, got %d", f0.IntervalSeconds)
		}

		// Enqueue a manual refresh and call Notify() -> must execute immediately even though RecoverInterval is 1h.
		if err := queue.Enqueue(ctx, db.Job{Type: db.JobTypeFetchFeed, FeedID: "f-0"}, new(time.Now().UnixMilli())); err != nil {
			t.Fatal(err)
		}
		sched.Notify()

		synctest.Sleep(50 * time.Millisecond)
		if got := totalFetches.Load(); got != 5 {
			t.Fatalf("expected Notify() to trigger 5th fetch immediately, got %d", got)
		}

		// Advance fake clock past 1h RecoverInterval/CheckInterval -> all 4 feeds (interval 900s) become due and are scanned.
		synctest.Sleep(time.Hour + 100*time.Millisecond)
		if got := totalFetches.Load(); got != 9 {
			t.Fatalf("expected periodic check to trigger 4 more fetches (total 9), got %d", got)
		}

		// Graceful Close returns promptly without leaking goroutines in the bubble.
		sched.Close()
	})
}
