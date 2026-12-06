import type { ImportList, ImportListInput, ImportListMediaType, TraktStatus } from '../../../types';
import { ago } from '../../activity/model';

interface SourceSpec { label: string; placeholder: string; hint: string; pattern: RegExp; error: string }
interface KindDef { label: string; provider: 'Trakt' | 'IMDb' | 'TMDb' | 'Plex'; source?: SourceSpec; movieOnly?: boolean }

const tmdbId = (what: string): SourceSpec => ({
    label: `TMDb ${what} ID`, placeholder: '12345',
    hint: `The number in the TMDb ${what} URL, for example themoviedb.org/${what}/12345.`,
    pattern: /^[0-9]{1,10}$/, error: `Enter the numeric TMDb ${what} ID.`,
});

// Source patterns mirror the server's validation in internal/importlists.
export const LIST_KINDS: Record<string, KindDef> = {
    trakt_watchlist: { label: 'Trakt watchlist', provider: 'Trakt' },
    trakt_list: { label: 'Trakt list', provider: 'Trakt', source: { label: 'Trakt list', placeholder: 'user/list-slug', hint: 'The user and list slug from the list URL, for example trakt.tv/users/user/lists/list-slug.', pattern: /^[A-Za-z0-9_.-]{1,64}\/[A-Za-z0-9_.-]{1,128}$/, error: 'Enter the list as user/list-slug.' } },
    trakt_popular: { label: 'Trakt popular', provider: 'Trakt' },
    trakt_trending: { label: 'Trakt trending', provider: 'Trakt' },
    imdb_list: { label: 'IMDb list or watchlist', provider: 'IMDb', source: { label: 'IMDb list ID', placeholder: 'ls012345678', hint: 'ls012345678 or ur12345678 (must be public).', pattern: /^(ls|ur)[0-9]{1,12}$/, error: 'Enter an IMDb list ID like ls012345678 or a user ID like ur12345678.' } },
    tmdb_list: { label: 'TMDb list', provider: 'TMDb', source: tmdbId('list') },
    tmdb_collection: { label: 'TMDb collection', provider: 'TMDb', source: tmdbId('collection'), movieOnly: true },
    tmdb_keyword: { label: 'TMDb keyword', provider: 'TMDb', source: tmdbId('keyword') },
    tmdb_company: { label: 'TMDb company', provider: 'TMDb', source: tmdbId('company') },
    plex_watchlist: { label: 'Plex watchlist', provider: 'Plex' },
};

export const PROVIDERS = ['Trakt', 'IMDb', 'TMDb', 'Plex'] as const;

export const MONITOR_OPTIONS: Record<ImportListMediaType, [string, string][]> = {
    movie: [['all', 'Monitored'], ['none', 'Not monitored']],
    show: [['all', 'All episodes'], ['future', 'Future episodes'], ['missing', 'Missing episodes'], ['none', 'Not monitored']],
};

export const INTERVALS: [number, string][] = [[15, '15 min'], [60, '1 h'], [360, '6 h'], [720, '12 h'], [1440, '24 h'], [10080, '7 days']];

export const blankList = (): ImportListInput => ({
    name: '', kind: 'trakt_watchlist', source: '', mediaType: 'movie', enabled: true, qualityProfileId: 0,
    rootFolderPath: '', monitor: 'all', searchOnAdd: true, syncIntervalMinutes: 360,
});

export const toInput = (l: ImportList): ImportListInput => ({
    name: l.name, kind: l.kind, source: l.source, mediaType: l.mediaType, enabled: l.enabled, qualityProfileId: l.qualityProfileId,
    rootFolderPath: l.rootFolderPath, monitor: l.monitor, searchOnAdd: l.searchOnAdd, syncIntervalMinutes: l.syncIntervalMinutes,
});

// Changing kind or media type keeps the draft valid: no stray source, collections stay movies, monitor fits the type.
export function normalizeDraft(d: ImportListInput): ImportListInput {
    const def = LIST_KINDS[d.kind];
    const mediaType = def?.movieOnly ? 'movie' : d.mediaType;
    const monitor = MONITOR_OPTIONS[mediaType].some(([v]) => v === d.monitor) ? d.monitor : 'all';
    return { ...d, mediaType, monitor, source: def?.source ? d.source : '' };
}

export type ListErrors = Partial<Record<'name' | 'source' | 'rootFolderPath' | 'kind', string>>;

export function buildListInput(draft: ImportListInput): { input: ImportListInput } | { errors: ListErrors } {
    const d = normalizeDraft({ ...draft, name: draft.name.trim(), source: draft.source.trim(), rootFolderPath: draft.rootFolderPath.trim() });
    const errors: ListErrors = {};
    const def = LIST_KINDS[d.kind];
    if (!d.name || d.name.length > 100) errors.name = 'Give the list a name of 1 to 100 characters.';
    if (!def) errors.kind = 'Choose a list type.';
    else if (def.source && !def.source.pattern.test(d.source)) errors.source = def.source.error;
    if (d.rootFolderPath && (!d.rootFolderPath.startsWith('/') || d.rootFolderPath.length > 4096)) errors.rootFolderPath = 'The root folder must be an absolute path, like /media/movies.';
    return Object.keys(errors).length ? { errors } : { input: d };
}

export const isSet = (iso?: string) => !!iso && !iso.startsWith('0001-') && Number.isFinite(Date.parse(iso));

export function listStatus(l: ImportList, now = Date.now()): { text: string; tone: 'ok' | 'signal' | 'mute' } {
    if (l.lastStatus === 'error') return { text: `Sync failed: ${l.lastError || 'unknown error'}`, tone: 'signal' };
    if (!isSet(l.lastSyncAt)) return { text: 'Never synced', tone: 'mute' };
    const counts = [`${l.lastFound} found`, `${l.lastAdded} added`,
        l.lastExisting ? `${l.lastExisting} existing` : '', l.lastExcluded ? `${l.lastExcluded} excluded` : '', l.lastUnresolved ? `${l.lastUnresolved} not matched` : ''].filter(Boolean).join(', ');
    return { text: `Synced ${ago(l.lastSyncAt, now)} · ${counts}`, tone: l.enabled ? 'ok' : 'mute' };
}

export const nextSync = (l: ImportList) => l.enabled && isSet(l.nextSyncAt)
    ? `Next sync ${new Date(l.nextSyncAt).toLocaleString([], { weekday: 'short', hour: '2-digit', minute: '2-digit' })}`
    : '';

// What a kind still needs before it can sync, or '' when nothing is missing.
export function accountHint(kind: string, trakt: TraktStatus | null, plexConfigured: boolean | null): string {
    if (kind === 'trakt_watchlist' && trakt && !trakt.connected) return 'Connect your Trakt account under Trakt account below before this list can sync.';
    if (kind.startsWith('trakt_') && trakt && !trakt.clientId) return 'Add a Trakt client ID under Trakt account below before this list can sync.';
    if (kind === 'plex_watchlist' && plexConfigured === false) return 'Save your Plex token under Plex below before this list can sync.';
    return '';
}
