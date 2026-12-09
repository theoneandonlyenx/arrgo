import { expect, test } from 'bun:test';
import type { DownloadRow, Movie, Show } from '../../types';
import { countOf, movieTile, showTile, tilesOf, visibleTiles } from './model';

const movie = (o: Partial<Movie> = {}): Movie => ({ id: 1, title: 'Dune', year: 2021, monitored: true, tmdbId: 10, hasFile: false, isAvailable: true, status: 'Missing (Monitored)', searchEligible: true, ...o });
const show = (o: Partial<Show> = {}): Show => ({ id: 2, tmdbId: 20, title: 'Severance', year: 2022, monitored: true, qualityProfileId: 1, watchOrder: 'standard', addedAt: '2026-01-01T00:00:00Z', status: 'Continuing (Monitored)', ...o });
const row = (o: Partial<DownloadRow> = {}): DownloadRow => ({ intentId: 1, state: 'intent.active', reason: '', active: true, automationPaused: false, movie: { id: 1, title: 'Dune', year: 2021 }, mediaType: 'movie', attempt: { progress: 0.72, healthState: 'healthy' } as DownloadRow['attempt'], ...o });

test('a movie with a file is in the library; one without is wanted', () => {
    expect(movieTile(movie({ hasFile: true, qualityProfileName: 'HD-1080p' }))).toMatchObject({ state: 'library', label: 'In library', sub: 'HD-1080p', href: '#movie/1' });
    expect(movieTile(movie())).toMatchObject({ state: 'wanted', label: 'Wanted' });
    expect(movieTile(movie({ status: 'Unreleased' }))).toMatchObject({ state: 'upcoming', label: 'Not released' });
});

test('an active download shows its percentage; unhealthy ones need you', () => {
    expect(movieTile(movie(), [row()])).toMatchObject({ state: 'downloading', label: 'Downloading 72%', progress: 72 });
    const sick = row({ attempt: { progress: 0.1, healthState: 'suspect' } as DownloadRow['attempt'] });
    expect(movieTile(movie(), [sick]).state).toBe('needs');
    expect(movieTile(movie({ intentState: 'intent.needs_attention' })).label).toBe('Needs you');
});

test('a show needs you when any episode does, and counts moving episodes', () => {
    const ep = (n: number, extra: Partial<DownloadRow> = {}) => row({ mediaType: 'episode', movie: undefined, show: { id: 2, title: 'Severance', year: 2022 }, episode: { season: 2, episode: n }, ...extra });
    expect(showTile(show(), [ep(1), ep(2)])).toMatchObject({ state: 'downloading', sub: '2 episodes' });
    expect(showTile(show(), [ep(1), ep(3, { state: 'intent.failed' })])).toMatchObject({ state: 'needs', sub: 'Season 2, episode 3' });
    expect(showTile(show({ status: 'Missing (Monitored)' }))).toMatchObject({ state: 'wanted' });
    expect(showTile(show({ status: 'Fetching metadata' })).state).toBe('preparing');
});

test('download rows only attach to their own kind and id', () => {
    const tiles = tilesOf('movies', [movie({ id: 1 }), movie({ id: 9, title: 'Other' })], [row(), row({ movie: { id: 5, title: 'x', year: 1 } })]);
    expect(tiles.map(t => t.state)).toEqual(['downloading', 'wanted']);
});

test('filters, searches and sorts client-side', () => {
    const tiles = tilesOf('movies', [
        movie({ id: 1, title: 'Zodiac', year: 2007, hasFile: true }),
        movie({ id: 2, title: 'Anora', year: 2024 }),
        movie({ id: 3, title: 'Past Lives', year: 2023, intentState: 'failed' }),
    ], []);
    const view = { query: '', filter: 'all' as const, sort: 'title' as const };
    expect(visibleTiles(tiles, view).map(t => t.title)).toEqual(['Anora', 'Past Lives', 'Zodiac']);
    expect(visibleTiles(tiles, { ...view, sort: 'year' }).map(t => t.title)).toEqual(['Anora', 'Past Lives', 'Zodiac']);
    expect(visibleTiles(tiles, { ...view, sort: 'added' }).map(t => t.id)).toEqual([3, 2, 1]);
    expect(visibleTiles(tiles, { ...view, filter: 'needs' }).map(t => t.title)).toEqual(['Past Lives']);
    expect(visibleTiles(tiles, { ...view, query: ' ZOD ' }).map(t => t.title)).toEqual(['Zodiac']);
    expect(countOf(tiles, 'needs')).toBe(1);
    expect(countOf(tiles, 'all')).toBe(3);
});
