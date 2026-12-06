package fulfillment

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

func writeAdoptFile(t *testing.T) (string, []byte, os.FileInfo) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "Movie (2020)", "Movie.2020.1080p.mkv")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	content := []byte("user media bytes")
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, content, info
}

func adoptCmd(intentID int64, path string) AdoptExistingCommand {
	return AdoptExistingCommand{IntentID: intentID, Path: path, SizeBytes: 16, Actor: ActorSystem, IdempotencyKey: "libraryimport:1:" + path}
}

func intentReasons(t *testing.T, repo *Repository, intentID int64) []string {
	t.Helper()
	trs, err := repo.ListTransitionsByEntity(EntityIntent, intentID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, tr := range trs {
		out = append(out, tr.ToState+"/"+tr.Reason)
	}
	return out
}

func TestAdoptExistingMovieFulfilsInPlace(t *testing.T) {
	repo, eng, _, pub := newEngineFixture(t)
	path, content, before := writeAdoptFile(t)
	intent := seedIntent(t, repo, IntentWanted)

	file, created, err := eng.AdoptExisting(adoptCmd(intent.ID, path))
	if err != nil || !created {
		t.Fatalf("adopt: created=%v err=%v", created, err)
	}
	if file.Mode != ImportModeExisting || file.Path != path || file.SourcePath != path || file.SizeBytes != 16 {
		t.Fatalf("imported media = %+v", file)
	}
	got, err := repo.GetIntent(intent.ID)
	if err != nil || got.State != IntentFulfilled || got.Reason != ReasonFulfilledViaImport {
		t.Fatalf("intent = %+v, %v", got, err)
	}
	attempt, err := repo.GetAttempt(file.AttemptID)
	if err != nil || attempt.State != AttemptImported || attempt.Reason != ReasonLibraryImported || attempt.CandidateID != 0 || attempt.SavePath != filepath.Dir(path) {
		t.Fatalf("attempt = %+v, %v", attempt, err)
	}
	plan, err := repo.GetImportPlan(file.ImportPlanID)
	if err != nil || plan.State != "committed" || plan.SourcePath != path || plan.DestinationPath != path || plan.RequestedMode != ImportModeExisting || plan.EffectiveMode != ImportModeExisting {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	verified, err := repo.ListVerifiedMediaByIntent(intent.ID)
	if err != nil || len(verified) != 1 || verified[0].Kind != "movie" || verified[0].Path != path || verified[0].Confidence != 1 {
		t.Fatalf("verified = %+v, %v", verified, err)
	}
	want := []string{"intent.wanted/intent_created", "intent.verifying/media_already_present", "intent.fulfilled/fulfilled_via_import"}
	if reasons := intentReasons(t, repo, intent.ID); len(reasons) < 2 || reasons[len(reasons)-2] != want[1] || reasons[len(reasons)-1] != want[2] {
		t.Fatalf("intent transitions = %v, want suffix %v", reasons, want[1:])
	}
	work, err := repo.ListWorkItems()
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]bool{}
	for _, w := range work {
		if w.IntentID == intent.ID {
			kinds[w.Kind] = true
		}
	}
	if !kinds[WorkKindSubtitleEvaluate] || kinds[WorkKindShowsImportCommitted] {
		t.Fatalf("enqueued work = %v", kinds)
	}
	if len(pub.types()) == 0 {
		t.Fatal("no events published after commit")
	}

	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !bytes.Equal(data, content) || !after.ModTime().Equal(before.ModTime()) || after.Size() != before.Size() {
		t.Fatal("adoption touched the user's file")
	}
}

func TestAdoptExistingReplayIsIdempotent(t *testing.T) {
	repo, eng, _, _ := newEngineFixture(t)
	path, _, _ := writeAdoptFile(t)
	intent := seedIntent(t, repo, IntentWanted)

	first, _, err := eng.AdoptExisting(adoptCmd(intent.ID, path))
	if err != nil {
		t.Fatal(err)
	}
	again, created, err := eng.AdoptExisting(adoptCmd(intent.ID, path))
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("replay: file=%+v created=%v err=%v", again, created, err)
	}
	attempts, err := repo.ListAttemptsByIntent(intent.ID)
	if err != nil || len(attempts) != 1 {
		t.Fatalf("attempts = %d, %v", len(attempts), err)
	}
}

func TestAdoptExistingEpisodeRecordsCoverage(t *testing.T) {
	repo, eng, _, _ := newEngineFixture(t)
	path, _, _ := writeAdoptFile(t)
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeEpisode, "tmdb:1396:s1e2"))
	eps := []parser.EpisodeRef{{Season: 1, Episode: 2}, {Season: 1, Episode: 3}}

	cmd := adoptCmd(intent.ID, path)
	cmd.ShowTMDbID, cmd.Episodes = 1396, eps
	file, created, err := eng.AdoptExisting(cmd)
	if err != nil || !created {
		t.Fatalf("adopt: %v", err)
	}
	stored, err := repo.GetImportedMedia(file.ID)
	if err != nil || stored.ShowTMDbID != 1396 || len(stored.Episodes) != 2 || stored.Episodes[1] != eps[1] {
		t.Fatalf("imported media = %+v, %v", stored, err)
	}
	verified, err := repo.ListVerifiedMediaByIntent(intent.ID)
	if err != nil || len(verified) != 1 || verified[0].Kind != "episode" || len(verified[0].Episodes) != 2 {
		t.Fatalf("verified = %+v, %v", verified, err)
	}
	work, err := repo.ListWorkItems()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range work {
		found = found || (w.IntentID == intent.ID && w.Kind == WorkKindShowsImportCommitted)
	}
	if !found {
		t.Fatal("shows import-committed work not enqueued")
	}
}

func TestAdoptExistingReopensNeedsAttentionAndCancelled(t *testing.T) {
	for _, tc := range []struct {
		from   IntentState
		reason string
	}{
		{IntentNeedsAttention, ReasonRetryFromNeedsAttention},
		{IntentCancelled, ReasonMonitoringReenabled},
	} {
		t.Run(string(tc.from), func(t *testing.T) {
			repo, eng, _, _ := newEngineFixture(t)
			path, _, _ := writeAdoptFile(t)
			intent := seedIntent(t, repo, tc.from)
			if _, _, err := eng.AdoptExisting(adoptCmd(intent.ID, path)); err != nil {
				t.Fatal(err)
			}
			reasons := intentReasons(t, repo, intent.ID)
			want := []string{"intent.wanted/" + tc.reason, "intent.verifying/media_already_present", "intent.fulfilled/fulfilled_via_import"}
			if len(reasons) != 3 || reasons[0] != want[0] || reasons[1] != want[1] || reasons[2] != want[2] {
				t.Fatalf("transitions = %v, want %v", reasons, want)
			}
		})
	}
}

func TestAdoptExistingRejectsBusyAndAlreadyFulfilled(t *testing.T) {
	for _, state := range []IntentState{IntentSearching, IntentAttempting, IntentVerifying} {
		t.Run(string(state), func(t *testing.T) {
			repo, eng, _, _ := newEngineFixture(t)
			path, _, _ := writeAdoptFile(t)
			intent := seedIntent(t, repo, state)
			_, _, err := eng.AdoptExisting(adoptCmd(intent.ID, path))
			var ce *CommandError
			if !errors.As(err, &ce) || ce.Kind != ErrKindConflict {
				t.Fatalf("err = %v, want conflict", err)
			}
			if got, _ := repo.GetIntent(intent.ID); got.State != state {
				t.Fatalf("intent moved to %s", got.State)
			}
		})
	}
	t.Run("fulfilled with another file", func(t *testing.T) {
		repo, eng, _, _ := newEngineFixture(t)
		path, _, _ := writeAdoptFile(t)
		intent := seedIntent(t, repo, IntentWanted)
		if _, _, err := eng.AdoptExisting(adoptCmd(intent.ID, path)); err != nil {
			t.Fatal(err)
		}
		other := filepath.Join(filepath.Dir(path), "Other.mkv")
		_, _, err := eng.AdoptExisting(adoptCmd(intent.ID, other))
		var ce *CommandError
		if !errors.As(err, &ce) || ce.Kind != ErrKindConflict {
			t.Fatalf("err = %v, want conflict", err)
		}
		attempts, _ := repo.ListAttemptsByIntent(intent.ID)
		if len(attempts) != 1 {
			t.Fatalf("attempts = %d, want 1", len(attempts))
		}
	})
	t.Run("unknown intent", func(t *testing.T) {
		_, eng, _, _ := newEngineFixture(t)
		_, _, err := eng.AdoptExisting(adoptCmd(999, "/media/x.mkv"))
		var ce *CommandError
		if !errors.As(err, &ce) || ce.Kind != ErrKindNotFound {
			t.Fatalf("err = %v, want not_found", err)
		}
	})
}
