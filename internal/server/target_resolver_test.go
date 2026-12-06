package server

import (
	"context"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
)

func TestTargetResolverDispatchesOnMediaType(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	movieSvc := movies.NewService(db, &config.Config{}, nil, nil, nil, nil, nil, nil)
	showSvc := shows.NewService(db, &config.Config{}, nil, nil, nil, nil, nil)
	synced := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	if err := movies.NewRepository(db).Create(&movies.Movie{TmdbID: 7, Title: "Stored Movie", Year: 2001, QualityProfileID: 1, RootFolderPath: "/movies", IdentitySyncedAt: synced}); err != nil {
		t.Fatal(err)
	}
	if err := showSvc.Repo().Create(&shows.Show{TmdbID: 7, Title: "Stored Show", Year: 2005, QualityProfileID: 1, RootFolderPath: "/tv", IdentitySyncedAt: synced}); err != nil {
		t.Fatal(err)
	}

	resolve := func(resolver fulfillment.TargetResolver, mediaType fulfillment.MediaType, kind indexer.TargetKind) *indexer.Target {
		target := &indexer.Target{Kind: kind, Titles: []string{"Snapshot"}, TmdbID: 7, Season: 1, Episode: 1}
		if err := resolver(context.Background(), &fulfillment.Intent{MediaType: mediaType, ExternalKey: "tmdb:7"}, target); err != nil {
			t.Fatal(err)
		}
		return target
	}

	both := TargetResolver(movieSvc, showSvc)
	if got := resolve(both, fulfillment.MediaTypeMovie, indexer.TargetMovie); got.Titles[0] != "Stored Movie" {
		t.Fatalf("movie target titles = %q", got.Titles)
	}
	if got := resolve(both, fulfillment.MediaTypeEpisode, indexer.TargetEpisode); got.Titles[0] != "Stored Show" {
		t.Fatalf("episode target titles = %q", got.Titles)
	}
	moviesOnly := TargetResolver(movieSvc, nil)
	if got := resolve(moviesOnly, fulfillment.MediaTypeEpisode, indexer.TargetEpisode); got.Titles[0] != "Snapshot" {
		t.Fatalf("episode target without a show service = %q, want the snapshot", got.Titles)
	}
}
