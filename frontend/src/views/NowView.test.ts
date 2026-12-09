import { afterEach, expect, spyOn, test } from 'bun:test';
import { API } from '../services/api';
import type { DownloadRow } from '../types';
import type { NowView } from './NowView';
import { summaryOf } from './NowView';
import { bucket } from '../data/downloads';

await import('./NowView');
afterEach(() => { document.body.innerHTML = ''; spyOn(API.downloads, 'list').mockRestore(); });

const row = (o: Partial<DownloadRow> = {}): DownloadRow => ({ intentId: 1, state: 'intent.downloading', reason: '', active: true, automationPaused: false, ...o });
const movie = (id: number, title: string) => ({ mediaType: 'movie' as const, movie: { id, title, year: 2024 } });

async function mount(rows: DownloadRow[]) {
    spyOn(API.downloads, 'list').mockResolvedValue(rows);
    const el = document.createElement('now-view') as NowView;
    document.body.appendChild(el);
    await el.updateComplete;
    await new Promise(r => setTimeout(r, 0));
    await el.updateComplete;
    return el;
}
const text = (el: NowView) => el.shadowRoot!.textContent!.replace(/\s+/g, ' ');

test('summarises what needs you and what is moving', () => {
    expect(summaryOf(bucket([]))).toBe('Nothing needs you.');
    const b = bucket([
        row({ intentId: 1, state: 'intent.needs_attention', active: false }),
        row({ intentId: 2 }), row({ intentId: 3 }),
    ]);
    expect(summaryOf(b)).toBe('One thing needs you. 2 are on their way.');
});

test('lists needs-you, on-its-way and imported sections', async () => {
    const el = await mount([
        row({ intentId: 1, ...movie(1, 'Past Lives'), state: 'intent.needs_attention', active: false, reason: 'no_candidates' }),
        row({ intentId: 2, ...movie(2, 'Dune: Part Two'), attempt: { number: 1, state: 'attempt.active', reason: '', progress: 0.72 } }),
        row({ intentId: 3, ...movie(3, 'Anora'), state: 'intent.fulfilled', active: false, finishedAt: '2026-11-30T10:00:00Z' }),
    ]);
    const t = text(el);
    expect(t).toContain('Needs you');
    expect(t).toContain('Past Lives');
    expect(t).toContain('No suitable release found yet');
    expect(t).toContain('72%');
    expect(t).toContain('Imported recently');
    expect(el.shadowRoot!.querySelector('a[href="#movie/3"]')).not.toBeNull();
});

test('a needs-you row expands in place on a narrow screen', async () => {
    const el = await mount([row({ intentId: 1, ...movie(1, 'Past Lives'), state: 'intent.needs_attention', active: false, version: 2 })]);
    expect(el.shadowRoot!.querySelector('intent-detail')).toBeNull();
    el.shadowRoot!.querySelector<HTMLButtonElement>('button.needs')!.click();
    await el.updateComplete;
    expect(el.shadowRoot!.querySelector('intent-detail')).not.toBeNull();
});

test('shows an empty state with nothing in motion', async () => {
    const el = await mount([]);
    expect(el.shadowRoot!.querySelector('ds-state')!.getAttribute('heading')).toBe('Nothing in motion');
});

test('shows an error state with a retry when the load fails', async () => {
    spyOn(API.downloads, 'list').mockRejectedValue(new Error('boom'));
    const el = document.createElement('now-view') as NowView;
    document.body.appendChild(el);
    await new Promise(r => setTimeout(r, 0));
    await el.updateComplete;
    expect(el.shadowRoot!.querySelector('ds-state[kind="error"]')).not.toBeNull();
});

test('keeps polling when nothing is active so new requests show up', async () => {
    const ticks: Array<() => void> = [];
    const interval = spyOn(window, 'setInterval').mockImplementation(((fn: () => void) => { ticks.push(fn); return 1; }) as unknown as typeof window.setInterval);
    try {
        const el = await mount([]);
        const list = spyOn(API.downloads, 'list').mockResolvedValue([row({ intentId: 9, ...movie(9, 'New Request'), state: 'intent.wanted', active: false })]);
        ticks.forEach(t => t());
        await new Promise(r => setTimeout(r, 0));
        await el.updateComplete;
        expect(list).toHaveBeenCalled();
        expect(text(el)).toContain('New Request');
    } finally {
        interval.mockRestore();
    }
});
