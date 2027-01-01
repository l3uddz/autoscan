package autoscan

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/rs/zerolog"

	"github.com/l3uddz/autoscan/targets/internal/httpapi"
)

// manualTrigger is the path of the manual trigger of the other autoscan.
var manualTrigger = []string{"triggers", "manual"}

// apiClient sends availability and scan requests to another autoscan instance.
type apiClient struct {
	http *httpapi.Client
}

// newAPIClient creates an apiClient for baseURL with optional HTTP Basic authentication.
func newAPIClient(baseURL string, user string, pass string, log zerolog.Logger) (apiClient, error) {
	client, err := httpapi.New(httpapi.Config{
		BaseURL: baseURL,
		Log:     log,
		Prepare: func(req *http.Request) {
			if user != "" && pass != "" {
				req.SetBasicAuth(user, pass)
			}
		},
		AuthMessage: "invalid basic auth",
	})
	return apiClient{http: client}, err
}

// Available sends a HEAD request to the remote manual trigger to verify connectivity and credentials.
func (c apiClient) Available(ctx context.Context) error {
	if err := c.http.Send(ctx, http.MethodHead, nil, manualTrigger...); err != nil {
		return fmt.Errorf("availability: %w", err)
	}

	return nil
}

// Scan posts path as the dir query parameter on the remote manual trigger endpoint.
func (c apiClient) Scan(ctx context.Context, path string) error {
	if err := c.http.Send(ctx, http.MethodPost, url.Values{"dir": {path}}, manualTrigger...); err != nil {
		return fmt.Errorf("scan: %w", err)
	}

	return nil
}
