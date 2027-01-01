package sonarr

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/l3uddz/autoscan"
)

// TestHandler verifies Sonarr webhook fixtures across Download, EpisodeFileDelete, Rename, SeriesDelete, Windows paths,
// and malformed payloads.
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
		Name:     "sonarr",
		Priority: 5,
		Rewrite: []autoscan.Rewrite{{
			From: "/TV/*",
			To:   "/mnt/unionfs/Media/TV/$1",
		}},
	}

	var testCases = []Test{
		{
			"Scan has all the correct fields on Download event",
			Given{
				Config:  standardConfig,
				Fixture: "testdata/westworld.json",
			},
			Expected{
				StatusCode: 200,
				Scans: []autoscan.Scan{
					{
						Folder:   "/mnt/unionfs/Media/TV/Westworld/Season 1",
						Priority: 5,
					},
				},
			},
		},
		{
			"Scan on EpisodeFileDelete",
			Given{
				Config:  standardConfig,
				Fixture: "testdata/episode_delete.json",
			},
			Expected{
				StatusCode: 200,
				Scans: []autoscan.Scan{
					{
						Folder:   "/mnt/unionfs/Media/TV/Westworld/Season 2",
						Priority: 5,
					},
				},
			},
		},
		{
			"Picks up the Rename event without duplicates",
			Given{
				Config:  standardConfig,
				Fixture: "testdata/rename.json",
			},
			Expected{
				StatusCode: 200,
				Scans: []autoscan.Scan{
					{
						Folder:   "/mnt/unionfs/Media/TV/Westworld/Season 1",
						Priority: 5,
					},
					{
						Folder:   "/mnt/unionfs/Media/TV/Westworld [imdb:tt0475784]/Season 1",
						Priority: 5,
					},
					{
						Folder:   "/mnt/unionfs/Media/TV/Westworld/Season 2",
						Priority: 5,
					},
					{
						Folder:   "/mnt/unionfs/Media/TV/Westworld [imdb:tt0475784]/Season 2",
						Priority: 5,
					},
				},
			},
		},
		{
			"Rename with empty relative path scans series folder",
			Given{
				Config:  standardConfig,
				Fixture: "testdata/rename_empty_relative.json",
			},
			Expected{
				StatusCode: 200,
				Scans: []autoscan.Scan{
					{
						Folder:   "/mnt/unionfs/Media/TV/Westworld",
						Priority: 5,
					},
				},
			},
		},
		{
			"Scans show folder on SeriesDelete event",
			Given{
				Config:  standardConfig,
				Fixture: "testdata/series_delete.json",
			},
			Expected{
				StatusCode: 200,
				Scans: []autoscan.Scan{
					{
						Folder:   "/mnt/unionfs/Media/TV/Westworld",
						Priority: 5,
					},
				},
			},
		},
		{
			"Download Event with Windows paths",
			Given{
				Config:  Config{Name: "sonarr", Priority: 5},
				Fixture: "testdata/download_windows.json",
			},
			Expected{
				StatusCode: 200,
				Scans: []autoscan.Scan{
					{
						Folder:   `C:\TV\Westworld\Season 1`,
						Priority: 5,
					},
				},
			},
		},
		{
			"Rename Event with Windows paths",
			Given{
				Config:  Config{Name: "sonarr", Priority: 5},
				Fixture: "testdata/rename_windows.json",
			},
			Expected{
				StatusCode: 200,
				Scans: []autoscan.Scan{
					{
						Folder:   `C:\TV\Westworld\Season 1`,
						Priority: 5,
					},
					{
						Folder:   `C:\TV\Westworld\Specials`,
						Priority: 5,
					},
					{
						Folder:   `C:\TV\Westworld\Season 0`,
						Priority: 5,
					},
					{
						Folder:   `C:\TV\Westworld\Season 2`,
						Priority: 5,
					},
				},
			},
		},
		{
			"Rejects a bare drive instead of scanning its root",
			Given{Config: standardConfig, Fixture: "testdata/download-drive-relative.json"},
			Expected{StatusCode: http.StatusBadRequest},
		},
		{
			"Rejects a download without a relative file path",
			Given{Config: standardConfig, Fixture: "testdata/download-no-file.json"},
			Expected{StatusCode: http.StatusBadRequest},
		},
		{
			"Rejects a rename without a series folder",
			Given{Config: standardConfig, Fixture: "testdata/rename-no-series.json"},
			Expected{StatusCode: http.StatusBadRequest},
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
			var got []autoscan.Scan
			callback := func(_ context.Context, scans ...autoscan.Scan) error {
				// The webhook package tests the scan time.
				for i := range scans {
					scans[i].Time = time.Time{}
				}
				got = append(got, scans...)
				return nil
			}

			handler, err := New(tc.Given.Config, callback)
			if err != nil {
				t.Fatalf("Could not create Sonarr Trigger: %v", err)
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
			if !reflect.DeepEqual(got, tc.Expected.Scans) {
				t.Errorf("Got scans %v, want %v", got, tc.Expected.Scans)
			}
		})
	}
}
