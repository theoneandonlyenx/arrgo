package shows

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/events"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/logger"
	"github.com/theoneandonlyenx/arrgo/internal/notifications"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

var ErrSearchUnavailable = errors.New("show lookup unavailable: TMDb not configured")
var ErrShowNotFound = errors.New("show not found")
var ErrInvalidMonitoringMode = errors.New("invalid monitoring mode")
var ErrInvalidSeriesType = errors.New("invalid series type")

type Notifier interface {
	Notify(eventType notifications.EventType, subject, message string, payload *notifications.NotificationPayload)
}

type Service struct {
	repo            *Repository
	cfg             *config.Config
	tmdb            *tmdb.Client
	qualitySvc      *quality.Service
	events          *events.Manager
	notificationSvc Notifier
	loggerSvc       *logger.Service
	lifecycle       *Lifecycle
	mu              sync.Mutex
	identityTried   sync.Map
}

func NewService(db *database.DB, cfg *config.Config, tmdbClient *tmdb.Client, qualitySvc *quality.Service, eventMgr *events.Manager, notificationSvc Notifier, loggerSvc *logger.Service) *Service {
	return &Service{
		repo:            NewRepository(db),
		cfg:             cfg,
		tmdb:            tmdbClient,
		qualitySvc:      qualitySvc,
		events:          eventMgr,
		notificationSvc: notificationSvc,
		loggerSvc:       loggerSvc,
	}
}

// Repo exposes the underlying repository to the admin API and to test seeding.
func (s *Service) Repo() *Repository {
	return s.repo
}

func (s *Service) Lifecycle() *Lifecycle {
	return s.lifecycle
}

func (s *Service) Notifier() Notifier {
	return s.notificationSvc
}

// EpisodesFor returns only the wanted episodes of the intent's show, so the TV verifier can never
// verify a file that maps to a non-wanted episode.
func (s *Service) EpisodesFor(intent *fulfillment.Intent) ([]parser.EpisodeDescriptor, error) {
	if intent == nil {
		return nil, fmt.Errorf("episodes for nil intent")
	}
	showID, ok := showIDFromExternalKey(intent.ExternalKey)
	if !ok {
		return nil, fmt.Errorf("episodes for %s: not a show-scoped external key", intent.ExternalKey)
	}
	show, err := s.repo.GetByTmdbID(showID)
	if err != nil {
		return nil, err
	}
	if show == nil {
		return nil, ErrShowNotFound
	}
	seasons, err := s.repo.Seasons(show.ID)
	if err != nil {
		return nil, err
	}
	episodes, err := s.repo.Episodes(show.ID)
	if err != nil {
		return nil, err
	}
	wanted := ComputeWanted(show, seasons, episodes, time.Now())
	return episodeDescriptors(episodes, wanted.Wanted), nil
}

// ReconcileAfterImport re-runs wanted reconciliation for the importing show: unfulfilled wanted
// episodes get a fresh intent, fulfilled intents are untouched, and siblings covered by the
// imported pack are fulfilled with a durable version row.
func (s *Service) ReconcileAfterImport(intent *fulfillment.Intent) error {
	if intent == nil {
		return fmt.Errorf("reconcile after import for nil intent")
	}
	showID, ok := showIDFromExternalKey(intent.ExternalKey)
	if !ok {
		return fmt.Errorf("reconcile after import %s: not a show-scoped external key", intent.ExternalKey)
	}
	show, err := s.repo.GetByTmdbID(showID)
	if err != nil {
		return err
	}
	if show == nil {
		return ErrShowNotFound
	}
	if err := s.lifecycle.ReconcileWanted(show.ID); err != nil {
		return err
	}
	if err := s.lifecycle.SyncCoverage(show.ID); err != nil {
		return err
	}
	s.notifyEpisodeImport(show, intent)
	// A finished episode frees a download slot: start the next one now, not at the next refresh.
	return s.lifecycle.RescheduleShow(show.ID)
}

// AdmitAutomaticSearch is the retry controller's admission check; see
// Lifecycle.AdmitAutomaticSearch.
func (s *Service) AdmitAutomaticSearch(intent *fulfillment.Intent) (bool, error) {
	if s.lifecycle == nil {
		return true, nil
	}
	return s.lifecycle.AdmitAutomaticSearch(intent)
}

// episodeSubject renders the stable "Show - S01E01 - Title" reference used by
// grab and import notifications.
func episodeSubject(show *Show, season, episode int, episodeTitle string) string {
	subject := fmt.Sprintf("%s - S%02dE%02d", show.Title, season, episode)
	if episodeTitle != "" {
		subject += " - " + episodeTitle
	}
	return subject
}

// notifyEpisodeImport fires only after the version row is durable: OnUpgrade when a previous
// current version existed, OnImport otherwise.
func (s *Service) notifyEpisodeImport(show *Show, intent *fulfillment.Intent) {
	if s.notificationSvc == nil {
		return
	}
	_, season, episode, ok := ParseEpisodeKey(intent.ExternalKey)
	if !ok {
		return
	}
	version, err := s.repo.CurrentEpisodeQualityVersion(intent.ID)
	if err != nil || version == nil {
		return
	}
	qualityName := ""
	if s.qualitySvc != nil {
		for _, q := range s.qualitySvc.GetDefinitions() {
			if q.ID == version.QualityID {
				qualityName = q.Name
				break
			}
		}
	}
	release := ""
	if parsed, err := decodeEpisodeRelease(version.ParsedEvidence); err == nil {
		release = parsed.RawTitle
	}
	files, refs, ok := s.importedAttemptFiles(version, season, episode)
	if !ok {
		return
	}
	episodes := s.repo.episodeInfos(show.ID, refs)
	history, err := s.repo.ListEpisodeQualityVersions(intent.ID)
	if err != nil {
		history = nil
	}
	eventType := notifications.EventTypeImport
	verb := "Imported"
	if len(history) > 1 {
		eventType = notifications.EventTypeUpgrade
		verb = "Upgraded"
	}
	subject := episodeSubject(show, season, episode, episodeTitleOf(episodes, season, episode))
	if len(episodes) > 1 {
		subject = fmt.Sprintf("%s - Season %d (%d episodes)", show.Title, season, len(episodes))
	}
	payload := seriesPayload(show)
	payload.SeasonNumber = season
	payload.Episodes = episodes
	payload.Files = files
	payload.Quality = qualityName
	payload.Release = release
	payload.DedupKey = fmt.Sprintf("import:%d", version.AttemptID)
	s.notificationSvc.Notify(eventType, "Episode "+verb, subject, payload)
}

// importedAttemptFiles lists every file and episode the version's attempt
// committed, so a season pack is one event. It reports false while sibling
// files of the pack are still importing; their commit enqueues another pass.
func (s *Service) importedAttemptFiles(version *EpisodeQualityVersion, season, episode int) ([]notifications.FileInfo, []parser.EpisodeRef, bool) {
	own := []parser.EpisodeRef{{Season: season, Episode: episode}}
	if s.lifecycle == nil {
		return []notifications.FileInfo{{ID: version.ImportedMediaID}}, own, true
	}
	plans, err := s.lifecycle.fulfillmentRepo.ListImportPlansByAttempt(version.AttemptID)
	if err != nil {
		return nil, nil, false
	}
	for _, p := range plans {
		if p.State != "committed" && p.State != "failed" {
			return nil, nil, false
		}
	}
	imported, err := s.lifecycle.engine.ListImportedMediaByAttempt(version.AttemptID)
	if err != nil || len(imported) == 0 {
		return []notifications.FileInfo{{ID: version.ImportedMediaID}}, own, true
	}
	var files []notifications.FileInfo
	var refs []parser.EpisodeRef
	seen := map[parser.EpisodeRef]bool{}
	for _, f := range imported {
		files = append(files, notifications.FileInfo{ID: f.ID, Path: f.Path, SizeBytes: f.SizeBytes})
		for _, ref := range f.Episodes {
			if !seen[ref] {
				seen[ref] = true
				refs = append(refs, ref)
			}
		}
	}
	if len(refs) == 0 {
		refs = own
	}
	return files, refs, true
}

// SyncCoverage fans an imported pack's covered episodes out to sibling intents
// (current version rows plus fulfilled intents) without re-searching them.
func (s *Service) SyncCoverage(showID int) error {
	return s.lifecycle.SyncCoverage(showID)
}

// showIDFromExternalKey parses the show id from a "tmdb:<id>:..." external
// key (episode keys look like "tmdb:<id>:s<season>e<episode>").
func showIDFromExternalKey(externalKey string) (int, bool) {
	const prefix = "tmdb:"
	if !strings.HasPrefix(externalKey, prefix) {
		return 0, false
	}
	rest := externalKey[len(prefix):]
	idx := strings.IndexByte(rest, ':')
	if idx <= 0 {
		return 0, false
	}
	id, err := strconv.Atoi(rest[:idx])
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

func (s *Service) ConfigureFulfillment(engine *fulfillment.Engine, scheduler *fulfillment.Scheduler, search ShowSearch, clock fulfillment.Clock) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lifecycle != nil {
		return nil
	}
	s.lifecycle = newLifecycle(s.repo, s.tmdb, s.qualitySvc, engine, scheduler, search, clock)
	s.lifecycle.notifier = s.notificationSvc
	s.lifecycle.showsCfg = s.cfg.Shows
	return nil
}

func (s *Service) SetFulfillmentRetryController(retry *fulfillment.RetryController) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lifecycle != nil {
		s.lifecycle.SetRetryController(retry)
	}
}

func (s *Service) Lookup(ctx context.Context, query string) ([]Show, error) {
	if s.tmdb == nil {
		return nil, ErrSearchUnavailable
	}
	result, err := s.tmdb.SearchTV(query)
	if err != nil {
		return nil, err
	}
	shows := make([]Show, 0, len(result.Results))
	for _, r := range result.Results {
		shows = append(shows, showFromTVResult(r))
	}
	return shows, nil
}

// LookupTVDB resolves a TVDB identity for Sonarr/Seerr compatibility. The
// resulting Show is not persisted; it supplies canonical TMDb identity to the
// subsequent explicit intake request.
func (s *Service) LookupTVDB(ctx context.Context, tvdbID int) ([]Show, error) {
	if s.tmdb == nil {
		return nil, ErrSearchUnavailable
	}
	result, err := s.tmdb.FindTVByTVDBID(tvdbID)
	if err != nil || result == nil {
		return nil, err
	}
	show := showFromTVResult(*result)
	show.TvdbID = tvdbID
	return []Show{show}, nil
}

func showFromTVResult(result tmdb.TVShowResult) Show {
	show := Show{TmdbID: result.ID, Title: result.Name, PosterPath: result.PosterPath, Overview: result.Overview}
	if t, ok := parseAirDate(result.FirstAirDate); ok {
		show.Year = t.Year()
	}
	return show
}

func (s *Service) Add(show *Show) (bool, error) {
	if s.lifecycle == nil {
		return false, ErrSearchUnavailable
	}
	if show.WatchOrder == "" {
		show.WatchOrder = WatchOrderStandard
	}
	created, err := s.lifecycle.Upsert(show)
	if err != nil {
		return false, err
	}
	if err := s.lifecycle.ReconcileWanted(show.ID); err != nil {
		return false, err
	}
	return created, nil
}

func (s *Service) RefreshIntake(show *Show) error {
	if s.lifecycle == nil {
		return ErrSearchUnavailable
	}
	_, err := s.lifecycle.Upsert(show)
	if err != nil {
		return err
	}
	return s.lifecycle.ReconcileWanted(show.ID)
}

func (s *Service) SyncIdentity(ctx context.Context, tmdbID int) error {
	if s.tmdb == nil {
		return ErrSearchUnavailable
	}
	show, err := s.repo.GetByTmdbID(tmdbID)
	if err != nil {
		return err
	}
	if show == nil {
		return ErrShowNotFound
	}
	details, err := s.tmdb.GetTVShowDetailsContext(ctx, tmdbID)
	if err != nil {
		return fmt.Errorf("fetch tmdb identity for %d: %w", tmdbID, err)
	}
	now := time.Now()
	if s.lifecycle != nil {
		now = s.lifecycle.clock.Now()
	}
	applyIdentity(show, details, now)
	return s.repo.UpdateIdentity(show)
}

func (s *Service) GetByTmdbID(tmdbID int) (*Show, error) {
	return s.repo.GetByTmdbID(tmdbID)
}

func (s *Service) List() ([]Show, error) {
	shows, err := s.repo.List()
	if err != nil {
		return nil, err
	}
	for i := range shows {
		if s.lifecycle != nil {
			s.lifecycle.Project(&shows[i])
		} else {
			shows[i].Status = shows[i].StatusString()
		}
	}
	return shows, nil
}

type WantedSummary struct {
	Mode     MonitoringMode `json:"mode"`
	Wanted   int            `json:"wanted"`
	Total    int            `json:"total"`
	Frontier []Episode      `json:"frontier,omitempty"`

	// wantedList is the full ordered wanted set, used by the readiness
	// projection; not serialized.
	wantedList []Episode
}

type SeasonDetail struct {
	Season   Season              `json:"season"`
	Episodes []EpisodeProjection `json:"episodes"`
}

type ShowDetail struct {
	Show    Show           `json:"show"`
	Seasons []SeasonDetail `json:"seasons"`
	Wanted  WantedSummary  `json:"wanted"`
}

func (s *Service) Get(id int) (*ShowDetail, error) {
	show, err := s.repo.Get(id)
	if err != nil {
		return nil, err
	}
	if show == nil {
		return nil, nil
	}
	if s.lifecycle != nil {
		s.lifecycle.Project(show)
	} else {
		show.Status = show.StatusString()
	}
	seasons, err := s.repo.Seasons(id)
	if err != nil {
		return nil, err
	}
	episodes, err := s.repo.Episodes(id)
	if err != nil {
		return nil, err
	}
	ordered := OrderEpisodes(episodes, show.WatchOrder)
	ws := ComputeWanted(show, seasons, episodes, time.Now())
	wantedSet := make(map[string]bool, len(ws.Wanted))
	for _, ep := range ws.Wanted {
		wantedSet[fmt.Sprintf("%d:%d", ep.SeasonNumber, ep.EpisodeNumber)] = true
	}

	epKey := func(sn, en int) string { return fmt.Sprintf("%d:%d", sn, en) }
	downloading := map[string]bool{}
	available := map[string]bool{}
	failed := map[string]bool{}
	cancelled := map[string]bool{}
	if s.lifecycle != nil {
		actives, err := s.lifecycle.ActiveEpisodeIntents()
		if err != nil {
			return nil, err
		}
		for _, ai := range actives {
			if ai.ShowID == show.TmdbID && (ai.State == fulfillment.IntentSearching || ai.State == fulfillment.IntentAttempting) {
				downloading[epKey(ai.Season, ai.Episode)] = true
			}
		}
		fulfilled, err := s.lifecycle.FulfilledEpisodes(id)
		if err != nil {
			return nil, err
		}
		for _, e := range fulfilled {
			available[epKey(e.SeasonNumber, e.EpisodeNumber)] = true
		}
		failedEps, err := s.lifecycle.FailedEpisodes(id)
		if err != nil {
			return nil, err
		}
		for _, e := range failedEps {
			failed[epKey(e.SeasonNumber, e.EpisodeNumber)] = true
		}
		cancelledEps, err := s.lifecycle.CancelledEpisodes(id)
		if err != nil {
			return nil, err
		}
		for _, e := range cancelledEps {
			cancelled[epKey(e.SeasonNumber, e.EpisodeNumber)] = true
		}
	}

	seasonMap := make(map[int]int, len(seasons))
	details := make([]SeasonDetail, 0, len(seasons))
	for i := range seasons {
		details = append(details, SeasonDetail{Season: seasons[i], Episodes: []EpisodeProjection{}})
		seasonMap[seasons[i].SeasonNumber] = len(details) - 1
	}
	// Specials (season 0) may not exist in seasons; keep them in their own group.
	for _, ep := range ordered {
		key := epKey(ep.SeasonNumber, ep.EpisodeNumber)
		proj := EpisodeProjection{
			Episode:     ep,
			Wanted:      wantedSet[key],
			Downloading: downloading[key],
			Available:   available[key],
			Status:      EpisodeStatus(wantedSet[key], downloading[key], available[key], failed[key], cancelled[key]),
		}
		if idx, ok := seasonMap[ep.SeasonNumber]; ok {
			details[idx].Episodes = append(details[idx].Episodes, proj)
		} else {
			details = append(details, SeasonDetail{Season: Season{SeasonNumber: ep.SeasonNumber}, Episodes: []EpisodeProjection{proj}})
		}
	}
	return &ShowDetail{
		Show:    *show,
		Seasons: details,
		Wanted: WantedSummary{
			Mode:       show.MonitoringMode,
			Wanted:     len(ws.Wanted),
			Total:      len(episodes),
			Frontier:   ws.Frontier,
			wantedList: ws.Wanted,
		},
	}, nil
}

func (s *Service) Update(show *Show) error {
	existing, err := s.repo.Get(show.ID)
	if err != nil {
		return err
	}
	if existing == nil {
		return ErrShowNotFound
	}
	// Operator-owned fields overwrite; metadata fields keep their last known values.
	existing.Monitored = show.Monitored
	existing.WatchOrder = show.WatchOrder
	existing.QualityProfileID = show.QualityProfileID
	existing.RootFolderPath = show.RootFolderPath
	existing.MonitoringMode = show.MonitoringMode
	existing.StartFromSeason = show.StartFromSeason
	existing.StartFromEpisode = show.StartFromEpisode
	if show.SeriesType != "" {
		if !show.SeriesType.Valid() {
			return ErrInvalidSeriesType
		}
		existing.SeriesType = show.SeriesType
	}
	if existing.WatchOrder == "" {
		existing.WatchOrder = WatchOrderStandard
	}
	if existing.MonitoringMode == "" {
		existing.MonitoringMode = MonitoringModeAll
	}
	if !existing.MonitoringMode.Valid() {
		return ErrInvalidMonitoringMode
	}
	if err := s.repo.Update(existing); err != nil {
		return err
	}
	if err := s.lifecycle.ReconcileWanted(existing.ID); err != nil {
		return err
	}
	return s.lifecycle.RescheduleShow(existing.ID)
}

// SetSeasonMonitored applies a Sonarr season-level monitoring selection and
// immediately reconciles the affected per-episode desired state.
func (s *Service) SetSeasonMonitored(showID, seasonNumber int, monitored bool) error {
	if s.lifecycle == nil {
		return ErrSearchUnavailable
	}
	seasons, err := s.repo.Seasons(showID)
	if err != nil {
		return err
	}
	for _, season := range seasons {
		if season.SeasonNumber != seasonNumber {
			continue
		}
		if err := s.repo.SetSeasonMonitored(season.ID, monitored); err != nil {
			return err
		}
		return s.lifecycle.ReconcileWanted(showID)
	}
	return ErrShowNotFound
}

// ApplySeasonSelection replaces season monitoring from a Sonarr payload, then
// reconciles once. Unspecified seasons are unmonitored so a request for one
// season cannot silently create intents for every catalog season or special.
func (s *Service) ApplySeasonSelection(showID int, selected map[int]bool) error {
	if s.lifecycle == nil {
		return ErrSearchUnavailable
	}
	seasons, err := s.repo.Seasons(showID)
	if err != nil {
		return err
	}
	for _, season := range seasons {
		want := selected[season.SeasonNumber]
		if season.Monitored == want {
			continue
		}
		if err := s.repo.SetSeasonMonitored(season.ID, want); err != nil {
			return err
		}
	}
	return s.lifecycle.ReconcileWanted(showID)
}

func (s *Service) SetMonitoring(id int, mode MonitoringMode, startFromSeason, startFromEpisode, nextCount *int) error {
	if s.lifecycle == nil {
		return ErrSearchUnavailable
	}
	existing, err := s.repo.Get(id)
	if err != nil {
		return err
	}
	if existing == nil {
		return ErrShowNotFound
	}
	if !mode.Valid() {
		return ErrInvalidMonitoringMode
	}
	existing.MonitoringMode = mode
	existing.StartFromSeason = startFromSeason
	existing.StartFromEpisode = startFromEpisode
	if nextCount != nil {
		existing.NextCount = nextCount
	}
	if err := s.repo.Update(existing); err != nil {
		return err
	}
	if err := s.lifecycle.ReconcileWanted(existing.ID); err != nil {
		return err
	}
	return s.lifecycle.RescheduleShow(existing.ID)
}

// SearchNow runs the show's check right away, so wanted episodes start
// searching instead of waiting for the next refresh.
func (s *Service) SearchNow(showID int) error {
	if s.lifecycle == nil {
		return ErrSearchUnavailable
	}
	return s.lifecycle.RescheduleShow(showID)
}

// SetWatchProgress lets next-N mode follow what has been watched.
func (s *Service) SetWatchProgress(progress WatchProgress) {
	if s.lifecycle != nil {
		s.lifecycle.watched = progress
	}
}

// CancelSeason unmonitors one season and its episodes, then reconciles the
// wanted set so the season's wanted/searching episode intents are cancelled.
// When no season remains monitored, the show's lifecycle work item is cancelled
// so the cancelled season never re-triggers search.
func (s *Service) CancelSeason(showID, seasonNumber int) error {
	existing, err := s.repo.Get(showID)
	if err != nil {
		return err
	}
	if existing == nil {
		return ErrShowNotFound
	}
	seasons, err := s.repo.Seasons(showID)
	if err != nil {
		return err
	}
	var target *Season
	for i := range seasons {
		if seasons[i].SeasonNumber == seasonNumber {
			target = &seasons[i]
			break
		}
	}
	if target == nil {
		return ErrShowNotFound
	}
	if err := s.repo.SetSeasonMonitored(target.ID, false); err != nil {
		return err
	}
	if s.lifecycle == nil {
		return nil
	}
	if err := s.lifecycle.ReconcileWanted(showID); err != nil {
		return err
	}
	remaining := false
	for i := range seasons {
		if seasons[i].ID == target.ID {
			continue
		}
		if seasons[i].Monitored {
			remaining = true
			break
		}
	}
	if !remaining {
		return s.lifecycle.CancelWork(showID)
	}
	return nil
}

// Cancel unmonitors a show entirely, cancels every episode intent through the
// wanted-set reconcile, and cancels the show's lifecycle work item so it never
// re-triggers search.
func (s *Service) Cancel(showID int) error {
	existing, err := s.repo.Get(showID)
	if err != nil {
		return err
	}
	if existing == nil {
		return ErrShowNotFound
	}
	existing.Monitored = false
	if err := s.repo.Update(existing); err != nil {
		return err
	}
	if s.lifecycle == nil {
		return nil
	}
	if err := s.lifecycle.ReconcileWanted(showID); err != nil {
		return err
	}
	return s.lifecycle.CancelWork(showID)
}

func (s *Service) Coverage(id int) (int, error) {
	if s.lifecycle == nil {
		return 0, nil
	}
	return s.lifecycle.Coverage(id)
}

// FulfilledEpisodes returns exact fulfilled episode identities for API
// projections that must not infer files from an aggregate count.
func (s *Service) FulfilledEpisodes(id int) ([]Episode, error) {
	if s.lifecycle == nil {
		return []Episode{}, nil
	}
	return s.lifecycle.FulfilledEpisodes(id)
}

// Delete removes a show and cancels its fulfillment intents.
func (s *Service) Delete(id int) error {
	if s.lifecycle == nil {
		return s.repo.Delete(id)
	}
	return s.lifecycle.Remove(id)
}

func (s *Service) Queue(id int) ([]QueueItem, error) {
	if s.lifecycle == nil {
		return []QueueItem{}, nil
	}
	return s.lifecycle.Queue(id)
}

type ReadinessProjection struct {
	ReadyToStart     *Episode       `json:"readyToStart,omitempty"`
	AvailableThrough *Episode       `json:"availableThrough,omitempty"`
	Frontier         []FrontierItem `json:"frontier"`
	Stalled          []FrontierItem `json:"stalled"`
}

// Readiness projects the show's watch-order readiness: the next episode
// ready to start, the furthest episode available through the frontier, the
// ordered frontier with priority classes, and any stalled frontier torrents.
func (s *Service) Readiness(id int) (*ReadinessProjection, error) {
	detail, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	if detail == nil {
		return nil, nil
	}
	if s.lifecycle == nil {
		return &ReadinessProjection{Frontier: []FrontierItem{}}, nil
	}
	active, err := s.lifecycle.ActiveEpisodeIntents()
	if err != nil {
		return nil, err
	}
	var showActive []EpisodeIntent
	for _, a := range active {
		// ActiveEpisodeIntents keys ShowID by the TMDb ID in the external key, never the internal DB ID.
		if a.ShowID == detail.Show.TmdbID {
			showActive = append(showActive, a)
		}
	}
	ws := WantedSet{Wanted: detail.Wanted.wantedList, Frontier: detail.Wanted.Frontier}
	frontier := ComputePriorities(ws, showActive)
	proj := &ReadinessProjection{Frontier: frontier}
	for i := range frontier {
		if frontier[i].Priority == PriorityStalled {
			proj.Stalled = append(proj.Stalled, frontier[i])
		}
	}
	fulfilled, err := s.lifecycle.FulfilledEpisodes(id)
	if err != nil {
		return nil, err
	}
	if len(fulfilled) > 0 {
		last := fulfilled[len(fulfilled)-1]
		proj.AvailableThrough = &last
	}
	if len(detail.Wanted.wantedList) > 0 {
		first := detail.Wanted.wantedList[0]
		proj.ReadyToStart = &first
	}
	return proj, nil
}

func (s *Service) Backfill(ctx context.Context) error {
	if s.lifecycle == nil {
		return nil
	}
	return s.lifecycle.Backfill(ctx)
}
