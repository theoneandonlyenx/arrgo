package testkit

import (
	"context"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
)

func TestProductionBootstrapsManagedIndexersOnce(t *testing.T) {
	app := NewAppWithIndexers(t, "test-api-key", config.IndexersConfig{
		BitSearch:       config.IndexerConfig{Enabled: true, BaseURL: "https://bitsearch.example"},
		TorrentDownload: config.IndexerConfig{Enabled: true, BaseURL: "https://torrentdownload.example"},
		EZTV:            config.IndexerConfig{Enabled: true, BaseURL: "https://eztv.example"},
	})
	configurations, err := app.Indexers.ListConfigurations(context.Background())
	if err != nil {
		t.Fatalf("list managed indexers: %v", err)
	}
	if len(configurations) != 3 || !configurations[0].Enabled {
		t.Fatalf("initial configurations = %+v", configurations)
	}
	if _, err := app.Indexers.CreateConfiguration(context.Background(), indexer.Configuration{
		Kind: "torznab", Name: "Private", BaseURL: "https://torznab.example/api", APIKey: "secret",
		RateLimit: time.Second, Timeout: time.Second,
	}); err != nil {
		t.Fatalf("create Torznab configuration: %v", err)
	}

	configuration := configurations[0]
	if _, err := app.Indexers.UpdateConfiguration(context.Background(), indexer.Configuration{
		ID:         configuration.ID,
		Kind:       configuration.Kind,
		Name:       configuration.Name,
		BaseURL:    configuration.BaseURL,
		Enabled:    false,
		Categories: configuration.Categories,
		RateLimit:  time.Duration(configuration.RateLimitMS) * time.Millisecond,
		Timeout:    time.Duration(configuration.TimeoutMS) * time.Millisecond,
	}); err != nil {
		t.Fatalf("disable managed indexer: %v", err)
	}

	app.Restart(t)
	configurations, err = app.Indexers.ListConfigurations(context.Background())
	if err != nil {
		t.Fatalf("list restarted managed indexers: %v", err)
	}
	if configurations[0].Enabled {
		t.Fatal("YAML bootstrap overwrote operator change")
	}
}

func TestApp_Restart(t *testing.T) {
	app := NewApp(t, "test-api-key")

	// Add a movie and grab it so the download linkage persists through the
	// fulfillment attempt record.
	svc := app.MovieSvc
	movie := &movies.Movie{TmdbID: 7001, Title: "Restart Me", Year: 2021, Monitored: true}
	if err := svc.Add(movie, false); err != nil {
		t.Fatal(err)
	}
	const hash = "2222222222222222222222222222222222222222"
	GrabViaSearch(t, app, movie, "magnet:?xt=urn:btih:"+hash+"&dn=Restart.Me.2021")

	app.Restart(t)

	reloaded, err := app.MovieSvc.Get(movie.ID)
	if err != nil {
		t.Fatalf("failed to read movie after restart: %v", err)
	}
	repo := fulfillment.NewRepository(app.DB.DB)
	attempts, err := repo.ListAttemptsByIntent(reloaded.FulfillmentIntentID)
	if err != nil {
		t.Fatalf("failed to read attempts after restart: %v", err)
	}
	linked := false
	for _, attempt := range attempts {
		if attempt.DownloaderHash == hash {
			linked = true
		}
	}
	if !linked {
		t.Errorf("download linkage not preserved across restart: %#v", attempts)
	}

	app.Restart(t)
	reloaded, err = app.MovieSvc.Get(movie.ID)
	if err != nil || reloaded == nil {
		t.Fatalf("failed after second restart: %v", err)
	}
}

func TestApp_EventCollector(t *testing.T) {
	app := NewApp(t, "test-api-key")
	collector := NewEventCollector(app.EventMgr)

	svc := app.MovieSvc
	movie := &movies.Movie{TmdbID: 7002, Title: "Event Me", Year: 2022, Monitored: true}
	if err := svc.Add(movie, false); err != nil {
		t.Fatal(err)
	}

	if !collector.RequireEvent(t, "MovieAdded", timeout()) {
		t.Fatal("expected MovieAdded event")
	}
}

func timeout() time.Duration { return 5 * time.Second }
