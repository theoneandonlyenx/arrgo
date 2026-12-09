import { afterEach, expect, spyOn, test } from 'bun:test';
import { API } from '../services/api';
import type { CutoffUnmetRecord, DownloadRow } from '../types';
import type { ActivityView } from './ActivityView';

await import('./ActivityView');
afterEach(() => {
    document.body.innerHTML = '';
    for (const s of [spyOn(API.downloads, 'list'), spyOn(API.fulfillment, 'history'), spyOn(API.wanted, 'cutoff'), spyOn(API.wanted, 'searchCutoff'), spyOn(API.wanted, 'searchAllCutoff')]) s.mockRestore();
});

const row = (o: Partial<DownloadRow> = {}): DownloadRow => ({ intentId: 1, state: 'intent.downloading', reason: '', active: true, automationPaused: false, ...o });
const movie = (id: number, title: string) => ({ mediaType: 'movie' as const, movie: { id, title, year: 2024 } });
const settle = async (el: ActivityView) => { await el.updateComplete; await new Promise(r => setTimeout(r, 0)); await el.updateComplete; };

const cutoffRecords = (): CutoffUnmetRecord[] => [
    { intentId: 11, kind: 'movie', movieId: 5, title: 'Dune', year: 2021, currentQuality: 'WEBDL-1080p', cutoffQuality: 'Bluray-1080p', profileName: 'HD-1080p' },
    { intentId: 12, kind: 'episode', showId: 7, season: 1, episode: 2, title: 'Severance', episodeTitle: 'Half Loop', currentQuality: 'HDTV-720p', cutoffQuality: 'WEBDL-1080p', profileName: 'HD-1080p' },
];

async function mount(rows: DownloadRow[] | Error, wide = false, cutoff: CutoffUnmetRecord[] | Error = cutoffRecords()) {
    spyOn(API.fulfillment, 'history').mockResolvedValue([]);
    spyOn(API.wanted, 'cutoff').mockImplementation((async () => { if (cutoff instanceof Error) throw cutoff; return { records: cutoff, total: cutoff.length }; }) as any);
    spyOn(API.downloads, 'list').mockImplementation((async () => { if (rows instanceof Error) throw rows; return rows; }) as any);
    const el = document.createElement('downloads-view') as ActivityView;
    document.body.appendChild(el);
    el.wide = wide;
    await settle(el);
    return el;
}
const root = (el: ActivityView) => el.shadowRoot!;
const text = (el: ActivityView) => root(el).textContent!.replace(/\s+/g, ' ');

const rows = () => [
    row({ intentId: 1, ...movie(1, 'Past Lives'), state: 'intent.needs_attention', active: false, reason: 'no_candidates' }),
    row({ intentId: 2, ...movie(2, 'Dune: Part Two'), attempt: { number: 1, state: 'attempt.active', reason: '', progress: 0.72, speed: 1048576, sizeBytes: 2147483648 } }),
    row({ intentId: 3, ...movie(3, 'Anora'), state: 'intent.fulfilled', active: false, finishedAt: '2026-11-30T10:00:00Z' }),
];

test('shows the header, tabs, scope counts and sectioned rows', async () => {
    const el = await mount(rows());
    expect(text(el)).toContain('Activity');
    expect(root(el).querySelector('a[href="#activity/logs"]')?.textContent).toBe('Logs');
    expect(root(el).querySelector('a[aria-current="page"]')?.textContent).toBe('Downloads');
    const chips = [...root(el).querySelectorAll('.chip')].map(c => c.textContent!.replace(/\s+/g, ''));
    expect(chips).toEqual(['Active1', 'Recent2', 'All3', 'Cutoffunmet2']);
    const t = text(el);
    expect(t).toContain('Needs you');
    expect(t).toContain('On its way');
    expect(t).toContain('Finished');
    expect(root(el).querySelector('.item .line.signal')?.textContent).toContain('No suitable release');
    expect(root(el).querySelector('[role="progressbar"]')?.getAttribute('aria-valuenow')).toBe('72');
});

test('empty, loading-failure and retry states', async () => {
    const empty = await mount([]);
    expect(root(empty).querySelector('ds-state')?.getAttribute('heading')).toBe('Nothing is downloading');
    document.body.innerHTML = '';
    const failed = await mount(new Error('down'));
    const s = root(failed).querySelector('ds-state')!;
    expect(s.getAttribute('kind')).toBe('error');
    expect(s.querySelector('button')?.textContent).toBe('Try again');
});

test('a failed refresh keeps the rows and says so', async () => {
    const el = await mount(rows());
    (API.downloads.list as any).mockImplementation(async () => { throw new Error('x'); });
    await el.load(true);
    await el.updateComplete;
    expect(el.stale).toBe(true);
    expect(text(el)).toContain('Could not refresh');
    expect(root(el).querySelectorAll('.item').length).toBe(3);
});

test('wide: selecting a row opens its detail in the right-hand pane', async () => {
    const el = await mount(rows(), true);
    expect(root(el).querySelector('aside')?.textContent).toContain('Pick a request');
    (root(el).querySelectorAll('.item')[0] as HTMLElement).click();
    await el.updateComplete;
    const detail = root(el).querySelector('aside intent-detail') as any;
    expect(detail.row.intentId).toBe(1);
    expect(root(el).querySelector('.item.selected')?.getAttribute('aria-current')).toBe('true');
    expect(root(el).querySelector('ds-sheet')).toBeNull();
});

test('narrow: selecting a row opens a sheet; closing it clears the selection', async () => {
    const el = await mount(rows(), false);
    (root(el).querySelectorAll('.item')[1] as HTMLElement).click();
    await el.updateComplete;
    const sheet = root(el).querySelector('ds-sheet') as any;
    expect(sheet.heading).toBe('Dune: Part Two');
    expect(sheet.querySelector('intent-detail')).not.toBeNull();
    sheet.dispatchEvent(new CustomEvent('close'));
    expect(el.selected).toBeNull();
});

test('live observations update progress in place and a terminal state reloads', async () => {
    const el = await mount(rows());
    (el as any).onMessage({ type: 'fulfillment.attempt.observed', payload: { intentId: 2, state: 'attempt.active', progress: 0.9 } });
    await el.updateComplete;
    expect(root(el).querySelector('[role="progressbar"]')?.getAttribute('aria-valuenow')).toBe('90');
    const calls = (API.downloads.list as any).mock.calls.length;
    (el as any).onMessage({ type: 'fulfillment.attempt.observed', payload: { intentId: 2, state: 'attempt.imported' } });
    await settle(el);
    expect((API.downloads.list as any).mock.calls.length).toBeGreaterThan(calls);
});

test('reconnecting is stated, and a changed event reloads and confirms', async () => {
    const el = await mount(rows());
    el.live = 'reconnecting';
    await el.updateComplete;
    expect(text(el)).toContain('Reconnecting');
    const calls = (API.downloads.list as any).mock.calls.length;
    window.dispatchEvent(new CustomEvent('changed'));
    await new Promise(r => setTimeout(r, 120));
    await el.updateComplete;
    expect((API.downloads.list as any).mock.calls.length).toBeGreaterThan(calls);
    expect(text(el)).toContain('Updated.');
});

test('switching scope loads that scope', async () => {
    const el = await mount(rows());
    (root(el).querySelectorAll('.chip')[1] as HTMLElement).click();
    await settle(el);
    expect(el.scope).toBe('recent');
    expect((API.downloads.list as any).mock.calls.some((c: any[]) => c[0] === 'recent')).toBe(true);
});

test('transfer details and release decisions sit in quiet disclosures', async () => {
    const el = await mount([row({ intentId: 5, ...movie(5, 'Heat'), attempt: { number: 2, state: 'attempt.active', reason: '', progress: 0.1, seeds: 3, healthState: 'suspect', healthReason: 'no_progress' },
        switchDecisions: [{ kind: 'trial', toRelease: 'B', fromScore: 1, toScore: 2, activationState: 'activated', occurredAt: '2026-01-01T00:00:00Z' }] })], true);
    (root(el).querySelector('.item') as HTMLElement).click();
    await el.updateComplete;
    const t = text(el);
    expect(t).toContain('Transfer details');
    expect(t).toContain('Seeds');
    expect(t).toContain('Release decisions');
    expect(root(el).querySelector('.health')?.textContent).toContain('stopped making progress');
});

const openCutoff = async (el: ActivityView) => {
    (root(el).querySelectorAll('.chip')[3] as HTMLElement).click();
    await settle(el);
};

test('cutoff unmet lists records that link to their title page', async () => {
    const el = await mount(rows());
    await openCutoff(el);
    expect(el.scope).toBe('cutoff');
    const items = [...root(el).querySelectorAll('li.cut')];
    expect(items.length).toBe(2);
    expect(items[0].querySelector('a')?.getAttribute('href')).toBe('#movie/5');
    expect(items[1].querySelector('a')?.getAttribute('href')).toBe('#show/7');
    expect(items[0].textContent).toContain('WEBDL-1080p → Bluray-1080p');
    expect(items[1].textContent).toContain('S01E02 · Half Loop');
});

test('a row search reports what it found, and search all says how many were queued', async () => {
    const el = await mount(rows());
    await openCutoff(el);
    let finish!: (v: { grabbed: boolean }) => void;
    spyOn(API.wanted, 'searchCutoff').mockImplementation(() => new Promise(r => { finish = r; }));
    const button = () => root(el).querySelector('li.cut button') as HTMLButtonElement;
    button().click();
    await el.updateComplete;
    expect(button().textContent).toBe('Searching…');
    expect(button().disabled).toBe(true);
    finish({ grabbed: true });
    await settle(el);
    expect((API.wanted.searchCutoff as any).mock.calls[0][0]).toBe(11);
    expect(root(el).querySelector('li.cut')?.textContent).toContain('Upgrade grabbed');

    (API.wanted.searchCutoff as any).mockResolvedValue({ grabbed: false });
    (root(el).querySelectorAll('li.cut button')[1] as HTMLButtonElement).click();
    await settle(el);
    expect(root(el).querySelectorAll('li.cut')[1].textContent).toContain('Nothing better yet');

    spyOn(API.wanted, 'searchAllCutoff').mockResolvedValue({ queued: 2 });
    ([...root(el).querySelectorAll('button')].find(b => b.textContent === 'Search all') as HTMLButtonElement).click();
    await settle(el);
    expect(text(el)).toContain('Queued 2 searches');
});

test('cutoff unmet: empty and error states', async () => {
    const empty = await mount(rows(), false, []);
    await openCutoff(empty);
    expect(root(empty).querySelector('ds-state')?.getAttribute('heading')).toBe('Everything meets its cutoff');
    document.body.innerHTML = '';
    const failed = await mount(rows(), false, new Error('down'));
    expect(root(failed).querySelectorAll('.item').length).toBe(3);
    await openCutoff(failed);
    const s = root(failed).querySelector('ds-state')!;
    expect(s.getAttribute('kind')).toBe('error');
    expect(s.querySelector('button')?.textContent).toBe('Try again');
});

test('keeps polling when nothing is active so new requests show up', async () => {
    const ticks: Array<() => void> = [];
    const interval = spyOn(window, 'setInterval').mockImplementation(((fn: () => void) => { ticks.push(fn); return 1; }) as unknown as typeof window.setInterval);
    try {
        await mount([row({ intentId: 9, state: 'intent.fulfilled', active: false })]);
        const list = API.downloads.list as unknown as { mock: { calls: unknown[] } };
        const before = list.mock.calls.length;
        ticks.forEach(t => t());
        await new Promise(r => setTimeout(r, 0));
        expect(list.mock.calls.length).toBeGreaterThan(before);
    } finally {
        interval.mockRestore();
    }
});
