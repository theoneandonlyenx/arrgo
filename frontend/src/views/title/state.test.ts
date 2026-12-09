import { expect, test } from 'bun:test';
import type { EpisodeProjection, MovieCandidate, SeasonDetail } from '../../types';
import {
    chosenFacts, defaultOpenSeason, episodeBadge, historyOf, isStale, mergeHistory, otherReleases, planActions, progressOf,
    releaseMeta, scoreBreakdown, seasonSummary, sentenceOf, showSentence, showStanding, standingOf, tally, versionLines, whenLabel,
    searchStartOf,
} from './state';

const attempt = (over = {}) => ({ number: 1, state: 'active', reason: '', progress: 0.72, release: 'Dune.2160p', speed: 19_000_000, eta: 840, sizeBytes: 41e9, seeds: 214, ...over });
const cand = (rank: number, over: Partial<MovieCandidate> = {}): MovieCandidate => ({ rank, title: `Release ${rank}`, score: 90 - rank, accepted: true, selectable: true, ...over });

test('standing: library, needs you, downloading, checking, wanted, cancelled', () => {
    expect(standingOf({ state: 'intent.fulfilled', hasFile: false }).eyebrow).toBe('In library');
    expect(standingOf({ state: 'intent.wanted', hasFile: true }).phase).toBe('library');
    expect(standingOf({ state: 'intent.needs_attention', hasFile: false })).toMatchObject({ phase: 'needs', signal: true, eyebrow: 'Needs you' });
    expect(standingOf({ state: 'intent.wanted', hasFile: false, attempt: attempt({ state: 'failed' }) }).phase).toBe('needs');
    expect(standingOf({ state: 'intent.attempting', hasFile: false, attempt: attempt({ healthState: 'suspect' }) }).phase).toBe('needs');
    expect(standingOf({ state: 'intent.attempting', hasFile: false, degradation: { system: 'qBittorrent', reason: 'down' } }).signal).toBe(true);
    expect(standingOf({ state: 'intent.attempting', hasFile: false, attempt: attempt() }).eyebrow).toBe('Downloading');
    expect(standingOf({ state: 'intent.attempting', hasFile: false, attempt: attempt({ state: 'verifying' }) }).eyebrow).toBe('Checking file');
    expect(standingOf({ state: 'intent.attempting', hasFile: false, attempt: attempt({ state: 'verified' }) }).eyebrow).toBe('Importing');
    expect(standingOf({ state: 'intent.searching', hasFile: false }).eyebrow).toBe('Wanted');
    expect(standingOf({ state: 'intent.cancelled', hasFile: false }).phase).toBe('cancelled');
});

test('only a download that is moving gets a meter', () => {
    expect(progressOf({ state: 'intent.attempting', hasFile: false, attempt: attempt() })).toBe(72);
    expect(progressOf({ state: 'intent.attempting', hasFile: false, attempt: attempt({ progress: 1.4 }) })).toBe(100);
    expect(progressOf({ state: 'intent.wanted', hasFile: false })).toBeNull();
    expect(progressOf({ state: 'intent.fulfilled', hasFile: true, attempt: attempt() })).toBeNull();
});

test('sentences say what is true and what happens next', () => {
    expect(sentenceOf({ state: 'intent.attempting', hasFile: false, attempt: attempt() })).toBe('Downloading at 18.1 MB/s, about 14m left. When it finishes, ArrGo checks the file, then moves it into your library.');
    expect(sentenceOf({ state: 'intent.fulfilled', hasFile: true })).toBe('In your library.');
    const stuck = sentenceOf({ state: 'intent.needs_attention', hasFile: false, reason: 'needs_attention_no_candidates' });
    expect(stuck).toContain('No suitable release found.');
    expect(stuck).toContain('library is untouched');
    expect(sentenceOf({ state: 'intent.attempting', hasFile: false, degradation: { system: 'qBittorrent', reason: 'Last contact failed.' } })).toContain('qBittorrent is not responding: Last contact failed.');
    const paused = sentenceOf({ state: 'intent.wanted', hasFile: false, automationPaused: true });
    expect(paused).toContain('Automation is paused.');
    expect(sentenceOf({ state: 'intent.wanted', hasFile: false, nextAction: 'backoff_search' })).toContain('Next: retrying later automatically');
    expect(sentenceOf({ state: 'intent.cancelled', hasFile: false }, 'episode')).toContain('This episode');
});

test('actions split into one primary, quiet secondaries, one danger, and explained blocks', () => {
    const actions = [
        { name: 'retry', label: 'Retry now', enabled: true },
        { name: 'pause_automation', label: 'Pause automation', enabled: true },
        { name: 'choose_candidate', label: 'Choose candidate', enabled: true },
        { name: 'verify_again', label: 'Verify again', enabled: false, disabledReason: 'Downloader health is degraded.' },
        { name: 'import_again', label: 'Import again', enabled: false, disabledReason: 'Downloader health is degraded.' },
        { name: 'cancel_intent', label: 'Cancel fulfillment', enabled: true },
    ];
    const plan = planActions(actions, 'needs');
    expect(plan.primary?.name).toBe('retry');
    expect(plan.secondary.map(a => a.name)).toEqual(['pause_automation']);
    expect(plan.danger?.name).toBe('cancel_intent');
    expect(plan.blocked).toHaveLength(2);
    expect(plan.reasons).toEqual(['Downloader health is degraded.']);
    const calm = planActions(actions, 'downloading');
    expect(calm.primary).toBeUndefined();
    expect(calm.secondary.map(a => a.name)).toEqual(['retry', 'pause_automation']);
    expect(planActions(undefined, 'wanted')).toEqual({ secondary: [], blocked: [], reasons: [] });
});

test('releases: chosen facts, others split into usable and rejected', () => {
    const list = [cand(3, { accepted: false, selectable: false, reason: 'pre_retail_source' }), cand(1, { title: 'Dune.2160p' }), cand(2)];
    const chosen = chosenFacts(attempt(), list)!;
    expect(chosen.name).toBe('Dune.2160p');
    expect(chosen.facts).toBe('38.2 GB · 214 seeds');
    expect(chosenFacts(undefined, list)).toBeNull();
    const split = otherReleases(list, attempt());
    expect(split.usable.map(c => c.rank)).toEqual([2]);
    expect(split.rejected.map(c => c.rank)).toEqual([3]);
    expect(releaseMeta(list[0])).toContain('Pre-retail source');
    expect(releaseMeta(cand(2))).toBe('');
    expect(releaseMeta(cand(2, { sizeBytes: 8 * 2 ** 30, seeds: 44 }))).toBe('8.0 GB · 44 seeders');
});

test('score breakdown reads as signed rows', () => {
    const b = scoreBreakdown(cand(1, { components: [{ name: 'quality', score: 30, detail: '2160p matches' }, { name: 'size', score: -4.5, detail: 'Large' }, { name: 'audio', score: 0, detail: '' }], downloadComponents: [{ name: 'completion', score: 2, detail: 'Fast' }] }));
    expect(b.search.map(r => [r.label, r.value, r.tone])).toEqual([['Quality match', '+30', 'up'], ['File size fit', '-4.5', 'down']]);
    expect(b.download[0].label).toBe('Expected completion time');
});

test('history: newest first, known reasons appended, bad states flagged', () => {
    const now = new Date('2026-12-01T14:00:00');
    const lines = historyOf([
        { state: 'intent.wanted', reason: 'retry_scheduled', occurredAt: '2026-11-30T09:00:00' },
        { state: 'intent.needs_attention', reason: 'needs_attention_no_candidates', occurredAt: '2026-12-01T13:02:00' },
        { state: 'intent.searching', reason: 'weird_unknown_code', occurredAt: '2026-12-01T12:00:00' },
    ], now);
    expect(lines.map(l => l.when)).toEqual(['13:02', '12:00', '30 Nov']);
    expect(lines[0]).toMatchObject({ text: 'Needs your attention. No suitable release found.', bad: true });
    expect(lines[1].text).toBe('Searching for a release.');
    expect(historyOf(undefined)).toEqual([]);
    const merged = mergeHistory(lines, versionLines([{ ID: 1, IntentID: 1, AttemptID: 1, ImportedMediaID: 1, QualityID: 1, ParsedEvidence: '', ProfileID: 1, ProfileVersion: 1, Current: true, CreatedAt: '2026-12-01T13:30:00' }], '1080p', now));
    expect(merged[0].text).toBe('Quality set to 1080p.');
    expect(whenLabel('not a date')).toBe('');
});

test('stale conflicts are recognised from the API error', () => {
    expect(isStale(new Error('movie operation target is stale'))).toBe(true);
    expect(isStale(new Error('HTTP error'))).toBe(false);
    expect(isStale('stale')).toBe(false);
});

const ep = (n: number, status: EpisodeProjection['status']): EpisodeProjection => ({ id: n, showId: 1, seasonId: 1, seasonNumber: 1, episodeNumber: n, isSpecial: false, monitored: true, wanted: true, status });
const season = (n: number, statuses: EpisodeProjection['status'][]): SeasonDetail => ({ season: { id: n, showId: 1, seasonNumber: n, airedEpisodeCount: statuses.length, monitored: true }, episodes: statuses.map((s, i) => ep(i + 1, s)) });

test('shows: badges, tallies, summaries, first open season', () => {
    expect(episodeBadge('failed')).toEqual({ label: 'Needs you', tone: 'signal' });
    expect(episodeBadge('available').label).toBe('In library');
    expect(episodeBadge('unwanted').label).toBe('Skipped');
    const t = tally([ep(1, 'available'), ep(2, 'downloading'), ep(3, 'missing'), ep(4, 'failed'), ep(5, 'unwanted')]);
    expect(t).toEqual({ total: 4, available: 1, downloading: 1, wanted: 1, failed: 1 });
    expect(seasonSummary(t)).toBe('1 of 4 in library · 1 downloading · 1 need you');
    expect(seasonSummary(tally([]))).toBe('Nothing wanted');
    expect(defaultOpenSeason([season(1, ['available']), season(2, ['missing']), season(3, ['available'])])).toBe(2);
    expect(defaultOpenSeason([season(1, ['available', 'failed']), season(2, ['downloading'])])).toBe(1);
    expect(defaultOpenSeason([season(1, ['available']), season(2, ['available'])])).toBe(2);
    expect(defaultOpenSeason([])).toBeNull();
});

test('show standing and sentence', () => {
    const t = tally([ep(1, 'available'), ep(2, 'available'), ep(3, 'missing')]);
    expect(showStanding(t, 0).eyebrow).toBe('Wanted');
    expect(showStanding(t, 1)).toMatchObject({ phase: 'needs', signal: true });
    expect(showStanding(tally([ep(1, 'available')]), 0).eyebrow).toBe('In library');
    expect(showSentence(t, showStanding(t, 0), true)).toBe('2 of 3 episodes are in your library. ArrGo is looking for the other 1 and will tell you if it needs you.');
    expect(showSentence(t, showStanding(t, 0), false)).toContain('not monitored');
    expect(showSentence(t, showStanding(t, 2), true, 2)).toContain('2 episodes are stuck');
});

test('searchStartOf says when searching starts and which release date it waits for', () => {
    const now = Date.parse('2026-12-06T12:00:00Z');
    expect(searchStartOf({ awaitingReleaseDate: true }, now)).toBe('Searching starts once TMDb lists a release date.');
    expect(searchStartOf({ minimumAvailability: 'released', searchStartsAt: '2027-03-10T12:00:00Z', digitalReleaseAt: '2027-03-03T12:00:00Z', physicalReleaseAt: '2027-04-01T12:00:00Z' }, now))
        .toBe('Searching starts 10 Mar 2027, based on the digital release 3 Mar 2027.');
    expect(searchStartOf({ minimumAvailability: 'inCinemas', searchStartsAt: '2027-01-05T12:00:00Z', inCinemasAt: '2027-01-05T12:00:00Z' }, now))
        .toBe('Searching starts 5 Jan 2027, based on the cinema release 5 Jan 2027.');
    expect(searchStartOf({ minimumAvailability: 'announced', searchStartsAt: '2027-01-05T12:00:00Z' }, now)).toBe('Searching starts 5 Jan 2027.');
    expect(searchStartOf({ minimumAvailability: 'released', searchStartsAt: '2026-12-01T12:00:00Z' }, now)).toBe('');
    expect(searchStartOf({}, now)).toBe('');
});
