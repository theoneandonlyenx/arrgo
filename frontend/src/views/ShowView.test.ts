import { afterAll, afterEach, expect, test } from 'bun:test';
import type { EpisodeOperations, EpisodeProjection, ShowDetail, ShowOperations } from '../types';
import { FakeSocket, buttonWith, deepAll, deepOne, deepText, installFakeSocket, mockFetch, plain, restoreFetch, settle } from './title/test-helpers';

const { ShowView } = await import('./ShowView');
type El = InstanceType<typeof ShowView>;

const ep = (season: number, n: number, status: EpisodeProjection['status'], title = `Episode ${n}`): EpisodeProjection =>
    ({ id: season * 100 + n, showId: 4, seasonId: season, seasonNumber: season, episodeNumber: n, title, airDate: '2024-03-01', isSpecial: false, monitored: true, wanted: true, status });

const detail = (over: Partial<ShowDetail['show']> = {}, seasons?: ShowDetail['seasons']): ShowDetail => ({
    show: { id: 4, tmdbId: 1, title: 'Severance', year: 2022, network: 'Apple TV+', monitored: true, qualityProfileId: 1, watchOrder: 'standard', monitoringMode: 'all', addedAt: '', ...over },
    seasons: seasons ?? [
        { season: { id: 1, showId: 4, seasonNumber: 1, airedEpisodeCount: 3, monitored: true }, episodes: [ep(1, 1, 'available', 'Good News About Hell'), ep(1, 2, 'available'), ep(1, 3, 'available')] },
        { season: { id: 2, showId: 4, seasonNumber: 2, airedEpisodeCount: 3, monitored: true }, episodes: [ep(2, 1, 'available'), ep(2, 2, 'failed', 'Goodbye, Mrs. Selvig'), ep(2, 3, 'missing')] },
    ],
    wanted: { mode: 'all', wanted: 2, total: 6, frontier: [ep(2, 2, 'failed')] },
});

const showOps = (over: Partial<ShowOperations> = {}): ShowOperations => ({
    show: { id: 4, tmdbId: 1, title: 'Severance', year: 2022, monitored: true },
    episodes: [{ season: 2, episode: 2, title: 'Goodbye', monitored: true, status: 'failed', state: 'intent.needs_attention', reason: '', hasAttempt: true, currentQuality: '1080p' }],
    timeline: [{ state: 'intent.needs_attention', reason: 'needs_attention_all_rejected', occurredAt: '2026-12-01T13:02:00' }],
    actions: [{ name: 'cancel_show', label: 'Cancel show', enabled: true }],
    ...over,
});

const episodeOps = (over: Partial<EpisodeOperations> = {}): EpisodeOperations => ({
    show: { id: 4, tmdbId: 1, title: 'Severance', year: 2022, monitored: true },
    episode: { season: 2, episode: 2, title: 'Goodbye', monitored: true, status: 'failed' },
    state: 'intent.needs_attention', reason: 'needs_attention_all_rejected', version: 9, automationPaused: false,
    candidates: [{ rank: 1, title: 'Severance.S02E02.1080p', score: 70, accepted: true, selectable: true }],
    timeline: [{ state: 'intent.needs_attention', reason: '', occurredAt: '2026-12-01T13:02:00' }],
    quality: {}, actions: [{ name: 'retry', label: 'Retry now', enabled: true }, { name: 'choose_candidate', label: 'Choose candidate', enabled: true }],
    ...over,
});

console.error = () => {};
let el: El | undefined;
const uninstall = installFakeSocket();
afterEach(() => { el?.remove(); el = undefined; restoreFetch(); });
afterAll(uninstall);

async function mount(d: ShowDetail | Response = detail(), extra: Parameters<typeof mockFetch>[0] = [], ops: ShowOperations | Response = showOps()) {
    const calls = mockFetch([
        ['GET', /^\/admin\/shows\/4$/, d],
        ['GET', /^\/admin\/shows\/4\/operations$/, ops],
        ['GET', /^\/admin\/shows\/4\/readiness$/, { frontier: [{}], stalled: [] }],
        ...extra,
    ]);
    el = document.createElement('show-view') as El;
    document.body.append(el);
    el.showId = 4;
    await settle(el);
    return calls;
}

test('needs you leads, with the sentence, the meter only when downloading, and seasons below', async () => {
    await mount();
    const root = el!.shadowRoot!;
    const hero = deepOne(root, 'title-hero')!;
    expect(hero.getAttribute('eyebrow')).toBe('Needs you');
    expect(hero.hasAttribute('signal')).toBe(true);
    const text = deepText(root);
    expect(text).toContain('Severance');
    expect(text).toContain('2022 · Show · Apple TV+');
    expect(text).toContain('4 of 6 episodes are in your library. One episode is stuck and needs you.');
    expect(text).toContain('Season 1');
    expect(text).toContain('3 of 3 in library');
    expect(text).toContain('1 of 3 in library · 1 need you');
    expect(deepOne(root, '[role="progressbar"]')).toBeNull();
    const [s1, s2] = deepAll(root, 'show-seasons').flatMap(s => deepAll(s.shadowRoot!, 'details')) as HTMLDetailsElement[];
    expect(s1.hasAttribute('open')).toBe(false);
    expect(s2.hasAttribute('open')).toBe(true);
    expect(text).toContain('Next up: S02E02');
});

test('downloading shows a thin meter of how much is in the library', async () => {
    await mount(detail({}, [{ season: { id: 1, showId: 4, seasonNumber: 1, airedEpisodeCount: 4, monitored: true }, episodes: [ep(1, 1, 'available'), ep(1, 2, 'available'), ep(1, 3, 'downloading'), ep(1, 4, 'missing')] }]), [], showOps({ episodes: [] }));
    const bar = deepOne(el!.shadowRoot!, '[role="progressbar"]')!;
    expect(bar.getAttribute('aria-valuenow')).toBe('50');
    expect(deepOne(el!.shadowRoot!, 'title-hero')!.getAttribute('eyebrow')).toBe('Downloading');
});

test('an episode opens into its own story and runs actions with its own version', async () => {
    const calls = await mount(detail(), [
        ['GET', /seasons\/2\/episodes\/2\/operations$/, episodeOps()],
        ['GET', /\/timeline$/, { showId: 4, episodes: [{ season: 2, episode: 2, intentId: 55, searches: [], attempts: [], imports: [], transitions: [], versions: [] }] }],
        ['POST', /seasons\/2\/episodes\/2\/operations\/retry$/, episodeOps({ state: 'intent.searching', actions: [] })],
    ]);
    const row = deepAll(el!.shadowRoot!, 'button.ep').find(b => b.textContent!.includes('Goodbye, Mrs. Selvig')) as HTMLElement;
    expect(row.getAttribute('aria-expanded')).toBe('false');
    row.click();
    await settle(el, 10);
    expect(row.getAttribute('aria-expanded')).toBe('true');
    const text = deepText(el!.shadowRoot!);
    expect(text).toContain('Needs you');
    expect(text).toContain('Severance.S02E02.1080p');
    expect(calls.some(c => c.url.endsWith('/seasons/2/episodes/2/operations'))).toBe(true);
    buttonWith(el!.shadowRoot!, 'Retry now')!.click();
    await settle(el, 10);
    const post = calls.find(c => c.method === 'POST')!;
    expect(post.body).toMatchObject({ version: 9 });
    expect(deepText(el!.shadowRoot!)).toContain('Looking again.');
});

test('a stale episode reloads and says it changed', async () => {
    const calls = await mount(detail(), [
        ['GET', /seasons\/2\/episodes\/2\/operations$/, episodeOps()],
        ['POST', /operations\/retry$/, plain('episode operation target is stale', 409)],
    ]);
    (deepAll(el!.shadowRoot!, 'button.ep').find(b => b.textContent!.includes('Goodbye')) as HTMLElement).click();
    await settle(el, 10);
    buttonWith(el!.shadowRoot!, 'Retry now')!.click();
    await settle(el, 10);
    expect(deepText(el!.shadowRoot!)).toContain('This episode changed while you were looking. Showing the latest.');
    expect(calls.filter(c => c.url.endsWith('/episodes/2/operations') && c.method === 'GET').length).toBeGreaterThanOrEqual(2);
});

test('stopping monitoring asks first, then cancels the show', async () => {
    const calls = await mount(detail(), [['POST', /\/shows\/4\/cancel$/, {}]]);
    buttonWith(el!.shadowRoot!, 'Stop monitoring…')!.click();
    await settle(el);
    expect(calls.some(c => c.method === 'POST')).toBe(false);
    const go = deepAll(el!.shadowRoot!, '#stop button').find(b => b.textContent === 'Stop monitoring') as HTMLElement;
    go.click();
    await settle(el, 10);
    expect(calls.find(c => c.method === 'POST')?.url).toBe('/admin/shows/4/cancel');
    expect(deepText(el!.shadowRoot!)).toContain('Stopped. Nothing was deleted.');
});

test('the monitoring sheet saves a mode, and start-from needs valid numbers', async () => {
    const calls = await mount(detail(), [['POST', /\/shows\/4\/monitoring$/, detail({ monitoringMode: 'missing' })]]);
    buttonWith(el!.shadowRoot!, 'Monitoring: All episodes')!.click();
    await settle(el);
    const radios = deepAll(el!.shadowRoot!, '#monitoring input[type="radio"]') as HTMLInputElement[];
    expect(radios).toHaveLength(6);
    radios[3].dispatchEvent(new Event('change'));
    await settle(el);
    const season = deepOne(el!.shadowRoot!, '#monitoring input[type="number"]') as HTMLInputElement;
    season.value = '-1';
    season.dispatchEvent(new Event('input'));
    (deepAll(el!.shadowRoot!, '#monitoring button').find(b => b.textContent === 'Save') as HTMLElement).click();
    await settle(el);
    expect(deepText(el!.shadowRoot!)).toContain('Enter a season (0 or more) and an episode (1 or more).');
    expect(calls.some(c => c.method === 'POST')).toBe(false);
    radios[2].dispatchEvent(new Event('change'));
    await settle(el);
    (deepAll(el!.shadowRoot!, '#monitoring button').find(b => b.textContent === 'Save') as HTMLElement).click();
    await settle(el, 10);
    expect(calls.find(c => c.method === 'POST')?.body).toEqual({ mode: 'missing' });
    expect(deepText(el!.shadowRoot!)).toContain('Now monitoring: Missing only.');
});

test('next-episodes mode saves how many to keep ready and where to start', async () => {
    const calls = await mount(detail(), [['POST', /\/shows\/4\/monitoring$/, detail({ monitoringMode: 'next', nextCount: 10 })]]);
    buttonWith(el!.shadowRoot!, 'Monitoring: All episodes')!.click();
    await settle(el);
    const radios = deepAll(el!.shadowRoot!, '#monitoring input[type="radio"]') as HTMLInputElement[];
    radios[4].dispatchEvent(new Event('change'));
    await settle(el);
    const [count] = deepAll(el!.shadowRoot!, '#monitoring input[type="number"]') as HTMLInputElement[];
    count.value = '10';
    count.dispatchEvent(new Event('input'));
    (deepAll(el!.shadowRoot!, '#monitoring button').find(b => b.textContent === 'Save') as HTMLElement).click();
    await settle(el, 10);
    expect(calls.find(c => c.method === 'POST')?.body).toMatchObject({ mode: 'next', nextCount: 10, startFromEpisode: 1 });
});

test('ticking an episode or a range asks for exactly those episodes', async () => {
    const calls = await mount(detail(), [['POST', /\/shows\/4\/episodes\/monitor$/, detail()]]);
    const pick = deepOne(el!.shadowRoot!, 'input.pick') as HTMLInputElement;
    pick.checked = !pick.checked;
    pick.dispatchEvent(new Event('change'));
    await settle(el, 10);
    const first = calls.find(c => c.method === 'POST')?.body as { episodeIds: number[]; monitored: boolean };
    expect(first.episodeIds).toHaveLength(1);
    expect(first.monitored).toBe(pick.checked);
    const want = deepAll(el!.shadowRoot!, '.range button').find(b => b.textContent === 'Want') as HTMLElement;
    want.click();
    await settle(el, 10);
    expect(calls.filter(c => c.method === 'POST')[1]?.body).toMatchObject({ from: 1, to: 10, monitored: true });
});

test('an unmonitored show offers Start monitoring as the one primary', async () => {
    const calls = await mount(detail({ monitored: false }), [['POST', /\/shows\/4\/monitoring$/, detail()]], showOps({ actions: [{ name: 'cancel_show', label: 'Cancel show', enabled: false, disabledReason: 'This show is not monitored.' }] }));
    const start = buttonWith(el!.shadowRoot!, 'Start monitoring')!;
    expect(start.className).toContain('primary');
    expect(deepText(el!.shadowRoot!)).toContain('not monitored, so ArrGo is not fetching anything');
    expect(buttonWith(el!.shadowRoot!, 'Stop monitoring…')).toBeUndefined();
    start.click();
    await settle(el, 10);
    expect(calls.find(c => c.method === 'POST')?.body).toEqual({ mode: 'all' });
});

test('removing a show asks first and returns to the library', async () => {
    const calls = await mount(detail(), [['DELETE', /\/shows\/4\?/, {}]]);
    buttonWith(el!.shadowRoot!, 'Remove show…')!.click();
    await settle(el);
    expect(calls.some(c => c.method === 'DELETE')).toBe(false);
    (deepAll(el!.shadowRoot!, '#remove button').find(b => b.textContent === 'Remove show') as HTMLElement).click();
    await settle(el, 10);
    expect(calls.some(c => c.method === 'DELETE' && c.url === '/admin/shows/4?deleteFiles=true&cancelSeerr=true')).toBe(true);
    expect(window.location.hash).toBe('#library/shows');
});

test('a removal that could not finish everything says what is left', async () => {
    window.location.hash = '#show/4';
    await mount(detail(), [['DELETE', /\/shows\/4\?/, { warnings: ['Seerr did not remove request 7: offline'] }]]);
    buttonWith(el!.shadowRoot!, 'Remove show…')!.click();
    await settle(el);
    (deepAll(el!.shadowRoot!, '#remove button').find(b => b.textContent === 'Remove show') as HTMLElement).click();
    await settle(el, 10);
    expect(deepText(el!.shadowRoot!)).toContain('Seerr did not remove request 7: offline');
    expect(window.location.hash).toBe('#show/4');
});

test('episode activity failing is a partial state, not a dead page', async () => {
    await mount(detail(), [], plain('boom', 500));
    const text = deepText(el!.shadowRoot!);
    expect(text).toContain('Episode activity is unavailable right now.');
    expect(text).toContain('Season 2');
    expect(text).toContain('History is unavailable right now.');
});

test('loading failure, missing show and reconnecting', async () => {
    await mount(plain('boom', 500));
    expect(deepOne(el!.shadowRoot!, 'ds-state[kind="error"]')).not.toBeNull();
    el!.remove();
    await mount(plain('Show not found', 404));
    expect(deepText(el!.shadowRoot!)).toContain('This show is not in ArrGo');
    el!.remove();
    await mount();
    expect(deepOne(el!.shadowRoot!, 'a.back')!.getAttribute('href')).toBe('#library/shows');
    FakeSocket.all.at(-1)!.onclose!();
    await settle(el);
    expect(deepText(el!.shadowRoot!)).toContain('Reconnecting for live updates');
});
