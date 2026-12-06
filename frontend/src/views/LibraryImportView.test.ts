import { afterEach, beforeEach, expect, test } from 'bun:test';
import type { LibraryImportItem, LibraryImportOverview } from '../types';

const { POLL_MS } = await import('./LibraryImportView');

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } });
const item = (o: Partial<LibraryImportItem> = {}): LibraryImportItem => ({
    id: 1, mediaType: 'movie', rootPath: '/movies', path: '/movies/Dune', name: 'Dune', fileCount: 2, sizeBytes: 2048,
    state: 'matched', match: { tmdbId: 10, title: 'Dune', year: 2021 }, confidence: 'high', alternatives: [],
    monitored: true, importedFiles: 0, createdAt: '', updatedAt: '', ...o,
});
const overview = (items: LibraryImportItem[], movies = ['/movies']): LibraryImportOverview => ({ roots: { movies, shows: [] }, summary: {}, items });

type Call = { method: string; url: string; body: any };
let calls: Call[];
let routes: Record<string, (c: Call) => Response>;
let timers: Array<() => void>;
const realFetch = globalThis.fetch;
const realSetTimeout = globalThis.setTimeout;
const realClearTimeout = globalThis.clearTimeout;

beforeEach(() => {
    calls = [];
    timers = [];
    routes = { 'GET /admin/quality-profiles': () => json([{ id: 1, name: 'HD-1080p' }, { id: 2, name: 'Ultra-HD' }]) };
    globalThis.fetch = (async (url: string, init: RequestInit = {}) => {
        const call = { method: init.method ?? 'GET', url: String(url).replace(/^\/api/, ''), body: init.body ? JSON.parse(String(init.body)) : undefined };
        calls.push(call);
        const hit = routes[`${call.method} ${call.url.split('?')[0]}`];
        if (!hit) throw new Error(`unmocked ${call.method} ${call.url}`);
        return hit(call);
    }) as typeof fetch;
    // Only the view's poll timer is captured, so tests step polling by hand.
    globalThis.setTimeout = ((fn: () => void, ms?: number, ...a: unknown[]) => {
        if (ms === POLL_MS) { timers.push(fn); return fn; }
        return realSetTimeout(fn, ms, ...a);
    }) as unknown as typeof setTimeout;
    globalThis.clearTimeout = ((id: unknown) => {
        const at = timers.indexOf(id as () => void);
        if (at >= 0) timers.splice(at, 1); else realClearTimeout(id as never);
    }) as typeof clearTimeout;
});
afterEach(() => { globalThis.fetch = realFetch; globalThis.setTimeout = realSetTimeout; globalThis.clearTimeout = realClearTimeout; document.body.innerHTML = ''; });

const settle = async (el: any) => { for (let i = 0; i < 5; i++) { await new Promise(r => realSetTimeout(r, 0)); await el.updateComplete; } };
async function mount() {
    const el = document.createElement('library-import-view') as any;
    document.body.appendChild(el);
    await settle(el);
    return el;
}
const root = (el: any) => el.shadowRoot as ShadowRoot;
const text = (el: any) => (root(el).textContent! + [...root(el).querySelectorAll('ds-state')].map(s => ` ${s.getAttribute('heading')} ${s.getAttribute('message')}`).join('')).replace(/\s+/g, ' ');
const button = (el: any, label: string) => [...root(el).querySelectorAll('button')].find(b => b.textContent!.trim().startsWith(label) || b.getAttribute('aria-label')?.startsWith(label)) as HTMLButtonElement;
const click = async (el: any, label: string) => { button(el, label).click(); await settle(el); };

test('loading, then empty state with roots and a Scan button', async () => {
    routes['GET /admin/library-import'] = () => json(overview([]));
    const el = document.createElement('library-import-view') as any;
    document.body.appendChild(el);
    await el.updateComplete;
    expect(root(el).querySelector('ds-state')?.getAttribute('kind')).toBe('loading');
    await settle(el);
    expect(text(el)).toContain('Scan your library');
    expect(text(el)).toContain('/movies');
    expect(button(el, 'Scan')).toBeTruthy();
});

test('no media folders points to Settings', async () => {
    routes['GET /admin/library-import'] = () => json(overview([], []));
    const el = await mount();
    expect(text(el)).toContain('No media folders yet');
    expect(root(el).querySelector('a.btn.primary')?.getAttribute('href')).toBe('#settings/media');
});

test('load error offers a retry that recovers', async () => {
    let fail = true;
    routes['GET /admin/library-import'] = () => fail ? json({ error: 'boom' }, 500) : json(overview([item()]));
    const el = await mount();
    expect(root(el).querySelector('ds-state')?.getAttribute('kind')).toBe('error');
    fail = false;
    await click(el, 'Try again');
    expect(text(el)).toContain('Ready');
});

test('scan then loops match until nothing remains, then groups the list', async () => {
    const pending = [item({ id: 1, state: 'unmatched', match: null, confidence: undefined }), item({ id: 2, name: 'Heat', state: 'unmatched', match: null, confidence: undefined })];
    let scanned = false;
    let steps = 0;
    routes['GET /admin/library-import'] = () => json(overview(steps < 2 ? (scanned ? pending : []) : [
        item({ id: 1 }),
        item({ id: 2, name: 'Heat', match: { tmdbId: 11, title: 'Heat', year: 1995 }, confidence: 'medium' }),
        item({ id: 3, name: 'Odd', state: 'unmatched', match: null, confidence: undefined }),
        item({ id: 4, name: 'Old', state: 'skipped' }),
        item({ id: 5, name: 'Bad', state: 'failed', reason: 'disk full' }),
    ]));
    routes['POST /admin/library-import/scan'] = () => { scanned = true; return json(overview(pending)); };
    routes['POST /admin/library-import/match'] = () => { steps++; return json({ matched: 1, remaining: 2 - steps }); };
    const el = await mount();
    await click(el, 'Scan');
    expect(calls.filter(c => c.url === '/admin/library-import/match')).toHaveLength(2);
    const t = text(el);
    for (const h of ['Ready', 'Check', 'Needs a match', 'Failed', 'Skipped']) expect(t).toContain(h);
    expect(t).toContain('disk full');
    expect(t).toContain('2 files');
    expect(t).toContain('2.0 KB');
    expect(root(el).querySelector('.badge.medium')?.textContent).toBe('Likely');
});

test('a 503 while matching shows a clear message and Try again resumes', async () => {
    let up = false;
    routes['GET /admin/library-import'] = () => json(overview([item({ state: 'unmatched', match: null, confidence: undefined })]));
    routes['POST /admin/library-import/match'] = () => up ? json({ matched: 1, remaining: 0 }) : json({ error: 'x' }, 503);
    const el = await mount();
    await click(el, 'Match now');
    expect(text(el)).toContain('TMDb is not set up or not reachable');
    up = true;
    await click(el, 'Try again');
    expect(text(el)).not.toContain('TMDb is not set up');
});

test('change match from alternatives or search, skip and restore', async () => {
    let current = item({ id: 7, name: 'Dune.2021', match: { tmdbId: 10, title: 'Dune', year: 2021 }, confidence: 'low', alternatives: [{ tmdbId: 20, title: 'Dune', year: 1984 }] });
    routes['GET /admin/library-import'] = () => json(overview([current]));
    routes['PATCH /admin/library-import/items/7'] = c => {
        current = c.body.skip !== undefined ? { ...current, state: c.body.skip ? 'skipped' : 'matched' } : { ...current, match: { tmdbId: c.body.tmdbId, title: 'Dune', year: 1984 }, confidence: 'high' };
        return json(current);
    };
    routes['GET /admin/movie/lookup'] = () => json([{ id: 30, title: 'Dune: Part Two', release_date: '2024-03-01' }]);
    const el = await mount();
    expect(text(el)).toContain('Needs a match');

    await click(el, 'Change match for Dune.2021');
    expect(text(el)).toContain('Other likely titles');
    const input = root(el).querySelector('input[type=search]') as HTMLInputElement;
    input.value = 'Dune part two';
    input.dispatchEvent(new Event('input'));
    root(el).querySelector('form.find')!.dispatchEvent(new Event('submit', { cancelable: true }));
    await settle(el);
    expect(calls.find(c => c.url.startsWith('/admin/movie/lookup'))!.url).toContain('term=Dune%20part%20two');
    await click(el, 'Match to Dune: Part Two');
    expect(calls.find(c => c.method === 'PATCH')!.body).toEqual({ tmdbId: 30 });
    expect(text(el)).toContain('Ready');

    await click(el, 'Skip Dune.2021');
    expect(calls.filter(c => c.method === 'PATCH').at(-1)!.body).toEqual({ skip: true });
    expect(text(el)).toContain('Skipped');
    await click(el, 'Restore Dune.2021');
    expect(calls.find(c => c.method === 'PATCH' && c.body.skip === false)).toBeTruthy();
});

test('select all ready then Import sends the bulk request and polls until done', async () => {
    let items = [item({ id: 1 }), item({ id: 2, name: 'Heat', match: { tmdbId: 11, title: 'Heat', year: 1995 } }), item({ id: 3, name: 'Odd', confidence: 'medium' })];
    routes['GET /admin/library-import'] = () => json(overview(items));
    routes['POST /admin/library-import/import'] = () => {
        items = items.map(i => i.id < 3 ? { ...i, state: 'queued' as const } : i);
        return json({ queued: 2 });
    };
    const el = await mount();
    expect(root(el).querySelector('.bulk')).toBeNull();
    await click(el, 'Select all ready');
    expect(button(el, 'Import 2')).toBeTruthy();
    const monitored = [...root(el).querySelectorAll('.bulk input[type=checkbox]')][0] as HTMLInputElement;
    monitored.checked = false;
    monitored.dispatchEvent(new Event('change'));
    await click(el, 'Import 2');
    expect(calls.find(c => c.url === '/admin/library-import/import')!.body).toEqual({ itemIds: [1, 2], qualityProfileId: 1, monitored: false, monitoringMode: 'all' });
    expect(text(el)).toContain('Importing 2 titles');
    expect(text(el)).toContain('Importing 0 of 2');

    expect(timers).toHaveLength(1);
    items = items.map(i => i.id === 1 ? { ...i, state: 'imported' as const } : i);
    timers.pop()!();
    await settle(el);
    expect(text(el)).toContain('Importing 1 of 2');
    expect(timers).toHaveLength(1);

    items = items.map(i => ({ ...i, state: i.id < 3 ? 'imported' as const : i.state }));
    timers.pop()!();
    await settle(el);
    expect(text(el)).not.toContain('Importing 1 of 2');
    expect(timers).toHaveLength(0);
});

test('shows use the monitoring mode and stop polling on disconnect', async () => {
    const items = [item({ id: 1, mediaType: 'show', name: 'Andor', state: 'queued' }), item({ id: 2, mediaType: 'show', name: 'Lost' })];
    routes['GET /admin/library-import'] = () => json(overview(items));
    routes['POST /admin/library-import/import'] = () => json({ queued: 1 });
    const el = await mount();
    expect(timers).toHaveLength(1);
    await click(el, 'Movies');
    await click(el, 'Shows');
    await click(el, 'Select all ready');
    const mode = root(el).querySelector('select[aria-label="Monitor episodes"]') as HTMLSelectElement;
    mode.value = 'future';
    mode.dispatchEvent(new Event('change'));
    await click(el, 'Import 1');
    expect(calls.find(c => c.url === '/admin/library-import/import')!.body).toEqual({ itemIds: [2], qualityProfileId: 1, monitored: true, monitoringMode: 'future' });
    el.remove();
    expect(timers).toHaveLength(0);
});
