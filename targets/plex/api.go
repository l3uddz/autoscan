package plex

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/rs/zerolog"

	"github.com/l3uddz/autoscan/targets/internal/httpapi"
	"github.com/l3uddz/autoscan/targets/internal/media"
)

// apiClient talks to a Plex Media Server's HTTP API using an X-Plex-Token header.
type apiClient struct {
	http *httpapi.Client
}

// newAPIClient creates a Plex apiClient configured for baseURL and token.
func newAPIClient(baseURL string, token string, log zerolog.Logger) (apiClient, error) {
	client, err := httpapi.New(httpapi.Config{
		BaseURL: baseURL,
		Log:     log,
		Prepare: func(req *http.Request) {
			req.Header.Set("X-Plex-Token", token)
		},
		AuthMessage: "invalid plex token",
	})
	return apiClient{http: client}, err
}

// Version queries the Plex root endpoint and returns the server version string.
func (c apiClient) Version(ctx context.Context) (string, error) {
	var resp struct {
		MediaContainer struct {
			Version string
		}
	}

	// The trailing "/" requests the root path with its trailing slash, also
	// behind a reverse proxy with a path prefix.
	if err := c.http.GetJSON(ctx, &resp, "/"); err != nil {
		return "", fmt.Errorf("version: %w", err)
	}

	return resp.MediaContainer.Version, nil
}

// Available checks that the server answers with its version.
func (c apiClient) Available(ctx context.Context) error {
	_, err := c.Version(ctx)
	return err
}

// Libraries fetches Plex library sections and flattens each section's locations into media.Library entries.
func (c apiClient) Libraries(ctx context.Context) ([]media.Library, error) {
	var resp struct {
		MediaContainer struct {
			Libraries []struct {
				ID       int    `json:"key,string"`
				Name     string `json:"title"`
				Sections []struct {
					Path string `json:"path"`
				} `json:"Location"`
			} `json:"Directory"`
		} `json:"MediaContainer"`
	}

	if err := c.http.GetJSON(ctx, &resp, "library", "sections"); err != nil {
		return nil, fmt.Errorf("libraries: %w", err)
	}

	libraries := make([]media.Library, 0)
	for _, lib := range resp.MediaContainer.Libraries {
		for _, folder := range lib.Sections {
			libraries = append(libraries, media.NewLibrary(lib.ID, lib.Name, folder.Path))
		}
	}

	return libraries, nil
}

// Scan refreshes path in each unique library section of libs.
func (c apiClient) Scan(ctx context.Context, path string, libs []media.Library) error {
	for _, lib := range media.UniqueByID(libs) {
		if err := c.refresh(ctx, path, lib.ID); err != nil {
			return err
		}
	}
	return nil
}

// refresh asks Plex to scan path in the library with libraryID.
func (c apiClient) refresh(ctx context.Context, path string, libraryID int) error {
	query := url.Values{"path": {path}}
	if err := c.http.Send(ctx, http.MethodGet, query, "library", "sections", strconv.Itoa(libraryID), "refresh"); err != nil {
		return fmt.Errorf("scan: %w", err)
	}

	return nil
}
