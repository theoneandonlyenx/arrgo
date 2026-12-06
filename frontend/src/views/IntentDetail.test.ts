import { expect, test } from 'bun:test';
import type { DownloadRow, SearchQueryAttempt } from '../types';
import { sentenceOf, stepsOf } from './IntentDetail';

const row = (o: Partial<DownloadRow> = {}): DownloadRow => ({ intentId: 1, state: 'intent.downloading', reason: '', active: true, automationPaused: false, ...o });
const search = (o: Partial<SearchQueryAttempt>): SearchQueryAttempt => ({ id: 1, searchRunId: 1, sequence: 1, query: 'q', category: 'movie', page: 1, indexers: ['a', 'b'], sources: [], durationMs: 10, errors: {}, candidateCount: 11, nextAction: '', startedAt: '2026-12-01T09:12:00Z', finishedAt: '2026-12-01T09:12:00Z', ...o });

test('timeline lists searches oldest first and counts indexers and releases', () => {
    const steps = stepsOf(row(), [
        search({ id: 2, finishedAt: '2026-12-01T09:20:00Z', candidateCount: 0, indexers: ['a'] }),
        search({ id: 1 }),
    ]);
    expect(steps.map(s => s.text)).toEqual(['Searched 2 indexers, found 11 releases.', 'Searched 1 indexer, found nothing.']);
});

test('a failing attempt ends the timeline in the signal colour', () => {
    const steps = stepsOf(row({ state: 'intent.needs_attention', active: false, attempt: { number: 1, state: 'attempt.failed', reason: 'attempt_failed_health', progress: 1, observedAt: '2026-12-01T09:53:00Z' } }), []);
    expect(steps.at(-1)!.bad).toBe(true);
});

test('the sentence says nothing was imported when a row needs you', () => {
    expect(sentenceOf(row({ state: 'intent.needs_attention', active: false, reason: 'no_candidates' }))).toContain('library is untouched');
    expect(sentenceOf(row({ state: 'intent.fulfilled', active: false, finishedAt: '2026-12-01T10:00:00Z' }))).toContain('Finished');
});
