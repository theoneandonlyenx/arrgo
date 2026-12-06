package shows

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

const workKindShowLifecycle = "shows.lifecycle"

// ShowSearch is the discovery-only boundary used by shows desired-state work.
// It cannot add downloads or establish fulfillment.
type ShowSearch interface {
	Search(context.Context, int64, fulfillment.SearchTrigger, fulfillment.Actor, string) (*fulfillment.SearchResult, error)
}

// ShowRetry is the durable admission boundary that turns a completed search into a successor
// attempt or retry work.
type ShowRetry interface {
	AdvanceInitial(context.Context, int64, *fulfillment.SearchResult, error, string) error
}

type Lifecycle struct {
	repo            *Repository
	fulfillmentRepo *fulfillment.Repository
	tmdb            *tmdb.Client
	qualitySvc      *quality.Service
	engine          *fulfillment.Engine
	scheduler       *fulfillment.Scheduler
	search          ShowSearch
	retry           ShowRetry
	notifier        Notifier
	showsCfg        config.ShowsConfig
	clock           fulfillment.Clock
	downloader      downloader.Client
	seerr           SeerrRemover
	watched         WatchProgress
}

// WatchProgress reports the furthest episode of a show anyone has watched in
// the media server; ok is false when it is unknown.
type WatchProgress func(show *Show) (ref EpisodeRef, ok bool)

func (l *Lifecycle) lastWatched(show *Show) *EpisodeRef {
	if l.watched == nil {
		return nil
	}
	if ref, ok := l.watched(show); ok {
		return &ref
	}
	return nil
}

func newLifecycle(repo *Repository, tmdbClient *tmdb.Client, qualitySvc *quality.Service, engine *fulfillment.Engine, scheduler *fulfillment.Scheduler, search ShowSearch, clock fulfillment.Clock) *Lifecycle {
	return &Lifecycle{repo: repo, fulfillmentRepo: fulfillment.NewRepository(repo.db.DB), tmdb: tmdbClient, qualitySvc: qualitySvc, engine: engine, scheduler: scheduler, search: search, clock: clock}
}

func (l *Lifecycle) SetRetryController(retry ShowRetry) { l.retry = retry }

// Register wires the show desired-state work kind and backfills scheduling for
// every pre-existing show row at startup.
func (l *Lifecycle) Register() error {
	if l.engine == nil || l.scheduler == nil || l.search == nil || l.retry == nil || l.clock == nil {
		return fmt.Errorf("show lifecycle requires engine, scheduler, search, retry, and clock")
	}
	l.scheduler.RegisterHandler(workKindShowLifecycle, l.runShow)
	return l.Backfill(context.Background())
}

// Upsert creates or reloads the show by TMDb ID, refreshes its metadata and episode inventory, and
// ensures the show-level intent exists. It returns true for a new show.
func (l *Lifecycle) Upsert(show *Show) (bool, error) {
	existing, err := l.repo.GetByTmdbID(show.TmdbID)
	if err != nil {
		return false, err
	}
	created := existing == nil
	if created {
		if err := l.fetchInventory(show); err != nil {
			return false, err
		}
		if err := l.repo.Create(show); err != nil {
			return false, err
		}
		if err := l.repo.ReplaceInventory(show.ID, show.seasons, show.episodes); err != nil {
			return false, err
		}
	} else {
		show.ID = existing.ID
		show.AddedAt = existing.AddedAt
		show.OriginalTitle = existing.OriginalTitle
		show.OriginalLanguage = existing.OriginalLanguage
		show.OriginCountries = existing.OriginCountries
		show.AlternateTitles = existing.AlternateTitles
		show.EpisodeRuntimeMinutes = existing.EpisodeRuntimeMinutes
		show.IdentitySyncedAt = existing.IdentitySyncedAt
		if err := l.fetchInventory(show); err != nil {
			// Keep the row but mark degraded; do not fail intake on an outage.
			if existing.MetadataStatus == "tmdb" {
				show.MetadataStatus = "tmdb_degraded"
			} else {
				show.MetadataStatus = "degraded"
			}
		}
		if err := l.repo.Update(show); err != nil {
			return false, err
		}
		if err := l.repo.ReplaceInventory(show.ID, show.seasons, show.episodes); err != nil {
			return false, err
		}
	}
	intent, _, err := l.engine.CreateIntent(fulfillment.CreateIntentCommand{
		MediaType:        fulfillment.MediaTypeShow,
		ExternalKey:      fmt.Sprintf("tmdb:%d", show.TmdbID),
		Title:            show.Title,
		Year:             show.Year,
		Monitored:        show.Monitored,
		QualityProfileID: show.QualityProfileID,
		RootFolderPath:   show.RootFolderPath,
		Actor:            fulfillment.ActorSystem,
		IdempotencyKey:   fmt.Sprintf("show-intent:%d", show.TmdbID),
	})
	if err != nil {
		return false, err
	}
	if show.FulfillmentIntentID != intent.ID {
		show.FulfillmentIntentID = intent.ID
		if err := l.repo.Backfill(show.ID, intent.ID); err != nil {
			return false, err
		}
	}
	prevEligible := existing != nil && l.eligible(existing, intent)
	if err := l.scheduleShow(show, intent, created || prevEligible != l.eligible(show, intent)); err != nil {
		return false, err
	}
	return created, nil
}

// fetchInventory stores TMDb details, external IDs and per-season episodes on the model; it never
// writes to the database.
func (l *Lifecycle) fetchInventory(show *Show) error {
	if l.tmdb == nil {
		if show.MetadataStatus == "" {
			show.MetadataStatus = "degraded"
		}
		return nil
	}
	details, err := l.tmdb.GetTVShowDetails(show.TmdbID)
	if err != nil {
		return err
	}
	ids, _ := l.tmdb.GetTVExternalIDs(show.TmdbID)

	show.Title = details.Name
	show.Overview = details.Overview
	show.PosterPath = details.PosterPath
	show.BackdropPath = details.BackdropPath
	show.Status = details.Status
	if len(details.Networks) > 0 {
		show.Network = details.Networks[0].Name
	}
	show.FirstAirDate = details.FirstAirDate
	show.LastAirDate = details.LastAirDate
	show.ImdbID = ids.ImdbID
	show.TvdbID = ids.TvdbID
	if show.Year == 0 {
		if t, ok := parseAirDate(details.FirstAirDate); ok {
			show.Year = t.Year()
		}
	}
	show.MetadataStatus = "tmdb"
	applyIdentity(show, details, l.clock.Now())

	seasons := make([]Season, 0, len(details.Seasons))
	episodes := make([]Episode, 0)
	complete := true
	for _, summary := range details.Seasons {
		if summary.SeasonNumber < 0 {
			continue
		}
		// Keep specials in inventory for accurate metadata, but leave season 0
		// unmonitored by default. It contains extras, not broadcast seasons.
		season := Season{SeasonNumber: summary.SeasonNumber, AiredEpisodeCount: summary.EpisodeCount, Overview: summary.Overview, PosterPath: summary.PosterPath, Monitored: summary.SeasonNumber != 0}
		seasons = append(seasons, season)
		seasonDetails, err := l.tmdb.GetTVSeason(show.TmdbID, summary.SeasonNumber)
		if err != nil {
			complete = complete && summary.SeasonNumber == 0
			continue
		}
		for _, te := range seasonDetails.Episodes {
			ep := Episode{
				SeasonNumber:   te.SeasonNumber,
				EpisodeNumber:  te.EpisodeNumber,
				Title:          te.Name,
				Overview:       te.Overview,
				AirDate:        te.AirDate,
				IsSpecial:      te.SeasonNumber == 0,
				RuntimeMinutes: te.Runtime,
			}
			episodes = append(episodes, ep)
		}
	}
	// A missing season would shift every later absolute number onto the wrong episode.
	if complete {
		numberAbsoluteEpisodes(episodes)
	}
	show.seasons = seasons
	show.episodes = episodes
	return nil
}

// numberAbsoluteEpisodes counts regular episodes across seasons in order, the
// numbering anime releases use ("Show - 17"). TMDb has no absolute numbers of
// its own, and search, verification and import all match on this one.
func numberAbsoluteEpisodes(episodes []Episode) {
	order := make([]int, 0, len(episodes))
	for i, ep := range episodes {
		if ep.SeasonNumber > 0 && !ep.IsSpecial {
			order = append(order, i)
		}
	}
	sort.SliceStable(order, func(a, b int) bool {
		x, y := episodes[order[a]], episodes[order[b]]
		if x.SeasonNumber != y.SeasonNumber {
			return x.SeasonNumber < y.SeasonNumber
		}
		return x.EpisodeNumber < y.EpisodeNumber
	})
	for n, i := range order {
		absolute := n + 1
		episodes[i].AbsoluteNumber = &absolute
	}
}

func applyIdentity(show *Show, details *tmdb.TVShowDetails, now time.Time) {
	show.OriginalTitle = details.OriginalName
	show.OriginalLanguage = details.OriginalLanguage
	show.OriginCountries = details.OriginCountry
	show.AlternateTitles = details.AlternateTitles()
	show.EpisodeRuntimeMinutes = 0
	for _, minutes := range details.EpisodeRunTime {
		if minutes > 0 {
			show.EpisodeRuntimeMinutes = minutes
			break
		}
	}
	show.IdentitySyncedAt = now.UTC()
}

// Remove cancels all of a show's intents, then deletes the show and its
// inventory, leaving files and Seerr alone. It returns ErrShowNotFound for a
// missing show.
func (l *Lifecycle) Remove(showID int) error {
	_, err := l.RemoveWith(context.Background(), showID, RemoveOptions{})
	return err
}

// showIntents returns the show-level intent and every episode intent of show.
func (l *Lifecycle) showIntents(show *Show) ([]*fulfillment.Intent, error) {
	intents, err := l.engine.ListIntents()
	if err != nil {
		return nil, err
	}
	// Match this show's intents exactly: episodes use "tmdb:<id>:sSeE" and the
	// show-level intent uses "tmdb:<id>". A bare "tmdb:<id>" prefix would also
	// match "tmdb:<id2>..." (e.g. deleting show 12 must not cancel show 123).
	episodePrefix := fmt.Sprintf("tmdb:%d:", show.TmdbID)
	showKey := fmt.Sprintf("tmdb:%d", show.TmdbID)
	var out []*fulfillment.Intent
	for _, intent := range intents {
		switch {
		case intent.MediaType == fulfillment.MediaTypeShow && intent.ExternalKey == showKey,
			intent.MediaType == fulfillment.MediaTypeEpisode && strings.HasPrefix(intent.ExternalKey, episodePrefix):
			out = append(out, intent)
		}
	}
	return out, nil
}

type QueueItem struct {
	ShowID        int    `json:"showId"`
	EpisodeID     int    `json:"episodeId,omitempty"`
	Title         string `json:"title"`
	SeasonNumber  int    `json:"seasonNumber,omitempty"`
	EpisodeNumber int    `json:"episodeNumber,omitempty"`
	Status        string `json:"status"`
}

// ActiveEpisodeIntents returns the wanted/searching/attempting episode intents with the hash of
// their latest attempt, for the watch-order scheduler.
func (l *Lifecycle) ActiveEpisodeIntents() ([]EpisodeIntent, error) {
	intents, err := l.engine.ListIntents()
	if err != nil {
		return nil, err
	}
	out := make([]EpisodeIntent, 0)
	for _, intent := range intents {
		if intent.MediaType != fulfillment.MediaTypeEpisode {
			continue
		}
		switch intent.State {
		case fulfillment.IntentWanted, fulfillment.IntentSearching, fulfillment.IntentAttempting:
		default:
			continue
		}
		showID, season, episode, ok := ParseEpisodeKey(intent.ExternalKey)
		if !ok {
			continue
		}
		hash := ""
		attempts, err := l.engine.ListAttemptsByIntent(intent.ID)
		if err != nil {
			return nil, err
		}
		// Attempts are ordered oldest first, and only the latest one is the torrent in flight now.
		if len(attempts) > 0 {
			latest := attempts[len(attempts)-1]
			if latest.DownloaderHash != "" {
				hash = latest.DownloaderHash
			} else if latest.InfoHash != "" {
				hash = latest.InfoHash
			}
		}
		out = append(out, EpisodeIntent{ShowID: showID, Season: season, Episode: episode, InfoHash: hash, State: intent.State})
	}
	return out, nil
}

// Queue returns the show's episode intents that are actively downloading
// (searching/attempting), projected for the Sonarr queue.
func (l *Lifecycle) Queue(showID int) ([]QueueItem, error) {
	show, err := l.repo.Get(showID)
	if err != nil {
		return nil, err
	}
	if show == nil {
		return nil, ErrShowNotFound
	}
	intents, err := l.engine.ListIntents()
	if err != nil {
		return nil, err
	}
	prefix := fmt.Sprintf("tmdb:%d:", show.TmdbID)
	items := make([]QueueItem, 0)
	for _, intent := range intents {
		if intent.MediaType != fulfillment.MediaTypeEpisode {
			continue
		}
		if !strings.HasPrefix(intent.ExternalKey, prefix) {
			continue
		}
		status := string(intent.State)
		switch intent.State {
		case fulfillment.IntentWanted, fulfillment.IntentSearching, fulfillment.IntentAttempting:
		default:
			continue
		}
		items = append(items, QueueItem{
			ShowID: show.ID,
			Title:  show.Title,
			Status: status,
		})
	}
	return items, nil
}

// Coverage counts fulfilled episode intents, not torrents present in qBittorrent; it backs the
// Sonarr /series coverage projection.
func (l *Lifecycle) Coverage(showID int) (downloaded int, err error) {
	show, err := l.repo.Get(showID)
	if err != nil {
		return 0, err
	}
	if show == nil {
		return 0, nil
	}
	intents, err := l.engine.ListIntents()
	if err != nil {
		return 0, err
	}
	prefix := fmt.Sprintf("tmdb:%d:", show.TmdbID)
	for _, intent := range intents {
		if intent.MediaType != fulfillment.MediaTypeEpisode {
			continue
		}
		if !strings.HasPrefix(intent.ExternalKey, prefix) {
			continue
		}
		if intent.State == fulfillment.IntentFulfilled {
			downloaded++
		}
	}
	return downloaded, nil
}

// FulfilledEpisodes returns the show's fulfilled episode identities, ordered
// by season then episode, for the readiness projection.
func (l *Lifecycle) FulfilledEpisodes(showID int) ([]Episode, error) {
	show, err := l.repo.Get(showID)
	if err != nil {
		return nil, err
	}
	if show == nil {
		return nil, nil
	}
	intents, err := l.engine.ListIntents()
	if err != nil {
		return nil, err
	}
	prefix := fmt.Sprintf("tmdb:%d:", show.TmdbID)
	var out []Episode
	for _, intent := range intents {
		if intent.MediaType != fulfillment.MediaTypeEpisode {
			continue
		}
		if !strings.HasPrefix(intent.ExternalKey, prefix) {
			continue
		}
		if intent.State != fulfillment.IntentFulfilled {
			continue
		}
		_, season, episode, ok := ParseEpisodeKey(intent.ExternalKey)
		if !ok {
			continue
		}
		out = append(out, Episode{SeasonNumber: season, EpisodeNumber: episode})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SeasonNumber != out[j].SeasonNumber {
			return out[i].SeasonNumber < out[j].SeasonNumber
		}
		return out[i].EpisodeNumber < out[j].EpisodeNumber
	})
	return out, nil
}

// CancelledEpisodes returns episodes whose intent is intent.cancelled. Status derivation must check
// it before FailedEpisodes: a cancelled intent may still hold an old attempt.failed row and is
// not gap-recovery.
func (l *Lifecycle) CancelledEpisodes(showID int) ([]Episode, error) {
	show, err := l.repo.Get(showID)
	if err != nil {
		return nil, err
	}
	if show == nil {
		return nil, nil
	}
	intents, err := l.engine.ListIntents()
	if err != nil {
		return nil, err
	}
	prefix := fmt.Sprintf("tmdb:%d:", show.TmdbID)
	var out []Episode
	for _, intent := range intents {
		if intent.MediaType != fulfillment.MediaTypeEpisode {
			continue
		}
		if !strings.HasPrefix(intent.ExternalKey, prefix) {
			continue
		}
		if intent.State != fulfillment.IntentCancelled {
			continue
		}
		_, season, episode, ok := ParseEpisodeKey(intent.ExternalKey)
		if !ok {
			continue
		}
		out = append(out, Episode{SeasonNumber: season, EpisodeNumber: episode})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SeasonNumber != out[j].SeasonNumber {
			return out[i].SeasonNumber < out[j].SeasonNumber
		}
		return out[i].EpisodeNumber < out[j].EpisodeNumber
	})
	return out, nil
}

// FailedEpisodes returns the show's episode identities with a failed or
// needs-attention download: the intent sits in needs_attention or one of its
// attempts reached the failed terminal state. gap-recovery episodes (wanted +
// failed) are derived from this set combined with the wanted projection.
func (l *Lifecycle) FailedEpisodes(showID int) ([]Episode, error) {
	show, err := l.repo.Get(showID)
	if err != nil {
		return nil, err
	}
	if show == nil {
		return nil, nil
	}
	intents, err := l.engine.ListIntents()
	if err != nil {
		return nil, err
	}
	prefix := fmt.Sprintf("tmdb:%d:", show.TmdbID)
	var out []Episode
	for _, intent := range intents {
		if intent.MediaType != fulfillment.MediaTypeEpisode {
			continue
		}
		if !strings.HasPrefix(intent.ExternalKey, prefix) {
			continue
		}
		_, season, episode, ok := ParseEpisodeKey(intent.ExternalKey)
		if !ok {
			continue
		}
		failed := intent.State == fulfillment.IntentNeedsAttention
		if !failed {
			attempts, err := l.engine.ListAttemptsByIntent(intent.ID)
			if err != nil {
				return nil, err
			}
			for _, a := range attempts {
				if a.State == fulfillment.AttemptFailed {
					failed = true
					break
				}
			}
		}
		if failed {
			out = append(out, Episode{SeasonNumber: season, EpisodeNumber: episode})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SeasonNumber != out[j].SeasonNumber {
			return out[i].SeasonNumber < out[j].SeasonNumber
		}
		return out[i].EpisodeNumber < out[j].EpisodeNumber
	})
	return out, nil
}

// ReconcileWanted reconciles the show's episode intents against the wanted
// set derived from its monitoring mode. Wanted episodes get episode intents;
// no-longer-wanted pre-attempt intents are cancelled; active-attempt intents
// are unmonitored so their download can finish.
func (l *Lifecycle) ReconcileWanted(showID int) error {
	show, err := l.repo.Get(showID)
	if err != nil {
		return err
	}
	if show == nil {
		return ErrShowNotFound
	}
	// An operator-cancelled show wants nothing: cancel every episode intent.
	if !show.Monitored {
		return l.cancelUnwantedIntents(show, map[string]Episode{})
	}
	seasons, err := l.repo.Seasons(showID)
	if err != nil {
		return err
	}
	episodes, err := l.repo.Episodes(showID)
	if err != nil {
		return err
	}

	// Apply the monitoring mode to the persisted episode flags (Sonarr-style
	// monitoring template), then derive the wanted set from the flags. An
	// explicitly unmonitored season stays unmonitored in every mode, so a
	// cancelled season never becomes wanted again.
	seasonMonitored := make(map[int]bool, len(seasons))
	for _, s := range seasons {
		seasonMonitored[s.SeasonNumber] = s.Monitored
	}
	now := l.clock.Now()
	var window map[int]bool
	if show.MonitoringMode == MonitoringModeNext {
		window = NextWindow(show, episodes, l.lastWatched(show))
	}
	for i := range episodes {
		want := modeWants(show, seasonMonitored, episodes[i], now)
		if window != nil {
			want = window[episodes[i].ID]
		}
		if !seasonMonitored[episodes[i].SeasonNumber] {
			want = false
		}
		if want != episodes[i].Monitored {
			episodes[i].Monitored = want
			if err := l.repo.SetEpisodeMonitored(episodes[i].ID, want); err != nil {
				return err
			}
		}
	}

	ws := ComputeWanted(show, seasons, episodes, now)

	wanted := make(map[string]Episode, len(ws.Wanted))
	for _, ep := range ws.Wanted {
		wanted[fmt.Sprintf("%d:%d", ep.SeasonNumber, ep.EpisodeNumber)] = ep
	}

	for _, ep := range ws.Wanted {
		if _, err := l.ensureEpisodeIntent(show, ep); err != nil {
			return err
		}
	}

	return l.cancelUnwantedIntents(show, wanted)
}

// cancelUnwantedIntents cancels wanted/searching/attempting intents that left the wanted set, so an
// in-flight download stops. Verifying and fulfilled intents are only unmonitored, so a nearly
// complete or existing file is never discarded.
func (l *Lifecycle) cancelUnwantedIntents(show *Show, wanted map[string]Episode) error {
	intents, err := l.engine.ListIntents()
	if err != nil {
		return err
	}
	prefix := fmt.Sprintf("tmdb:%d:", show.TmdbID)
	for _, intent := range intents {
		if intent.MediaType != fulfillment.MediaTypeEpisode {
			continue
		}
		if !strings.HasPrefix(intent.ExternalKey, prefix) {
			continue
		}
		key := intentKey(intent.ExternalKey)
		if _, stillWanted := wanted[key]; stillWanted {
			continue
		}
		if !intent.Monitored {
			continue
		}
		if intent.State == fulfillment.IntentWanted || intent.State == fulfillment.IntentSearching || intent.State == fulfillment.IntentAttempting {
			if _, _, err := l.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
				EntityID: intent.ID,
				To:       fulfillment.IntentCancelled.State(),
				Reason:   fulfillment.ReasonCancelledByUser,
				Actor:    fulfillment.ActorSystem,
				// Keyed on the policy version, not just the ID: the same intent row can be cancelled and reopened
				// many times, and a per-intent key would replay the first cancel and silently skip later ones.
				// A retry of the same in-flight command still replays.
				IdempotencyKey: fmt.Sprintf("reconcile-cancel:%d:%d", intent.ID, intent.PolicyVersion),
			}); err != nil {
				return err
			}
		} else if err := l.engine.SetIntentMonitored(intent.ID, false, fulfillment.ActorSystem); err != nil {
			return err
		}
	}
	return nil
}

// CancelWork cancels the show's recurring desired-state work item so an
// operator-cancelled show never re-triggers search. No-op when the show has no
// fulfillment intent or no scheduler.
func (l *Lifecycle) CancelWork(showID int) error {
	if l.scheduler == nil {
		return nil
	}
	show, err := l.repo.Get(showID)
	if err != nil {
		return err
	}
	if show == nil {
		return ErrShowNotFound
	}
	if show.FulfillmentIntentID == 0 {
		return nil
	}
	_, err = l.engine.CancelWorkForIntent(show.FulfillmentIntentID)
	return err
}

// SyncCoverage gives every sibling episode covered by an imported pack a version row for the same
// file (current when the sibling has no file of its own, historical otherwise) and fulfils it, so a
// covering pack is never re-searched. Reruns are no-ops.
func (l *Lifecycle) SyncCoverage(showID int) error {
	return l.syncCoverageTx(nil, showID)
}

// syncCoverageTx keeps quality-version projection and intent fulfillment in
// one repository transaction. Callers that already own the lifecycle write
// transaction use this entry point to preserve the transition chain.
func (l *Lifecycle) syncCoverageTx(repo *fulfillment.Repository, showID int) error {
	if repo == nil {
		repo = l.fulfillmentRepo
	}
	show, err := l.repo.Get(showID)
	if err != nil {
		return err
	}
	if show == nil {
		return ErrShowNotFound
	}
	intents, err := l.engine.ListIntents()
	if err != nil {
		return err
	}
	keyOf := make(map[int64]string, len(intents))
	for _, in := range intents {
		keyOf[in.ID] = in.ExternalKey
	}
	versions, err := l.repo.ListShowEpisodeQualityVersions(show.TmdbID)
	if err != nil {
		return err
	}
	handled := make(map[string]bool)
	for _, v := range versions {
		files, err := l.engine.ListImportedMediaByAttempt(v.AttemptID)
		if err != nil {
			return err
		}
		ownKey := intentKey(keyOf[v.IntentID])
		for _, file := range files {
			if file == nil || len(file.Episodes) == 0 {
				continue
			}
			for _, ref := range file.Episodes {
				key := fmt.Sprintf("%d:%d", ref.Season, ref.Episode)
				if handled[key] || key == ownKey {
					continue
				}
				handled[key] = true
				ep, err := l.repo.Episode(show.ID, ref.Season, ref.Episode)
				if err != nil {
					return err
				}
				if ep == nil || !ep.Monitored {
					continue
				}
				sibling, err := l.ensureEpisodeIntent(show, *ep)
				if err != nil {
					return err
				}
				// A verified pack outranks a redundant individual attempt for the same episode.
				if sibling.State == fulfillment.IntentAttempting {
					if _, err := l.engine.SupersedeAttemptsForReverify(sibling.ID, fulfillment.ActorSystem, fmt.Sprintf("coverage-supersede:%d", sibling.ID)); err != nil {
						return err
					}
				}
				current, err := l.repo.CurrentEpisodeQualityVersion(sibling.ID)
				if err != nil {
					return err
				}
				version := &EpisodeQualityVersion{
					IntentID:        sibling.ID,
					AttemptID:       v.AttemptID,
					ImportedMediaID: file.ID,
					QualityID:       v.QualityID,
					ParsedEvidence:  v.ParsedEvidence,
					ProfileID:       v.ProfileID,
					ProfileVersion:  v.ProfileVersion,
					Current:         current == nil,
					CreatedAt:       l.clock.Now(),
				}
				tx, err := repo.DB().Begin()
				if err != nil {
					return err
				}
				if current == nil {
					err = l.repo.RecordEpisodeQualityVersionTx(tx, version)
				} else {
					err = l.repo.InsertEpisodeQualityVersionTx(tx, version)
				}
				if err != nil {
					_ = tx.Rollback()
					return err
				}
				if err := l.fulfillFromCoverageTx(tx, sibling); err != nil {
					_ = tx.Rollback()
					return err
				}
				if err := tx.Commit(); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// fulfillFromCoverageTx fulfils a sibling through the sanctioned
// verifying -> fulfilled path without a download: the pack file was verified as a whole.
func (l *Lifecycle) fulfillFromCoverageTx(tx *sql.Tx, intent *fulfillment.Intent) error {
	apply := func(to fulfillment.State, reason, step string) error {
		_, _, err := l.engine.ApplyIntentTransitionTx(tx, fulfillment.TransitionCommand{
			EntityID: intent.ID, To: to, Reason: reason, Actor: fulfillment.ActorSystem,
			IdempotencyKey: fmt.Sprintf("coverage:%d:%s", intent.ID, step),
		})
		return err
	}
	chain := func() error {
		if err := apply(fulfillment.IntentVerifying.State(), fulfillment.ReasonMediaAlreadyPresent, "verify"); err != nil {
			return err
		}
		return apply(fulfillment.IntentFulfilled.State(), fulfillment.ReasonFulfilledViaPack, "fulfill")
	}
	switch intent.State {
	case fulfillment.IntentFulfilled:
		return nil
	case fulfillment.IntentVerifying:
		return apply(fulfillment.IntentFulfilled.State(), fulfillment.ReasonFulfilledViaPack, "fulfill")
	case fulfillment.IntentWanted, fulfillment.IntentAttempting:
		return chain()
	case fulfillment.IntentSearching:
		if err := apply(fulfillment.IntentWanted.State(), fulfillment.ReasonSearchCancelled, "wanted"); err != nil {
			return err
		}
		return chain()
	case fulfillment.IntentNeedsAttention:
		if err := apply(fulfillment.IntentWanted.State(), fulfillment.ReasonRetryFromNeedsAttention, "wanted"); err != nil {
			return err
		}
		return chain()
	default:
		return nil
	}
}

func (l *Lifecycle) ensureEpisodeIntent(show *Show, ep Episode) (*fulfillment.Intent, error) {
	intent, created, err := l.engine.CreateIntent(fulfillment.CreateIntentCommand{
		MediaType:        fulfillment.MediaTypeEpisode,
		ExternalKey:      fmt.Sprintf("tmdb:%d:s%de%d", show.TmdbID, ep.SeasonNumber, ep.EpisodeNumber),
		Title:            fmt.Sprintf("%s S%02dE%02d", show.Title, ep.SeasonNumber, ep.EpisodeNumber),
		Year:             show.Year,
		Monitored:        true,
		QualityProfileID: show.QualityProfileID,
		RootFolderPath:   show.RootFolderPath,
		Actor:            fulfillment.ActorSystem,
		IdempotencyKey:   fmt.Sprintf("episode-intent:%d:%d:%d", show.TmdbID, ep.SeasonNumber, ep.EpisodeNumber),
	})
	if err != nil {
		return nil, err
	}
	// A previous unmonitor cancelled this episode's intent. Re-enabling
	// monitoring reopens it to wanted so the download resumes instead of the
	// episode staying stranded in a terminal state.
	if !created && intent.State == fulfillment.IntentCancelled {
		// Keyed on the policy version, as in cancelUnwantedIntents: a per-episode key would replay an
		// earlier reopen and leave the intent cancelled.
		reopened, _, err := l.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
			EntityID:       intent.ID,
			To:             fulfillment.IntentWanted.State(),
			Reason:         fulfillment.ReasonMonitoringReenabled,
			Actor:          fulfillment.ActorSystem,
			IdempotencyKey: fmt.Sprintf("monitor-reopen:%d:%d:%d:%d", show.TmdbID, ep.SeasonNumber, ep.EpisodeNumber, intent.PolicyVersion),
		})
		if err != nil {
			return nil, err
		}
		return reopened, nil
	}
	return intent, nil
}

func intentKey(externalKey string) string {
	// external key is tmdb:<id>:s<season>e<episode>
	idx := strings.LastIndex(externalKey, ":s")
	if idx < 0 {
		return ""
	}
	tail := externalKey[idx+1:] // s<season>e<episode>
	season, episode := 0, 0
	fmt.Sscanf(tail, "s%de%d", &season, &episode)
	return fmt.Sprintf("%d:%d", season, episode)
}

// Project annotates the show with its derived status. Intent-state annotation
// is added by the service which owns the fulfillment read path.
func (l *Lifecycle) Project(show *Show) {
	show.Status = show.StatusString()
}

// Backfill maps pre-existing show rows to show-level intents at startup and
// schedules the desired-state work kind for every eligible show.
func (l *Lifecycle) Backfill(ctx context.Context) error {
	shows, err := l.repo.List()
	if err != nil {
		return err
	}
	for i := range shows {
		if shows[i].FulfillmentIntentID == 0 {
			intent, _, err := l.engine.CreateIntent(fulfillment.CreateIntentCommand{
				MediaType:        fulfillment.MediaTypeShow,
				ExternalKey:      fmt.Sprintf("tmdb:%d", shows[i].TmdbID),
				Title:            shows[i].Title,
				Year:             shows[i].Year,
				Monitored:        shows[i].Monitored,
				QualityProfileID: shows[i].QualityProfileID,
				RootFolderPath:   shows[i].RootFolderPath,
				Actor:            fulfillment.ActorSystem,
				IdempotencyKey:   fmt.Sprintf("show-intent:%d", shows[i].TmdbID),
			})
			if err != nil {
				return err
			}
			if err := l.repo.Backfill(shows[i].ID, intent.ID); err != nil {
				return err
			}
		}
		if l.scheduler == nil {
			continue
		}
		intent, err := l.engine.GetIntent(shows[i].FulfillmentIntentID)
		if err != nil {
			return err
		}
		if intent == nil {
			continue
		}
		if err := l.scheduleShow(&shows[i], intent, false); err != nil {
			return err
		}
	}
	return nil
}

// eligible reports whether a show's desired-state work may run: the show must
// be monitored and its show-level intent must not already be fulfilled or
// cancelled.
func (l *Lifecycle) eligible(show *Show, intent *fulfillment.Intent) bool {
	return show != nil && intent != nil && show.Monitored &&
		intent.State != fulfillment.IntentFulfilled && intent.State != fulfillment.IntentCancelled
}

// scheduleShow bumps a duplicate pending item forward instead of doubling it, and never schedules
// an ineligible show.
func (l *Lifecycle) scheduleShow(show *Show, intent *fulfillment.Intent, reschedule bool) error {
	if l.scheduler == nil {
		return nil
	}
	// The show-level intent can still end up cancelled (for example by a generic intervention by ID)
	// and nothing else reopens it, so the show would look monitored but never search. Every scheduling
	// path routes through here.
	if show.Monitored && intent.State == fulfillment.IntentCancelled {
		reopened, _, err := l.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
			EntityID:       intent.ID,
			To:             fulfillment.IntentWanted.State(),
			Reason:         fulfillment.ReasonMonitoringReenabled,
			Actor:          fulfillment.ActorSystem,
			IdempotencyKey: fmt.Sprintf("show-monitor-reopen:%d:%d", intent.ID, intent.PolicyVersion),
		})
		if err != nil {
			return err
		}
		intent = reopened
	}
	if !l.eligible(show, intent) {
		return nil
	}
	items, err := l.engine.ListWorkItems()
	if err != nil {
		return err
	}
	for _, item := range items {
		if item.Kind == workKindShowLifecycle && item.IntentID == intent.ID && !reschedule {
			return nil
		}
	}
	now := l.clock.Now()
	_, err = l.scheduler.Enqueue(workKindShowLifecycle, intent.ID, nil, now, 3)
	if errors.Is(err, fulfillment.ErrDuplicate) {
		var bumped bool
		bumped, err = l.engine.ReschedulePendingWork(workKindShowLifecycle, intent.ID, now, now)
		if err == nil && !bumped {
			// An unmonitor cancels the show's work item; re-monitoring must revive that exact row or the show
			// never searches again.
			_, err = l.engine.ReviveWorkForIntent(workKindShowLifecycle, intent.ID, now, now)
		}
	}
	return err
}

// RescheduleShow bumps an operator-toggled show's desired-state work forward so
// a monitoring change takes effect on the next scheduler pass instead of the
// next refresh interval.
func (l *Lifecycle) RescheduleShow(showID int) error {
	if l.scheduler == nil {
		return nil
	}
	show, err := l.repo.Get(showID)
	if err != nil || show == nil {
		return err
	}
	if show.FulfillmentIntentID == 0 {
		return nil
	}
	intent, err := l.engine.GetIntent(show.FulfillmentIntentID)
	if err != nil {
		return err
	}
	if intent == nil {
		return nil
	}
	return l.scheduleShow(show, intent, true)
}

// runShow is the shows desired-state handler: refresh TMDb metadata and the
// episode inventory, reconcile the wanted set, sync pack coverage, then search
// any uncovered wanted episode whose release window has opened. It reschedules
// itself at the next refresh interval (or the next future release date,
// whichever comes first) and never claims to be done.
func (l *Lifecycle) runShow(ctx context.Context, item *fulfillment.WorkItem) error {
	show, err := l.repo.GetByFulfillmentIntentID(item.IntentID)
	if err != nil || show == nil {
		return err
	}
	intent, err := l.engine.GetIntent(item.IntentID)
	if err != nil {
		return err
	}
	if !l.eligible(show, intent) {
		return nil
	}
	if err := l.refreshInventory(show); err != nil {
		return err
	}
	if err := l.ReconcileWanted(show.ID); err != nil {
		return err
	}
	if err := l.SyncCoverage(show.ID); err != nil {
		return err
	}
	refreshInterval, err := l.showsCfg.RefreshInterval()
	if err != nil {
		return err
	}
	delay, err := l.showsCfg.ReleaseDelay()
	if err != nil {
		return err
	}
	limit, err := l.showsCfg.ActiveDownloadLimit()
	if err != nil {
		return err
	}
	now := l.clock.Now()
	nextWake := now.Add(refreshInterval)
	paused, err := l.engine.IsAutomationPaused(item.IntentID)
	if err != nil {
		return err
	}
	if !paused {
		airDates := make(map[string]string)
		episodes, err := l.repo.Episodes(show.ID)
		if err != nil {
			return err
		}
		absolute := make(map[parser.EpisodeRef]int)
		for _, ep := range episodes {
			airDates[fmt.Sprintf("%d:%d", ep.SeasonNumber, ep.EpisodeNumber)] = ep.AirDate
			if ep.AbsoluteNumber != nil {
				absolute[parser.EpisodeRef{Season: ep.SeasonNumber, Episode: ep.EpisodeNumber}] = *ep.AbsoluteNumber
			}
		}
		seasons, err := l.repo.Seasons(show.ID)
		if err != nil {
			return err
		}
		intents, err := l.engine.ListIntents()
		if err != nil {
			return err
		}
		prefix := fmt.Sprintf("tmdb:%d:", show.TmdbID)
		intents = inWatchOrder(intents, prefix, ComputeWanted(show, seasons, episodes, now).Frontier)
		// Without shared coverage, episodes searched in the same pass could each select their own season
		// pack. coverage starts from packs already in flight and grows as each episode is processed, so a
		// pack found for an earlier episode is visible to the later ones.
		coverage := newPackCoverage()
		active := 0
		for _, epIntent := range intents {
			if epIntent.MediaType != fulfillment.MediaTypeEpisode || !strings.HasPrefix(epIntent.ExternalKey, prefix) {
				continue
			}
			if downloading(epIntent.State) {
				active++
			}
			if epIntent.State == fulfillment.IntentAttempting {
				l.notePackCoverage(epIntent.ID, coverage)
			}
		}
		for _, epIntent := range intents {
			if active >= limit {
				break
			}
			if epIntent.MediaType != fulfillment.MediaTypeEpisode {
				continue
			}
			if !strings.HasPrefix(epIntent.ExternalKey, prefix) {
				continue
			}
			if epIntent.State != fulfillment.IntentWanted {
				continue
			}
			if _, season, episode, ok := ParseEpisodeKey(epIntent.ExternalKey); ok && coverage.covers(season, episode, absolute[parser.EpisodeRef{Season: season, Episode: episode}]) {
				// An already in-flight pack/multi-episode attempt from a
				// sibling episode covers this one. SyncCoverage fulfills it
				// directly once that attempt imports; searching independently
				// here would only risk selecting a second, redundant release.
				continue
			}
			releaseAt := releaseAtFor(airDates[intentKey(epIntent.ExternalKey)], delay, now)
			if releaseAt.After(now) {
				if releaseAt.Before(nextWake) {
					nextWake = releaseAt
				}
				continue
			}
			// Scoped per invocation (now), not just per intent: a fixed key
			// makes CreateSearchRunWithStatus replay the first-ever search's
			// stale result on every later pass instead of searching again.
			idem := fmt.Sprintf("shows.lifecycle:%d:%d", epIntent.ID, now.Unix())
			result, searchErr := l.search.Search(ctx, epIntent.ID, fulfillment.TriggerAuto, fulfillment.ActorSystem, idem)
			if l.retry == nil {
				return fmt.Errorf("show lifecycle has no retry controller")
			}
			if err := l.retry.AdvanceInitial(ctx, epIntent.ID, result, searchErr, idem); err != nil {
				return err
			}
			if after, err := l.engine.GetIntent(epIntent.ID); err == nil && downloading(after.State) {
				active++
			}
			l.notePackCoverage(epIntent.ID, coverage)
		}
	}
	if err := l.engine.RescheduleWork(item.ID, nextWake, now); err != nil {
		return err
	}
	return fulfillment.ErrWorkDeferred
}

func downloading(state fulfillment.IntentState) bool {
	return state == fulfillment.IntentAttempting || state == fulfillment.IntentVerifying
}

// AdmitAutomaticSearch holds automatic retries for an episode back while its
// show already has shows.max_active_downloads other episodes downloading, so a
// long backlog arrives in watch order instead of as hundreds of parallel grabs.
// Other media are always admitted.
func (l *Lifecycle) AdmitAutomaticSearch(intent *fulfillment.Intent) (bool, error) {
	if intent == nil || intent.MediaType != fulfillment.MediaTypeEpisode {
		return true, nil
	}
	showID, ok := showIDFromExternalKey(intent.ExternalKey)
	if !ok {
		return true, nil
	}
	limit, err := l.showsCfg.ActiveDownloadLimit()
	if err != nil {
		return false, err
	}
	intents, err := l.engine.ListIntents()
	if err != nil {
		return false, err
	}
	prefix := fmt.Sprintf("tmdb:%d:", showID)
	active := 0
	for _, other := range intents {
		if other.ID != intent.ID && other.MediaType == fulfillment.MediaTypeEpisode && strings.HasPrefix(other.ExternalKey, prefix) && downloading(other.State) {
			active++
		}
	}
	return active < limit, nil
}

// inWatchOrder returns the show's episode intents (those with prefix) in the
// order of the wanted frontier; intents outside it keep their order after it.
func inWatchOrder(intents []*fulfillment.Intent, prefix string, frontier []Episode) []*fulfillment.Intent {
	position := make(map[string]int, len(frontier))
	for i, ep := range frontier {
		position[fmt.Sprintf("%d:%d", ep.SeasonNumber, ep.EpisodeNumber)] = i
	}
	rank := func(intent *fulfillment.Intent) int {
		if !strings.HasPrefix(intent.ExternalKey, prefix) {
			return len(frontier)
		}
		if pos, ok := position[intentKey(intent.ExternalKey)]; ok {
			return pos
		}
		return len(frontier)
	}
	ordered := slices.Clone(intents)
	slices.SortStableFunc(ordered, func(a, b *fulfillment.Intent) int { return rank(a) - rank(b) })
	return ordered
}

// canonicalHash normalizes a BTIH info hash for comparison, tolerating
// malformed historic values case-insensitively. Mirrors
// fulfillment's own unexported canonicalOrLegacyHash, which this package
// cannot call directly.
func canonicalHash(value string) string {
	if canonical, ok := indexer.CanonicalInfoHash(value); ok {
		return canonical
	}
	return strings.ToLower(strings.TrimSpace(value))
}

// packCoverage tracks which episodes of a show are already covered by some
// other intent's in-flight (non-terminal) attempt - a season pack, an explicit
// multi-episode release or an absolute-numbered batch. Season-pack coverage is
// season-wide, regardless of which episodes the show currently has monitored,
// since a pack file's actual episode list is determined at import time.
type packCoverage struct {
	seasons  map[int]bool
	episodes map[parser.EpisodeRef]bool
	absolute [][2]int
}

func newPackCoverage() *packCoverage {
	return &packCoverage{seasons: map[int]bool{}, episodes: map[parser.EpisodeRef]bool{}}
}

func (c *packCoverage) covers(season, episode, absolute int) bool {
	if c.seasons[season] || c.episodes[parser.EpisodeRef{Season: season, Episode: episode}] {
		return true
	}
	for _, batch := range c.absolute {
		if absolute >= batch[0] && absolute <= batch[1] && absolute > 0 {
			return true
		}
	}
	return false
}

// notePackCoverage adds the intent's non-terminal attempt to coverage when its release is a season
// pack or explicit multi-episode range. Errors are ignored on purpose: this only avoids redundant
// searches, and on failure the episode simply searches on its own.
func (l *Lifecycle) notePackCoverage(intentID int64, coverage *packCoverage) {
	attempts, err := l.engine.ListAttemptsByIntent(intentID)
	if err != nil || len(attempts) == 0 {
		return
	}
	attempt := attempts[len(attempts)-1]
	if fulfillment.IsTerminal(attempt.State.State()) {
		return
	}
	entries, err := l.fulfillmentRepo.ListReservoirByIntent(intentID)
	if err != nil {
		return
	}
	hash := attempt.InfoHash
	if attempt.DownloaderHash != "" {
		hash = attempt.DownloaderHash
	}
	canonical := canonicalHash(hash)
	for _, entry := range entries {
		if canonicalHash(entry.InfoHash) != canonical {
			continue
		}
		parsed, ok := decodeCandidateRelease(entry.Parsed)
		if !ok {
			return
		}
		if parsed.AbsoluteEpisodeEnd > parsed.AbsoluteEpisode {
			coverage.absolute = append(coverage.absolute, [2]int{parsed.AbsoluteEpisode, parsed.AbsoluteEpisodeEnd})
			return
		}
		if parsed.MediaKind == parser.MediaKindSeasonPack {
			coverage.seasons[parsed.Season] = true
			return
		}
		for _, ref := range parsed.EpisodeSet {
			coverage.episodes[ref] = true
		}
		return
	}
}

// refreshInventory refreshes TMDb-owned show metadata and the episode inventory,
// degrading the metadata status on outage instead of failing the pass. Monitored
// flags are preserved by the inventory replace; ReconcileWanted recomputes them.
func (l *Lifecycle) refreshInventory(show *Show) error {
	if l.tmdb == nil {
		return nil
	}
	if err := l.fetchInventory(show); err != nil {
		if show.MetadataStatus == "tmdb" {
			show.MetadataStatus = "tmdb_degraded"
		} else {
			show.MetadataStatus = "degraded"
		}
		return l.repo.Update(show)
	}
	if err := l.repo.Update(show); err != nil {
		return err
	}
	return l.repo.ReplaceInventory(show.ID, show.seasons, show.episodes)
}

// releaseAtFor applies the configured release delay to an episode air date. An
// unknown or unparseable air date is treated as immediately eligible.
func releaseAtFor(airDate string, delay time.Duration, now time.Time) time.Time {
	if airDate == "" {
		return now
	}
	t, err := time.Parse("2006-01-02", airDate)
	if err != nil {
		return now
	}
	return t.UTC().Add(delay)
}
