package processor

import (
	"context"
	"errors"
	"time"

	"github.com/l3uddz/autoscan"
	"github.com/rs/zerolog/log"
)

// pollInterval is the wait between queue polls when no scan is ready or delivery pauses on a store error.
const pollInterval = 15 * time.Second

// maxScanAttempts is how many times in a row a target can reject one scan
// before the worker sets the scan aside.
const maxScanAttempts = 5

// targetWorker holds the per-target client connection and consecutive scan-rejection state.
type targetWorker struct {
	Target
	client autoscan.Target

	// rejected is the scan revision that the target rejected last, and
	// rejections counts how many times in a row it rejected it.
	rejected   scanRevision
	rejections int

	// setAside reports whether the worker set a scan aside since the last
	// successful delivery.
	setAside bool
}

// scanRevision identifies a specific queued scan folder and its database revision.
type scanRevision struct {
	folder   string
	revision string
}

// runTarget delivers the scans of target until ctx ends.
func (p *Processor) runTarget(ctx context.Context, target *targetWorker) {
	for {
		wake := p.waitChannel()
		delay, idle, err := p.deliver(ctx, target)
		if err != nil && ctx.Err() == nil {
			log.Error().Err(err).Str("target", target.ID).Msg("Scan delivery paused")
			delay = pollInterval
		}
		if !idle {
			wake = nil
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-time.After(delay):
		}
	}
}

// deliver performs one delivery step for target, respecting backoff, establishing the client, and sending one scan.
func (p *Processor) deliver(ctx context.Context, target *targetWorker) (time.Duration, bool, error) {
	retry, err := p.store.retry(ctx, target.ID)
	if err != nil {
		return 0, false, err
	}
	if wait := time.Until(retry.next); wait > 0 {
		return wait, false, nil
	}
	if target.client == nil {
		if err := target.connect(ctx); err != nil {
			delay, retryErr := p.retryTarget(ctx, target, retry.delay, err)
			return delay, false, retryErr
		}
	}
	return p.deliverScan(ctx, target, retry.delay)
}

// connect opens a fresh target client, checks its availability, and caches it on target.
func (target *targetWorker) connect(ctx context.Context) error {
	client, err := target.Open(ctx)
	if err != nil {
		return err
	}
	if err := client.Available(ctx); err != nil {
		return err
	}
	target.client = client
	return nil
}

// deliverScan dequeues the next eligible scan for target, checks anchors, sends the scan, and records completion.
func (p *Processor) deliverScan(ctx context.Context, target *targetWorker, retryDelay time.Duration) (time.Duration, bool, error) {
	scan, err := p.store.GetAvailableScan(ctx, target.ID, time.Now().Add(-p.minimumAge))
	if errors.Is(err, errNoScans) {
		if retryDelay > 0 {
			if err := p.store.clearIdleRetry(ctx, target.ID); err != nil {
				return pollInterval, false, err
			}
		}
		return pollInterval, true, nil
	}
	if err != nil {
		return 0, false, err
	}
	if err := p.waitForAnchors(ctx); err != nil {
		return 0, false, err
	}
	err = target.client.Scan(ctx, scan.Scan)
	if err != nil {
		return p.handleScanError(ctx, target, scan, retryDelay, err)
	}
	result, err := p.store.completeDelivery(ctx, target.ID, scan)
	if err != nil {
		return 0, false, err
	}
	target.rejected, target.rejections, target.setAside = scanRevision{}, 0, false
	p.processed.Add(result.scans)
	return p.scanDelay, false, nil
}

// handleScanError skips missing folders/libraries, sets persistently rejected scans aside, or schedules target backoff.
func (p *Processor) handleScanError(ctx context.Context, target *targetWorker, scan queuedScan, retryDelay time.Duration, err error) (time.Duration, bool, error) {
	if errors.Is(err, autoscan.ErrNoLibrary) || errors.Is(err, autoscan.ErrFolderMissing) {
		delay, skipErr := p.skipScan(ctx, target, scan, err)
		return delay, false, skipErr
	}
	target.client = nil
	// A request that the shutdown stopped is no failure of the target.
	// The scan stays queued for the next start.
	if ctx.Err() != nil {
		return 0, false, ctx.Err()
	}
	if target.recordRejection(scan, err) {
		delay, setAsideErr := p.setScanAside(ctx, target, scan, err)
		return delay, false, setAsideErr
	}
	delay, retryErr := p.retryTarget(ctx, target, retryDelay, err)
	return delay, false, retryErr
}

// skipScan removes the delivery of a scan that the target has no folder for:
// reason is autoscan.ErrNoLibrary or autoscan.ErrFolderMissing. The target answered, so its client stays connected, and the
// skip does not count as a rejection. A scan that no target needs any more
// counts as processed, as it does after a delivery. If a newer event for
// the folder arrived during the delivery, the delivery stays for the new
// revision, and only the skip of that revision counts.
func (p *Processor) skipScan(ctx context.Context, target *targetWorker, scan queuedScan, reason error) (time.Duration, error) {
	result, err := p.store.dropDelivery(ctx, target.ID, scan)
	if err != nil {
		return 0, err
	}
	if !result.removed {
		return p.scanDelay, nil
	}
	p.processed.Add(result.scans)
	p.skipped.Add(1)
	log.Warn().Err(reason).Str("target", target.ID).Msg("Scan skipped, target has no folder to scan")
	return p.scanDelay, nil
}

// recordRejection counts a failed delivery of scan and reports whether the worker
// sets the scan aside. An error that means that the target is unavailable
// does not count. A failed scan resets the client, so each counted failure
// after the first follows a successful availability check. The worker sets
// aside at most one scan between two successful deliveries, because a target
// that rejects every scan is broken and must keep its scans.
func (target *targetWorker) recordRejection(scan queuedScan, err error) bool {
	if errors.Is(err, autoscan.ErrTargetUnavailable) {
		return false
	}
	current := scanRevision{folder: scan.Folder, revision: scan.revision}
	if target.rejected != current {
		target.rejected, target.rejections = current, 0
	}
	target.rejections++
	return target.rejections >= maxScanAttempts && !target.setAside
}

// setScanAside removes the delivery of scan to target without counting it
// as processed. Delivery continues with the next scan. If a newer event for
// the folder arrived during the delivery, the delivery stays for the new
// revision, and the worker can still set aside a scan.
func (p *Processor) setScanAside(ctx context.Context, target *targetWorker, scan queuedScan, failure error) (time.Duration, error) {
	result, err := p.store.dropDelivery(ctx, target.ID, scan)
	if err != nil {
		return 0, errors.Join(failure, err)
	}
	target.rejected, target.rejections = scanRevision{}, 0
	if !result.removed {
		return p.scanDelay, nil
	}
	target.setAside = true
	log.Error().
		Err(failure).
		Str("target", target.ID).
		Str("path", scan.Folder).
		Int("attempts", maxScanAttempts).
		Msg("Target keeps rejecting scan, scan set aside")
	return p.scanDelay, nil
}

// retryTarget records failure and the retry delay of target. If ctx ended,
// the failure came from the shutdown, so it records nothing.
func (p *Processor) retryTarget(ctx context.Context, target *targetWorker, previous time.Duration, failure error) (time.Duration, error) {
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	delay := min(time.Hour, max(15*time.Second, 2*previous))
	if err := p.store.recordFailure(ctx, target.ID, delay, time.Now().Add(delay), failure.Error()); err != nil {
		return 0, errors.Join(failure, err)
	}
	log.Warn().Err(failure).Str("target", target.ID).Dur("retry_in", delay).Msg("Target delivery failed")
	return delay, nil
}
