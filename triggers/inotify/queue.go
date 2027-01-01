package inotify

import (
	"context"
	"path/filepath"
	"time"

	"github.com/rs/zerolog"

	"github.com/l3uddz/autoscan"
)

// Debounce, retry backoff, and shutdown flush timing constants for the inotify queue.
const (
	// queueDelay is how long a path waits after its last event.
	// Further events for the same path in that time restart the wait.
	queueDelay = 10 * time.Second

	// queueInterval is how often the queue looks for paths that are ready.
	queueInterval = time.Second

	queueRetryMin = time.Second
	queueRetryMax = time.Minute

	// flushRetryTimeout and flushRetryDelay bound how long shutdown retries a
	// failed final flush (for example, a transient SQLite lock while active
	// deliveries finish) before giving up so shutdown stays within its budget.
	flushRetryTimeout = 2 * time.Second
	flushRetryDelay   = 100 * time.Millisecond
)

// pendingScan tracks when a debounced folder is next ready to send and its current retry backoff.
type pendingScan struct {
	readyAt    time.Time
	retryDelay time.Duration
}

// A queue holds filesystem paths until the processor accepts them.
// Only the worker goroutine reads or writes scans.
type queue struct {
	callback autoscan.ProcessorFunc
	log      zerolog.Logger
	priority int
	inputs   chan string
	done     chan struct{}
	scans    map[string]pendingScan
}

// newQueue creates a debounce queue and starts its background worker goroutine.
func newQueue(ctx context.Context, cb autoscan.ProcessorFunc, log zerolog.Logger, priority int) *queue {
	q := &queue{
		callback: cb,
		log:      log,
		priority: priority,
		inputs:   make(chan string),
		done:     make(chan struct{}),
		scans:    make(map[string]pendingScan),
	}

	go q.worker(ctx)

	return q
}

// stop closes the input channel and waits for the queue worker to flush and exit.
func (q *queue) stop() {
	close(q.inputs)
	<-q.done
}

// worker debounces incoming paths and flushes pending scans as soon as ctx
// ends or inputs closes, so a stalled filesystem walk in the event worker
// cannot delay saving scans from healthy roots during shutdown.
func (q *queue) worker(ctx context.Context) {
	defer close(q.done)
	ticker := time.NewTicker(queueInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			q.flush(ctx)
			return

		case path, ok := <-q.inputs:
			if !ok {
				q.flush(ctx)
				return
			}
			q.enqueue(path)

		case <-ticker.C:
			q.process(ctx)
		}
	}
}

// enqueue schedules or extends the debounce deadline for path without shortening an active retry backoff.
func (q *queue) enqueue(path string) {
	scan := q.scans[path]
	// A new event restarts the normal wait without shortening a retry.
	if readyAt := time.Now().Add(queueDelay); readyAt.After(scan.readyAt) {
		scan.readyAt = readyAt
		q.scans[path] = scan
	}
}

// pendingScans builds the slice of cleaned autoscan.Scan entries currently waiting in q.
func (q *queue) pendingScans() []autoscan.Scan {
	now := time.Now()
	scans := make([]autoscan.Scan, 0, len(q.scans))
	for path := range q.scans {
		scans = append(scans, autoscan.Scan{
			Folder:   filepath.Clean(path),
			Priority: q.priority,
			Time:     now,
		})
	}
	return scans
}

// clearFlushed empties q.scans and logs each flushed folder.
func (q *queue) clearFlushed(scans []autoscan.Scan) {
	clear(q.scans)
	for _, scan := range scans {
		q.log.Info().
			Str("path", scan.Folder).
			Msg("Scan flushed to processor")
	}
}

// flush delivers all pending scans during shutdown, retrying transient failures until flushRetryTimeout elapses.
func (q *queue) flush(ctx context.Context) {
	if len(q.scans) == 0 {
		return
	}

	scans := q.pendingScans()
	deadline := time.Now().Add(flushRetryTimeout)
	flushCtx, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	defer cancel()

	var err error
	for time.Now().Before(deadline) {
		if err = q.callback(flushCtx, scans...); err == nil {
			q.clearFlushed(scans)
			return
		}
		// The shutdown deadline is the only cancellation of flushCtx.
		time.Sleep(min(flushRetryDelay, time.Until(deadline)))
	}
	q.log.Error().
		Err(err).
		Int("count", len(scans)).
		Msg("Failed flushing pending scans to processor during shutdown")
}

// process dispatches every queued scan whose readyAt timestamp has been reached.
func (q *queue) process(ctx context.Context) {
	for path, scan := range q.scans {
		if ctx.Err() != nil {
			return
		}
		if now := time.Now(); !now.Before(scan.readyAt) {
			q.send(ctx, path, scan, now)
		}
	}
}

// send invokes q.callback for path, removing it on success or scheduling exponential backoff on failure.
func (q *queue) send(ctx context.Context, path string, scan pendingScan, now time.Time) {
	err := q.callback(ctx, autoscan.Scan{
		Folder:   filepath.Clean(path),
		Priority: q.priority,
		Time:     now,
	})
	if err == nil {
		delete(q.scans, path)
		q.log.Info().
			Str("path", path).
			Msg("Scan moved to processor")
		return
	}
	if ctx.Err() != nil {
		return
	}

	scan.retryDelay = min(queueRetryMax, max(queueRetryMin, 2*scan.retryDelay))
	scan.readyAt = time.Now().Add(scan.retryDelay)
	q.scans[path] = scan
	q.log.Error().
		Err(err).
		Str("path", path).
		Dur("retry_delay", scan.retryDelay).
		Msg("Failed moving scan to processor, will retry")
}
