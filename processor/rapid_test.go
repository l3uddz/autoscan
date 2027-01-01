package processor

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"pgregory.net/rapid"

	"github.com/l3uddz/autoscan"
)

// TestRapidConcurrentUpdatesSurviveStaleDelivery verifies completing or dropping a stale scan revision leaves
// concurrent updates intact with the maximum priority and newest timestamp.
func TestRapidConcurrentUpdatesSurviveStaleDelivery(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		store := getDatastore(t)
		ctx := t.Context()
		priorities := rapid.SliceOfN(rapid.IntRange(-20, 100), 3, 7).Draw(t, "priorities")
		var newest time.Time
		var scans []autoscan.Scan
		for _, p := range priorities {
			zone := time.FixedZone("offset", rapid.IntRange(-12, 14).Draw(t, "UTC offset")*3600)
			when := time.Unix(1750000000, rapid.Int64Range(0, 3000000000).Draw(t, "nanoseconds")).In(zone)
			if when.After(newest) {
				newest = when
			}
			scans = append(scans, autoscan.Scan{Folder: "/tv", Priority: p, Time: when})
		}
		if err := store.UpsertContext(ctx, scans[:1]); err != nil {
			t.Fatal(err)
		}
		old, err := store.GetAvailableScan(ctx, "target", newest.Add(time.Second))
		if err != nil {
			t.Fatal(err)
		}

		// Several triggers report the same folder while the first scan is in flight.
		var workers sync.WaitGroup
		errs := make([]error, len(scans)-1)
		for i, scan := range scans[1:] {
			workers.Go(func() { errs[i] = store.UpsertContext(ctx, []autoscan.Scan{scan}) })
		}
		workers.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
		finish := store.completeDelivery
		if rapid.Bool().Draw(t, "skip stale delivery") {
			finish = store.dropDelivery
		}
		if _, err := finish(ctx, "target", old); err != nil {
			t.Fatal(err)
		}
		if _, err := store.GetAvailableScan(ctx, "target", newest); !errors.Is(err, errNoScans) {
			t.Fatalf("available too early: %v", err)
		}
		got, err := store.GetAvailableScan(ctx, "target", newest.Add(time.Nanosecond))
		if err != nil || got.Folder != "/tv" || got.Priority != slices.Max(priorities) || !got.Time.Equal(newest) {
			t.Fatalf("after stale delivery got %+v, %v, want /tv priority %d at %v", got, err, slices.Max(priorities), newest)
		}
		if _, err := store.completeDelivery(ctx, "target", got); err != nil {
			t.Fatal(err)
		}
		if n, err := store.GetScansRemaining(ctx); err != nil || n != 0 {
			t.Fatalf("remaining %d, %v", n, err)
		}
	})
}

// TestRapidRetrySurvivesRestart verifies exponential target backoff schedules persist across processor restarts until
// delivery succeeds.
func TestRapidRetrySurvivesRestart(t *testing.T) {
	original := log.Logger
	log.Logger = zerolog.Nop()
	defer func() { log.Logger = original }()
	delays := []time.Duration{
		15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute,
		8 * time.Minute, 16 * time.Minute, 32 * time.Minute, time.Hour, time.Hour,
	}
	rapid.Check(t, func(rt *rapid.T) {
		failures := rapid.IntRange(1, len(delays)).Draw(rt, "outages")
		restart := rapid.IntRange(0, failures-1).Draw(rt, "restart after failure")
		var got []time.Duration
		var recovered bool
		var deliveryErr error
		synctest.Test(t, func(t *testing.T) {
			server := &fakeTarget{err: autoscan.ErrTargetUnavailable}
			target := connectedTarget("server", server)
			cfg := Config{Targets: []Target{target}}
			p := testProcessorWithConfig(t, cfg)
			worker := &targetWorker{Target: target}
			addScans(t, p, "show")
			for i, expected := range delays[:failures] {
				var delay time.Duration
				delay, _, deliveryErr = p.deliver(t.Context(), worker)
				if deliveryErr != nil {
					return
				}
				got = append(got, delay)
				if i == restart {
					p = processorWithDB(t, p.store.db, cfg)
					worker = &targetWorker{Target: target}
				}
				time.Sleep(expected - time.Nanosecond)
				var remaining time.Duration
				remaining, _, deliveryErr = p.deliver(t.Context(), worker)
				if deliveryErr != nil || remaining != time.Nanosecond || p.Status(t.Context()).CanDeliver {
					return
				}
				time.Sleep(time.Nanosecond)
			}
			server.err = nil
			if _, _, deliveryErr = p.deliver(t.Context(), worker); deliveryErr != nil {
				return
			}
			status := p.Status(t.Context())
			sent := len(server.scans) == 1 && server.scans[0].Folder == "show" && p.ScansProcessed() == 1
			recovered = sent && status.CanDeliver && len(status.Targets) == 1 &&
				status.Targets[0].Pending == 0 && status.Targets[0].LastError == ""
		})
		if deliveryErr != nil {
			rt.Fatal(deliveryErr)
		}
		if !recovered || len(got) != failures {
			rt.Fatalf("retry delays %v, recovered %v", got, recovered)
		}
		for i, delay := range got {
			if delay != delays[i] {
				rt.Fatalf("retry %d waited %v", i+1, delay)
			}
		}
	})
}

// A replacement target needs all queued folders. An unchanged one only
// needs the folders it hadn't finished before the restart.
func TestRapidTargetChangesPreserveDeliveryOrder(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		store := getDatastore(t)
		priorities := rapid.SliceOfN(rapid.IntRange(1, 4), 2, 6).Draw(t, "priorities")
		done := rapid.IntRange(1, len(priorities)).Draw(t, "already delivered")
		var scans []autoscan.Scan
		for i, p := range priorities {
			scans = append(scans, autoscan.Scan{Folder: fmt.Sprintf("/show/%d", i), Priority: p, Time: time.Unix(int64(100-i), 0)})
		}
		if err := store.configureTargets([]Target{{ID: "kept"}, {ID: "removed"}}); err != nil {
			t.Fatal(err)
		}
		if err := store.UpsertContext(t.Context(), scans); err != nil {
			t.Fatal(err)
		}
		slices.SortFunc(scans, func(a, b autoscan.Scan) int {
			if a.Priority != b.Priority {
				return b.Priority - a.Priority
			}
			return a.Time.Compare(b.Time)
		})
		deliver := func(target string, want []autoscan.Scan) {
			for _, s := range want {
				scan, err := store.GetAvailableScan(t.Context(), target, time.Unix(200, 0))
				if err != nil || scan.Folder != s.Folder {
					t.Fatalf("%s got %q, %v, want %q", target, scan.Folder, err, s.Folder)
				}
				if _, err := store.completeDelivery(t.Context(), target, scan); err != nil {
					t.Fatal(err)
				}
			}
		}
		deliver("kept", scans[:done])
		if err := store.configureTargets([]Target{{ID: "new"}, {ID: "kept"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := store.GetAvailableScan(t.Context(), "removed", time.Unix(200, 0)); !errors.Is(err, errNoScans) {
			t.Fatalf("removed target: %v", err)
		}
		deliver("kept", scans[done:])
		deliver("new", scans)
		if n, err := store.GetScansRemaining(t.Context()); err != nil || n != 0 {
			t.Fatalf("remaining %d, %v", n, err)
		}
	})
}
