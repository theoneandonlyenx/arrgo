import { expect, test } from 'bun:test';
import type { DownloadRow } from '../../types';
import { ago, applyObservation, countsOf, cutoffRowOf, decisionsOf, filterLogs, healthOf, lineOf, markOf, meterOf, stamp, telemetryOf, trailOf, until } from './model';

const row = (o: Partial<DownloadRow> = {}): DownloadRow => ({ intentId: 1, state: 'intent.downloading', reason: '', active: true, automationPaused: false, ...o });
const attempt = (o: object = {}) => ({ number: 1, state: 'attempt.active', reason: '', progress: 0.5, ...o });

test('counts split active from finished across the full list', () => {
    expect(countsOf([row(), row({ intentId: 2, active: false }), row({ intentId: 3, active: false })])).toEqual({ active: 1, recent: 2, all: 3 });
});

test('a live observation updates the matching row and reports unknown rows', () => {
    const rows = [row({ attempt: attempt() })];
    const hit = applyObservation(rows, { intentId: 1, state: 'attempt.active', progress: 0.8, speed: 100 });
    expect(hit.matched).toBe(true);
    expect(hit.rows[0].attempt?.progress).toBe(0.8);
    expect(rows[0].attempt?.progress).toBe(0.5);
    expect(applyObservation(rows, { intentId: 9 }).matched).toBe(false);
});

test('marks: signal for failures and health trouble, live for moving, ok for available', () => {
    expect(markOf(row({ state: 'intent.needs_attention', active: false }))).toBe('signal');
    expect(markOf(row({ attempt: attempt({ healthState: 'suspect' }) }))).toBe('signal');
    expect(markOf(row())).toBe('live');
    expect(markOf(row({ state: 'intent.fulfilled', active: false }))).toBe('ok');
    expect(markOf(row({ state: 'intent.cancelled', active: false }))).toBe('mute');
});

test('the live line, trail and meter describe a moving download', () => {
    const r = row({ attempt: attempt({ speed: 1048576, sizeBytes: 2147483648, eta: 600, downloadState: 'stalled' }), automationPaused: true });
    expect(lineOf(r)).toBe('Stalled · 2.0 GB · 1.0 MB/s · Automation paused');
    expect(trailOf(r)).toEqual({ top: '50%', bottom: '10m left' });
    expect(meterOf(r)).toBe(50);
    expect(meterOf(row({ active: false }))).toBeNull();
});

test('finished rows say when, and rows without an attempt say what is next', () => {
    const at = new Date(Date.now() - 3 * 3600_000).toISOString();
    expect(lineOf(row({ active: false, finishedAt: at, state: 'intent.fulfilled' }))).toBe('Finished 3 h ago');
    expect(trailOf(row({ active: false, finishedAt: at })).bottom).toBe('3 h ago');
    expect(lineOf(row({ nextAction: 'search' }))).toBe('Search again');
    expect(ago('nope')).toBe('');
});

test('telemetry lists client facts, health and decisions as plain lines', () => {
    const r = row({
        attempt: attempt({ downloadState: 'active', speed: 1024, seeds: 4, peers: 9, ratio: 1.234, healthState: 'suspect', healthReason: 'stale_activity' }),
        automationPaused: true,
        switchDecisions: [{ kind: 'hard_exclude', fromRelease: 'A', toRelease: 'B', fromScore: 1, toScore: 3, margin: 2, activationState: 'activated', occurredAt: '2026-01-01T00:00:00Z' }],
    });
    const t = Object.fromEntries(telemetryOf(r));
    expect(t['Client state']).toBe('Downloading');
    expect(t.Seeds).toBe('4');
    expect(t.Ratio).toBe('1.23');
    expect(t.Automation).toBe('Paused');
    expect(healthOf(r)).toBe('Download activity has stalled');
    expect(healthOf(row({ attempt: attempt({ healthState: 'healthy' }) }))).toBe('');
    const [d] = decisionsOf(r);
    expect(d.hard).toBe(true);
    expect(d.route).toBe('A → B');
    expect(d.scores).toBe('3 (was 1) · margin 2');
});

test('log filter matches component, source, message and details; stamps drop today\'s date', () => {
    const logs = [
        { id: 1, level: 'INFO', component: 'indexer', message: 'ok', source: 'a.go', details: '', created_at: '2026-01-01T00:00:00Z' },
        { id: 2, level: 'ERROR', component: 'qbit', message: 'boom', source: 'b.go', details: 'timeout while dialing', created_at: '2026-01-01T00:00:00Z' },
    ];
    expect(filterLogs(logs, '  DIALING ').map(l => l.id)).toEqual([2]);
    expect(filterLogs(logs, '')).toHaveLength(2);
    const now = new Date(2026, 5, 1, 12, 0, 0);
    expect(stamp(now.toISOString(), now)).toMatch(/^\d{2}:\d{2}:\d{2}$/);
    expect(stamp(new Date(2026, 4, 1, 9, 0, 0).toISOString(), now)).toMatch(/\d/);
    expect(stamp('garbage')).toBe('garbage');
});

test('until describes a future time in relative words', () => {
    const now = Date.parse('2026-12-06T12:00:00Z');
    const later = (s: number) => new Date(now + s * 1000).toISOString();
    expect(until(later(-30), now)).toBe('soon');
    expect(until(later(600), now)).toBe('in 10 min');
    expect(until(later(3 * 3600), now)).toBe('in 3 h');
    expect(until(later(30 * 3600), now)).toBe('tomorrow');
    expect(until(later(5 * 86400), now)).toBe('in 5 days');
    expect(until(undefined, now)).toBe('');
});

test('cutoff rows name the episode, the quality gap and where they link', () => {
    const now = Date.parse('2026-12-06T12:00:00Z');
    expect(cutoffRowOf({ intentId: 1, kind: 'movie', movieId: 5, title: 'Dune', currentQuality: 'WEBDL-1080p', cutoffQuality: 'Bluray-1080p', profileName: 'HD-1080p', nextSearchAt: '2026-12-06T15:00:00Z' }, now))
        .toEqual({ title: 'Dune', episode: '', quality: 'WEBDL-1080p → Bluray-1080p', profile: 'HD-1080p', next: 'Next search in 3 h', href: '#movie/5' });
    const ep = cutoffRowOf({ intentId: 2, kind: 'episode', showId: 7, season: 1, episode: 2, title: 'Severance', episodeTitle: 'Pilot', cutoffQuality: 'WEBDL-1080p' }, now);
    expect(ep).toMatchObject({ episode: 'S01E02 · Pilot', quality: 'Unknown → WEBDL-1080p', profile: '', next: '', href: '#show/7' });
    expect(cutoffRowOf({ intentId: 3, kind: 'episode', season: 2, episode: 10 }, now)).toMatchObject({ title: 'Unknown title', episode: 'S02E10', href: '' });
});
