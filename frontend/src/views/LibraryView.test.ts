import { afterEach, beforeEach, expect, test } from 'bun:test';
import type { Movie } from '../types';

await import('./LibraryView');

class FakeSocket {
    static all: FakeSocket[] = [];
    onopen: (() => void) | null = null;
    onmessage: ((e: { data: string }) => void) | null = null;
    onclose: (() => void) | null = null;
    closed = false;
    constructor(public url: string) { FakeSocket.all.push(this); }
    close() { this.closed = true; }
}

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } });
const movie = (o: Partial<Movie> = {}): Movie => ({ id: 1, title: 'Dune', year: 2021, monitored: true, tmdbId: 10, hasFile: true, isAvailable: true, status: 'Downloaded', searchEligible: true, ...o });

let handlers: Record<string, () => Response>;
const realFetch = globalThis.fetch;

beforeEach(() => {
    FakeSocket.all = [];
    (globalThis as any).WebSocket = FakeSocket;
    handlers = { '/admin/downloads': () => json([]) };
    globalThis.fetch = (async (url: string) => {
        const hit = Object.keys(handlers).find(k => String(url).includes(k));
        if (!hit) throw new Error(`unmocked ${url}`);
        return handlers[hit]();
    }) as typeof fetch;
});
afterEach(() => { globalThis.fetch = realFetch; document.body.innerHTML = ''; });

const settle = async (el: HTMLElement & { updateComplete: Promise<boolean> }) => {
    for (let i = 0; i < 4; i++) { await new Promise(r => setTimeout(r, 0)); await el.updateComplete; }
};
async function mount(kind = 'movies') {
    const el = document.createElement('catalog-view') as any;
    el.kind = kind;
    document.body.appendChild(el);
    await settle(el);
    return el;
}
const text = (el: HTMLElement) => (el.shadowRoot!.textContent! + [...el.shadowRoot!.querySelectorAll('ds-state')].map(s => ` ${s.getAttribute('heading')} ${s.getAttribute('message')}`).join('')).replace(/\s+/g, ' ');

test('shows a loading state, then poster tiles linking to the title page', async () => {
    handlers['/admin/movie'] = () => json([movie({ posterPath: '/p.jpg' }), movie({ id: 2, title: 'Anora', hasFile: false, status: 'Missing (Monitored)' })]);
    const el = document.createElement('catalog-view') as any;
    document.body.appendChild(el);
    await el.updateComplete;
    expect(el.shadowRoot.querySelector('ds-state')?.getAttribute('kind')).toBe('loading');
    await settle(el);
    const links = [...el.shadowRoot.querySelectorAll('a.tile')] as HTMLAnchorElement[];
    expect(links.map(a => a.getAttribute('href'))).toEqual(['#movie/2', '#movie/1']);
    expect(el.shadowRoot.querySelector('img.poster')?.getAttribute('alt')).toBe('Dune');
    expect(text(el)).toContain('In library');
    expect(text(el)).toContain('Wanted');
    expect(el.shadowRoot.querySelector('.tab[aria-current="page"]')?.textContent).toBe('Movies');
});

test('empty library offers to add; failure offers retry and recovers', async () => {
    handlers['/admin/movie'] = () => json([]);
    let el = await mount();
    expect(text(el)).toContain('No movies yet');
    let opened = 0;
    window.addEventListener('open-add', () => opened++);
    (el.shadowRoot.querySelector('ds-state .btn.primary') as HTMLElement).click();
    expect(opened).toBe(1);

    handlers['/admin/movie'] = () => json({}, 500);
    document.body.innerHTML = '';
    el = await mount();
    expect(el.shadowRoot.querySelector('ds-state')?.getAttribute('kind')).toBe('error');
    handlers['/admin/movie'] = () => json([movie()]);
    (el.shadowRoot.querySelector('ds-state .btn') as HTMLElement).click();
    await settle(el);
    expect(el.shadowRoot.querySelectorAll('a.tile').length).toBe(1);
});

test('filters by title and state, with a way back from no matches', async () => {
    handlers['/admin/movie'] = () => json([movie(), movie({ id: 2, title: 'Anora', hasFile: false, status: 'Missing (Monitored)' })]);
    const el = await mount();
    const input = el.shadowRoot.querySelector('input[type=search]') as HTMLInputElement;
    input.value = 'zzz'; input.dispatchEvent(new Event('input'));
    await el.updateComplete;
    expect(text(el)).toContain('Nothing matches');
    (el.shadowRoot.querySelector('ds-state .btn') as HTMLElement).click();
    await el.updateComplete;
    expect(el.shadowRoot.querySelectorAll('a.tile').length).toBe(2);
    const wanted = [...el.shadowRoot.querySelectorAll('.chip')].find((c: any) => c.textContent.includes('Wanted')) as HTMLElement;
    wanted.click();
    await el.updateComplete;
    expect(el.shadowRoot.querySelectorAll('a.tile').length).toBe(1);
    expect(wanted.getAttribute('aria-pressed')).toBe('true');
});

test('live updates change tiles; losing the socket says reconnecting and reloads on return', async () => {
    let list = [movie()];
    handlers['/admin/movie'] = () => json(list);
    const el = await mount();
    const socket = FakeSocket.all[0];
    expect(socket.url).toContain('/api/admin/ws');
    socket.onopen!();
    socket.onmessage!({ data: JSON.stringify({ type: 'MovieAdded', payload: movie({ id: 3, title: 'Heat' }) }) });
    await el.updateComplete;
    expect(el.shadowRoot.querySelectorAll('a.tile').length).toBe(2);
    socket.onmessage!({ data: JSON.stringify({ type: 'MovieDeleted', payload: { id: 1 } }) });
    await el.updateComplete;
    expect(el.shadowRoot.querySelectorAll('a.tile').length).toBe(1);

    socket.onclose!();
    await el.updateComplete;
    expect(el.shadowRoot.querySelector('.live')?.textContent).toContain('Reconnecting');
    list = [movie({ id: 7, title: 'Reloaded' })];
    socket.onopen!(); // a fresh socket would call this; same handler path
    await settle(el);
    expect(el.shadowRoot.querySelector('.live')).toBeNull();
    expect(text(el)).toContain('Reloaded');
});

test('shows kind loads shows and a kind switch resets the list', async () => {
    handlers['/admin/shows'] = () => json([{ id: 4, tmdbId: 1, title: 'Andor', year: 2022, monitored: true, qualityProfileId: 1, watchOrder: 'standard', addedAt: '', status: 'Continuing (Monitored)' }]);
    handlers['/admin/movie'] = () => json([movie()]);
    const el = await mount('shows');
    expect(el.shadowRoot.querySelector('a.tile')?.getAttribute('href')).toBe('#show/4');
    el.kind = 'movies';
    await settle(el);
    expect(el.shadowRoot.querySelector('a.tile')?.getAttribute('href')).toBe('#movie/1');
});

test('closing the socket on removal stops reconnect attempts', async () => {
    handlers['/admin/movie'] = () => json([]);
    const el = await mount();
    const socket = FakeSocket.all[0];
    el.remove();
    expect(socket.closed).toBe(true);
    expect(socket.onclose).toBeNull();
});
