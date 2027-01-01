// Package radarr is the webhook trigger for Radarr.
package radarr

import (
	"net/http"
	"strings"

	"github.com/l3uddz/autoscan"
	"github.com/l3uddz/autoscan/triggers/webhook"
)

// Config is the webhook configuration for a Radarr trigger.
type Config = webhook.Config

// New returns the HTTP handler for Radarr webhooks. It sends the scans to
// callback.
func New(c Config, callback autoscan.ProcessorFunc) (http.Handler, error) {
	return webhook.New(c, parse, callback)
}

// renamedMovieFile represents one entry in Radarr's renamedMovieFiles array.
type renamedMovieFile struct {
	PreviousPath string
}

// radarrEvent is the subset of a Radarr webhook JSON payload needed to derive scan folders.
type radarrEvent struct {
	Type string `json:"eventType"`

	File struct {
		RelativePath string
	} `json:"movieFile"`

	Movie struct {
		FolderPath string
	} `json:"movie"`

	RenamedFiles []renamedMovieFile `json:"renamedMovieFiles"`
}

// parse decodes a Radarr webhook request and returns the folders to scan for supported event types.
func parse(r *http.Request) (webhook.Event, error) {
	var e radarrEvent
	if err := webhook.DecodeJSON(r, &e); err != nil {
		return webhook.Event{}, err
	}

	event := webhook.Event{Type: e.Type}

	switch {
	case strings.EqualFold(e.Type, "Download"), strings.EqualFold(e.Type, "MovieFileDelete"):
		if e.File.RelativePath == "" || e.Movie.FolderPath == "" {
			return event, webhook.ErrMissingFields
		}

		event.Folders = []string{webhook.FileFolder(e.Movie.FolderPath, e.File.RelativePath)}

	case strings.EqualFold(e.Type, "MovieDelete"):
		if e.Movie.FolderPath == "" {
			return event, webhook.ErrMissingFields
		}

		event.Folders = []string{e.Movie.FolderPath}

	case strings.EqualFold(e.Type, "Rename"):
		folders, err := renameFolders(e.Movie.FolderPath, e.RenamedFiles)
		if err != nil {
			return event, err
		}
		event.Folders = folders
	}

	// Other events, such as Test or Grab, have no folders to scan.
	return event, nil
}

// renameFolders returns the movie folder and the old folder of each renamed
// file. Older Radarr releases send no renamed files. The handler removes
// duplicate folders.
func renameFolders(movieFolder string, renamed []renamedMovieFile) ([]string, error) {
	if movieFolder == "" {
		return nil, webhook.ErrMissingFields
	}

	folders := []string{movieFolder}
	for _, file := range renamed {
		if folder := webhook.ParentFolder(file.PreviousPath); folder != "" {
			folders = append(folders, folder)
		}
	}
	return folders, nil
}
