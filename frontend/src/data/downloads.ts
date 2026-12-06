import { API } from '../services/api';
import { intentLabel, formatBytes, formatETA } from '../services/format';
import type { DownloadRow, MovieOperationAction } from '../types';
import { routes } from './routes';

const code = (value?: string) => (value ?? '').replace(/^(intent|attempt)\./, '');
const pad = (n: number) => String(n).padStart(2, '0');

export function titleOf(row: DownloadRow): string {
    if (row.mediaType === 'episode' && row.show && row.episode) {
        return `${row.show.title} S${pad(row.episode.season)}E${pad(row.episode.episode)}`;
    }
    return row.movie?.title || row.show?.title || 'Unknown title';
}

export function hrefOf(row: DownloadRow): string {
    if (row.mediaType === 'episode' && row.show) return routes.show(row.show.id);
    if (row.movie) return routes.movie(row.movie.id);
    return '';
}

export function kindLabel(row: DownloadRow): string {
    if (row.mediaType === 'episode' && row.show && row.episode) {
        return `Show · season ${row.episode.season}, episode ${row.episode.episode}${row.episode.title ? ` · ${row.episode.title}` : ''}`;
    }
    return `Movie${row.movie?.year ? ` · ${row.movie.year}` : ''}`;
}

export function needsYou(row: DownloadRow): boolean {
    const bad = new Set(['needs_attention', 'failed']);
    if (bad.has(code(row.state)) || bad.has(code(row.attempt?.state))) return true;
    return row.active && !!row.attempt?.healthState && row.attempt.healthState !== 'healthy';
}

export interface Buckets { needs: DownloadRow[]; moving: DownloadRow[]; done: DownloadRow[] }

export function bucket(rows: DownloadRow[]): Buckets {
    const out: Buckets = { needs: [], moving: [], done: [] };
    for (const row of rows) (needsYou(row) ? out.needs : row.active ? out.moving : out.done).push(row);
    const at = (r: DownloadRow) => (r.finishedAt ? Date.parse(r.finishedAt) || 0 : 0);
    out.done.sort((a, b) => at(b) - at(a));
    return out;
}

export function reasonOf(row: DownloadRow): string {
    const a = row.attempt;
    if (a?.healthState && a.healthState !== 'healthy') return intentLabel(a.healthReason || a.healthState);
    if (code(a?.state) === 'failed' && a?.reason) return intentLabel(a.reason);
    return intentLabel(row.reason || row.state);
}

export function progressOf(row: DownloadRow): number {
    const p = row.attempt?.progress ?? 0;
    return p > 0 ? Math.round(p * 100) : 0;
}

export function liveMeta(row: DownloadRow): string {
    const a = row.attempt;
    if (!a || !row.active) return '';
    const parts: string[] = [];
    if (a.sizeBytes) parts.push(formatBytes(a.sizeBytes));
    if (a.speed) parts.push(`${formatBytes(a.speed)}/s`);
    return parts.join(' · ');
}

export function etaOf(row: DownloadRow): string {
    const seconds = row.attempt?.eta || row.predictedRemainingSeconds;
    return seconds ? formatETA(seconds) : '';
}

export function nextStepOf(row: DownloadRow): string {
    if (row.automationPaused) return 'Automation is paused.';
    if (row.nextAction) {
        const label = intentLabel(row.nextAction);
        return row.nextActionAt ? `${label} at ${new Date(row.nextActionAt).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}` : label;
    }
    return '';
}

export async function loadDownloads(): Promise<DownloadRow[]> {
    const [active, recent] = await Promise.all([API.downloads.list('active'), API.downloads.list('recent')]);
    const merged = new Map<number, DownloadRow>();
    for (const row of [...(active || []), ...(recent || [])]) merged.set(row.intentId, row);
    return [...merged.values()];
}

export const findAction = (row: DownloadRow, ...names: string[]): MovieOperationAction | undefined =>
    row.actions?.find(a => names.includes(a.name));

// Throws Error('stale') when the row changed on the server; callers should reload.
export async function runAction(row: DownloadRow, name: string): Promise<void> {
    const version = row.version;
    const isEpisode = !row.movie && !!(row.show && row.episode);
    if ((!row.movie && !isEpisode) || version === undefined) throw new Error('This request cannot be changed from here.');
    try {
        if (isEpisode) await API.shows.applyEpisodeOperation(row.show!.id, row.episode!.season, row.episode!.episode, name, version);
        else await API.movies.operate(row.movie!.id, name, version);
    } catch (err) {
        const message = err instanceof Error ? err.message : '';
        throw new Error(message.includes('stale') ? 'stale' : 'The command did not complete.');
    }
}
