// Package readarr is the webhook trigger for Readarr.
package readarr

import (
	"net/http"

	"github.com/l3uddz/autoscan"
	"github.com/l3uddz/autoscan/triggers/webhook"
)

// Config is the webhook configuration for a Readarr trigger.
type Config = webhook.Config

// New returns the HTTP handler for Readarr webhooks. It sends the scans to
// callback.
func New(c Config, callback autoscan.ProcessorFunc) (http.Handler, error) {
	return webhook.New(c, parse, callback)
}

// readarrEvent is the subset of a Readarr webhook JSON payload needed to extract book file paths.
type readarrEvent struct {
	Type  string         `json:"eventType"`
	Files []webhook.File `json:"bookFiles"`
}

// parse decodes a Readarr webhook request and converts its bookFiles into a webhook.Event.
func parse(r *http.Request) (webhook.Event, error) {
	var event readarrEvent
	if err := webhook.DecodeJSON(r, &event); err != nil {
		return webhook.Event{}, err
	}

	return webhook.FileEvent(event.Type, event.Files)
}
