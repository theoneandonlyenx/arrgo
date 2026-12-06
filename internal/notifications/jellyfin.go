package notifications

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// JellyfinConfig also drives Emby: both servers share the MediaBrowser API.
// ServerType is "jellyfin" (the default) or "emby".
type JellyfinConfig struct {
	Host          string `json:"host"`
	APIKey        string `json:"apiKey"`
	UpdateLibrary bool   `json:"updateLibrary"`
	ServerType    string `json:"serverType"`
}

type JellyfinProvider struct{}

func init() { register("Jellyfin", &JellyfinProvider{}, "apiKey") }

func (p *JellyfinProvider) Send(ctx context.Context, n *Notification, ev Event) error {
	var config JellyfinConfig
	if err := decodeConfig(n, &config); err != nil {
		return err
	}
	serverType := strings.ToLower(strings.TrimSpace(config.ServerType))
	if serverType != "" && serverType != "jellyfin" && serverType != "emby" {
		return fmt.Errorf("unknown media server type %q: use jellyfin or emby", config.ServerType)
	}

	baseURL, header := mediaServerRequest(config, serverType)

	if ev.Type == EventTypeTest {
		var info struct{ ProductName string }
		if err := getJSON(ctx, baseURL+"/System/Info", header, &info); err != nil {
			return scrubSecrets(err, config.APIKey)
		}
		isJellyfin := strings.Contains(info.ProductName, "Jellyfin")
		if serverType == "emby" && isJellyfin {
			return fmt.Errorf("this looks like Jellyfin, not Emby: set the server type to Jellyfin")
		}
		if serverType == "jellyfin" && !isJellyfin {
			return fmt.Errorf("this looks like Emby, not Jellyfin: set the server type to Emby")
		}
		return nil
	}

	if !config.UpdateLibrary {
		return nil
	}
	changes, ok := mediaChanges(ev)
	if !ok {
		return nil
	}
	if len(changes) == 0 {
		if err := send(ctx, http.MethodPost, baseURL+"/Library/Refresh", nil, header); err != nil {
			return fmt.Errorf("refresh library: %w", scrubSecrets(err, config.APIKey))
		}
		return nil
	}
	// Movies and episodes alike: the per-TMDb Movies/Series endpoints miss episodes
	// and are deprecated in Emby.
	body := struct{ Updates []mediaChange }{changes}
	if err := sendJSON(ctx, http.MethodPost, baseURL+"/Library/Media/Updated", body, header); err != nil {
		return fmt.Errorf("report media update: %w", scrubSecrets(err, config.APIKey))
	}
	return nil
}

// mediaChange is one changed path in Jellyfin/Emby's /Library/Media/Updated
// shape. File is false when Path is the title folder.
type mediaChange struct {
	Path       string
	UpdateType string
	File       bool `json:"-"`
}

// mediaChanges lists the media paths an event changed. ok is false for events
// that touch no library media; ok with no changes means no path is known.
func mediaChanges(ev Event) (changes []mediaChange, ok bool) {
	p := ev.Payload
	var updateType string
	switch ev.Type {
	case EventTypeImport:
		updateType = "Created"
	case EventTypeUpgrade, EventTypeRename:
		updateType = "Modified"
	case EventTypeMovieFileDelete, EventTypeMovieFileDeleteUpgrade, EventTypeMovieDelete, EventTypeSeriesDelete:
		updateType = "Deleted"
	default:
		return nil, false
	}
	if p == nil {
		return nil, true
	}
	folder := p.MoviePath
	if ev.IsSeries() {
		folder = p.SeriesPath
	}
	if ev.Type == EventTypeMovieDelete || ev.Type == EventTypeSeriesDelete {
		if folder == "" {
			return nil, true
		}
		return []mediaChange{{Path: folder, UpdateType: "Deleted"}}, true
	}
	for _, f := range p.Files {
		if f.Path != "" {
			changes = append(changes, mediaChange{Path: f.Path, UpdateType: updateType, File: true})
		}
	}
	if len(changes) == 0 && folder != "" {
		if updateType == "Deleted" {
			updateType = "Modified" // a file went, the title folder stays
		}
		changes = []mediaChange{{Path: folder, UpdateType: updateType}}
	}
	return changes, true
}

// getJSON GETs target and decodes its JSON answer into into. Like send, its
// errors never contain the URL.
func getJSON(ctx context.Context, target string, header http.Header, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return withoutURL(err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return withoutURL(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("%s returned %s", req.URL.Host, resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(into); err != nil {
		return fmt.Errorf("decode %s answer: %w", req.URL.Path, err)
	}
	return nil
}

func mediaServerRequest(config JellyfinConfig, serverType string) (string, http.Header) {
	baseURL := config.Host
	if !strings.HasPrefix(baseURL, "http://") && !strings.HasPrefix(baseURL, "https://") {
		baseURL = "http://" + baseURL
	}
	baseURL = strings.TrimRight(baseURL, "/")
	header := http.Header{}
	header.Set("X-Emby-Token", config.APIKey)
	if serverType != "emby" {
		// Jellyfin 12 disables legacy auth on upgrade, which ignores X-Emby-Token and
		// X-Emby-Authorization; the Authorization header works from 10.x onwards.
		header.Set("Authorization", fmt.Sprintf(`MediaBrowser Client="ArrGo", Device="ArrGo", DeviceId="ArrGo", Version="1.0.0", Token="%s"`, config.APIKey))
	}
	return baseURL, header
}
