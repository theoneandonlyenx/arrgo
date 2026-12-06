package shows

import (
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

func TestClaimedEpisodesExpandsBatchesAgainstTheInventory(t *testing.T) {
	var inventory []Episode
	for ep := 1; ep <= 200; ep++ {
		inventory = append(inventory, Episode{SeasonNumber: 1, EpisodeNumber: ep})
	}
	inventory = append(inventory, Episode{SeasonNumber: 2, EpisodeNumber: 1})

	// The batch that slipped through on a live Running Man test: an absolute range, no episode set.
	batch := parser.Parse("Running Man Episode 1-129 English Subbed 720P")
	if got := claimedEpisodes(1, 3, *batch, inventory); len(got) != 129 {
		t.Fatalf("batch claims %d episodes, want 129", len(got))
	}
	single := parser.Parse("Running Man - 003.mp4")
	if got := claimedEpisodes(1, 3, *single, inventory); len(got) != 1 || got[0] != (parser.EpisodeRef{Season: 1, Episode: 3}) {
		t.Fatalf("single episode claims %v", got)
	}
	pack := parser.Parse("Show.S01.1080p.WEB-DL.x264-GRP")
	if got := claimedEpisodes(1, 3, *pack, inventory); len(got) != 200 {
		t.Fatalf("season pack claims %d episodes, want the 200 of season 1", len(got))
	}
}
