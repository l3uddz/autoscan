// Package lidarr is the webhook trigger for Lidarr.
package lidarr

import (
	"net/http"

	"github.com/l3uddz/autoscan"
	"github.com/l3uddz/autoscan/triggers/webhook"
)

// Config is the webhook configuration for a Lidarr trigger.
type Config = webhook.Config

// New returns the HTTP handler for Lidarr webhooks. It sends the scans to
// callback.
func New(c Config, callback autoscan.ProcessorFunc) (http.Handler, error) {
	return webhook.New(c, parse, callback)
}

// lidarrEvent is the subset of a Lidarr webhook JSON payload needed to extract track file paths.
type lidarrEvent struct {
	Type  string         `json:"eventType"`
	Files []webhook.File `json:"trackFiles"`
}

// parse decodes a Lidarr webhook request and converts its trackFiles into a webhook.Event.
func parse(r *http.Request) (webhook.Event, error) {
	var event lidarrEvent
	if err := webhook.DecodeJSON(r, &event); err != nil {
		return webhook.Event{}, err
	}

	return webhook.FileEvent(event.Type, event.Files)
}
