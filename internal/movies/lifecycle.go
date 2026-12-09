package movies

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

const workKindMovieLifecycle = "movie.lifecycle"

// MovieSearch is the discovery-only boundary used by movie desired-state work.
// It cannot add downloads or establish fulfillment.
type MovieSearch interface {
	Search(context.Context, int64, fulfillment.SearchTrigger, fulfillment.Actor, string) (*fulfillment.SearchResult, error)
}

type Lifecycle struct {
	repo            *Repository
	fulfillmentRepo *fulfillment.Repository
	tmdb            *tmdb.Client
	engine          *fulfillment.Engine
	scheduler       *fulfillment.Scheduler
	search          MovieSearch
	retry           *fulfillment.RetryController
	clock           fulfillment.Clock
	quality         *quality.Service
}

func (l *Lifecycle) SetRetryController(retry *fulfillment.RetryController) { l.retry = retry }

func newLifecycle(repo *Repository, client *tmdb.Client, qualityService *quality.Service, engine *fulfillment.Engine, scheduler *fulfillment.Scheduler, search MovieSearch, clock fulfillment.Clock) *Lifecycle {
	return &Lifecycle{repo: repo, fulfillmentRepo: fulfillment.NewRepository(repo.db.DB), tmdb: client, quality: qualityService, engine: engine, scheduler: scheduler, search: search, clock: clock}
}

func (l *Lifecycle) Register() error {
	if l.engine == nil || l.scheduler == nil || l.search == nil || l.clock == nil {
		return fmt.Errorf("movie lifecycle requires engine, scheduler, search, and clock")
	}
	l.scheduler.RegisterHandler(workKindMovieLifecycle, l.run)
	return l.Backfill()
}

// Upsert creates or refreshes one TMDb movie without overwriting operator choices.
func (l *Lifecycle) Upsert(movie *Movie) (bool, error) {
	if movie == nil || movie.TmdbID == 0 {
		return false, fmt.Errorf("tmdb ID is required")
	}
	existing, err := l.repo.GetByTmdbID(movie.TmdbID)
	if err != nil {
		return false, err
	}
	if existing != nil {
		// TMDb can correct display metadata, but intake must not change choices
		// already made by an operator or prior request.
		*movie = *existing
	}
	l.refresh(movie)
	if existing == nil {
		if err := l.repo.Create(movie); err != nil {
			// Concurrent intake may have won the unique TMDb race.
			existing, getErr := l.repo.GetByTmdbID(movie.TmdbID)
			if getErr != nil || existing == nil {
				return false, fmt.Errorf("create movie: %w", err)
			}
			*movie = *existing
			l.refresh(movie)
			if err := l.repo.Update(movie); err != nil {
				return false, err
			}
		}
	} else if err := l.repo.Update(movie); err != nil {
		return false, err
	}

	intent, _, err := l.engine.CreateIntent(fulfillment.CreateIntentCommand{
		MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:" + strconv.Itoa(movie.TmdbID),
		Title: movie.Title, Year: movie.Year, Monitored: movie.Monitored,
		QualityProfileID: movie.QualityProfileID, RootFolderPath: movie.RootFolderPath,
		Actor: fulfillment.ActorSystem, IdempotencyKey: fmt.Sprintf("movie-intake:%d", movie.TmdbID),
	})
	if err != nil {
		return false, err
	}
	// A removal fences imports, pauses automation and cancels the intent. A new
	// request for the same movie is an explicit re-monitor, so every one of
	// those blocks is lifted here or the movie is added back but never fetched.
	if movie.Monitored {
		if err := l.fulfillmentRepo.ClearImportFence(intent.ID); err != nil {
			return false, err
		}
		if err := l.fulfillmentRepo.ResumeAutomation(intent.ID); err != nil {
			return false, err
		}
	}
	reopened := movie.Monitored && intent.State == fulfillment.IntentCancelled
	if reopened {
		reopened, _, err := l.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
			EntityID: intent.ID, To: fulfillment.IntentWanted.State(), Reason: fulfillment.ReasonMonitoringReenabled,
			Actor: fulfillment.ActorSystem, IdempotencyKey: fmt.Sprintf("movie-intake-reopen:%d:%d", intent.ID, intent.PolicyVersion),
		})
		if err != nil {
			return false, err
		}
		intent = reopened
	}
	if movie.FulfillmentIntentID != intent.ID {
		movie.FulfillmentIntentID = intent.ID
		if err := l.repo.Update(movie); err != nil {
			return false, err
		}
	}
	previousSearchEligible := existing != nil && l.eligible(existing, intent)
	// A reopened intent needs its search again: the work row from before the removal
	// is done or cancelled, and schedule only reschedules when told to.
	reschedule := existing == nil || reopened || previousSearchEligible != l.eligible(movie, intent) || !sameAvailability(existing, movie)
	if err := l.schedule(movie, intent, reschedule); err != nil {
		return false, err
	}
	l.Project(movie)
	return existing == nil, nil
}

// Backfill links movie rows that have no intent yet but never sets availability: only the verifier/importer can.
func (l *Lifecycle) Backfill() error {
	movies, err := l.repo.List()
	if err != nil {
		return err
	}
	for i := range movies {
		movie := &movies[i]
		intent, _, err := l.engine.CreateIntent(fulfillment.CreateIntentCommand{
			MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:" + strconv.Itoa(movie.TmdbID),
			Title: movie.Title, Year: movie.Year, Monitored: movie.Monitored,
			QualityProfileID: movie.QualityProfileID, RootFolderPath: movie.RootFolderPath,
			Actor: fulfillment.ActorSystem, IdempotencyKey: fmt.Sprintf("movie-backfill:%d", movie.TmdbID),
		})
		if err != nil {
			return err
		}
		if movie.FulfillmentIntentID != intent.ID {
			movie.FulfillmentIntentID = intent.ID
			if err := l.repo.Update(movie); err != nil {
				return err
			}
		}
		if err := l.schedule(movie, intent, false); err != nil {
			return err
		}
	}
	return nil
}

func (l *Lifecycle) refresh(movie *Movie) {
	if l.tmdb == nil {
		if movie.MetadataStatus == "" {
			movie.MetadataStatus = "degraded"
		}
		return
	}
	details, err := l.tmdb.GetMovieDetails(movie.TmdbID)
	if err != nil {
		// Keep previously confirmed eligibility during an outage. A new row has
		// no such evidence and remains degraded/non-searchable.
		if movie.MetadataStatus == "tmdb" {
			movie.MetadataStatus = "tmdb_degraded"
		} else {
			movie.MetadataStatus = "degraded"
		}
		return
	}
	movie.Title = details.Title
	movie.Overview = details.Overview
	movie.PosterPath = details.PosterPath
	movie.IsAvailable = details.Status == "Released"
	movie.MetadataStatus = "tmdb"
	applyIdentity(movie, details, l.clock.Now())
	movie.ReleaseAt = parseReleaseAt(details.ReleaseDate)
	if movie.ReleaseAt.IsZero() && movie.Year == 0 {
		movie.Year = 0
	} else if !movie.ReleaseAt.IsZero() {
		movie.Year = movie.ReleaseAt.Year()
	}
}

func applyIdentity(movie *Movie, details *tmdb.MovieDetails, now time.Time) {
	movie.OriginalTitle = details.OriginalTitle
	movie.OriginalLanguage = details.OriginalLanguage
	movie.ImdbID = details.ImdbID
	movie.RuntimeMinutes = details.Runtime
	movie.AlternateTitles = details.AlternateTitles()
	movie.InCinemasAt = details.InCinemasDate()
	movie.DigitalReleaseAt = details.DigitalReleaseDate()
	movie.PhysicalReleaseAt = details.PhysicalReleaseDate()
	movie.IdentitySyncedAt = now.UTC()
}

func parseReleaseAt(value string) time.Time {
	t, err := time.Parse("2006-01-02", value)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

// eligible says whether the movie wants automatic searching at all; when it may
// start is decided by searchRunAt.
func (l *Lifecycle) eligible(movie *Movie, intent *fulfillment.Intent) bool {
	return movie.Monitored && (movie.MetadataStatus == "tmdb" || movie.MetadataStatus == "tmdb_degraded") &&
		intent.State != fulfillment.IntentFulfilled && intent.State != fulfillment.IntentCancelled
}

func sameAvailability(a, b *Movie) bool {
	aFrom, aKnown := SearchableFrom(a, 0)
	bFrom, bKnown := SearchableFrom(b, 0)
	return aKnown == bKnown && aFrom.Equal(bFrom)
}

func (l *Lifecycle) searchableFrom(movie *Movie) (time.Time, bool, error) {
	days, err := availabilityDelayDays(l.repo.db.DB)
	if err != nil {
		return time.Time{}, false, err
	}
	from, known := SearchableFrom(movie, time.Duration(days)*24*time.Hour)
	return from, known, nil
}

// inFlight reports an intent already searching, downloading or verifying. That
// flow owns it: another search fails, and the retry controller then drops the
// intent back to wanted, stranding the running download, because import only
// advances an attempting intent.
func inFlight(intent *fulfillment.Intent) bool {
	switch intent.State {
	case fulfillment.IntentSearching, fulfillment.IntentAttempting, fulfillment.IntentVerifying:
		return true
	}
	return false
}

// searchRunAt is when the automatic search should run: now once available,
// the availability date when it is known, else the next re-check. It takes the
// caller's now: reading the clock again here would return a later instant that
// run treats as "not yet", deferring an available movie forever.
func (l *Lifecycle) searchRunAt(movie *Movie, now time.Time) (time.Time, error) {
	from, known, err := l.searchableFrom(movie)
	switch {
	case err != nil:
		return time.Time{}, err
	case !known:
		return now.Add(availabilityRecheck), nil
	case from.After(now):
		return from, nil
	default:
		return now, nil
	}
}

// reschedulePending moves only lifecycle work that has not run yet, so a
// changed availability rule never repeats a search that already happened.
func (l *Lifecycle) reschedulePending(movie *Movie) error {
	if movie.FulfillmentIntentID == 0 {
		return nil
	}
	now := l.clock.Now()
	runAt, err := l.searchRunAt(movie, now)
	if err != nil {
		return err
	}
	_, err = l.fulfillmentRepo.ReschedulePendingWork(workKindMovieLifecycle, movie.FulfillmentIntentID, runAt, now)
	return err
}

func (l *Lifecycle) rescheduleAllPending() error {
	movies, err := l.repo.List()
	if err != nil {
		return err
	}
	for i := range movies {
		if err := l.reschedulePending(&movies[i]); err != nil {
			return fmt.Errorf("reschedule movie %d: %w", movies[i].ID, err)
		}
	}
	return nil
}

func (l *Lifecycle) schedule(movie *Movie, intent *fulfillment.Intent, reschedule bool) error {
	if !l.eligible(movie, intent) {
		return nil
	}
	items, err := l.fulfillmentRepo.ListWorkItems()
	if err != nil {
		return err
	}
	for _, item := range items {
		if item.Kind == workKindMovieLifecycle && item.IntentID == intent.ID && !reschedule {
			return nil
		}
	}
	now := l.clock.Now()
	runAt, err := l.searchRunAt(movie, now)
	if err != nil {
		return err
	}
	_, err = l.scheduler.Enqueue(workKindMovieLifecycle, intent.ID, nil, runAt, 3)
	if errors.Is(err, fulfillment.ErrDuplicate) {
		var bumped bool
		bumped, err = l.fulfillmentRepo.ReschedulePendingWork(workKindMovieLifecycle, intent.ID, runAt, now)
		if err == nil && !bumped {
			// Removal cancels this movie's work row. A later re-request must
			// resurrect that exact row or the movie never searches again.
			_, err = l.engine.ReviveWorkForIntent(workKindMovieLifecycle, intent.ID, runAt, now)
		}
	}
	return err
}

func (l *Lifecycle) run(ctx context.Context, item *fulfillment.WorkItem) error {
	movie, err := l.repo.GetByFulfillmentIntentID(item.IntentID)
	if err != nil || movie == nil {
		return err
	}
	intent, err := l.fulfillmentRepo.GetIntent(item.IntentID)
	if err != nil {
		return err
	}
	if !l.eligible(movie, intent) {
		return nil
	}
	if inFlight(intent) {
		return nil
	}
	now := l.clock.Now()
	runAt, err := l.searchRunAt(movie, now)
	if err != nil {
		return err
	}
	// Nothing else refreshes TMDb, so a movie still waiting re-reads its dates
	// at most daily; an outage keeps the dates it already has.
	if runAt.After(now) && now.Sub(movie.IdentitySyncedAt) >= availabilityRecheck {
		l.refresh(movie)
		if err := l.repo.Update(movie); err != nil {
			return err
		}
		if runAt, err = l.searchRunAt(movie, now); err != nil {
			return err
		}
	}
	if runAt.After(now) {
		if next := now.Add(availabilityRecheck); runAt.After(next) {
			runAt = next
		}
		if err := l.fulfillmentRepo.RescheduleWork(item.ID, runAt, now); err != nil {
			return err
		}
		return fulfillment.ErrWorkDeferred
	}
	result, searchErr := l.search.Search(ctx, item.IntentID, fulfillment.TriggerAuto, fulfillment.ActorSystem, fmt.Sprintf("movie-lifecycle:%d", item.ID))
	if l.retry == nil {
		return searchErr
	}
	return l.retry.AdvanceInitial(ctx, item.IntentID, result, searchErr, fmt.Sprintf("movie-initial:%d", item.ID))
}

// TriggerSearch routes a search through durable discovery and admission, never an in-memory search-and-grab.
func (l *Lifecycle) TriggerSearch(ctx context.Context, movieID int64) error {
	movie, err := l.repo.Get(int(movieID))
	if err != nil || movie == nil {
		return err
	}
	intent, err := l.fulfillmentRepo.GetIntent(movie.FulfillmentIntentID)
	if err != nil {
		return err
	}
	if !l.eligible(movie, intent) || inFlight(intent) {
		return nil
	}
	result, searchErr := l.search.Search(ctx, intent.ID, fulfillment.TriggerManual, fulfillment.ActorSystem, fmt.Sprintf("movie-manual:%d:%d", movie.ID, l.clock.Now().UnixNano()))
	if l.retry == nil {
		return searchErr
	}
	return l.retry.AdvanceInitial(ctx, intent.ID, result, searchErr, fmt.Sprintf("movie-manual-initial:%d", movie.ID))
}

// RecoverMissingImportedFile reopens only a monitored, currently fulfilled
// movie after a library scan has durably recorded that its imported file is
// absent. The scan evidence is the trigger, never a replacement file claim.
func (l *Lifecycle) RecoverMissingImportedFile(ctx context.Context, intentID, importedMediaID int64) error {
	movie, err := l.repo.GetByFulfillmentIntentID(intentID)
	if err != nil || movie == nil {
		return err
	}
	intent, err := l.fulfillmentRepo.GetIntent(intentID)
	if err != nil {
		return err
	}
	if !movie.Monitored || !l.eligible(movie, intent) && intent.State != fulfillment.IntentFulfilled {
		return nil
	}
	// The scan has proved that the recorded import path is absent, so clear the
	// has_file flag even if another actor already reopened the intent.
	if movie.HasFile {
		movie.HasFile = false
		if err := l.repo.Update(movie); err != nil {
			return err
		}
	}
	if intent.State == fulfillment.IntentFulfilled {
		if _, _, err := l.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
			EntityID: intentID, To: fulfillment.IntentWanted.State(), Reason: fulfillment.ReasonImportedMediaMissing,
			Actor: fulfillment.ActorSystem, IdempotencyKey: fmt.Sprintf("library-missing:%d", importedMediaID),
		}); err != nil {
			return err
		}
		intent.State = fulfillment.IntentWanted
	}
	if !l.eligible(movie, intent) {
		return nil
	}
	// A completed lifecycle pass must not suppress recovery after evidence of a
	// missing import. Active work is safely rescheduled by schedule's duplicate
	// handling instead of creating a concurrent pass.
	return l.schedule(movie, intent, true)
}

// Project adds durable desired-state detail without changing the computed Status.
func (l *Lifecycle) Project(movie *Movie) {
	if movie.FulfillmentIntentID == 0 {
		return
	}
	intent, err := l.fulfillmentRepo.GetIntent(movie.FulfillmentIntentID)
	if err != nil {
		return
	}
	movie.IntentState = string(intent.State)
	movie.IntentReason = intent.Reason
	if current, err := l.repo.CurrentQualityVersion(movie.ID); err == nil && current != nil {
		movie.CurrentQualityID = current.QualityID
	}
	if l.quality != nil {
		if profile, err := l.quality.Get(movie.QualityProfileID); err == nil && profile != nil {
			movie.QualityProfileName = profile.Name
			if movie.CurrentQualityID == 0 {
				movie.QualityExplanation = "No verified current quality."
			} else if !profile.UpgradeAllowed {
				movie.QualityExplanation = "Upgrades disabled by profile."
			} else {
				movie.QualityExplanation = "Upgrades require a strict, non-regressing improvement."
			}
		}
	}
	movie.SearchEligible = l.eligible(movie, intent)
	if movie.SearchEligible {
		if from, known, err := l.searchableFrom(movie); err == nil {
			movie.AwaitingReleaseDate = !known
			if known && from.After(l.clock.Now()) {
				movie.SearchStartsAt = &from
			}
		}
	}
	work, err := l.fulfillmentRepo.ListWorkItems()
	if err == nil {
		for _, item := range work {
			if item.IntentID == movie.FulfillmentIntentID && item.Kind == workKindMovieLifecycle && (item.State == fulfillment.WorkPending || item.State == fulfillment.WorkClaimed) {
				movie.NextActionAt = item.RunAt
				break
			}
		}
	}
}
