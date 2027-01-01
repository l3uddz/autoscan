// Package sonarr is the webhook trigger for Sonarr.
package sonarr

import (
	"net/http"
	"strings"

	"github.com/l3uddz/autoscan"
	"github.com/l3uddz/autoscan/triggers/webhook"
)

// Config is the webhook configuration for a Sonarr trigger.
type Config = webhook.Config

// New returns the HTTP handler for Sonarr webhooks. It sends the scans to
// callback.
func New(c Config, callback autoscan.ProcessorFunc) (http.Handler, error) {
	return webhook.New(c, parse, callback)
}

// renamedEpisodeFile represents one entry in Sonarr's renamedEpisodeFiles array.
type renamedEpisodeFile struct {
	// use PreviousPath as the Series.Path might have changed.
	PreviousPath string
	RelativePath string
}

// sonarrEvent is the subset of a Sonarr webhook JSON payload needed to derive scan folders.
type sonarrEvent struct {
	Type string `json:"eventType"`

	File struct {
		RelativePath string
	} `json:"episodeFile"`

	Series struct {
		Path string
	} `json:"series"`

	RenamedFiles []renamedEpisodeFile `json:"renamedEpisodeFiles"`
}

// parse decodes a Sonarr webhook request and returns the folders to scan for supported event types.
func parse(r *http.Request) (webhook.Event, error) {
	var e sonarrEvent
	if err := webhook.DecodeJSON(r, &e); err != nil {
		return webhook.Event{}, err
	}

	event := webhook.Event{Type: e.Type}

	switch {
	// a Download event is either an upgrade or a new file.
	// the EpisodeFileDelete event shares the same request format as Download.
	case strings.EqualFold(e.Type, "Download"), strings.EqualFold(e.Type, "EpisodeFileDelete"):
		if e.File.RelativePath == "" || e.Series.Path == "" {
			return event, webhook.ErrMissingFields
		}

		event.Folders = []string{webhook.FileFolder(e.Series.Path, e.File.RelativePath)}

	// An entire show has been deleted
	case strings.EqualFold(e.Type, "SeriesDelete"):
		if e.Series.Path == "" {
			return event, webhook.ErrMissingFields
		}

		event.Folders = []string{e.Series.Path}

	case strings.EqualFold(e.Type, "Rename"):
		folders, err := renameFolders(e.Series.Path, e.RenamedFiles)
		if err != nil {
			return event, err
		}
		event.Folders = folders
	}

	// Other events, such as Test or Grab, have no folders to scan.
	return event, nil
}

// renameFolders returns the old and new folder of each renamed file.
// The handler removes duplicate folders.
func renameFolders(seriesPath string, renamed []renamedEpisodeFile) ([]string, error) {
	if seriesPath == "" {
		return nil, webhook.ErrMissingFields
	}

	folders := make([]string, 0, len(renamed)*2) //nomutant:arithmetic-base capacity only, one old and one new folder per file
	for _, file := range renamed {
		if folder := webhook.ParentFolder(file.PreviousPath); folder != "" {
			folders = append(folders, folder)
		}
		folders = append(folders, webhook.FileFolder(seriesPath, file.RelativePath))
	}
	return folders, nil
}
