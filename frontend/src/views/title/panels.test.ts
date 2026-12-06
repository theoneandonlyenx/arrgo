import { afterEach, expect, test } from 'bun:test';
import type { SubtitleCandidate, SubtitleOwnerMedia } from '../../types';
import { buttonWith, deepAll, deepText, mockFetch, plain, restoreFetch, settle } from './test-helpers';

const { TitleSearch, searchFailures, searchSummary } = await import('./Search');
const { TitleSubtitles } = await import('./Subtitles');
const { TitleReleases } = await import('./Releases');

console.error = () => {};
let host: HTMLElement | undefined;
afterEach(() => { host?.remove(); host = undefined; restoreFetch(); });
const mount = async <T extends HTMLElement>(tag: string, props: Record<string, unknown>) => {
    const el = document.createElement(tag) as T;
    Object.assign(el, props);
    document.body.append(el);
    host = el;
    await settle(el as unknown as { updateComplete: Promise<unknown> });
    return el;
};

const attempt = { id: 1, searchRunId: 1, sequence: 1, query: 'dune 2024', category: 'movies', page: 1, indexers: ['a', 'b'], sources: [], durationMs: 1800, errors: { b: 'timeout' }, candidateCount: 23, nextAction: 'stop_accepted_candidate', startedAt: '2026-12-01T13:00:00', finishedAt: '2026-12-01T13:00:02' };

test('search summaries are sentences and failures name the indexer', () => {
    expect(searchSummary(attempt)).toBe('Searched 2 indexers, found 23 releases.');
    expect(searchSummary({ ...attempt, indexers: ['a'], candidateCount: 0 })).toBe('Searched 1 indexer, found nothing.');
    expect(searchFailures(attempt)).toEqual(['b timed out']);
});

test('search tools: run a search, load history and the kept releases only when opened', async () => {
    const calls = mockFetch([
        ['POST', /intents\/77\/search$/, {}],
        ['GET', /intents\/77\/search-history$/, [attempt]],
        ['GET', /intents\/77\/reservoir$/, [{ id: 1, intentId: 77, infoHash: 'x', title: 'Dune.2160p', indexers: ['a'], sources: [], accepted: false, rejectReason: 'pre_retail_source', score: 3, rank: 4, policyVersion: 1, firstSeenAt: '', lastSeenAt: '' }]],
    ]);
    let changed = 0;
    const el = await mount<InstanceType<typeof TitleSearch>>('title-search', { intentId: 77 });
    el.addEventListener('changed', () => changed++);
    expect(calls).toHaveLength(0);
    buttonWith(el.shadowRoot!, 'Search again')!.click();
    await settle(el);
    expect(calls.find(c => c.method === 'POST')?.body).toEqual({ trigger: 'manual' });
    expect(changed).toBe(1);
    expect(deepText(el.shadowRoot!)).toContain('Searching again.');
    const [history, pool] = [...el.shadowRoot!.querySelectorAll('details')];
    history.open = true; history.dispatchEvent(new Event('toggle'));
    pool.open = true; pool.dispatchEvent(new Event('toggle'));
    await settle(el);
    const text = deepText(el.shadowRoot!);
    expect(text).toContain('Searched 2 indexers, found 23 releases.');
    expect(text).toContain('b timed out.');
    expect(text).toContain('Dune.2160p');
    expect(text).toContain('Pre-retail source');
});

test('search tools say so when history fails, and stay hidden without an intent', async () => {
    mockFetch([['GET', /search-history$/, plain('no', 500)]]);
    const el = await mount<InstanceType<typeof TitleSearch>>('title-search', { intentId: 5 });
    const history = el.shadowRoot!.querySelector('details')!;
    history.open = true; history.dispatchEvent(new Event('toggle'));
    await settle(el);
    expect(deepAll(el.shadowRoot!, 'ds-state[kind="error"]')).toHaveLength(1);
    el.intentId = 0;
    await settle(el);
    expect(el.shadowRoot!.querySelector('button')).toBeNull();
});

const media = (over: Partial<SubtitleOwnerMedia> = {}): SubtitleOwnerMedia => ({
    media: { verifiedMediaFileId: 77, path: '/media/Dune.mkv', digest: '', title: '', year: 0, season: 0, episode: 0, originalAudio: '', audioKnown: false, embeddedTracks: null, importedTracks: null, episodes: [] },
    wanted: [{ variant: { language: 'en', kind: 'full', hearingImpaired: false }, state: 'satisfied', source: '', reasonCode: '', explanation: '' }, { variant: { language: 'nl', kind: 'full', hearingImpaired: false }, state: 'wanted', source: '', reasonCode: '', explanation: '' }],
    files: [{ id: 5, language: 'en', kind: 'full', path: '/media/Dune.en.srt', providerId: 1, provenance: 'provider', digest: '', format: 'srt', state: 'active', candidateId: 1 }],
    operations: null, ...over,
});
const cand = (id: number, over: Partial<SubtitleCandidate> = {}): SubtitleCandidate => ({ id, verifiedMediaFileId: 77, providerRecordId: 1, provider: 'OpenSubs', language: 'nl', kind: 'full', hearingImpaired: false, downloadCount: 0, rating: 0, release: `Rel${id}`, releaseGroup: '', mediaHash: '', title: '', year: 0, season: 0, episode: 0, runtimeSeconds: 0, score: 50, confidence: 'high', rejected: false, rejectionReason: null, evidence: '', ...over });

const subRoutes = (extra: Parameters<typeof mockFetch>[0] = []) => mockFetch([
    ['GET', /owners\/movie\/5\/media$/, [media()]],
    ['GET', /media\/77\/candidates$/, [cand(1), cand(2, { rejected: true, rejectionReason: ['rejected: wrong runtime'] })]],
    ['GET', /assignments\/movie\/5$/, { id: 1, ownerKind: 'movie', ownerId: 5, profileId: 1, monitored: true, profileRevision: 1 }],
    ['GET', /subtitles\/profiles$/, []], ['GET', /subtitles\/providers$/, []],
    ['GET', /subtitles\/status$/, { blockers: [{ code: 'x', severity: 'blocking', summary: 'No provider is enabled.', action: 'Enable one in Settings.' }] }],
    ...extra,
]);

test('subtitles: plain coverage, blockers, candidates with download and a confirmed override', async () => {
    const calls = subRoutes([
        ['POST', /candidates\/1\/download$/, { path: '/media/Dune.nl.srt' }],
        ['POST', /candidates\/2\/override$/, { path: '/media/Dune.nl.srt' }],
    ]);
    const el = await mount<InstanceType<typeof TitleSubtitles>>('title-subtitles', { ownerKind: 'movie', ownerId: 5 });
    let text = deepText(el.shadowRoot!);
    expect(text).toContain('English found. Dutch missing. ArrGo keeps trying.');
    expect(text).toContain('No provider is enabled. Enable one in Settings.');
    expect(text).toContain('/media/Dune.en.srt');
    expect(text).toContain('Best match');
    buttonWith(el.shadowRoot!, 'Download')!.click();
    await settle(el, 10);
    expect(calls.find(c => c.url.endsWith('/candidates/1/download'))).toBeDefined();
    expect(deepText(el.shadowRoot!)).toContain('Subtitle downloaded.');

    buttonWith(el.shadowRoot!, 'Override…')!.click();
    await settle(el);
    expect(calls.some(c => c.url.endsWith('/override'))).toBe(false);
    (deepAll(el.shadowRoot!, '#confirm button').find(b => b.textContent === 'Force it') as HTMLElement).click();
    await settle(el, 10);
    expect(calls.some(c => c.url.endsWith('/candidates/2/override'))).toBe(true);
});

test('subtitles: removing an imported file asks first', async () => {
    const calls = subRoutes([['DELETE', /subtitles\/files\/5$/, {}]]);
    const el = await mount<InstanceType<typeof TitleSubtitles>>('title-subtitles', { ownerKind: 'movie', ownerId: 5 });
    buttonWith(el.shadowRoot!, 'Remove')!.click();
    await settle(el);
    expect(calls.some(c => c.method === 'DELETE')).toBe(false);
    expect(deepText(el.shadowRoot!)).toContain('This removes /media/Dune.en.srt.');
    (deepAll(el.shadowRoot!, '#confirm button').find(b => b.textContent === 'Remove file') as HTMLElement).click();
    await settle(el, 10);
    expect(calls.some(c => c.method === 'DELETE' && c.url.endsWith('/files/5'))).toBe(true);
});

test('subtitles: toggling automatic fetching patches the assignment; failure puts the switch back', async () => {
    const calls = subRoutes([['PATCH', /assignments\/movie\/5$/, plain('Subtitle provider is unavailable.', 503)]]);
    const el = await mount<InstanceType<typeof TitleSubtitles>>('title-subtitles', { ownerKind: 'movie', ownerId: 5 });
    const box = el.shadowRoot!.querySelector('input[type="checkbox"]') as HTMLInputElement;
    box.checked = false;
    box.dispatchEvent(new Event('change'));
    await settle(el, 10);
    expect(calls.find(c => c.method === 'PATCH')?.body).toEqual({ monitored: false });
    expect(box.checked).toBe(true);
    expect(deepText(el.shadowRoot!)).toContain('Subtitle provider is unavailable.');
});

test('subtitles: unavailable and empty states', async () => {
    mockFetch([['GET', /owners\/movie\/5\/media$/, plain('down', 500)]]);
    let el = await mount<InstanceType<typeof TitleSubtitles>>('title-subtitles', { ownerKind: 'movie', ownerId: 5 });
    expect(deepAll(el.shadowRoot!, 'ds-state[kind="error"]')).toHaveLength(1);
    el.remove();
    mockFetch([['GET', /owners\/movie\/5\/media$/, []]]);
    el = await mount<InstanceType<typeof TitleSubtitles>>('title-subtitles', { ownerKind: 'movie', ownerId: 5 });
    expect(deepText(el.shadowRoot!)).toContain('Nothing imported to check yet.');
});

test('releases: "Use this" only when allowed, the score is behind a disclosure, more are folded', async () => {
    const list = Array.from({ length: 7 }, (_, i) => ({ rank: i + 1, title: `Rel ${i + 1}`, score: 80 - i, accepted: true, selectable: true, components: i === 0 ? [{ name: 'quality', score: 12, detail: 'Matches' }] : undefined }));
    const el = await mount<InstanceType<typeof TitleReleases>>('title-releases', { candidates: list, canChoose: true });
    let picked = 0;
    el.addEventListener('choose', e => { picked = (e as CustomEvent).detail.rank; });
    expect(el.shadowRoot!.querySelectorAll('ul')[0].querySelectorAll('li')).toHaveLength(5);
    expect(deepText(el.shadowRoot!)).toContain('2 more releases');
    expect(el.shadowRoot!.querySelector('details.why')!.hasAttribute('open')).toBe(false);
    (el.shadowRoot!.querySelector('button') as HTMLElement).click();
    expect(picked).toBe(1);
    el.canChoose = false;
    el.reason = 'An active attempt must finish first.';
    await settle(el);
    expect(el.shadowRoot!.querySelector('button')).toBeNull();
    expect(deepText(el.shadowRoot!)).toContain('An active attempt must finish first.');
});
