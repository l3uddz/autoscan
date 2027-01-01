package processor

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/l3uddz/autoscan"
)

// Status is the JSON-serializable health and delivery snapshot reported by Processor.Status.
type Status struct {
	CanDeliver       bool             `json:"can_deliver"`
	Blockers         []string         `json:"blockers"`
	OldestPendingAge *int64           `json:"oldest_pending_scan_age_seconds"`
	Targets          []DeliveryStatus `json:"targets"`
}

// DeliveryStatus is the JSON-serializable per-target queue and retry snapshot included in Status.
type DeliveryStatus struct {
	ID        string     `json:"id"`
	Pending   int        `json:"pending"`
	LastError string     `json:"last_error"`
	NextRetry *time.Time `json:"next_retry"`
}

// Status returns the current delivery readiness, active blockers, oldest pending scan age, and per-target state.
func (p *Processor) Status(ctx context.Context) Status {
	status := Status{Blockers: []string{}, Targets: []DeliveryStatus{}}
	// Start the anchor check before the database read, so that a slow check
	// cannot use up the time that the read needs.
	var anchors *anchorProbe
	if len(p.anchors) != 0 {
		anchors = p.probeAnchors()
	}
	// Compare the queue state with the time of its read, not with the time
	// after the anchor wait.
	now := time.Now()
	targets, oldest, hasOldest, err := p.store.queueStatus(ctx)
	if anchors != nil && anchors.wait(ctx) != nil {
		status.Blockers = append(status.Blockers, "anchor_unavailable")
	}
	if len(p.targets) == 0 {
		status.Blockers = append(status.Blockers, "no_targets")
	}
	if err != nil {
		status.Blockers = append(status.Blockers, "database_unavailable")
		return status
	}
	if hasOldest {
		age := int64(max(0, now.Sub(oldest)) / time.Second)
		status.OldestPendingAge = &age
	}
	var hasReadyTarget bool
	status.Targets, hasReadyTarget = p.deliveryStatuses(targets, now)
	status.CanDeliver = len(status.Blockers) == 0 && hasReadyTarget
	return status
}

// deliveryStatuses maps persisted TargetStatus records to public DeliveryStatus entries and reports if any target is ready.
func (p *Processor) deliveryStatuses(targets []TargetStatus, now time.Time) ([]DeliveryStatus, bool) {
	byID := make(map[string]TargetStatus, len(targets))
	for _, target := range targets {
		byID[target.ID] = target
	}
	deliveries := make([]DeliveryStatus, 0, len(p.targets))
	ready := false
	for _, configured := range p.targets {
		target, ok := byID[configured.ID]
		if !ok {
			continue
		}
		delivery := DeliveryStatus{ID: configured.StatusLabel, Pending: target.Pending, LastError: publicTargetError(target.LastError)}
		// The retry record stays until a delivery succeeds, so only a future
		// retry time means that the worker waits. This matches deliver.
		if target.NextRetry.After(now) {
			delivery.NextRetry = &target.NextRetry
		} else {
			ready = true
		}
		deliveries = append(deliveries, delivery)
	}
	return deliveries, ready
}

// publicTargetError redacts internal target errors to either ErrTargetUnavailable or a generic request-failure message.
func publicTargetError(message string) string {
	// Target errors can include URLs, headers, or response bodies with credentials.
	if message == "" {
		return ""
	}
	unavailable := autoscan.ErrTargetUnavailable.Error()
	if message == unavailable || strings.HasSuffix(message, ": "+unavailable) {
		return unavailable
	}
	return "target request failed"
}

// queueStatus reads target statuses and the oldest queued scan time inside a read-only transaction.
func (store *datastore) queueStatus(ctx context.Context) ([]TargetStatus, time.Time, bool, error) {
	// A read-only transaction takes no write lock, so /status answers while
	// another process writes.
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, time.Time{}, false, err
	}
	defer tx.Rollback()

	targets, err := targetStatuses(ctx, tx)
	if err != nil {
		return nil, time.Time{}, false, err
	}
	oldest, ok, err := oldestPendingScan(ctx, tx)
	return targets, oldest, ok, err
}

// oldestPendingScan returns the earliest queued scan timestamp in tx, or false when the queue is empty.
func oldestPendingScan(ctx context.Context, tx *sql.Tx) (time.Time, bool, error) {
	// The datastore stores scan times in UTC, so the text order is time order.
	// The scan_time index gives the oldest row without a sort.
	var oldest time.Time
	err := tx.QueryRowContext(ctx, `SELECT time FROM scan ORDER BY time LIMIT 1`).Scan(&oldest)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	return oldest, true, nil
}
