import type { Movie, QualityProfile, Show } from '../../types';

export type TitleKind = 'movie' | 'show';

export interface Result {
    kind: TitleKind;
    tmdbId: number;
    title: string;
    year?: number;
    poster?: string;
    overview?: string;
}

// Raw TMDB search result, as /admin/movie/lookup returns it.
export interface TmdbMovie { id: number; title: string; release_date?: string; poster_path?: string; overview?: string }

export const keyOf = (r: Pick<Result, 'kind' | 'tmdbId'>) => `${r.kind}:${r.tmdbId}`;

const yearOf = (date?: string) => {
    const year = parseInt((date ?? '').slice(0, 4), 10);
    return year > 0 ? year : undefined;
};

export const fromMovie = (m: TmdbMovie): Result => ({ kind: 'movie', tmdbId: m.id, title: m.title, year: yearOf(m.release_date), poster: m.poster_path || undefined, overview: m.overview || undefined });
export const fromShow = (s: Show): Result => ({ kind: 'show', tmdbId: s.tmdbId, title: s.title, year: s.year || undefined, poster: s.posterPath || undefined, overview: s.overview || undefined });

// Movies and shows alternate so neither buries the other; each is capped.
export function mergeResults(movies: Result[], shows: Result[], cap = 8): Result[] {
    const a = movies.slice(0, cap), b = shows.slice(0, cap);
    const out: Result[] = [];
    for (let i = 0; i < Math.max(a.length, b.length); i++) {
        if (a[i]) out.push(a[i]);
        if (b[i]) out.push(b[i]);
    }
    return out;
}

// "HD-1080p" -> "1080p", "Ultra-HD" -> "2160p"; custom names stay as written.
export function qualityLabel(name: string): string {
    if (/^ultra-?hd$/i.test(name)) return '2160p';
    return name.replace(/^HD-/i, '');
}

// The server falls back to profile 1 when none is given, so that is its default.
export function defaultProfileId(profiles: QualityProfile[]): number {
    return (profiles.find(p => p.id === 1) ?? profiles[0])?.id ?? 0;
}

export const libraryKeys = (movies: Movie[], shows: Show[]) =>
    new Map<string, string>([
        ...movies.map(m => [`movie:${m.tmdbId}`, `#movie/${m.id}`] as [string, string]),
        ...shows.map(s => [`show:${s.tmdbId}`, `#show/${s.id}`] as [string, string]),
    ]);

export function addBody(r: Result, profileId: number, rootFolderPath: string) {
    const base = { tmdbId: r.tmdbId, title: r.title, year: r.year ?? 0, monitored: true, qualityProfileId: profileId, rootFolderPath };
    return r.kind === 'movie'
        ? { ...base, addOptions: { searchForMovie: true } }
        : { ...base, watchOrder: 'standard', monitoringMode: 'all' };
}
