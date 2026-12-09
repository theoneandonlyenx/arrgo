import { afterEach, expect, spyOn, test } from 'bun:test';
import { API } from '../services/api';
import type { DownloadRow } from '../types';
import { bucket, hrefOf, needsYou, runAction, titleOf } from './downloads';

const row = (o: Partial<DownloadRow> = {}): DownloadRow => ({ intentId: 1, state: 'intent.downloading', reason: '', active: true, automationPaused: false, ...o });

afterEach(() => { spyOn(API.movies, 'operate').mockRestore(); });

test('puts every row in exactly one bucket and sorts done newest first', () => {
    const b = bucket([
        row({ intentId: 1, state: 'intent.needs_attention', active: false }),
        row({ intentId: 2, attempt: { number: 1, state: 'attempt.active', reason: '', progress: 0.2, healthState: 'suspect' } }),
        row({ intentId: 3 }),
        row({ intentId: 4, state: 'intent.fulfilled', active: false, finishedAt: '2026-11-30T10:00:00Z' }),
        row({ intentId: 5, state: 'intent.cancelled', active: false, finishedAt: '2026-11-29T10:00:00Z' }),
    ]);
    expect(b.needs.map(r => r.intentId)).toEqual([1, 2]);
    expect(b.moving.map(r => r.intentId)).toEqual([3]);
    expect(b.done.map(r => r.intentId)).toEqual([4, 5]);
});

test('healthy downloads and finished rows do not need you', () => {
    expect(needsYou(row({ attempt: { number: 1, state: 'attempt.active', reason: '', progress: 0.5, healthState: 'healthy' } }))).toBe(false);
    expect(needsYou(row({ state: 'intent.fulfilled', active: false }))).toBe(false);
});

test('titles and links for movies and episodes', () => {
    const movie = row({ mediaType: 'movie', movie: { id: 7, title: 'Dune', year: 2021 } });
    const episode = row({ mediaType: 'episode', show: { id: 9, title: 'Severance', year: 2022 }, episode: { season: 2, episode: 3 } });
    expect(titleOf(movie)).toBe('Dune');
    expect(hrefOf(movie)).toBe('#movie/7');
    expect(titleOf(episode)).toBe('Severance S02E03');
    expect(hrefOf(episode)).toBe('#show/9');
    expect(hrefOf(row())).toBe('');
});

test('runAction runs a movie operation at the row version', async () => {
    const op = spyOn(API.movies, 'operate').mockResolvedValue({} as never);
    await runAction(row({ movie: { id: 7, title: 'Dune', year: 2021 }, version: 4 }), 'try_another_release');
    expect(op).toHaveBeenCalledWith(7, 'try_another_release', 4);
});

test('runAction reports a stale version as "stale" and refuses rows without a version', async () => {
    spyOn(API.movies, 'operate').mockRejectedValue(new Error('version is stale'));
    await expect(runAction(row({ movie: { id: 7, title: 'Dune', year: 2021 }, version: 4 }), 'retry')).rejects.toThrow('stale');
    await expect(runAction(row({ movie: { id: 7, title: 'Dune', year: 2021 } }), 'retry')).rejects.toThrow();
});

test('grace and finished health states are not a problem for the user', () => {
    for (const healthState of ['waiting', 'complete']) {
        expect(needsYou(row({ attempt: { number: 1, state: 'attempt.active', reason: '', progress: 0.1, healthState } }))).toBe(false);
    }
    expect(needsYou(row({ attempt: { number: 1, state: 'attempt.active', reason: '', progress: 0.1, healthState: 'failed' } }))).toBe(true);
});
