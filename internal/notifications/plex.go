package notifications

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
)

type PlexConfig struct {
	ServerURL     string `json:"serverUrl"`
	Token         string `json:"token"`
	UpdateLibrary bool   `json:"updateLibrary"`
}

type PlexProvider struct{}

func init() { register("Plex", &PlexProvider{}, "token") }

type plexSections struct {
	MediaContainer struct {
		Directory []struct {
			Key      json.Number `json:"key"` // a string in practice; json.Number also takes a bare number
			Type     string      `json:"type"`
			Location []struct {
				Path string `json:"path"`
			} `json:"Location"`
		} `json:"Directory"`
	} `json:"MediaContainer"`
}

func (p *PlexProvider) Send(ctx context.Context, n *Notification, ev Event) error {
	var config PlexConfig
	if err := decodeConfig(n, &config); err != nil {
		return err
	}
	baseURL, err := checkChannelURL("Plex", "serverUrl", config.ServerURL)
	if err != nil {
		return err
	}
	// The token goes in a header only: query strings end up in proxy logs and errors.
	header := http.Header{"X-Plex-Token": {config.Token}}

	var changes []mediaChange
	if ev.Type != EventTypeTest {
		var ok bool
		if changes, ok = mediaChanges(ev); !ok || !config.UpdateLibrary {
			return nil
		}
	}
	// Listing sections needs a valid token, so it doubles as the connection test.
	var sections plexSections
	if err := getJSON(ctx, baseURL+"/library/sections", header, &sections); err != nil {
		return fmt.Errorf("list Plex libraries: %w", scrubSecrets(err, config.Token))
	}
	if ev.Type == EventTypeTest {
		return nil
	}

	kind := "movie"
	if ev.IsSeries() {
		kind = "show"
	}
	var targets []string
	seen := map[string]bool{}
	add := func(target string) {
		if !seen[target] {
			seen[target] = true
			targets = append(targets, target)
		}
	}
	unmatched := len(changes) == 0
	for _, c := range changes {
		dir := c.Path
		if c.File || c.UpdateType == "Deleted" {
			dir = filepath.Dir(c.Path)
		}
		var key json.Number
		best := -1
		for _, s := range sections.MediaContainer.Directory {
			if s.Type != kind {
				continue
			}
			for _, loc := range s.Location {
				root := strings.TrimRight(loc.Path, `/\`)
				if len(root) > best && (dir == root || strings.HasPrefix(dir, root+"/") || strings.HasPrefix(dir, root+`\`)) {
					key, best = s.Key, len(root)
				}
			}
		}
		if key == "" {
			unmatched = true
			continue
		}
		add(baseURL + "/library/sections/" + url.PathEscape(string(key)) + "/refresh?" + url.Values{"path": {dir}}.Encode())
	}
	// Plex may see the library under different paths than ArrGo does; then a
	// full scan of every library of the right kind still picks the change up.
	if unmatched {
		for _, s := range sections.MediaContainer.Directory {
			if s.Type == kind {
				add(baseURL + "/library/sections/" + url.PathEscape(string(s.Key)) + "/refresh")
			}
		}
	}
	for _, target := range targets {
		if err := send(ctx, http.MethodGet, target, nil, header); err != nil {
			return fmt.Errorf("refresh Plex library: %w", scrubSecrets(err, config.Token))
		}
	}
	return nil
}
