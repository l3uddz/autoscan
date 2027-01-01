package silo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/rs/zerolog"

	"github.com/l3uddz/autoscan"
	"github.com/l3uddz/autoscan/targets/internal/httpapi"
	"github.com/l3uddz/autoscan/targets/internal/media"
)

// tokenParam is the query parameter that Silo reads the token from if the
// Authorization header has no bearer token.
const tokenParam = "token"

// missingPathDetail is the detail of the problem document that Silo returns
// for a scan of a path that does not exist. Silo uses the same status and
// problem type for other causes, such as a path without read permission, so
// only the detail tells them apart.
const missingPathDetail = "Path does not exist"

// apiClient talks to a Silo server's v2 HTTP API and redacts credentials from problem details.
type apiClient struct {
	http  *httpapi.Client
	log   zerolog.Logger
	token string
}

// newAPIClient creates a Silo apiClient using Bearer auth directly or a token query parameter behind a Basic Auth proxy.
func newAPIClient(baseURL string, token string, log zerolog.Logger) (apiClient, error) {
	client, err := httpapi.New(httpapi.Config{
		BaseURL: baseURL,
		Log:     log,
		Prepare: func(req *http.Request) {
			if req.URL.User != nil {
				// The Authorization header carries Basic auth for a reverse proxy.
				// The token is then in the URL. The client removes it from logs,
				// but the proxy access log can still contain it.
				q := req.URL.Query()
				q.Set(tokenParam, token)
				req.URL.RawQuery = q.Encode()
			} else {
				req.Header.Set("Authorization", "Bearer "+token)
			}
		},
		AuthMessage:  "invalid silo token",
		SecretParams: []string{tokenParam},
	})
	return apiClient{http: client, log: log, token: token}, err
}

// Available checks that the server accepts scan requests with the token.
func (c apiClient) Available(ctx context.Context) error {
	var resp struct {
		State string `json:"state"`
	}

	if err := c.http.GetJSON(ctx, &resp, "api", "v2", "scan", "capabilities"); err != nil {
		return fmt.Errorf("availability: %w", c.withDetail(err))
	}
	if resp.State != "available" {
		return fmt.Errorf("availability: silo scanner state is %q: %w", resp.State, autoscan.ErrTargetUnavailable)
	}

	return nil
}

// Libraries returns the enabled libraries. Silo rejects a scan of a disabled
// library.
func (c apiClient) Libraries(ctx context.Context) ([]media.Library, error) {
	var resp struct {
		Items []struct {
			ID      int      `json:"id,string"`
			Name    string   `json:"name"`
			Paths   []string `json:"paths"`
			Enabled bool     `json:"enabled"`
		} `json:"items"`
	}

	if err := c.http.GetJSON(ctx, &resp, "api", "v2", "libraries"); err != nil {
		return nil, fmt.Errorf("libraries: %w", c.withDetail(err))
	}

	libraries := make([]media.Library, 0)
	for _, lib := range resp.Items {
		if !lib.Enabled {
			continue
		}
		for _, folder := range lib.Paths {
			libraries = append(libraries, media.NewLibrary(lib.ID, lib.Name, folder))
		}
	}

	return libraries, nil
}

// Scan scans folder in each library of libs. It returns
// autoscan.ErrFolderMissing if no library had anything to scan.
func (c apiClient) Scan(ctx context.Context, folder string, libs []media.Library) error {
	result := fmt.Errorf("%s: %w", folder, autoscan.ErrFolderMissing)
	for _, lib := range media.UniqueByID(libs) {
		err := c.scanLibrary(ctx, folder, lib)
		if err != nil && !errors.Is(err, autoscan.ErrFolderMissing) {
			return err
		}
		if err == nil {
			result = nil
		}
	}

	return result
}

// scanLibrary scans folder in lib. If folder does not exist, a scan of its
// parent removes the deleted items. Silo scans the full library if the path
// is a library root, so a folder directly below the root causes no scan. The
// next library scan of the server then finds the deletion.
func (c apiClient) scanLibrary(ctx context.Context, folder string, lib media.Library) error {
	err := c.startScan(ctx, folder, lib.ID)
	if !errors.Is(err, autoscan.ErrFolderMissing) {
		return err
	}

	l := c.log.With().Str("path", folder).Str("library", lib.Name).Logger()
	parent, ok := parentBelowRoot(folder, lib)
	if !ok {
		l.Debug().Msg("Folder directly below the library root does not exist, nothing to scan")
		return err
	}

	l.Debug().Str("parent", parent).Msg("Folder does not exist, scanning its parent")
	return c.startScan(ctx, parent, lib.ID)
}

// startScan asks Silo to scan path in the library with libraryID. It returns
// autoscan.ErrFolderMissing if path does not exist.
func (c apiClient) startScan(ctx context.Context, path string, libraryID int) error {
	payload := struct {
		LibraryID string `json:"library_id"`
		Path      string `json:"path"`
	}{
		LibraryID: strconv.Itoa(libraryID),
		Path:      path,
	}

	err := c.http.PostJSON(ctx, payload, "api", "v2", "scan")
	if err == nil {
		return nil
	}
	if status, detail := problem(err); status == http.StatusBadRequest && detail == missingPathDetail {
		return fmt.Errorf("scan: %w", autoscan.ErrFolderMissing)
	}
	return fmt.Errorf("scan: %w", c.withDetail(err))
}

// parentBelowRoot returns the parent of folder. It returns false if the
// parent is not below the root of lib.
func parentBelowRoot(folder string, lib media.Library) (string, bool) {
	relative, ok := strings.CutPrefix(folder, lib.Path)
	if !ok {
		return "", false
	}

	// media.NewLibrary ends the path with the separator of the library.
	separator := lib.Path[len(lib.Path)-1:]
	relative = strings.Trim(relative, separator)
	i := strings.LastIndex(relative, separator)
	if i == -1 {
		return "", false
	}
	return lib.Path + strings.TrimRight(relative[:i], separator), true
}

// problem returns the status and the detail of the RFC 9457 problem document
// in err. The detail is empty if err has no such document.
func problem(err error) (status int, detail string) {
	var respErr *httpapi.ResponseError
	if !errors.As(err, &respErr) {
		return 0, ""
	}

	var doc struct {
		Detail string `json:"detail"`
	}
	if json.Unmarshal(respErr.Body, &doc) != nil {
		return respErr.StatusCode, ""
	}
	return respErr.StatusCode, doc.Detail
}

// withDetail adds the detail of the problem document in err to err, because
// Silo uses one status for several causes. A proxy can also send such a
// document and repeat the request in it, so withDetail removes the
// credentials.
func (c apiClient) withDetail(err error) error {
	if _, detail := problem(err); detail != "" {
		return fmt.Errorf("%s: %w", c.http.RedactText(detail, c.token), err)
	}
	return err
}
