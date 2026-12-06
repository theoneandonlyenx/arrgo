import { candidateReason, downloadComponentLabel, downloadDispositionLabel, fmtScore, formatBytes, formatETA, intentLabel, scoreLabel } from '../../services/format';
import type { EpisodeOperationAction, EpisodeOperations, EpisodeProjection, EpisodeQualityVersion, MovieCandidate, MovieOperationAction, MinimumAvailability, Movie, MovieScoreComponent, SeasonDetail } from '../../types';

export const code = (value?: string) => (value ?? '').replace(/^(intent|attempt)\./, '');

type Action = MovieOperationAction | EpisodeOperationAction;

export type Phase = 'library' | 'needs' | 'downloading' | 'checking' | 'wanted' | 'cancelled';
export interface Standing { phase: Phase; eyebrow: string; signal: boolean }

interface AttemptLike { state: string; reason?: string; healthState?: string; healthReason?: string; progress?: number; speed?: number; eta?: number; sizeBytes?: number; seeds?: number; release?: string }
export interface Fulfilment {
    state: string;
    hasFile: boolean;
    attempt?: AttemptLike;
    degradation?: { system: string; reason: string };
    automationPaused?: boolean;
    nextAction?: string;
    nextActionAt?: string;
    reason?: string;
}

const MOVING = new Set(['pending', 'queued', 'active', 'downloading']);
const CHECKING = new Set(['awaiting_verification', 'verifying', 'verified']);

export function standingOf(f: Fulfilment): Standing {
    const state = code(f.state);
    const attempt = code(f.attempt?.state);
    const unhealthy = !!f.attempt?.healthState && f.attempt.healthState !== 'healthy' && (MOVING.has(attempt) || CHECKING.has(attempt));
    if (f.hasFile || state === 'fulfilled') return { phase: 'library', eyebrow: 'In library', signal: false };
    if (state === 'needs_attention' || attempt === 'failed' || unhealthy || f.degradation) return { phase: 'needs', eyebrow: 'Needs you', signal: true };
    if (state === 'cancelled') return { phase: 'cancelled', eyebrow: 'Cancelled', signal: false };
    if (CHECKING.has(attempt)) return { phase: 'checking', eyebrow: attempt === 'verified' ? 'Importing' : 'Checking file', signal: false };
    if (MOVING.has(attempt) || state === 'attempting') return { phase: 'downloading', eyebrow: 'Downloading', signal: false };
    return { phase: 'wanted', eyebrow: 'Wanted', signal: false };
}

export const metaLine = (...parts: (string | number | undefined | null | false)[]) => parts.filter(p => p !== undefined && p !== null && p !== false && p !== '').join(' · ');

export function progressOf(f: Fulfilment): number | null {
    const phase = standingOf(f).phase;
    if (phase !== 'downloading' && phase !== 'checking') return null;
    const p = f.attempt?.progress ?? 0;
    return p > 0 ? Math.min(100, Math.round(p * 100)) : 0;
}

export function liveLine(attempt?: AttemptLike): string {
    if (!attempt) return '';
    const parts: string[] = [];
    if (attempt.speed) parts.push(`${formatBytes(attempt.speed)}/s`);
    if (attempt.sizeBytes) parts.push(formatBytes(attempt.sizeBytes));
    if (attempt.seeds !== undefined && attempt.seeds >= 0) parts.push(`${attempt.seeds} ${attempt.seeds === 1 ? 'seed' : 'seeds'}`);
    return parts.join(' · ');
}

// Server reasons are either machine codes or already a sentence.
export const say = (value?: string) => (value && /^[a-z][a-z0-9_.]*$/.test(value) ? intentLabel(value) : (value ?? ''));

const meaningful = (value: string) => {
    const text = intentLabel(value);
    return !!value && text !== 'More details are unavailable' && text !== 'Waiting for an automation decision';
};

export const clockTime = (iso?: string) => {
    const at = iso ? new Date(iso) : null;
    return at && !Number.isNaN(at.getTime()) ? at.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', hour12: false }) : '';
};

export function whenLabel(iso?: string, now: Date = new Date()): string {
    const at = iso ? new Date(iso) : null;
    if (!at || Number.isNaN(at.getTime())) return '';
    if (at.toDateString() === now.toDateString()) return clockTime(iso);
    return at.toLocaleDateString('en-GB', { day: 'numeric', month: 'short' });
}

export function sentenceOf(f: Fulfilment, noun = 'movie'): string {
    const s = standingOf(f);
    const a = f.attempt;
    let text: string;
    switch (s.phase) {
        case 'library':
            text = `In your library.`;
            break;
        case 'needs': {
            const why = f.degradation ? `${f.degradation.system} is not responding${f.degradation.reason ? `: ${say(f.degradation.reason).replace(/\.$/, '')}` : ''}`
                : a?.healthState && a.healthState !== 'healthy' ? intentLabel(a.healthReason || a.healthState)
                : intentLabel(f.reason || (code(a?.state) === 'failed' ? a?.reason : '') || f.state);
            text = `${why.replace(/\.$/, '')}. Nothing was imported, so your library is untouched.`;
            break;
        }
        case 'downloading': {
            const parts = [`Downloading${a?.speed ? ` at ${formatBytes(a.speed)}/s` : ''}`];
            const eta = a?.eta ? formatETA(a.eta) : '';
            if (eta && eta !== '—') parts.push(`about ${eta} left`);
            text = `${parts.join(', ')}. When it finishes, ArrGo checks the file, then moves it into your library.`;
            break;
        }
        case 'checking':
            text = code(a?.state) === 'verified' ? 'Importing into your library.' : 'Checking the file. Nothing is imported until it passes.';
            break;
        case 'cancelled':
            text = `This ${noun} is no longer being fetched. Nothing was deleted.`;
            break;
        default:
            text = `ArrGo is looking for a release and will pick the best match${f.nextAction && meaningful(f.nextAction) ? '' : ' for your quality profile'}.`;
    }
    if (f.automationPaused && s.phase !== 'library') text += ' Automation is paused.';
    else if (f.nextAction && meaningful(f.nextAction) && (s.phase === 'wanted' || s.phase === 'needs')) {
        const when = f.nextActionAt ? clockTime(f.nextActionAt) : '';
        text += ` Next: ${intentLabel(f.nextAction).toLowerCase()}${when ? ` at ${when}` : ''}.`;
    }
    return text;
}

export interface ActionPlan { primary?: Action; secondary: Action[]; danger?: Action; blocked: Action[]; reasons: string[] }

const PRIMARY_ORDER = ['retry', 'verify_again', 'import_again', 'try_another_release', 'replace'];
export const needsConfirm = (name: string) => name === 'cancel_intent' || name === 'replace';
export const actionLabel = (a: Action) => a.label || intentLabel(a.name);

// choose_candidate is not a button: it becomes "Use this" on each release.
export function planActions(actions: Action[] | undefined, phase: Phase): ActionPlan {
    const list = (actions ?? []).filter(a => a.name !== 'choose_candidate');
    const plan: ActionPlan = { secondary: [], blocked: [], reasons: [] };
    const enabled = list.filter(a => a.enabled);
    plan.blocked = list.filter(a => !a.enabled);
    plan.reasons = [...new Set(plan.blocked.map(a => a.disabledReason).filter((r): r is string => !!r))];
    plan.danger = enabled.find(a => a.name === 'cancel_intent' || a.name === 'cancel_show');
    const rest = enabled.filter(a => a !== plan.danger);
    if (phase === 'needs' || phase === 'wanted' || phase === 'cancelled') {
        plan.primary = PRIMARY_ORDER.map(n => rest.find(a => a.name === n)).find(Boolean);
    }
    plan.secondary = rest.filter(a => a !== plan.primary);
    return plan;
}

export const doneText: Record<string, string> = {
    retry: 'Looking again.', pause_automation: 'Automation paused.', resume_automation: 'Automation resumed.',
    try_another_release: 'Switching to another release.', replace: 'That release will not be used again. Looking for another.',
    verify_again: 'Checking the file again.', import_again: 'Trying the import again.', cancel_intent: 'Cancelled. Nothing was deleted.',
    choose_candidate: 'Using that release.',
};

export const confirmCopy: Record<string, { heading: string; body: string; go: string; keep: string }> = {
    cancel_intent: { heading: 'Cancel fulfillment?', body: 'ArrGo stops looking for this title. Partial downloads and anything already imported stay where they are.', go: 'Cancel fulfillment', keep: 'Keep going' },
    replace: { heading: 'Never use this release?', body: 'This release is blacklisted and ArrGo looks for another one. Files already downloaded are not deleted.', go: 'Blacklist it', keep: 'Keep it' },
};

export const isStale = (err: unknown) => err instanceof Error && err.message.includes('stale');

export function chosenFacts(attempt: AttemptLike | undefined, candidates: MovieCandidate[]) {
    if (!attempt?.release) return null;
    const match = candidates.find(c => c.title === attempt.release);
    const facts = [attempt.sizeBytes ? formatBytes(attempt.sizeBytes) : '', attempt.seeds !== undefined && attempt.seeds >= 0 ? `${attempt.seeds} ${attempt.seeds === 1 ? 'seed' : 'seeds'}` : ''].filter(Boolean);
    return { name: attempt.release, facts: facts.join(' · '), candidate: match };
}

export interface ReleaseSplit { usable: MovieCandidate[]; rejected: MovieCandidate[] }

export function otherReleases(candidates: MovieCandidate[] | undefined, attempt?: AttemptLike): ReleaseSplit {
    const rest = (candidates ?? []).filter(c => !(attempt?.release && c.title === attempt.release)).sort((a, b) => a.rank - b.rank);
    return { usable: rest.filter(c => c.accepted || c.selectable), rejected: rest.filter(c => !c.accepted && !c.selectable) };
}

export function releaseMeta(c: MovieCandidate): string {
    // Size and seeders help a person choose; the raw score stays in "Why this score".
    return metaLine(
        c.sizeBytes ? formatBytes(c.sizeBytes) : '',
        c.seeds !== undefined && c.seeds > 0 ? `${c.seeds} ${c.seeds === 1 ? 'seeder' : 'seeders'}` : '',
        !c.accepted && c.reason ? candidateReason(c.reason) : '',
        c.downloadDisposition && c.downloadDisposition !== 'eligible' ? downloadDispositionLabel(c.downloadDisposition) : '',
        c.predictedRemainingSeconds ? `about ${formatETA(c.predictedRemainingSeconds)} to fetch` : '',
    );
}

export interface ScoreRow { label: string; value: string; tone: 'up' | 'down' | 'flat'; detail: string }
const rowOf = (name: string, c: MovieScoreComponent, label: (n: string) => string): ScoreRow => ({
    label: label(name), value: `${c.score > 0 ? '+' : ''}${fmtScore(c.score)}`, tone: c.score > 0 ? 'up' : c.score < 0 ? 'down' : 'flat', detail: c.detail,
});

export function scoreBreakdown(c: MovieCandidate): { search: ScoreRow[]; download: ScoreRow[] } {
    return {
        search: (c.components ?? []).filter(x => x.detail || x.score).map(x => rowOf(x.name, x, scoreLabel)),
        download: (c.downloadComponents ?? []).filter(x => x.detail || x.score).map(x => rowOf(x.name, x, downloadComponentLabel)),
    };
}

export interface HistoryLine { at: number; when: string; text: string; bad: boolean }

export function historyOf(events: { state: string; reason: string; occurredAt: string }[] | undefined, now: Date = new Date()): HistoryLine[] {
    return (events ?? []).map(e => {
        const state = intentLabel(e.state);
        const reason = e.reason && code(e.reason) !== code(e.state) && meaningful(e.reason) ? intentLabel(e.reason) : '';
        return {
            at: Date.parse(e.occurredAt) || 0,
            when: whenLabel(e.occurredAt, now),
            text: `${state}${reason ? `. ${reason}` : ''}.`.replace(/\.\.$/, '.'),
            bad: ['needs_attention', 'failed'].includes(code(e.state)),
        };
    }).sort((a, b) => b.at - a.at);
}

export function versionLines(versions: EpisodeQualityVersion[] | undefined, quality?: string, now: Date = new Date()): HistoryLine[] {
    return (versions ?? []).map(v => ({
        at: Date.parse(v.CreatedAt) || 0,
        when: whenLabel(v.CreatedAt, now),
        text: v.Current ? `Quality set${quality ? ` to ${quality}` : ''}.` : 'An earlier quality version was replaced.',
        bad: false,
    }));
}

export const mergeHistory = (...lists: HistoryLine[][]) => lists.flat().sort((a, b) => b.at - a.at);

export const episodeFulfilment = (o: EpisodeOperations): Fulfilment => ({
    state: o.state, hasFile: o.episode.status === 'available', attempt: o.attempt, degradation: o.degradation,
    automationPaused: o.automationPaused, nextAction: o.nextAction, nextActionAt: o.nextActionAt, reason: o.reason,
});

export interface Badge { label: string; tone: 'signal' | 'ok' | 'ink' | 'mute' }

export function episodeBadge(status: EpisodeProjection['status'] | string): Badge {
    switch (status) {
        case 'available': return { label: 'In library', tone: 'ok' };
        case 'downloading': return { label: 'Downloading', tone: 'ink' };
        case 'missing': return { label: 'Wanted', tone: 'ink' };
        case 'gap-recovery': return { label: 'Retrying', tone: 'mute' };
        case 'failed': return { label: 'Needs you', tone: 'signal' };
        default: return { label: 'Skipped', tone: 'mute' };
    }
}

export const seasonLabel = (n: number) => (n === 0 ? 'Specials' : `Season ${n}`);
export const episodeCode = (season: number, episode: number) => `S${String(season).padStart(2, '0')}E${String(episode).padStart(2, '0')}`;

export interface Tally { total: number; available: number; downloading: number; wanted: number; failed: number }

export function tally(episodes: EpisodeProjection[]): Tally {
    const t: Tally = { total: 0, available: 0, downloading: 0, wanted: 0, failed: 0 };
    for (const e of episodes) {
        if (e.status === 'unwanted') continue;
        t.total++;
        if (e.status === 'available') t.available++;
        else if (e.status === 'downloading') t.downloading++;
        else if (e.status === 'failed') t.failed++;
        else t.wanted++;
    }
    return t;
}

export const tallyAll = (seasons: SeasonDetail[]) => tally(seasons.flatMap(s => s.episodes));

export function seasonSummary(t: Tally): string {
    if (t.total === 0) return 'Nothing wanted';
    return metaLine(`${t.available} of ${t.total} in library`, t.downloading ? `${t.downloading} downloading` : '', t.failed ? `${t.failed} need you` : '');
}

export function defaultOpenSeason(seasons: SeasonDetail[]): number | null {
    if (!seasons.length) return null;
    for (const key of ['failed', 'downloading', 'wanted'] as const) {
        const hit = seasons.find(s => tally(s.episodes)[key] > 0);
        if (hit) return hit.season.seasonNumber;
    }
    return seasons[seasons.length - 1].season.seasonNumber;
}

export function showStanding(t: Tally, stalled: number): Standing {
    if (stalled > 0 || t.failed > 0) return { phase: 'needs', eyebrow: 'Needs you', signal: true };
    if (t.downloading > 0) return { phase: 'downloading', eyebrow: 'Downloading', signal: false };
    if (t.wanted > 0) return { phase: 'wanted', eyebrow: 'Wanted', signal: false };
    return { phase: 'library', eyebrow: 'In library', signal: false };
}

export function showSentence(t: Tally, standing: Standing, monitored: boolean, stalled = 0): string {
    const base = t.total === 0 ? 'No episodes are wanted right now.' : `${t.available} of ${t.total} episodes are in your library.`;
    if (!monitored) return `${base} This show is not monitored, so ArrGo is not fetching anything.`;
    if (standing.phase === 'needs') {
        const n = t.failed + stalled;
        return `${base} ${n === 1 ? 'One episode is' : `${n} episodes are`} stuck and need${n === 1 ? 's' : ''} you.`;
    }
    if (standing.phase === 'downloading') return `${base} ${t.downloading} ${t.downloading === 1 ? 'is' : 'are'} downloading now; ArrGo checks each file before it moves it in.`;
    if (standing.phase === 'wanted') return `${base} ArrGo is looking for the other ${t.wanted} and will tell you if it needs you.`;
    return `${base} Nothing else is wanted.`;
}

export const MONITOR_MODES: { value: string; label: string; hint: string }[] = [
    { value: 'all', label: 'All episodes', hint: 'Every episode, past and future.' },
    { value: 'future', label: 'Future episodes', hint: 'Only episodes that have not aired yet.' },
    { value: 'missing', label: 'Missing only', hint: 'Episodes you do not have yet.' },
    { value: 'start_from', label: 'Start from…', hint: 'Everything from a season and episode onward.' },
    { value: 'next', label: 'Next episodes…', hint: 'A few episodes ahead of the last one watched in Jellyfin, or from a start point. It moves on as you watch.' },
    { value: 'picked', label: 'Picked episodes', hint: 'Only the episodes you tick in the list below.' },
];

export const modeLabel = (mode?: string) => (MONITOR_MODES.find(m => m.value === mode)?.label ?? (mode === 'seasons' ? 'Selected seasons' : 'All episodes'));
export const watchOrderLabel = (order?: string) => ({ air: 'Aired order', absolute: 'Absolute order' }[order ?? ''] ?? 'Standard order');

export const AVAILABILITY: { value: MinimumAvailability; label: string }[] = [
    { value: 'announced', label: 'Announced' },
    { value: 'inCinemas', label: 'In cinemas' },
    { value: 'released', label: 'Released' },
];

const longDate = (iso: string) => new Date(iso).toLocaleDateString('en-GB', { day: 'numeric', month: 'short', year: 'numeric' });

type ReleaseDates = Pick<Movie, 'minimumAvailability' | 'inCinemasAt' | 'digitalReleaseAt' | 'physicalReleaseAt' | 'searchStartsAt' | 'awaitingReleaseDate'>;

// Why a wanted movie is not searched yet, or '' when nothing holds it back.
export function searchStartOf(m: ReleaseDates, now = Date.now()): string {
    if (m.awaitingReleaseDate) return 'Searching starts once TMDb lists a release date.';
    const at = m.searchStartsAt ? Date.parse(m.searchStartsAt) : NaN;
    if (!Number.isFinite(at) || at <= now) return '';
    const dates: [string, string | undefined][] = m.minimumAvailability === 'inCinemas' ? [['cinema release', m.inCinemasAt]]
        : m.minimumAvailability === 'released' ? [['digital release', m.digitalReleaseAt], ['physical release', m.physicalReleaseAt]] : [];
    const basis = dates.filter((d): d is [string, string] => !!d[1] && Number.isFinite(Date.parse(d[1])))
        .sort((a, b) => Date.parse(a[1]) - Date.parse(b[1]))[0];
    return `Searching starts ${longDate(m.searchStartsAt!)}${basis ? `, based on the ${basis[0]} ${longDate(basis[1])}` : ''}.`;
}
