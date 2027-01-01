package autoscan

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"pgregory.net/rapid"

	"github.com/l3uddz/autoscan"
	"github.com/l3uddz/autoscan/triggers/manual"
)

// TestRapidForwardToManualTrigger verifies forwarded scans preserve rewritten Unicode and query-special folder names
// end-to-end through the manual trigger.
func TestRapidForwardToManualTrigger(t *testing.T) {
	received := make(chan string, 1)
	h, err := manual.New(manual.Config{}, func(_ context.Context, scans ...autoscan.Scan) error {
		if len(scans) != 1 {
			return errors.New("expected a single scan")
		}
		select {
		case received <- scans[0].Folder:
			return nil
		default:
			return errors.New("unexpected duplicate")
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	target, err := New(t.Context(), Config{URL: srv.URL, Verbosity: "error", Rewrite: []autoscan.Rewrite{{From: "^/source/", To: "/dest/"}}})
	if err != nil {
		t.Fatal(err)
	}
	rapid.Check(t, func(t *rapid.T) {
		name := rapid.StringMatching(`[a-zA-Z&=+#% ?$é映画]{1,20}`).Draw(t, "folder")
		if err := target.Scan(t.Context(), autoscan.Scan{Folder: "/source/" + name}); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-received:
			if got != "/dest/"+name {
				t.Fatalf("received %q for %q", got, name)
			}
		default:
			t.Fatal("no scan forwarded")
		}
	})
}
