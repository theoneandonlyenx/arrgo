package shows

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

func newOperationService(t *testing.T) (*Service, *database.DB) {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "arrgo.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	svc := NewService(db, &config.Config{}, nil, quality.NewService(quality.NewRepository(db)), nil, nil, nil)
	return svc, db
}

func seedOperationShow(t *testing.T, svc *Service, tmdbID int) *Show {
	t.Helper()
	show := &Show{TmdbID: tmdbID, Title: "Operations", Year: 2026, Monitored: true, QualityProfileID: 1}
	if err := svc.Repo().Create(show); err != nil {
		t.Fatal(err)
	}
	seasons := []Season{{ShowID: show.ID, SeasonNumber: 1, Monitored: true}}
	episodes := []Episode{
		{ShowID: show.ID, SeasonNumber: 1, EpisodeNumber: 1, Title: "Pilot", AirDate: "2026-01-01"},
		{ShowID: show.ID, SeasonNumber: 1, EpisodeNumber: 2, Title: "Second", AirDate: "2026-01-08"},
	}
	if err := svc.Repo().ReplaceInventory(show.ID, seasons, episodes); err != nil {
		t.Fatal(err)
	}
	all, err := svc.Repo().Episodes(show.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range all {
		if err := svc.Repo().SetEpisodeMonitored(all[i].ID, true); err != nil {
			t.Fatal(err)
		}
	}
	return show
}

func seedEpisodeIntent(t *testing.T, db *database.DB, tmdbID, season, episode int, state fulfillment.IntentState, reason string, policyVersion int) int64 {
	t.Helper()
	now := time.Now().UTC()
	repo := fulfillment.NewRepository(db.DB)
	intent := &fulfillment.Intent{
		MediaType:        fulfillment.MediaTypeEpisode,
		ExternalKey:      episodeExternalKey(tmdbID, season, episode),
		Title:            "Operations",
		Monitored:        true,
		State:            state,
		Reason:           reason,
		PolicyVersion:    policyVersion,
		QualityProfileID: 1,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	return intent.ID
}

func TestEpisodeOperationsBaselineNotRequested(t *testing.T) {
	svc, _ := newOperationService(t)
	show := seedOperationShow(t, svc, 42)

	ops, err := svc.EpisodeOperations(show.ID, 1, 1, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ops == nil {
		t.Fatal("expected operations for existing episode")
	}
	if ops.State != "not_requested" || ops.Actions == nil || len(ops.Actions) != 0 || ops.Version != 0 {
		t.Fatalf("baseline = %#v, want not_requested with no actions", ops)
	}
	if ops.Episode == nil || ops.Episode.Status != "not_requested" || !ops.Episode.Monitored {
		t.Fatalf("episode projection = %#v", ops.Episode)
	}
	if ops.Quality.Profile == "" {
		t.Fatalf("expected quality profile name, got %#v", ops.Quality)
	}
	if _, err := svc.EpisodeOperations(show.ID, 9, 9, true, nil); err != nil {
		t.Fatalf("missing episode should be nil, not error: %v", err)
	}
}

func TestEpisodeOperationsProjectsWantedIntentAndActions(t *testing.T) {
	svc, db := newOperationService(t)
	show := seedOperationShow(t, svc, 43)
	intentID := seedEpisodeIntent(t, db, 43, 1, 1, fulfillment.IntentWanted, fulfillment.ReasonCandidatesReady, 3)

	ops, err := svc.EpisodeOperations(show.ID, 1, 1, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ops.State != string(fulfillment.IntentWanted) || ops.Version != 3 || ops.Episode.Status != string(fulfillment.IntentWanted) {
		t.Fatalf("projection = %#v", ops)
	}
	names := map[string]bool{}
	for _, action := range ops.Actions {
		names[action.Name] = true
	}
	for _, want := range []string{"retry", "pause_automation", "cancel_intent"} {
		if !names[want] {
			t.Fatalf("actions %#v missing %q", ops.Actions, want)
		}
	}
	if names["choose_candidate"] || names["replace"] {
		t.Fatalf("actions %#v should not offer candidate/replace controls without candidates", ops.Actions)
	}

	command, err := ops.Command("retry", 0)
	if err != nil {
		t.Fatal(err)
	}
	if command.Action != fulfillment.InterventionRetry || command.IntentID != intentID {
		t.Fatalf("command = %#v, want retry on intent %d", command, intentID)
	}
}

func TestEpisodeOperationsCommandValidation(t *testing.T) {
	svc, db := newOperationService(t)
	show := seedOperationShow(t, svc, 44)
	intentID := seedEpisodeIntent(t, db, 44, 1, 1, fulfillment.IntentWanted, fulfillment.ReasonCandidatesReady, 1)

	ops, err := svc.EpisodeOperations(show.ID, 1, 1, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ops.Command("bogus", 0); err == nil {
		t.Fatal("unknown action accepted")
	}
	if _, err := ops.Command("choose_candidate", 1); err == nil {
		t.Fatal("choose_candidate accepted without a selectable candidate")
	}

	now := time.Now().UTC()
	repo := fulfillment.NewRepository(db.DB)
	evidence := []byte(`{"policyVersion":1,"accepted":true,"rejections":[],"total":34,"components":[{"name":"codec","score":15,"detail":"x264 preferred"}]}`)
	if err := repo.UpsertReservoirEntry(&fulfillment.CandidateReservoirEntry{IntentID: intentID, InfoHash: "abc", Title: "Ops.2026.1080p.WEB.x264-GRP", Accepted: true, Rank: 1, PolicyVersion: 1, PolicyEvidence: evidence, FirstSeenAt: now, LastSeenAt: now}); err != nil {
		t.Fatal(err)
	}

	ops, err = svc.EpisodeOperations(show.ID, 1, 1, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ops.Candidates) != 1 || !ops.Candidates[0].Selectable {
		t.Fatalf("candidate projection = %#v, want one selectable candidate", ops.Candidates)
	}
	if len(ops.Candidates[0].Components) != 1 || ops.Candidates[0].Components[0].Name != "codec" {
		t.Fatalf("candidate components = %#v", ops.Candidates[0].Components)
	}
	command, err := ops.Command("choose_candidate", 1)
	if err != nil {
		t.Fatal(err)
	}
	if command.Action != fulfillment.InterventionChooseCandidate || command.CandidateID == 0 {
		t.Fatalf("command = %#v, want choose_candidate with candidate id", command)
	}
}

// TestEpisodeOperationsAdminOverrideAvailableWhileAttempting pins the
// admin-override invariant: this is an admin dashboard, so retry and
// choose_candidate stay enabled even while an attempt is actively in flight,
// instead of disappearing or greying out until it fails.
func TestEpisodeOperationsAdminOverrideAvailableWhileAttempting(t *testing.T) {
	svc, db := newOperationService(t)
	show := seedOperationShow(t, svc, 46)
	intentID := seedEpisodeIntent(t, db, 46, 1, 1, fulfillment.IntentAttempting, fulfillment.ReasonCandidateSelected, 2)

	repo := fulfillment.NewRepository(db.DB)
	now := time.Now().UTC()
	evidence := []byte(`{"policyVersion":1,"accepted":true,"rejections":[],"total":34,"components":[]}`)
	if err := repo.UpsertReservoirEntry(&fulfillment.CandidateReservoirEntry{IntentID: intentID, InfoHash: "abc", Title: "Ops.2026.1080p.WEB.x264-GRP", Accepted: true, Rank: 1, PolicyVersion: 1, PolicyEvidence: evidence, FirstSeenAt: now, LastSeenAt: now}); err != nil {
		t.Fatal(err)
	}
	attempt := &fulfillment.DownloadAttempt{
		IntentID: intentID, AttemptNumber: 1, InfoHash: "abc", State: fulfillment.AttemptActive,
		Reason: fulfillment.ReasonAttemptAddSucceeded, DownloaderHash: "abc", SavePath: "/media/shows", PolicyVersion: 1,
	}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}

	ops, err := svc.EpisodeOperations(show.ID, 1, 1, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	enabled := map[string]bool{}
	for _, action := range ops.Actions {
		enabled[action.Name] = action.Enabled
	}
	for _, want := range []string{"retry", "choose_candidate"} {
		on, present := enabled[want]
		if !present || !on {
			t.Fatalf("actions %#v, want %q enabled while attempting", ops.Actions, want)
		}
	}
	if len(ops.Candidates) != 1 || !ops.Candidates[0].Selectable {
		t.Fatalf("candidates %#v, want the accepted candidate selectable while attempting", ops.Candidates)
	}
	command, err := ops.Command("choose_candidate", 1)
	if err != nil {
		t.Fatal(err)
	}
	if command.Action != fulfillment.InterventionChooseCandidate || command.CandidateID == 0 {
		t.Fatalf("command = %#v, want choose_candidate with candidate id while attempting", command)
	}
	if _, err := ops.Command("retry", 0); err != nil {
		t.Fatalf("retry command while attempting: %v", err)
	}
}

func TestShowOperationsProjectsOnlyIntentEpisodesAndGatesCancel(t *testing.T) {
	svc, db := newOperationService(t)
	show := seedOperationShow(t, svc, 45)
	seedEpisodeIntent(t, db, 45, 1, 1, fulfillment.IntentWanted, fulfillment.ReasonCandidatesReady, 1)

	ops, err := svc.ShowOperations(show.ID, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ops.Episodes) != 1 || ops.Episodes[0].Season != 1 || ops.Episodes[0].Episode != 1 {
		t.Fatalf("rows = %#v, want only the intent-backed episode", ops.Episodes)
	}
	if len(ops.Actions) != 1 || ops.Actions[0].Name != "cancel_show" || !ops.Actions[0].Enabled {
		t.Fatalf("actions = %#v, want enabled cancel_show", ops.Actions)
	}

	ops, err = svc.ShowOperations(show.ID, true, &fulfillment.DownloaderHealth{Name: "qBittorrent", State: "degraded", Reason: "connection refused"})
	if err != nil {
		t.Fatal(err)
	}
	if ops.Degradation == nil || ops.Actions[0].Enabled {
		t.Fatalf("degraded projection = %#v, want disabled cancel", ops)
	}

	show.Monitored = false
	if err := svc.Repo().Update(show); err != nil {
		t.Fatal(err)
	}
	ops, err = svc.ShowOperations(show.ID, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ops.Actions[0].Enabled || ops.Actions[0].DisabledReason == "" {
		t.Fatalf("unmonitored projection = %#v, want disabled cancel with reason", ops.Actions)
	}
}

func TestShowTimelineComposesEpisodeActivity(t *testing.T) {
	svc, db := newOperationService(t)
	show := seedOperationShow(t, svc, 46)

	timeline, err := svc.Timeline(show.ID)
	if err != nil {
		t.Fatal(err)
	}
	if timeline == nil || timeline.Episodes == nil || len(timeline.Episodes) != 0 {
		t.Fatalf("empty timeline = %#v, want no episode rows", timeline)
	}

	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	repo := fulfillment.NewRepository(db.DB)
	engine := fulfillment.NewEngine(repo, clock, nil)
	intent, created, err := engine.CreateIntent(fulfillment.CreateIntentCommand{
		MediaType:        fulfillment.MediaTypeEpisode,
		ExternalKey:      episodeExternalKey(46, 1, 1),
		Title:            "Operations",
		Monitored:        true,
		QualityProfileID: 1,
		RootFolderPath:   "/shows",
		Actor:            fulfillment.ActorSystem,
		IdempotencyKey:   "op-test-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("expected intent created")
	}
	attempt := &fulfillment.DownloadAttempt{IntentID: intent.ID, AttemptNumber: 1, InfoHash: "abc", State: fulfillment.AttemptActive, Reason: fulfillment.ReasonAttemptCreated, Progress: 0}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	plan := &fulfillment.ImportPlan{IntentID: intent.ID, AttemptID: attempt.ID, SourcePath: "/tmp/src.mkv", DestinationPath: "/shows/Ops - S01E01.mkv", RequestedMode: "copy", EffectiveMode: "copy", SizeBytes: 1, State: "committed", CreatedAt: clock.Now(), UpdatedAt: clock.Now()}
	if err := repo.CreateImportPlan(plan); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateImportedMediaFile(&fulfillment.ImportedMediaFile{IntentID: intent.ID, AttemptID: attempt.ID, ImportPlanID: plan.ID, SourcePath: "/tmp/src.mkv", Path: "/shows/Ops - S01E01.mkv", SizeBytes: 1, Mode: "copy", ImportedAt: clock.Now()}); err != nil {
		t.Fatal(err)
	}

	timeline, err = svc.Timeline(show.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(timeline.Episodes) != 1 {
		t.Fatalf("timeline = %#v, want one episode row", timeline)
	}
	row := timeline.Episodes[0]
	if row.IntentID != intent.ID || len(row.Imports) != 1 || len(row.Attempts) != 1 {
		t.Fatalf("row = %#v, want intent + import + attempt", row)
	}
	if len(row.Transitions) == 0 {
		t.Fatalf("row = %#v, want intent transitions", row)
	}
}
