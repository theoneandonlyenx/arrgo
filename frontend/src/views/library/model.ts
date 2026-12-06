import { intentLabel, isDownloadingStatus } from '../../services/format';
import { etaOf, needsYou, progressOf } from '../../data/downloads';
import { routes } from '../../data/routes';
import type { DownloadRow, Movie, Show } from '../../types';

export type Kind = 'movies' | 'shows';
export type Filter = 'all' | 'needs' | 'downloading' | 'wanted';
export type Sort = 'title' | 'year' | 'added';
export type TileState = 'library' | 'needs' | 'downloading' | 'wanted' | 'upcoming' | 'preparing';

export interface Tile {
    id: number;
    title: string;
    year?: number;
    poster?: string;
    href: string;
    state: TileState;
    label: string;
    sub: string;
    progress: number;
}

export const tmdbImage = (path: string | undefined, size = 'w342') => (path ? `https://image.tmdb.org/t/p/${size}${path}` : undefined);

const code = (value?: string) => (value ?? '').replace(/^(intent|attempt)\./, '');
const BAD_INTENT = new Set(['needs_attention', 'failed']);

function rowsById(rows: DownloadRow[], kind: Kind): Map<number, DownloadRow[]> {
    const out = new Map<number, DownloadRow[]>();
    for (const row of rows) {
        const id = kind === 'movies' ? row.movie?.id : row.show?.id;
        if (id === undefined || (kind === 'movies' && row.mediaType === 'episode')) continue;
        out.set(id, [...(out.get(id) ?? []), row]);
    }
    return out;
}

function live(rows: DownloadRow[]): { needs: boolean; moving?: DownloadRow } {
    const needs = rows.some(needsYou);
    const moving = rows.filter(r => r.active && !needsYou(r)).sort((a, b) => progressOf(b) - progressOf(a))[0];
    return { needs, moving };
}

const downloadingLabel = (row: DownloadRow) => (progressOf(row) > 0 ? `Downloading ${progressOf(row)}%` : 'Downloading');

export function movieTile(movie: Movie, rows: DownloadRow[] = []): Tile {
    const base = { id: movie.id, title: movie.title, year: movie.year || undefined, poster: tmdbImage(movie.posterPath), href: routes.movie(movie.id), progress: 0 };
    const { needs, moving } = live(rows);
    if (needs || BAD_INTENT.has(code(movie.intentState))) {
        return { ...base, state: 'needs', label: 'Needs you', sub: movie.intentReason ? intentLabel(movie.intentReason) : 'Open to see why' };
    }
    if (moving) return { ...base, state: 'downloading', label: downloadingLabel(moving), sub: etaOf(moving) === '—' ? '' : etaOf(moving), progress: progressOf(moving) };
    if (isDownloadingStatus(movie.status)) return { ...base, state: 'downloading', label: 'Downloading', sub: '' };
    if (movie.hasFile) return { ...base, state: 'library', label: 'In library', sub: movie.qualityProfileName ?? '' };
    if (movie.status === 'Unreleased') return { ...base, state: 'upcoming', label: 'Not released', sub: '' };
    return { ...base, state: 'wanted', label: 'Wanted', sub: movie.intentState ? intentLabel(movie.intentState) : '' };
}

export function showTile(show: Show, rows: DownloadRow[] = []): Tile {
    const base = { id: show.id, title: show.title, year: show.year, poster: tmdbImage(show.posterPath), href: routes.show(show.id), progress: 0 };
    const { needs, moving } = live(rows);
    const status = show.status ?? '';
    if (needs) {
        const bad = rows.find(needsYou)!;
        const episode = bad.episode ? `Season ${bad.episode.season}, episode ${bad.episode.episode}` : 'Open to see why';
        return { ...base, state: 'needs', label: 'Needs you', sub: episode };
    }
    if (moving) {
        const n = rows.filter(r => r.active).length;
        return { ...base, state: 'downloading', label: downloadingLabel(moving), sub: n > 1 ? `${n} episodes` : etaOf(moving) === '—' ? '' : etaOf(moving), progress: progressOf(moving) };
    }
    if (status === 'Fetching metadata') return { ...base, state: 'preparing', label: 'Preparing', sub: '' };
    if (status.startsWith('Missing')) return { ...base, state: 'wanted', label: 'Wanted', sub: show.network ?? '' };
    return { ...base, state: 'library', label: 'In library', sub: show.network ?? '' };
}

export function tilesOf(kind: Kind, items: Array<Movie | Show>, downloads: DownloadRow[]): Tile[] {
    const byId = rowsById(downloads, kind);
    return items.map(item => (kind === 'movies' ? movieTile(item as Movie, byId.get(item.id)) : showTile(item as Show, byId.get(item.id))));
}

export interface View { query: string; filter: Filter; sort: Sort }

const matches = (tile: Tile, filter: Filter) => filter === 'all' || filter === tile.state;

export function visibleTiles(tiles: Tile[], { query, filter, sort }: View): Tile[] {
    const q = query.trim().toLowerCase();
    return tiles
        .filter(t => (!q || t.title.toLowerCase().includes(q)) && matches(t, filter))
        .sort((a, b) => sort === 'year' ? (b.year ?? 0) - (a.year ?? 0) || a.title.localeCompare(b.title)
            : sort === 'added' ? b.id - a.id
            : a.title.localeCompare(b.title));
}

export function countOf(tiles: Tile[], filter: Filter): number {
    return filter === 'all' ? tiles.length : tiles.filter(t => t.state === filter).length;
}
