package fulfillment

import (
	"context"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

func TestImporterEpisodeCommitEnqueuesPostCommitReconciliation(t *testing.T) {
	repo, _, _, importer, intent, attempt, _ := newTVImportFixture(t, "tmdb:1:s1e1", []tvSourceSpec{
		{name: "Test.Show.S01E01.mkv", eps: []parser.EpisodeRef{{Season: 1, Episode: 1}}},
	})
	if _, err := importer.Import(context.Background(), attempt.ID); err != nil {
		t.Fatal(err)
	}
	items, err := repo.ListWorkItems()
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, item := range items {
		if item.Kind == WorkKindShowsImportCommitted && item.IntentID == intent.ID && item.State == WorkPending {
			found = true
		}
	}
	if !found {
		t.Fatalf("no %s work item for intent %d after episode import; items: %#v", WorkKindShowsImportCommitted, intent.ID, items)
	}
}

func TestImporterEpisodeCommitReplayDoesNotDuplicatePostCommitReconciliation(t *testing.T) {
	repo, _, _, importer, intent, attempt, _ := newTVImportFixture(t, "tmdb:1:s1e1", []tvSourceSpec{
		{name: "Test.Show.S01E01.mkv", eps: []parser.EpisodeRef{{Season: 1, Episode: 1}}},
	})
	if _, err := importer.Import(context.Background(), attempt.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := importer.Import(context.Background(), attempt.ID); err != nil {
		t.Fatal(err)
	}
	items, err := repo.ListWorkItems()
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, item := range items {
		if item.Kind == WorkKindShowsImportCommitted && item.IntentID == intent.ID {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("%s items for intent %d = %d, want 1 after commit replay", WorkKindShowsImportCommitted, intent.ID, count)
	}
}
