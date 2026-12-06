// Package tmdblists imports TMDb lists, collections, keywords and companies,
// and resolves IMDb and TVDB IDs to TMDb IDs for the other providers.
package tmdblists

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/theoneandonlyenx/arrgo/internal/importlists"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

var ErrNoAPIKey = errors.New("add a TMDb API key in Settings first")

type Provider struct{ client *tmdb.Client }

func New(client *tmdb.Client) *Provider { return &Provider{client: client} }

func tmdbType(m importlists.MediaType) string {
	if m == importlists.MediaShow {
		return "tv"
	}
	return "movie"
}

func (p *Provider) Fetch(ctx context.Context, list importlists.List) ([]importlists.Item, error) {
	if !p.client.HasAPIKey() {
		return nil, ErrNoAPIKey
	}
	id, err := strconv.Atoi(list.Source)
	if err != nil || id <= 0 {
		return nil, fmt.Errorf("invalid TMDb id %q", list.Source)
	}
	var entries []tmdb.ListEntry
	switch list.Kind {
	case importlists.KindTMDbList:
		entries, err = p.client.GetList(ctx, id)
	case importlists.KindTMDbCollection:
		entries, err = p.client.GetCollection(ctx, id)
	case importlists.KindTMDbKeyword:
		entries, err = p.client.Discover(ctx, tmdbType(list.MediaType), "with_keywords", id)
	case importlists.KindTMDbCompany:
		entries, err = p.client.Discover(ctx, tmdbType(list.MediaType), "with_companies", id)
	default:
		return nil, fmt.Errorf("tmdb provider cannot fetch %s lists", list.Kind)
	}
	if err != nil {
		return nil, err
	}
	want := tmdbType(list.MediaType)
	var items []importlists.Item
	for _, e := range entries {
		if e.MediaType == want && e.ID > 0 {
			items = append(items, importlists.Item{TmdbID: e.ID, Title: e.Title, Year: e.Year})
		}
	}
	return items, nil
}

type resolver struct{ client *tmdb.Client }

func NewResolver(client *tmdb.Client) importlists.Resolver { return resolver{client: client} }

func (r resolver) TmdbFromIMDb(ctx context.Context, imdbID string, mediaType importlists.MediaType) (int, error) {
	if !r.client.HasAPIKey() {
		return 0, ErrNoAPIKey
	}
	movieID, tvID, err := r.client.FindIDsByIMDbID(ctx, imdbID)
	if mediaType == importlists.MediaShow {
		return tvID, err
	}
	return movieID, err
}

func (r resolver) TmdbFromTVDB(ctx context.Context, tvdbID int) (int, error) {
	if !r.client.HasAPIKey() {
		return 0, ErrNoAPIKey
	}
	return r.client.FindByTVDBID(ctx, tvdbID)
}
