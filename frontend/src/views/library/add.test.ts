import { expect, test } from 'bun:test';
import type { Show } from '../../types';
import { addBody, defaultProfileId, fromMovie, fromShow, keyOf, libraryKeys, mergeResults, qualityLabel } from './add';

test('maps TMDB movie and show results to one shape', () => {
    expect(fromMovie({ id: 5, title: 'Dune', release_date: '2021-10-22', poster_path: '/p.jpg' })).toMatchObject({ kind: 'movie', tmdbId: 5, year: 2021, poster: '/p.jpg' });
    expect(fromMovie({ id: 6, title: 'Undated', release_date: '' }).year).toBeUndefined();
    expect(fromShow({ tmdbId: 7, title: 'Andor', year: 2022 } as Show)).toMatchObject({ kind: 'show', tmdbId: 7, year: 2022 });
});

test('interleaves movies and shows with a cap on each', () => {
    const m = [1, 2, 3].map(n => fromMovie({ id: n, title: `m${n}` }));
    const s = [1].map(n => fromShow({ tmdbId: n, title: `s${n}` } as Show));
    expect(mergeResults(m, s, 2).map(r => r.title)).toEqual(['m1', 's1', 'm2']);
});

test('labels quality profiles by resolution and defaults to profile 1', () => {
    expect(['HD-1080p', 'Ultra-HD', 'HD-720p', 'Any'].map(qualityLabel)).toEqual(['1080p', '2160p', '720p', 'Any']);
    expect(defaultProfileId([{ id: 3 }, { id: 1 }] as any)).toBe(1);
    expect(defaultProfileId([{ id: 3 }] as any)).toBe(3);
    expect(defaultProfileId([])).toBe(0);
});

test('detects library membership by kind and tmdb id', () => {
    const keys = libraryKeys([{ id: 4, tmdbId: 9 } as any], [{ id: 8, tmdbId: 9 } as any]);
    expect(keys.get(keyOf({ kind: 'movie', tmdbId: 9 }))).toBe('#movie/4');
    expect(keys.get(keyOf({ kind: 'show', tmdbId: 9 }))).toBe('#show/8');
    expect(keys.has('movie:10')).toBe(false);
});

test('builds the add request for each kind', () => {
    const movie = addBody({ kind: 'movie', tmdbId: 1, title: 'Dune', year: 2021 }, 2, '/movies');
    expect(movie).toMatchObject({ tmdbId: 1, qualityProfileId: 2, monitored: true, rootFolderPath: '/movies', addOptions: { searchForMovie: true } });
    expect(addBody({ kind: 'show', tmdbId: 2, title: 'Andor' }, 1, '/tv')).toMatchObject({ watchOrder: 'standard', monitoringMode: 'all', rootFolderPath: '/tv', year: 0 });
});
