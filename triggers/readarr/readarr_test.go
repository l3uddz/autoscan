package readarr

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/l3uddz/autoscan"
)

// TestHandler verifies Readarr webhook fixtures map to expected rewritten scans, no-op events, and HTTP 400 errors.
func TestHandler(t *testing.T) {
	type Given struct {
		Config  Config
		Fixture string
	}

	type Expected struct {
		Scans      []autoscan.Scan
		StatusCode int
	}

	type Test struct {
		Name     string
		Given    Given
		Expected Expected
	}

	standardConfig := Config{
		Name:     "readarr",
		Priority: 5,
		Rewrite: []autoscan.Rewrite{{
			From: "/Books/*",
			To:   "/mnt/unionfs/Media/Books/$1",
		}},
	}

	var testCases = []Test{
		{
			"Scan has all the correct fields",
			Given{
				Config:  standardConfig,
				Fixture: "testdata/sanderson.json",
			},
			Expected{
				StatusCode: 200,
				Scans: []autoscan.Scan{{
					Folder:   "/mnt/unionfs/Media/Books/Brandon Sanderson/The Way of Kings (2010)",
					Priority: 5,
				}},
			},
		},
		{
			"Returns bad request on invalid JSON",
			Given{
				Config:  standardConfig,
				Fixture: "testdata/invalid.json",
			},
			Expected{
				StatusCode: 400,
			},
		},
		{
			"Returns 200 on an unhandled event without emitting a scan",
			Given{
				Config:  standardConfig,
				Fixture: "testdata/grab.json",
			},
			Expected{
				StatusCode: 200,
			},
		},
		{
			"Returns bad request on a Download event without files",
			Given{
				Config:  standardConfig,
				Fixture: "testdata/download_without_files.json",
			},
			Expected{
				StatusCode: 400,
			},
		},
		{
			"Returns 200 on Test event without emitting a scan",
			Given{
				Config:  standardConfig,
				Fixture: "testdata/test.json",
			},
			Expected{
				StatusCode: 200,
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.Name, func(t *testing.T) {
			callback := func(_ context.Context, scans ...autoscan.Scan) error {
				// The webhook package tests the scan time.
				for i := range scans {
					scans[i].Time = time.Time{}
				}
				if !reflect.DeepEqual(tc.Expected.Scans, scans) {
					t.Logf("want: %v", tc.Expected.Scans)
					t.Logf("got:  %v", scans)
					t.Errorf("Scans do not equal")
					return errors.New("Scans do not equal")
				}

				return nil
			}

			handler, err := New(tc.Given.Config, callback)
			if err != nil {
				t.Fatalf("Could not create Readarr Trigger: %v", err)
			}

			server := httptest.NewServer(handler)
			defer server.Close()

			request, err := os.Open(tc.Given.Fixture)
			if err != nil {
				t.Fatalf("Could not open the fixture: %s", tc.Given.Fixture)
			}

			res, err := http.Post(server.URL, "application/json", request)
			if err != nil {
				t.Fatalf("Request failed: %v", err)
			}

			defer res.Body.Close()
			if res.StatusCode != tc.Expected.StatusCode {
				t.Errorf("Status codes do not match: %d vs %d", res.StatusCode, tc.Expected.StatusCode)
			}
		})
	}
}
