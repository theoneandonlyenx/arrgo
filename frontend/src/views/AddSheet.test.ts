import { afterEach, beforeEach, expect, test } from 'bun:test';

await import('./AddSheet');

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } });
const profiles = [{ id: 1, name: 'Any' }, { id: 2, name: 'HD-1080p' }, { id: 3, name: 'Ultra-HD' }];

let routes: Record<string, (init?: RequestInit) => Response>;
let calls: Array<{ url: string; init?: RequestInit }>;
const realFetch = globalThis.fetch;

beforeEach(() => {
    calls = [];
    routes = {
        '/admin/quality-profiles': () => json(profiles),
        '/admin/movie/lookup': () => json([{ id: 100, title: 'Dune', release_date: '2021-10-22', poster_path: '/d.jpg' }, { id: 101, title: 'Dune 1984', release_date: '1984-12-14' }]),
        '/admin/shows/lookup': () => json([{ tmdbId: 200, title: 'Dune: Prophecy', year: 2024 }]),
        '/admin/movie': () => json([{ id: 9, tmdbId: 101, title: 'Dune 1984' }]),
        '/admin/shows': () => json([]),
        '/admin/rootfolders': () => json([
            { id: 1, mediaType: 'movie', path: '/movies', isDefault: true }, { id: 2, mediaType: 'show', path: '/tv', isDefault: true },
        ]),
    };
    globalThis.fetch = (async (url: string, init?: RequestInit) => {
        calls.push({ url: String(url), init });
        const hit = Object.keys(routes).sort((a, b) => b.length - a.length).find(k => String(url).includes(k));
        if (!hit) throw new Error(`unmocked ${url}`);
        return routes[hit](init);
    }) as typeof fetch;
});
afterEach(() => { globalThis.fetch = realFetch; document.body.innerHTML = ''; });

const tick = async (el: any, n = 4) => { for (let i = 0; i < n; i++) { await new Promise(r => setTimeout(r, 0)); await el.updateComplete; } };
async function mount() {
    const el = document.createElement('add-sheet') as any;
    document.body.appendChild(el);
    await el.updateComplete;
    return el;
}
async function type(el: any, term: string) {
    const input = el.shadowRoot.querySelector('input.search') as HTMLInputElement;
    input.value = term;
    input.dispatchEvent(new Event('input'));
    await el.search?.call(el);
    await tick(el);
}
const text = (el: any) => (el.shadowRoot.textContent + [...el.shadowRoot.querySelectorAll('ds-state')].map((s: Element) => ` ${s.getAttribute('heading')} ${s.getAttribute('message')}`).join('')).replace(/\s+/g, ' ');
const click = (el: any, sel: string) => (el.shadowRoot.querySelector(sel) as HTMLElement).click();

test('opens from open() and from window open-add, with one listener', async () => {
    const el = await mount();
    window.dispatchEvent(new CustomEvent('open-add'));
    await tick(el);
    expect(el.shadowRoot.querySelector('dialog').open).toBe(true);
    expect(text(el)).toContain('Search for a title');
    el.close();
    el.open();
    expect(el.shadowRoot.querySelector('dialog').open).toBe(true);
    el.remove();
    window.dispatchEvent(new CustomEvent('open-add')); // removed: must not throw or reopen
});

test('short queries do not search; results show year, kind and the right pill', async () => {
    const el = await mount();
    el.open(); await tick(el);
    await type(el, 'd');
    expect(calls.some(c => c.url.includes('lookup'))).toBe(false);
    await type(el, 'dune');
    const rows = [...el.shadowRoot.querySelectorAll('.result')] as HTMLElement[];
    expect(rows.map(r => r.querySelector('.title')!.textContent)).toEqual(['Dune', 'Dune: Prophecy', 'Dune 1984']);
    expect(rows[0].textContent).toContain('2021 · Movie');
    expect(rows[1].textContent).toContain('2024 · Show');
    expect(rows[0].querySelector('button.pill')?.textContent).toBe('Add');
    const inLib = rows[2].querySelector('a.pill')!;
    expect(inLib.textContent).toBe('In library');
    expect(inLib.getAttribute('href')).toBe('#movie/9');
});

test('empty results, total failure and partial failure each say so', async () => {
    const el = await mount();
    el.open(); await tick(el);
    routes['/admin/movie/lookup'] = () => json([]);
    routes['/admin/shows/lookup'] = () => json([]);
    await type(el, 'zzzz');
    expect(text(el)).toContain('No results for zzzz');

    routes['/admin/movie/lookup'] = () => json('no', 500);
    routes['/admin/shows/lookup'] = () => json('no', 500);
    await type(el, 'dune');
    expect(el.shadowRoot.querySelector('ds-state')?.getAttribute('kind')).toBe('error');

    routes['/admin/shows/lookup'] = () => json([{ tmdbId: 200, title: 'Dune: Prophecy', year: 2024 }]);
    click(el, 'ds-state .btn');
    await tick(el);
    expect(text(el)).toContain('Movie results are unavailable');
    expect(el.shadowRoot.querySelectorAll('.result').length).toBe(1);
});

test('add expands the row with real profiles, defaulting to profile 1, and posts the choice', async () => {
    const el = await mount();
    el.open(); await tick(el);
    await type(el, 'dune');
    click(el, '.result button.pill');
    await tick(el);
    const options = [...el.shadowRoot.querySelectorAll('.seg button')] as HTMLElement[];
    expect(options.map(o => o.textContent)).toEqual(['Any', '1080p', '2160p']);
    expect(options[0].getAttribute('aria-checked')).toBe('true');
    expect(text(el)).toContain('ArrGo searches now and tells you if it needs you.');
    options[2].click();
    await tick(el);
    routes['/admin/movie'] = () => json({ id: 42, tmdbId: 100 });
    click(el, '.btn.primary');
    await tick(el);
    const post = calls.find(c => c.init?.method === 'POST')!;
    expect(post.url).toContain('/admin/movie');
    expect(JSON.parse(String(post.init!.body))).toMatchObject({ tmdbId: 100, title: 'Dune', year: 2021, qualityProfileId: 3, monitored: true, rootFolderPath: '/movies', addOptions: { searchForMovie: true } });
    expect(text(el)).toContain('Added.');
    expect(el.shadowRoot.querySelector('.form a.btn')?.getAttribute('href')).toBe('#movie/42');
    expect(el.shadowRoot.querySelector('.result a.pill')?.textContent).toBe('In library');
});

test('a failed add keeps the form open, says nothing was added, and can be retried', async () => {
    const el = await mount();
    el.open(); await tick(el);
    await type(el, 'dune');
    click(el, '.result button.pill');
    await tick(el);
    routes['/admin/movie'] = () => json('boom', 500);
    click(el, '.btn.primary');
    await tick(el);
    expect(el.shadowRoot.querySelector('.notice[role=alert]')?.textContent).toContain('Nothing was added');
    expect((el.shadowRoot.querySelector('.btn.primary') as HTMLButtonElement).disabled).toBe(false);
    routes['/admin/movie'] = () => json({ id: 5 });
    click(el, '.btn.primary');
    await tick(el);
    expect(text(el)).toContain('Added.');
});

test('adding a show posts to /admin/shows with the shows folder', async () => {
    const el = await mount();
    el.open(); await tick(el);
    await type(el, 'dune');
    const rows = [...el.shadowRoot.querySelectorAll('.result')] as HTMLElement[];
    (rows[1].querySelector('button.pill') as HTMLElement).click();
    await tick(el);
    routes['/admin/shows'] = () => json({ id: 77 });
    click(el, '.btn.primary');
    await tick(el);
    const post = calls.find(c => c.init?.method === 'POST')!;
    expect(post.url).toEndWith('/admin/shows');
    expect(JSON.parse(String(post.init!.body))).toMatchObject({ tmdbId: 200, rootFolderPath: '/tv', monitoringMode: 'all' });
    expect(el.shadowRoot.querySelector('.form a.btn')?.getAttribute('href')).toBe('#show/77');
});

test('quality profiles failing disables adding and offers retry', async () => {
    routes['/admin/quality-profiles'] = () => json('no', 500);
    const el = await mount();
    el.open(); await tick(el);
    await type(el, 'dune');
    click(el, '.result button.pill');
    await tick(el);
    expect(text(el)).toContain('Could not load quality options');
    expect((el.shadowRoot.querySelector('.btn.primary') as HTMLButtonElement).disabled).toBe(true);
    routes['/admin/quality-profiles'] = () => json(profiles);
    click(el, '.form .btn.ghost');
    await tick(el);
    expect((el.shadowRoot.querySelector('.btn.primary') as HTMLButtonElement).disabled).toBe(false);
});

test('with several roots of a type a select appears, defaulting to the default root, and its choice is posted', async () => {
    routes['/admin/rootfolders'] = () => json([
        { id: 1, mediaType: 'movie', path: '/movies', isDefault: false }, { id: 3, mediaType: 'movie', path: '/movies4k', isDefault: true },
        { id: 2, mediaType: 'show', path: '/tv', isDefault: true },
    ]);
    const el = await mount();
    el.open(); await tick(el);
    await type(el, 'dune');
    click(el, '.result button.pill');
    await tick(el);
    const select = el.shadowRoot.querySelector('select.root') as HTMLSelectElement;
    expect([...select.options].map(o => o.value)).toEqual(['/movies', '/movies4k']);
    expect(select.value).toBe('/movies4k');
    select.value = '/movies';
    select.dispatchEvent(new Event('change'));
    await tick(el);
    routes['/admin/movie'] = () => json({ id: 42, tmdbId: 100 });
    click(el, '.btn.primary');
    await tick(el);
    const post = calls.find(c => c.init?.method === 'POST')!;
    expect(JSON.parse(String(post.init!.body))).toMatchObject({ rootFolderPath: '/movies' });
});

test('a single root shows no select', async () => {
    const el = await mount();
    el.open(); await tick(el);
    await type(el, 'dune');
    click(el, '.result button.pill');
    await tick(el);
    expect(el.shadowRoot.querySelector('select.root')).toBeNull();
});
