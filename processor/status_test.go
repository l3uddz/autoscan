package processor

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/l3uddz/autoscan"
)

// TestStatusReadyAfterReconnectWithYoungScans verifies Status reports a target ready once its retry ends even while
// queued scans are still younger than MinimumAge.
func TestStatusReadyAfterReconnectWithYoungScans(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var failed atomic.Bool
		target := Target{ID: "plex", Open: func(context.Context) (autoscan.Target, error) {
			if failed.CompareAndSwap(false, true) {
				return nil, errors.New("offline")
			}
			return &fakeTarget{}, nil
		}}
		proc := testProcessorWithConfig(t, Config{MinimumAge: time.Hour, Targets: []Target{target}})
		if err := proc.Add(t.Context(), autoscan.Scan{Folder: "young", Time: time.Now()}); err != nil {
			t.Fatal(err)
		}
		defer startProcessor(t, proc)()

		time.Sleep(15 * time.Second)
		synctest.Wait()
		status := proc.Status(t.Context())
		if !status.CanDeliver || len(status.Targets) != 1 || status.Targets[0].Pending != 1 || status.Targets[0].NextRetry != nil {
			t.Fatalf("status after reconnect = %+v, want a ready target with one pending scan", status)
		}
		if age := status.OldestPendingAge; age == nil || *age != 15 {
			t.Errorf("OldestPendingAge = %v, want 15 seconds", age)
		}
		if got := status.Targets[0].LastError; got != "target request failed" {
			t.Errorf("LastError = %q, want the redacted failure until delivery", got)
		}
	})
}

// TestStatusStopsWaitingForHungAnchorCheck verifies Status respects ctx deadlines on a shared hung anchor check while
// returning the earlier queue snapshot.
func TestStatusStopsWaitingForHungAnchorCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		anchor := filepath.Join(t.TempDir(), "mount.anchor")
		if err := os.WriteFile(anchor, nil, 0600); err != nil {
			t.Fatal(err)
		}
		proc := testProcessorWithConfig(t, Config{Anchors: []string{anchor}, Targets: []Target{connectedTarget("plex", &fakeTarget{})}})
		retryAt := time.Now().Add(time.Second)
		if err := proc.store.recordFailure(t.Context(), "plex", 15*time.Second, retryAt, "offline"); err != nil {
			t.Fatal(err)
		}
		hung := hangAnchorCheck(proc)

		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		start := time.Now()
		status := proc.Status(ctx)
		if waited := time.Since(start); waited != 2*time.Second {
			t.Errorf("Status waited %v, want the 2s deadline", waited)
		}
		if !slices.Equal(status.Blockers, []string{"anchor_unavailable"}) || len(status.Targets) != 1 {
			t.Fatalf("status = %+v, want only the anchor blocker and the target state", status)
		}
		// The retry time passes during the wait, but the target state is from before it.
		if next := status.Targets[0].NextRetry; next == nil || !next.Equal(retryAt) {
			t.Errorf("next retry = %v, want %v from the time of the queue read", next, retryAt)
		}
		if proc.anchorProbe != hung {
			t.Error("Status started a second anchor check while one was running")
		}
	})
}

// TestStatusReadsWhileAnotherProcessWrites verifies read-only queueStatus succeeds while another connection holds a
// write lock.
func TestStatusReadsWhileAnotherProcessWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "autoscan.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_txlock=immediate&_pragma=busy_timeout(100)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	proc := processorWithDB(t, db, Config{})

	other, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	lock, err := other.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback()
	if _, err := lock.Exec(`INSERT INTO scan_target (id) VALUES ('other')`); err != nil {
		t.Fatal(err)
	}

	if _, _, _, err := proc.store.queueStatus(t.Context()); err != nil {
		t.Errorf("queueStatus returned %v while another process holds the write lock", err)
	}
}

// TestStatusReportsOnlyConfiguredTargetsWithStoredState verifies Status omits deleted target rows and redacts target
// error details to public messages.
func TestStatusReportsOnlyConfiguredTargetsWithStoredState(t *testing.T) {
	proc := testProcessorWithConfig(t, Config{Targets: []Target{
		{ID: "removed"}, {ID: "one", StatusLabel: "plex-1"}, {ID: "two", StatusLabel: "plex-2"},
	}})
	if _, err := proc.store.db.Exec("DELETE FROM scan_target WHERE id = 'removed'"); err != nil {
		t.Fatal(err)
	}
	unavailable := autoscan.ErrTargetUnavailable.Error()
	retry := time.Now().Add(time.Hour)
	if err := proc.store.recordFailure(t.Context(), "one", time.Hour, retry, unavailable); err != nil {
		t.Fatal(err)
	}
	if err := proc.store.recordFailure(t.Context(), "two", time.Hour, retry, "private URL: "+unavailable); err != nil {
		t.Fatal(err)
	}
	status := proc.Status(t.Context())
	if status.CanDeliver || len(status.Targets) != 2 {
		t.Fatalf("status = %+v, want two targets waiting for retry", status)
	}
	for i, label := range []string{"plex-1", "plex-2"} {
		got := status.Targets[i]
		if got.ID != label || got.LastError != unavailable {
			t.Errorf("target = %+v, want %s with only the public error", got, label)
		}
	}
}

// TestStatusReportsInvalidStoredScanTime verifies Status reports database_unavailable when a scan timestamp fails to scan.
func TestStatusReportsInvalidStoredScanTime(t *testing.T) {
	proc := testProcessorWithConfig(t, Config{Targets: []Target{{ID: "plex"}}})
	if _, err := proc.store.db.Exec("INSERT INTO scan (folder, priority, time) VALUES ('show', 1, 'invalid')"); err != nil {
		t.Fatal(err)
	}
	status := proc.Status(t.Context())
	if status.CanDeliver || status.OldestPendingAge != nil || !slices.Equal(status.Blockers, []string{"database_unavailable"}) {
		t.Errorf("status = %+v, want a database blocker and no scan age", status)
	}
}
