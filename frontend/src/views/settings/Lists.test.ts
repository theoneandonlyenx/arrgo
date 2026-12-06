import { afterEach, expect, spyOn, test } from 'bun:test';
import { API } from '../../services/api';
import type { ImportList, ImportListExclusion, TraktStatus } from '../../types';
import type { SettingsLists } from './Lists';
import { buildListInput, blankList, listStatus, normalizeDraft } from './lists/model';

await import('./Lists');

const spies: { mockRestore(): void }[] = [];
const spy = <T extends { mockRestore(): void }>(s: T) => { spies.push(s); return s; };
afterEach(() => { document.body.innerHTML = ''; spies.splice(0).forEach(s => s.mockRestore()); });

const ZERO = '0001-01-01T00:00:00Z';
const list = (o: Partial<ImportList> = {}): ImportList => ({
    id: 3, name: 'Watchlist', kind: 'trakt_watchlist', source: '', mediaType: 'movie', enabled: true, qualityProfileId: 0, rootFolderPath: '',
    monitor: 'all', searchOnAdd: true, syncIntervalMinutes: 360, nextSyncAt: ZERO, lastSyncAt: ZERO, lastStatus: 'pending', lastError: '',
    lastFound: 0, lastAdded: 0, lastExisting: 0, lastExcluded: 0, lastUnresolved: 0, createdAt: ZERO, updatedAt: ZERO, ...o,
});
const trakt = (o: Partial<TraktStatus> = {}): TraktStatus => ({ clientId: 'cid', secretConfigured: true, connected: false, expiresAt: ZERO, pending: false, deviceExpiresAt: ZERO, pollInterval: 5, ...o });
const exclusion = (o: Partial<ImportListExclusion> = {}): ImportListExclusion => ({ id: 1, mediaType: 'movie', tmdbId: 603, tvdbId: 0, title: 'The Matrix', year: 1999, createdAt: ZERO, ...o });

interface Setup { lists?: ImportList[] | Error; trakt?: TraktStatus; plex?: boolean; exclusions?: ImportListExclusion[] }
async function mount(s: Setup = {}) {
    spy(spyOn(API.importLists, 'list').mockImplementation((async () => { if (s.lists instanceof Error) throw s.lists; return s.lists ?? []; }) as never));
    spy(spyOn(API, 'get').mockResolvedValue([{ id: 4, name: 'HD' }] as never));
    spy(spyOn(API.importLists.trakt, 'status').mockResolvedValue(s.trakt ?? trakt()));
    spy(spyOn(API.importLists.plex, 'status').mockResolvedValue({ configured: s.plex ?? false }));
    spy(spyOn(API.importLists.exclusions, 'list').mockResolvedValue(s.exclusions ?? []));
    const el = document.createElement('settings-lists') as SettingsLists;
    document.body.appendChild(el);
    await settle();
    return el;
}
const settle = async () => { for (let i = 0; i < 4; i++) await new Promise(r => setTimeout(r, 0)); };

// Searches the section and the shadow roots of its account and exclusion parts.
function roots(el: Element): ShadowRoot[] {
    const found: ShadowRoot[] = [el.shadowRoot!];
    for (let i = 0; i < found.length; i++) found[i].querySelectorAll('*').forEach(n => { if (n.shadowRoot && n.tagName.startsWith('LISTS-')) found.push(n.shadowRoot); });
    return found;
}
const all = <T extends Element>(el: Element, selector: string): T[] => roots(el).flatMap(r => [...r.querySelectorAll<T>(selector)]);
const text = (el: Element) => roots(el).map(r => r.textContent).join(' ').replace(/\s+/g, ' ');
const btn = (el: Element, label: string) => all<HTMLButtonElement>(el, 'button').find(b => b.textContent?.trim() === label || b.getAttribute('aria-label') === label)!;
const field = <T extends HTMLElement = HTMLInputElement>(el: Element, name: string) => all<T>(el, `[name="${name}"]`)[0];
const type = (el: Element, name: string, value: string) => {
    const input = field(el, name);
    input.value = value;
    input.dispatchEvent(new Event('input', { bubbles: true }));
};
const choose = (el: Element, name: string, value: string) => {
    const select = field<HTMLSelectElement>(el, name);
    select.value = value;
    select.dispatchEvent(new Event('change', { bubbles: true }));
};

// Long timers are captured instead of run, so tests step polling by hand.
function fakeTimers() {
    const realSetTimeout = globalThis.setTimeout;
    const scheduled: { fn: () => void; ms: number }[] = [];
    spy(spyOn(globalThis, 'setTimeout').mockImplementation(((fn: () => void, ms?: number) => {
        if (ms && ms >= 1000) { scheduled.push({ fn, ms }); return 0; }
        return realSetTimeout(fn, ms);
    }) as never));
    return scheduled;
}

test('validation mirrors the server rules', () => {
    const draft = { ...blankList(), name: ' Picks ' };
    expect(buildListInput(draft)).toEqual({ input: { ...draft, name: 'Picks' } });
    expect(buildListInput({ ...draft, name: '' })).toHaveProperty('errors.name');
    expect(buildListInput({ ...draft, name: 'x'.repeat(101) })).toHaveProperty('errors.name');
    expect(buildListInput({ ...draft, kind: 'trakt_list', source: 'just-a-slug' })).toHaveProperty('errors.source');
    expect(buildListInput({ ...draft, kind: 'trakt_list', source: 'user/my-list' })).toHaveProperty('input.source', 'user/my-list');
    expect(buildListInput({ ...draft, kind: 'imdb_list', source: 'tt0133093' })).toHaveProperty('errors.source');
    expect(buildListInput({ ...draft, kind: 'imdb_list', source: 'ur12345678' })).toHaveProperty('input');
    expect(buildListInput({ ...draft, kind: 'tmdb_keyword', source: 'abc' })).toHaveProperty('errors.source');
    expect(buildListInput({ ...draft, rootFolderPath: 'media/movies' })).toHaveProperty('errors.rootFolderPath');
    // Kinds without a source drop a stale one; collections stay movies with a valid monitor.
    expect(normalizeDraft({ ...draft, source: '123' }).source).toBe('');
    expect(normalizeDraft({ ...draft, kind: 'tmdb_collection', mediaType: 'show', monitor: 'future' })).toMatchObject({ mediaType: 'movie', monitor: 'all' });
});

test('status line covers never, synced counts and errors', () => {
    const now = Date.parse('2026-12-06T12:00:00Z');
    expect(listStatus(list(), now)).toEqual({ text: 'Never synced', tone: 'mute' });
    expect(listStatus(list({ lastStatus: 'ok', lastSyncAt: '2026-12-06T10:00:00Z', lastFound: 40, lastAdded: 3, lastExisting: 5, lastExcluded: 2 }), now).text).toBe('Synced 2 h ago · 40 found, 3 added, 5 existing, 2 excluded');
    expect(listStatus(list({ lastStatus: 'error', lastError: 'trakt: 401' }), now)).toEqual({ text: 'Sync failed: trakt: 401', tone: 'signal' });
});

test('shows loading, then the empty state with an add action', async () => {
    let finish!: (l: ImportList[]) => void;
    spy(spyOn(API.importLists, 'list').mockImplementationOnce(() => new Promise<ImportList[]>(r => { finish = r; })));
    const el = document.createElement('settings-lists') as SettingsLists;
    spy(spyOn(API, 'get').mockResolvedValue([] as never));
    spy(spyOn(API.importLists.trakt, 'status').mockResolvedValue(trakt()));
    spy(spyOn(API.importLists.plex, 'status').mockResolvedValue({ configured: false }));
    spy(spyOn(API.importLists.exclusions, 'list').mockResolvedValue([]));
    document.body.appendChild(el);
    await settle();
    expect(el.shadowRoot!.querySelector('ds-state')?.getAttribute('kind')).toBe('loading');
    finish([]);
    await settle();
    expect(el.shadowRoot!.querySelector('ds-state')?.getAttribute('heading')).toBe('No lists yet');
    expect(btn(el, 'Add list')).toBeDefined();
    expect(text(el)).toContain('Titles you exclude are never added by a list.');
});

test('a failed load shows the error with retry', async () => {
    const el = await mount({ lists: new Error('import lists unavailable') });
    expect(el.shadowRoot!.querySelector('ds-state')?.getAttribute('message')).toBe('import lists unavailable');
    expect(btn(el, 'Try again')).toBeDefined();
});

test('renders each list with its kind, status and error text', async () => {
    const el = await mount({ lists: [
        list({ lastStatus: 'ok', lastSyncAt: new Date(Date.now() - 7_200_000).toISOString(), lastFound: 40, lastAdded: 3, lastExcluded: 2 }),
        list({ id: 4, name: 'Collection', kind: 'tmdb_collection', source: '10', lastStatus: 'error', lastError: 'TMDb timed out' }),
    ] });
    expect(all(el, 'li.item').length).toBe(2);
    expect(text(el)).toContain('Trakt watchlist · Movies');
    expect(text(el)).toContain('Synced 2 h ago · 40 found, 3 added, 2 excluded');
    expect(all(el, '.meta.signal')[0].textContent).toBe('Sync failed: TMDb timed out');
});

test('the form blocks a bad source inline, then shows a server error', async () => {
    const el = await mount();
    const create = spy(spyOn(API.importLists, 'create').mockRejectedValue(new Error('invalid import list: source is not valid')));
    btn(el, 'Add list').click();
    await settle();
    type(el, 'name', 'Picks');
    choose(el, 'kind', 'imdb_list');
    await settle();
    expect(text(el)).toContain('ls012345678 or ur12345678 (must be public)');
    type(el, 'source', 'tt123');
    btn(el, 'Save').click();
    await settle();
    expect(create).not.toHaveBeenCalled();
    expect(text(el)).toContain('Enter an IMDb list ID');
    expect(field(el, 'source').getAttribute('aria-invalid')).toBe('true');
    type(el, 'source', 'ls012345678');
    btn(el, 'Save').click();
    await settle();
    expect(create).toHaveBeenCalledTimes(1);
    expect(all(el, 'form [role="alert"]')[0].textContent).toContain('source is not valid');
});

test('creating sends the full payload and adds the row; the section is dirty until then', async () => {
    const el = await mount();
    const create = spy(spyOn(API.importLists, 'create').mockResolvedValue(list({ id: 9, name: 'Sci-fi', kind: 'tmdb_keyword', source: '9882', mediaType: 'show' })));
    btn(el, 'Add list').click();
    await settle();
    type(el, 'name', 'Sci-fi');
    expect(el.dirty).toBe(true);
    choose(el, 'kind', 'tmdb_keyword');
    await settle();
    type(el, 'source', '9882');
    choose(el, 'mediaType', 'show');
    await settle();
    choose(el, 'monitor', 'future');
    choose(el, 'qualityProfileId', '4');
    choose(el, 'syncIntervalMinutes', '1440');
    type(el, 'rootFolderPath', '/media/tv');
    await settle();
    btn(el, 'Save').click();
    await settle();
    expect(create.mock.calls[0][0]).toEqual({ name: 'Sci-fi', kind: 'tmdb_keyword', source: '9882', mediaType: 'show', enabled: true, qualityProfileId: 4, rootFolderPath: '/media/tv', monitor: 'future', searchOnAdd: true, syncIntervalMinutes: 1440 });
    expect(text(el)).toContain('Sci-fi added.');
    expect(all(el, 'li.item').length).toBe(1);
    expect(el.dirty).toBe(false);
});

test('a Trakt watchlist hints that Trakt must be connected', async () => {
    const el = await mount({ trakt: trakt({ connected: false }) });
    btn(el, 'Add list').click();
    await settle();
    expect(text(el)).toContain('Connect your Trakt account');
});

test('sync now stays busy while the queued sync runs, then shows the new status', async () => {
    const timers = fakeTimers();
    const before = list({ lastStatus: 'ok', lastSyncAt: '2026-12-01T00:00:00Z', lastFound: 1, lastAdded: 1 });
    const el = await mount({ lists: [before] });
    spy(spyOn(API.importLists, 'sync').mockResolvedValue({ ...before, nextSyncAt: new Date().toISOString() }));
    const done = list({ lastStatus: 'ok', lastSyncAt: new Date().toISOString(), lastFound: 5, lastAdded: 5 });
    const refetch = spy(spyOn(API.importLists, 'list').mockResolvedValueOnce([before]).mockResolvedValueOnce([done]));
    refetch.mockClear();
    btn(el, 'Sync Watchlist now').click();
    await settle();
    expect(btn(el, 'Sync Watchlist now').textContent).toContain('Syncing');
    expect(timers.map(t => t.ms)).toEqual([2000]);
    timers.shift()!.fn();
    await settle();
    expect(refetch).toHaveBeenCalledTimes(1);
    expect(btn(el, 'Sync Watchlist now').textContent).toContain('Syncing');
    expect(timers.length).toBe(1);
    timers.shift()!.fn();
    await settle();
    expect(timers.length).toBe(0);
    expect(btn(el, 'Sync Watchlist now').textContent).toBe('Sync now');
    expect(all(el, 'li.item .status')[0].textContent).toBe('Synced just now · 5 found, 5 added');
});

test('sync watching gives up after about two minutes and stops when the section closes', async () => {
    const timers = fakeTimers();
    const el = await mount({ lists: [list()] });
    spy(spyOn(API.importLists, 'sync').mockResolvedValue(list()));
    const refetch = spy(spyOn(API.importLists, 'list').mockResolvedValue([list()]));
    refetch.mockClear();
    btn(el, 'Sync Watchlist now').click();
    await settle();
    for (let i = 0; i < 60; i++) { timers.shift()!.fn(); await settle(); }
    expect(refetch).toHaveBeenCalledTimes(60);
    expect(timers.length).toBe(0);
    expect(text(el)).toContain('Watchlist is still syncing.');
    btn(el, 'Sync Watchlist now').click();
    await settle();
    const pending = timers.shift()!;
    el.remove();
    pending.fn();
    await settle();
    expect(refetch).toHaveBeenCalledTimes(60);
});

test('removing a list asks first and only deletes after confirmation', async () => {
    const el = await mount({ lists: [list()] });
    const remove = spy(spyOn(API.importLists, 'remove').mockResolvedValue(undefined));
    btn(el, 'Edit Watchlist').click();
    await settle();
    btn(el, 'Remove').click();
    await settle();
    expect(remove).not.toHaveBeenCalled();
    expect(text(el)).toContain('Watchlist will be removed');
    btn(el, 'Remove list').click();
    await settle();
    expect(remove).toHaveBeenCalledWith(3);
    expect(all(el, 'li.item').length).toBe(0);
});

test('the Trakt device flow shows the code, polls, and stops once connected', async () => {
    const scheduled = fakeTimers();
    const el = await mount();
    spy(spyOn(API.importLists.trakt, 'startDevice').mockResolvedValue(trakt({ pending: true, userCode: 'ABCD1234', verificationUrl: 'https://trakt.tv/activate', pollInterval: 7 })));
    const poll = spy(spyOn(API.importLists.trakt, 'poll')
        .mockResolvedValueOnce(trakt({ pending: true, userCode: 'ABCD1234', verificationUrl: 'https://trakt.tv/activate', pollInterval: 7 }))
        .mockResolvedValueOnce(trakt({ connected: true })));
    btn(el, 'Connect Trakt').click();
    await settle();
    expect(all(el, '.code')[0].textContent).toBe('ABCD1234');
    expect(all<HTMLAnchorElement>(el, 'a[href="https://trakt.tv/activate"]').length).toBe(1);
    expect(scheduled.map(s => s.ms)).toEqual([7000]);
    scheduled.shift()!.fn();
    await settle();
    expect(poll).toHaveBeenCalledTimes(1);
    expect(scheduled.length).toBe(1);
    scheduled.shift()!.fn();
    await settle();
    expect(poll).toHaveBeenCalledTimes(2);
    expect(scheduled.length).toBe(0);
    expect(text(el)).toContain('Connected');
    expect(btn(el, 'Disconnect')).toBeDefined();
});

test('an expired Trakt code shows the message and returns to Connect', async () => {
    const el = await mount({ trakt: trakt({ pending: true, userCode: 'XY', pollInterval: 5 }) });
    spy(spyOn(API.importLists.trakt, 'poll').mockRejectedValue(new Error('the Trakt code expired; start again')));
    const part = all<HTMLElement & { poll(): Promise<void> }>(el, 'lists-trakt')[0];
    await part.poll();
    await settle();
    expect(text(el)).toContain('the Trakt code expired; start again');
    expect(btn(el, 'Connect Trakt')).toBeDefined();
});

test('the Trakt secret and Plex token are write-only', async () => {
    const el = await mount({ plex: true });
    expect(field(el, 'traktSecret').value).toBe('');
    expect(field(el, 'traktSecret').getAttribute('placeholder')).toBe('Saved');
    const save = spy(spyOn(API.importLists.plex, 'save').mockResolvedValue({ configured: true }));
    expect(field(el, 'plexToken').value).toBe('');
    expect(text(el)).toContain('Token saved');
    type(el, 'plexToken', 'secret-token');
    await settle();
    expect(el.dirty).toBe(true);
    btn(el, 'Replace token').click();
    await settle();
    expect(save).toHaveBeenCalledWith('secret-token');
    expect(field(el, 'plexToken').value).toBe('');
    expect(text(el)).not.toContain('secret-token');
});

test('removing the Plex token asks first', async () => {
    const el = await mount({ plex: true });
    const remove = spy(spyOn(API.importLists.plex, 'remove').mockResolvedValue({ configured: false }));
    btn(el, 'Remove').click();
    await settle();
    expect(remove).not.toHaveBeenCalled();
    btn(el, 'Remove token').click();
    await settle();
    expect(remove).toHaveBeenCalled();
    expect(text(el)).toContain('No token saved');
});

test('exclusions can be added and removed after confirmation', async () => {
    const el = await mount({ exclusions: [exclusion()] });
    expect(text(el)).toContain('The Matrix (1999)');
    expect(text(el)).toContain('Movie · TMDb 603');
    const add = spy(spyOn(API.importLists.exclusions, 'add').mockResolvedValue(exclusion({ id: 2, mediaType: 'show', tmdbId: 1399, title: 'Game of Thrones', year: 2011 })));
    type(el, 'exclusionTmdbId', 'abc');
    btn(el, 'Exclude title').click();
    await settle();
    expect(add).not.toHaveBeenCalled();
    expect(text(el)).toContain('Enter a numeric TMDb ID, a TVDB ID, or both.');
    choose(el, 'exclusionMediaType', 'show');
    type(el, 'exclusionTmdbId', '1399');
    type(el, 'exclusionTitle', 'Game of Thrones');
    type(el, 'exclusionTmdbId', '');
    type(el, 'exclusionTvdbId', '121361');
    btn(el, 'Exclude title').click();
    await settle();
    expect(add).toHaveBeenLastCalledWith({ mediaType: 'show', tmdbId: 0, tvdbId: 121361, title: 'Game of Thrones' });
    type(el, 'exclusionTmdbId', '1399');
    type(el, 'exclusionTitle', 'Game of Thrones');
    btn(el, 'Exclude title').click();
    await settle();
    expect(add).toHaveBeenLastCalledWith({ mediaType: 'show', tmdbId: 1399, tvdbId: 0, title: 'Game of Thrones' });
    expect(all(el, 'lists-exclusions')[0].shadowRoot!.querySelectorAll('li.item').length).toBe(2);
    const remove = spy(spyOn(API.importLists.exclusions, 'remove').mockResolvedValue(undefined));
    btn(el, 'Remove exclusion The Matrix (1999)').click();
    await settle();
    expect(remove).not.toHaveBeenCalled();
    btn(el, 'Remove exclusion').click();
    await settle();
    expect(remove).toHaveBeenCalledWith(1);
    expect(all(el, 'lists-exclusions')[0].shadowRoot!.querySelectorAll('li.item').length).toBe(1);
});
