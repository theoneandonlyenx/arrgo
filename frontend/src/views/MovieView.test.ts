import { afterAll, afterEach, expect, test } from 'bun:test';
import type { MovieOperations } from '../types';
import { FakeSocket, buttonWith, deepAll, deepOne, deepText, installFakeSocket, mockFetch, plain, restoreFetch, settle } from './title/test-helpers';

const { MovieView } = await import('./MovieView');
type El = InstanceType<typeof MovieView>;

const ops = (over: Partial<MovieOperations> = {}): MovieOperations => ({
    movie: { id: 12, title: 'Dune: Part Two', year: 2024, monitored: true, hasFile: false, available: false, overview: 'Paul Atreides unites with the Fremen.' },
    state: 'intent.attempting', reason: '', version: 3, automationPaused: false,
    attempt: { number: 1, state: 'active', reason: '', progress: 0.72, release: 'Dune.Part.Two.2024.2160p.WEB-DL', speed: 19_083_264, eta: 840, sizeBytes: 41_227_000_000, seeds: 214 },
    candidates: [
        { rank: 1, title: 'Dune.Part.Two.2024.2160p.WEB-DL', score: 92, accepted: true, selectable: false },
        { rank: 2, title: '2160p.BluRay.REMUX', score: 88, accepted: true, selectable: true, components: [{ name: 'quality', score: 30, detail: '2160p matches your profile' }] },
        { rank: 3, title: 'Dune.CAM', score: 1, accepted: false, selectable: false, reason: 'pre_retail_source' },
    ],
    timeline: [{ state: 'intent.attempting', reason: 'attempt_add_succeeded', occurredAt: '2026-12-01T13:02:00' }, { state: 'intent.searching', reason: '', occurredAt: '2026-12-01T13:00:00' }],
    quality: { profile: '2160p', explanation: 'Awaiting an eligible release.' },
    actions: [
        { name: 'try_another_release', label: 'Try another release', enabled: true },
        { name: 'pause_automation', label: 'Pause automation', enabled: true },
        { name: 'choose_candidate', label: 'Choose candidate', enabled: false, disabledReason: 'An active attempt must finish before choosing another candidate.' },
        { name: 'cancel_intent', label: 'Cancel fulfillment', enabled: true },
    ],
    external: [],
    ...over,
});

console.error = () => {};
let el: El | undefined;
const uninstall = installFakeSocket();
afterEach(() => { el?.remove(); el = undefined; restoreFetch(); });
afterAll(uninstall);

async function mount(operations: MovieOperations | Response, extra: Parameters<typeof mockFetch>[0] = []) {
    const calls = mockFetch([
        ['GET', /^\/admin\/movie\/12\/operations$/, operations],
        ['GET', /^\/admin\/movie\/12$/, { id: 12, fulfillmentIntentId: 77 }],
        ...extra,
    ]);
    el = document.createElement('movie-view') as El;
    document.body.append(el);
    el.movieId = 12;
    await settle(el);
    return calls;
}

test('shows loading first, then the downloading story in plain words', async () => {
    globalThis.fetch = (() => new Promise(() => {})) as unknown as typeof fetch;
    el = document.createElement('movie-view') as El;
    document.body.append(el);
    el.movieId = 12;
    await el.updateComplete;
    expect(deepOne(el.shadowRoot!, 'ds-state[kind="loading"]')).not.toBeNull();
    el.remove();

    await mount(ops());
    const text = deepText(el!.shadowRoot!);
    expect(text).toContain('Downloading');
    expect(text).toContain('Dune: Part Two');
    expect(text).toContain('2024 · Movie · 2160p profile');
    expect(text).toContain('Downloading at 18.2 MB/s, about 14m left.');
    expect(text).toContain('72%');
    expect(text).toContain('Dune.Part.Two.2024.2160p.WEB-DL');
    expect(text).toContain('38.4 GB · 214 seeds');
    expect(text).toContain('2160p.BluRay.REMUX');
    expect(text).toContain('1 rejected');
    expect(text).toContain('Searching for a release.');
    expect(text).toContain('Paul Atreides');
    expect(deepOne(el!.shadowRoot!, '[role="progressbar"]')?.getAttribute('aria-valuenow')).toBe('72');
});

test('a release cannot be picked while a download is active, and the page says why', async () => {
    await mount(ops());
    expect(buttonWith(el!.shadowRoot!, 'Use this')).toBeUndefined();
    expect(deepText(el!.shadowRoot!)).toContain('An active attempt must finish before choosing another candidate.');
    expect(buttonWith(el!.shadowRoot!, 'Choose a release…')).toBeUndefined();
});

test('needs you: signal eyebrow, an ink primary fix, destructive actions quiet', async () => {
    await mount(ops({
        state: 'intent.needs_attention', reason: 'needs_attention_no_candidates', attempt: undefined, candidates: [],
        actions: [{ name: 'retry', label: 'Retry now', enabled: true }, { name: 'pause_automation', label: 'Pause automation', enabled: false, disabledReason: 'Downloader health is degraded.' }, { name: 'cancel_intent', label: 'Cancel fulfillment', enabled: true }],
    }));
    const hero = deepOne(el!.shadowRoot!, 'title-hero')!;
    expect(hero.getAttribute('eyebrow')).toBe('Needs you');
    expect(hero.hasAttribute('signal')).toBe(true);
    expect(buttonWith(el!.shadowRoot!, 'Retry now')!.className).toContain('primary');
    expect(buttonWith(el!.shadowRoot!, 'Cancel fulfillment')!.className).toContain('danger');
    expect(buttonWith(el!.shadowRoot!, 'Pause automation')).toBeUndefined();
    expect(deepText(el!.shadowRoot!)).toContain('Not available right now: Downloader health is degraded.');
    expect(deepText(el!.shadowRoot!)).toContain('No other releases yet');
});

test('running an action sends the version it was shown, then shows the result', async () => {
    const calls = await mount(ops({ state: 'intent.needs_attention', attempt: undefined, candidates: [], actions: [{ name: 'retry', label: 'Retry now', enabled: true }] }),
        [['POST', /operations\/retry$/, ops({ state: 'intent.searching', attempt: undefined, candidates: [], actions: [] })]]);
    buttonWith(el!.shadowRoot!, 'Retry now')!.click();
    await settle(el);
    const post = calls.find(c => c.method === 'POST')!;
    expect(post.url).toBe('/admin/movie/12/operations/retry');
    expect(post.body).toMatchObject({ version: 3 });
    expect(deepText(el!.shadowRoot!)).toContain('Looking again.');
    expect(deepOne(el!.shadowRoot!, 'title-hero')!.getAttribute('eyebrow')).toBe('Wanted');
});

test('a stale version reloads the movie and says it changed', async () => {
    const calls = await mount(ops(), [['POST', /operations\/pause_automation$/, plain('movie operation target is stale', 409)]]);
    buttonWith(el!.shadowRoot!, 'Pause automation')!.click();
    await settle(el);
    expect(deepText(el!.shadowRoot!)).toContain('This movie changed while you were looking. Showing the latest.');
    expect(calls.filter(c => c.url.endsWith('/operations') && c.method === 'GET')).toHaveLength(2);
});

test('cancelling fulfillment asks first and only then sends the command', async () => {
    const calls = await mount(ops(), [['POST', /operations\/cancel_intent$/, ops({ state: 'intent.cancelled', attempt: undefined, actions: [] })]]);
    buttonWith(el!.shadowRoot!, 'Cancel fulfillment')!.click();
    await settle(el);
    expect(calls.some(c => c.method === 'POST')).toBe(false);
    expect(deepText(el!.shadowRoot!)).toContain('Cancel fulfillment?');
    const confirm = deepAll(el!.shadowRoot!, '#confirm button').find(b => b.textContent === 'Cancel fulfillment') as HTMLElement;
    confirm.click();
    await settle(el);
    expect(calls.find(c => c.method === 'POST')?.url).toBe('/admin/movie/12/operations/cancel_intent');
    expect(deepOne(el!.shadowRoot!, 'title-hero')!.getAttribute('eyebrow')).toBe('Cancelled');
});

test('when the server allows it, "Use this" picks a specific release by rank', async () => {
    const wanted = ops({
        state: 'intent.wanted', attempt: undefined,
        actions: [{ name: 'retry', label: 'Retry now', enabled: true }, { name: 'choose_candidate', label: 'Choose candidate', enabled: true }],
    });
    const calls = await mount(wanted, [['POST', /operations\/choose_candidate$/, ops({ attempt: undefined, actions: [] })]]);
    expect(buttonWith(el!.shadowRoot!, 'Choose a release…')).toBeDefined();
    const use = deepAll(el!.shadowRoot!, 'title-releases').flatMap(r => deepAll(r.shadowRoot!, 'button')).find(b => b.textContent === 'Use this') as HTMLElement;
    use.click();
    await settle(el);
    expect(calls.find(c => c.method === 'POST')?.body).toMatchObject({ version: 3, candidateRank: 2 });
    expect(deepText(el!.shadowRoot!)).toContain('Using that release.');
});

test('in your library: no meter, no fix buttons, the movie file is not a download', async () => {
    await mount(ops({ state: 'intent.fulfilled', attempt: undefined, candidates: [], movie: { id: 12, title: 'Dune: Part Two', year: 2024, monitored: true, hasFile: true, available: true }, actions: [] }));
    const text = deepText(el!.shadowRoot!);
    expect(text).toContain('In library');
    expect(text).toContain('In your library.');
    expect(deepOne(el!.shadowRoot!, '[role="progressbar"]')).toBeNull();
    expect(text).toContain('Imported earlier');
});

test('failure and missing states offer the way out', async () => {
    await mount(plain('boom', 500));
    expect(deepOne(el!.shadowRoot!, 'ds-state[kind="error"]')).not.toBeNull();
    expect(buttonWith(el!.shadowRoot!, 'Try again')).toBeDefined();
    el!.remove();
    await mount(plain('Movie not found', 404));
    expect(deepText(el!.shadowRoot!)).toContain('This movie is not in ArrGo');
    expect((buttonWith(el!.shadowRoot!, 'Back to the library') as HTMLAnchorElement).getAttribute('href')).toBe('#library/movies');
});

test('back link goes to the movie library; Seerr and degradation are explained', async () => {
    await mount(ops({
        degradation: { system: 'qBittorrent', reason: 'Last contact failed.' },
        external: [{ url: 'https://seerr.local/r/1', requester: 'sam', status: 'approved', divergence: [{ code: 'missing_remote', detectedAt: '' }] }],
    }));
    expect(deepOne(el!.shadowRoot!, 'a.back')!.getAttribute('href')).toBe('#library/movies');
    const text = deepText(el!.shadowRoot!);
    expect(text).toContain('qBittorrent is not responding: Last contact failed.');
    expect(text).toContain('Requested by sam');
    expect(buttonWith(el!.shadowRoot!, 'Refresh from Seerr')).toBeDefined();
});

test('minimum availability: says when searching starts, and changing it saves and reports failures', async () => {
    const future = new Date(Date.now() + 90 * 86400_000).toISOString();
    let fail = false;
    const calls = mockFetch([
        ['GET', /^\/admin\/movie\/12\/operations$/, ops()],
        ['GET', /^\/admin\/movie\/12$/, { id: 12, minimumAvailability: 'released', searchStartsAt: future, digitalReleaseAt: future }],
        ['PUT', /^\/admin\/movie\/12\/availability$/, (c: { body: any }) => fail ? plain('nope', 500) : { id: 12, minimumAvailability: c.body.minimumAvailability, awaitingReleaseDate: true }],
    ]);
    el = document.createElement('movie-view') as El;
    document.body.append(el);
    el.movieId = 12;
    await settle(el);
    expect(deepText(el.shadowRoot!)).toContain('based on the digital release');
    // happy-dom misreports select.value, so the choice is read from the movie the page holds.
    const select = deepOne(el.shadowRoot!, 'select#availability') as HTMLSelectElement;
    expect([...select.options].map(o => o.textContent)).toEqual(['Announced', 'In cinemas', 'Released']);
    expect(el.info?.minimumAvailability).toBe('released');

    select.value = 'inCinemas';
    select.dispatchEvent(new Event('change'));
    await settle(el);
    expect(calls.find(c => c.method === 'PUT')?.body).toEqual({ minimumAvailability: 'inCinemas' });
    expect(deepText(el.shadowRoot!)).toContain('Searching starts once TMDb lists a release date.');
    expect(deepText(el.shadowRoot!)).toContain('until the movie is in cinemas');

    fail = true;
    select.value = 'announced';
    select.dispatchEvent(new Event('change'));
    await settle(el);
    expect(deepText(el.shadowRoot!)).toContain('Could not change minimum availability');
    expect(el.info?.minimumAvailability).toBe('inCinemas');
    expect(calls.filter(c => c.method === 'PUT').length).toBe(2);
});

test('losing the live channel says so, and the page keeps its last good state', async () => {
    await mount(ops());
    expect(deepText(el!.shadowRoot!)).not.toContain('Reconnecting');
    FakeSocket.all.at(-1)!.onclose!();
    await settle(el);
    expect(deepText(el!.shadowRoot!)).toContain('Reconnecting for live updates');
    expect(deepText(el!.shadowRoot!)).toContain('Dune: Part Two');
});

test('a movie in the library leads with the file and folds other releases away', async () => {
    const base = ops();
    await mount(ops({ movie: { ...base.movie, hasFile: true } }));
    const sr = el!.shadowRoot!;
    const headings = [...sr.querySelectorAll('.cols h2')].map(h => h.textContent);
    expect(headings).toEqual(['Your copy', 'Subtitles', 'Request and settings', 'History', 'Other releases']);
    expect(sr.querySelector('#others details.fold')).not.toBeNull();
    expect(sr.querySelector('.lede')?.textContent).toContain('Paul Atreides');
    const heroActions = [...sr.querySelectorAll('title-hero [slot="actions"]')].map(b => b.textContent);
    expect(heroActions.some(t => t?.includes('Remove'))).toBe(false);
    expect(sr.querySelector('.remove button')?.textContent).toBe('Remove movie…');
});

test('a movie not yet in the library leads with the download and its releases', async () => {
    await mount(ops());
    const headings = [...el!.shadowRoot!.querySelectorAll('.cols h2')].map(h => h.textContent);
    expect(headings).toEqual(['Download', 'Other releases', 'Request and settings', 'History', 'Subtitles']);
    expect(el!.shadowRoot!.querySelector('#others details.fold')).toBeNull();
});
