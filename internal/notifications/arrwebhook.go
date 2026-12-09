package notifications

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

// ArrWebhookConfig is the "Radarr/Sonarr webhook" channel (formerly "Bazarr").
type ArrWebhookConfig struct {
	URL      string `json:"url"`
	Method   string `json:"method"` // POST or PUT
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
}

// ArrWebhookProvider sends the payloads Radarr v5 (movie events) and Sonarr v4
// (series events) send from their Webhook connection, so receivers written
// for them, such as Bazarr, work unchanged. Fields ArrGo does not track are
// left out or sent with the empty value Radarr/Sonarr send when they lack it;
// nothing is made up. testdata/arr holds the upstream shapes the tests check.
type ArrWebhookProvider struct{}

func init() { register("ArrWebhook", &ArrWebhookProvider{}, "password") }

func (p *ArrWebhookProvider) Send(ctx context.Context, n *Notification, ev Event) error {
	var config ArrWebhookConfig
	if err := decodeConfig(n, &config); err != nil {
		return err
	}
	if strings.TrimSpace(config.URL) == "" {
		return errors.New("webhook url is required")
	}
	method := strings.ToUpper(config.Method)
	if method == "" {
		method = http.MethodPost
	}
	if method != http.MethodPost && method != http.MethodPut {
		return fmt.Errorf("invalid webhook method %q: use POST or PUT", config.Method)
	}
	body, err := arrPayload(ev, time.Now().UTC())
	if err != nil || body == nil {
		return err
	}
	header := http.Header{}
	secrets := []string{config.Password}
	if config.Username != "" || config.Password != "" {
		cred := base64.StdEncoding.EncodeToString([]byte(config.Username + ":" + config.Password))
		header.Set("Authorization", "Basic "+cred)
		secrets = append(secrets, cred)
	}
	if parsed, err := url.Parse(config.URL); err == nil {
		for _, values := range parsed.Query() {
			secrets = append(secrets, values...)
		}
	}
	return scrubSecrets(sendJSON(ctx, method, config.URL, body, header), secrets...)
}

// arrPayload returns nil for events Radarr and Sonarr have no webhook for.
func arrPayload(ev Event, now time.Time) (map[string]any, error) {
	body := map[string]any{"instanceName": "ArrGo", "applicationUrl": ""}
	switch ev.Type {
	case EventTypeTest:
		return radarrTestPayload(body), nil
	case EventTypeDownloadFailure:
		// Radarr/Sonarr webhooks have no failed-download event, so receivers expect none.
		return nil, nil
	case EventTypeHealthIssue:
		level := "error"
		if ev.Payload != nil && ev.Payload.HealthLevel != "" {
			level = ev.Payload.HealthLevel
		}
		body["eventType"], body["level"], body["message"] = "Health", level, ev.Message
		return body, nil
	case EventTypeApplicationUpdate:
		body["eventType"], body["message"] = "ApplicationUpdate", ev.Message
		return body, nil
	}

	p := ev.Payload
	if p == nil || (p.MovieID == 0 && p.SeriesID == 0) {
		return nil, fmt.Errorf("%s event has no movie or series to send", ev.Type)
	}
	series := ev.IsSeries()
	base := p.MoviePath
	if series {
		base = p.SeriesPath
		body["series"] = arrSeries(p)
		body["episodes"] = arrEpisodes(p)
	} else {
		body["movie"] = arrMovie(p)
	}
	emptyCustomFormats := map[string]any{"customFormats": []any{}, "customFormatScore": 0}

	switch ev.Type {
	case EventTypeGrab:
		body["eventType"] = "Grab"
		if !series {
			body["remoteMovie"] = arrRemoteMovie(p)
		}
		release := map[string]any{"quality": p.Quality, "qualityVersion": 1, "size": 0, "customFormatScore": 0,
			"customFormats": []any{}, "languages": []any{}, "indexerFlags": []any{}}
		setIf(release, "releaseTitle", p.Release)
		body["release"] = release
		setIf(body, "downloadClient", p.DownloadClient)
		setIf(body, "downloadId", p.DownloadID)
		body["customFormatInfo"] = emptyCustomFormats

	case EventTypeImport, EventTypeUpgrade:
		body["eventType"] = "Download"
		body["isUpgrade"] = ev.Type == EventTypeUpgrade
		added := now.Format(time.RFC3339Nano)
		files := arrFiles(p, base, added, !series)
		if series {
			// One event carries the whole season pack: episodeFile as in Sonarr's
			// per-file Download, episodeFiles (what Bazarr reads) as in its ImportComplete.
			if len(files) > 0 {
				body["episodeFile"] = files[0]
			}
			body["episodeFiles"] = files
			body["fileCount"] = len(files)
		} else {
			body["remoteMovie"] = arrRemoteMovie(p)
			if len(files) > 0 {
				body["movieFile"] = files[0]
			}
		}
		setIf(body, "downloadClient", p.DownloadClient)
		setIf(body, "downloadId", p.DownloadID)
		body["customFormatInfo"] = emptyCustomFormats
		body["release"] = arrGrabbedRelease(p, series)

	case EventTypeRename:
		body["eventType"] = "Rename"
		key := "renamedMovieFiles"
		if series {
			key = "renamedEpisodeFiles"
		}
		body[key] = arrFiles(p, base, "", !series)
		delete(body, "episodes")

	case EventTypeMovieAdded:
		body["eventType"] = "MovieAdded"
		if series {
			body["eventType"] = "SeriesAdd"
			delete(body, "episodes")
		} else {
			body["addMethod"] = "manual"
		}

	case EventTypeMovieDelete, EventTypeSeriesDelete:
		body["eventType"] = "MovieDelete"
		body["deletedFiles"] = p.DeletedFiles
		if series {
			body["eventType"] = "SeriesDelete"
			delete(body, "episodes")
		} else {
			var size int64
			if p.DeletedFiles {
				for _, f := range p.Files {
					size += f.SizeBytes
				}
			}
			body["movieFolderSize"] = size
		}

	case EventTypeMovieFileDelete, EventTypeMovieFileDeleteUpgrade:
		body["eventType"] = "MovieFileDelete"
		key := "movieFile"
		if series {
			body["eventType"], key = "EpisodeFileDelete", "episodeFile"
		}
		if files := arrFiles(p, base, "", !series); len(files) > 0 {
			body[key] = files[0]
		}
		body["deleteReason"] = "manual"
		if ev.Type == EventTypeMovieFileDeleteUpgrade {
			body["deleteReason"] = "upgrade"
		}

	case EventTypeManualInteraction:
		body["eventType"] = "ManualInteractionRequired"
		info := map[string]any{"quality": p.Quality, "qualityVersion": 1, "size": 0}
		setIf(info, "title", p.Release)
		body["downloadInfo"] = info
		setIf(body, "downloadClient", p.DownloadClient)
		setIf(body, "downloadId", p.DownloadID)
		body["downloadStatus"] = "Warning"
		messages := []any{}
		if p.Reason != "" {
			messages = append(messages, map[string]any{"title": p.Release, "messages": []string{p.Reason}})
		}
		body["downloadStatusMessages"] = messages
		body["customFormatInfo"] = emptyCustomFormats
		body["release"] = arrGrabbedRelease(p, series)

	default:
		return nil, fmt.Errorf("unsupported event type %s", ev.Type)
	}
	return body, nil
}

// radarrTestPayload is Radarr's own BuildTestPayload sample, which receivers
// recognise as a test and never act on.
func radarrTestPayload(body map[string]any) map[string]any {
	body["eventType"] = "Test"
	body["movie"] = map[string]any{"id": 1, "title": "Test Title", "year": 1970, "releaseDate": "1970-01-01",
		"folderPath": `C:\testpath`, "tmdbId": 0, "tags": []string{"test-tag"}}
	body["remoteMovie"] = map[string]any{"tmdbId": 1234, "imdbId": "5678", "title": "Test title", "year": 1970}
	body["release"] = map[string]any{"quality": "Test Quality", "qualityVersion": 1, "releaseGroup": "Test Group",
		"releaseTitle": "Test Title", "indexer": "Test Indexer", "size": 9999999, "customFormatScore": 0}
	return body
}

func arrMovie(p *NotificationPayload) map[string]any {
	m := map[string]any{"id": p.MovieID, "title": p.MovieTitle, "year": p.MovieYear, "tmdbId": p.TmdbID,
		"genres": []any{}, "images": arrImages(p), "tags": []any{}}
	setIf(m, "folderPath", p.MoviePath)
	setIf(m, "imdbId", p.ImdbID)
	return m
}

func arrRemoteMovie(p *NotificationPayload) map[string]any {
	m := map[string]any{"tmdbId": p.TmdbID, "title": p.MovieTitle, "year": p.MovieYear}
	setIf(m, "imdbId", p.ImdbID)
	return m
}

func arrSeries(p *NotificationPayload) map[string]any {
	m := map[string]any{"id": p.SeriesID, "title": p.SeriesTitle, "tvdbId": p.TvdbID, "tvMazeId": 0,
		"tmdbId": p.TmdbID, "malIds": []any{}, "aniListIds": []any{}, "type": "standard", "year": p.SeriesYear,
		"genres": []any{}, "images": arrImages(p), "tags": []any{}}
	setIf(m, "path", p.SeriesPath)
	setIf(m, "imdbId", p.ImdbID)
	return m
}

func arrEpisodes(p *NotificationPayload) []map[string]any {
	eps := make([]map[string]any, 0, len(p.Episodes))
	for _, e := range p.Episodes {
		ep := map[string]any{"id": e.ID, "episodeNumber": e.EpisodeNumber, "seasonNumber": e.SeasonNumber,
			"seriesId": p.SeriesID, "tvdbId": 0}
		setIf(ep, "title", e.Title)
		eps = append(eps, ep)
	}
	return eps
}

func arrImages(p *NotificationPayload) []any {
	if p.PosterURL == "" {
		return []any{}
	}
	return []any{map[string]any{"coverType": "poster", "remoteUrl": p.PosterURL}}
}

// arrFiles renders movieFile/episodeFile objects. dateAdded is set only when
// the file was just imported; Radarr's movieFile adds indexerFlags, which is
// "0" for a file without flags.
func arrFiles(p *NotificationPayload, base, dateAdded string, movie bool) []map[string]any {
	files := make([]map[string]any, 0, len(p.Files))
	for _, f := range p.Files {
		m := map[string]any{"id": f.ID, "relativePath": relativeTo(base, f.Path), "path": f.Path,
			"quality": p.Quality, "qualityVersion": 1, "size": f.SizeBytes, "languages": []any{}}
		setIf(m, "sceneName", p.Release)
		setIf(m, "dateAdded", dateAdded)
		if movie {
			m["indexerFlags"] = "0"
		}
		files = append(files, m)
	}
	return files
}

// arrGrabbedRelease mirrors WebhookGrabbedRelease when only the title is
// known: Radarr sends size 0, Sonarr's nullable size is omitted.
func arrGrabbedRelease(p *NotificationPayload, series bool) map[string]any {
	r := map[string]any{"indexerFlags": []any{}}
	setIf(r, "releaseTitle", p.Release)
	if !series {
		r["size"] = 0
		return r
	}
	switch {
	case len(p.Files) > 1:
		r["releaseType"] = "seasonPack"
	case len(p.Episodes) > 1:
		r["releaseType"] = "multiEpisode"
	default:
		r["releaseType"] = "singleEpisode"
	}
	return r
}

func relativeTo(base, path string) string {
	if base != "" {
		if rel, err := filepath.Rel(base, path); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.Base(path)
}

func setIf(m map[string]any, key, value string) {
	if value != "" {
		m[key] = value
	}
}
