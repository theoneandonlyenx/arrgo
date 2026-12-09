import { downloadLabel, fmtScore, formatBytes, formatETA, intentLabel, isUnhealthy, switchActivationLabel, switchKindLabel } from '../../services/format';
import { etaOf, liveMeta, needsYou, reasonOf } from '../../data/downloads';
import { routes } from '../../data/routes';
import type { CutoffUnmetRecord, DownloadRow } from '../../types';

export type Scope = 'active' | 'recent' | 'all' | 'cutoff';

export const SCOPES: { id: Scope; label: string }[] = [
    { id: 'active', label: 'Active' },
    { id: 'recent', label: 'Recent' },
    { id: 'all', label: 'All' },
    { id: 'cutoff', label: 'Cutoff unmet' },
];

export const SCOPE_COPY: Record<Scope, { heading: string; message: string }> = {
    active: { heading: 'Nothing is downloading', message: 'Requests appear here while ArrGo is searching, downloading or importing.' },
    recent: { heading: 'No recent finishes', message: 'Requests that finished in the last 7 days appear here.' },
    all: { heading: 'No requests yet', message: 'Once ArrGo starts fulfilling a movie or episode, it appears here.' },
    cutoff: { heading: 'Everything meets its cutoff', message: "Titles whose quality is below their profile's cutoff appear here." },
};

// Counts come from the full list so the chips stay honest whichever scope is open.
export const countsOf = (all: DownloadRow[]) => ({
    active: all.filter(r => r.active).length,
    recent: all.filter(r => !r.active).length,
    all: all.length,
});

export const TERMINAL_ATTEMPT = ['attempt.failed', 'attempt.imported', 'attempt.verified', 'attempt.superseded', 'attempt.cancelled'];

// `matched` is false when the row is unknown, so the caller reloads.
export function applyObservation(rows: DownloadRow[], payload: any): { rows: DownloadRow[]; matched: boolean } {
    let matched = false;
    const next = rows.map(row => {
        if (row.intentId !== payload.intentId || !row.attempt) return row;
        matched = true;
        const { state, progress, downloadState, speed, uploadSpeed, eta, sizeBytes, amountLeft, seeds, peers, swarmSeeds, swarmPeers, ratio, observedAt } = payload;
        return { ...row, attempt: { ...row.attempt, state, progress, downloadState, speed, uploadSpeed, eta, sizeBytes, amountLeft, seeds, peers, swarmSeeds, swarmPeers, ratio, observedAt } };
    });
    return { rows: next, matched };
}

export function ago(iso?: string, now = Date.now()): string {
    const at = iso ? Date.parse(iso) : NaN;
    if (!Number.isFinite(at)) return '';
    const s = Math.max(0, Math.round((now - at) / 1000));
    if (s < 60) return 'just now';
    if (s < 3600) return `${Math.floor(s / 60)} min ago`;
    if (s < 86400) return `${Math.floor(s / 3600)} h ago`;
    if (s < 172800) return 'yesterday';
    return `${Math.floor(s / 86400)} days ago`;
}

export function until(iso?: string, now = Date.now()): string {
    const at = iso ? Date.parse(iso) : NaN;
    if (!Number.isFinite(at)) return '';
    const s = Math.round((at - now) / 1000);
    if (s < 60) return 'soon';
    if (s < 3600) return `in ${Math.floor(s / 60)} min`;
    if (s < 86400) return `in ${Math.floor(s / 3600)} h`;
    if (s < 172800) return 'tomorrow';
    return `in ${Math.floor(s / 86400)} days`;
}

const pad = (n?: number) => String(n ?? 0).padStart(2, '0');

export function cutoffRowOf(r: CutoffUnmetRecord, now = Date.now()) {
    const episode = r.kind === 'episode';
    return {
        title: r.title || 'Unknown title',
        episode: episode ? [`S${pad(r.season)}E${pad(r.episode)}`, r.episodeTitle].filter(Boolean).join(' · ') : '',
        quality: `${r.currentQuality || 'Unknown'} → ${r.cutoffQuality || 'cutoff'}`,
        profile: r.profileName ?? '',
        next: r.nextSearchAt ? `Next search ${until(r.nextSearchAt, now)}` : '',
        href: episode ? (r.showId ? routes.show(r.showId) : '') : r.movieId ? routes.movie(r.movieId) : '',
    };
}

const stateCode = (v?: string) => (v ?? '').replace(/^(intent|attempt)\./, '');

export type Mark = 'signal' | 'live' | 'ok' | 'mute';

export function markOf(row: DownloadRow): Mark {
    if (needsYou(row)) return 'signal';
    if (row.active) return 'live';
    return ['fulfilled', 'imported', 'verified'].includes(stateCode(row.attempt?.state || row.state)) || stateCode(row.state) === 'fulfilled' ? 'ok' : 'mute';
}

export function lineOf(row: DownloadRow): string {
    const a = row.attempt;
    let line: string;
    if (needsYou(row)) line = reasonOf(row);
    else if (row.active && a) {
        const parts = [];
        if (a.downloadState && a.downloadState !== 'active') parts.push(downloadLabel(a.downloadState));
        const meta = liveMeta(row);
        if (meta) parts.push(meta);
        line = parts.join(' · ') || intentLabel(a.state);
    } else if (row.active) line = intentLabel(row.nextAction || row.state);
    else line = row.finishedAt ? `Finished ${ago(row.finishedAt)}` : intentLabel(row.state);
    return row.automationPaused ? `${line} · Automation paused` : line;
}

export function trailOf(row: DownloadRow): { top: string; bottom: string } {
    const p = row.attempt?.progress ?? 0;
    if (row.active && !needsYou(row)) {
        const eta = etaOf(row);
        return { top: p > 0 ? `${Math.round(p * 100)}%` : '', bottom: eta && eta !== '—' ? `${eta} left` : '' };
    }
    return { top: '', bottom: row.active || !row.finishedAt ? '' : ago(row.finishedAt) };
}

export const meterOf = (row: DownloadRow): number | null =>
    row.active && row.attempt && !needsYou(row) ? Math.round(Math.min(1, Math.max(0, row.attempt.progress ?? 0)) * 100) : null;

const when = (iso?: string) => (iso ? new Date(iso).toLocaleString() : '');

export function telemetryOf(row: DownloadRow): [string, string][] {
    const a = row.attempt;
    const out: ([string, string] | null)[] = [];
    if (a) {
        out.push(['Attempt', a.number ? `#${a.number}` : intentLabel(a.state)]);
        if (a.downloadState) out.push(['Client state', downloadLabel(a.downloadState)]);
        if (a.speed) out.push(['Down', `${formatBytes(a.speed)}/s`]);
        if (a.uploadSpeed) out.push(['Up', `${formatBytes(a.uploadSpeed)}/s`]);
        if (a.seeds !== undefined) out.push(['Seeds', String(a.seeds)]);
        if (a.peers !== undefined) out.push(['Peers', String(a.peers)]);
        if (a.swarmSeeds !== undefined) out.push(['Swarm seeds', String(a.swarmSeeds)]);
        if (a.swarmPeers !== undefined) out.push(['Swarm peers', String(a.swarmPeers)]);
        if (a.ratio) out.push(['Ratio', a.ratio.toFixed(2)]);
        if (a.sizeBytes) out.push(['Size', formatBytes(a.sizeBytes)]);
        if (a.amountLeft) out.push(['Left', formatBytes(a.amountLeft)]);
        const live = a.eta && a.amountLeft != null && a.amountLeft > 0;
        if (live) out.push(['ETA', formatETA(a.eta)]);
        else if (row.predictedRemainingSeconds) out.push(['Predicted ETA', formatETA(row.predictedRemainingSeconds)]);
        if (a.observedAt) out.push(['Observed', when(a.observedAt)]);
    }
    if (row.state) out.push(['Intent', intentLabel(row.state)]);
    if (row.reason) out.push(['Reason', intentLabel(row.reason)]);
    if (row.nextAction) out.push(['Next', intentLabel(row.nextAction)]);
    if (row.nextActionAt) out.push(['Next at', when(row.nextActionAt)]);
    if (row.automationPaused) out.push(['Automation', 'Paused']);
    if (row.finishedAt) out.push(['Finished', when(row.finishedAt)]);
    return out.filter((x): x is [string, string] => x !== null);
}

export function healthOf(row: DownloadRow): string {
    const a = row.attempt;
    if (!a || !isUnhealthy(a.healthState)) return '';
    return intentLabel(a.healthReason || a.healthState);
}

export function decisionsOf(row: DownloadRow) {
    return [...(row.switchDecisions ?? [])].reverse().slice(0, 5).map(d => ({
        kind: switchKindLabel(d.kind),
        hard: d.kind === 'hard_exclude',
        route: `${d.fromRelease || 'A previous release'}${d.toRelease ? ` → ${d.toRelease}` : ''}`,
        scores: `${fmtScore(d.toScore)}${d.fromScore !== d.toScore ? ` (was ${fmtScore(d.fromScore)})` : ''}${d.margin ? ` · margin ${fmtScore(d.margin)}` : ''}`,
        reason: d.reason ? intentLabel(d.reason) : '',
        state: switchActivationLabel(d.activationState),
        at: when(d.occurredAt),
    }));
}

export interface LogEntry { id: number; level: string; component: string; message: string; source: string; details: string; created_at: string }

export function filterLogs(logs: LogEntry[], term: string): LogEntry[] {
    const t = term.trim().toLowerCase();
    if (!t) return logs;
    return logs.filter(l => [l.component, l.source, l.message, l.details].some(v => (v ?? '').toLowerCase().includes(t)));
}

export function stamp(iso: string, now = new Date()): string {
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return iso;
    const time = d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false });
    return d.toDateString() === now.toDateString() ? time : `${d.toLocaleDateString([], { day: 'numeric', month: 'short' })} ${time}`;
}
