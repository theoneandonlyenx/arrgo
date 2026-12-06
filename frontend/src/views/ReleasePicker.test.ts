import { afterEach, expect, spyOn, test } from 'bun:test';
import { API } from '../services/api';
import type { DownloadRow, MovieOperations } from '../types';
import type { ReleasePicker } from './ReleasePicker';
import { factsOf, whyOf } from './ReleasePicker';

await import('./ReleasePicker');
afterEach(() => { document.body.innerHTML = ''; for (const [o, k] of [[API.movies, 'operations'], [API.movies, 'operate'], [API.fulfillment, 'history']] as const) spyOn(o as any, k).mockRestore(); });

const row: DownloadRow = { intentId: 4, mediaType: 'movie', movie: { id: 7, title: 'Heat', year: 1995 }, state: 'intent.needs_attention', reason: '', active: false, automationPaused: false, version: 3 };
const cand = (rank: number, o: object = {}) => ({ rank, title: `Heat.1995.1080p.${rank}`, score: 12.5, accepted: true, selectable: true, components: [{ name: 'size', score: 2, detail: '7.9 GB' }, { name: 'swarm', score: 5, detail: '12 seeds' }, { name: 'quality', score: 3, detail: '' }], ...o });
const ops = (candidates: any[], version = 3): MovieOperations => ({ version, candidates, quality: { profile: '1080p' }, attempt: undefined } as any);
const settle = async (el: ReleasePicker) => { await el.updateComplete; await new Promise(r => setTimeout(r, 0)); await el.updateComplete; };

async function openPicker(o: MovieOperations | Error, history: any = []) {
    spyOn(API.movies, 'operations').mockImplementation((async () => { if (o instanceof Error) throw o; return o; }) as any);
    spyOn(API.fulfillment, 'history').mockResolvedValue(history);
    const el = document.createElement('release-picker') as ReleasePicker;
    document.body.appendChild(el);
    await el.open(row);
    await settle(el);
    return el;
}
const root = (el: ReleasePicker) => el.shadowRoot!;
const text = (el: ReleasePicker) => root(el).textContent!.replace(/\s+/g, ' ');
const click = (el: ReleasePicker, sel: string, i = 0) => (root(el).querySelectorAll(sel)[i] as HTMLElement).click();

test('lists candidates with size, seeds, score, why it ranks and rejected reasons', async () => {
    const el = await openPicker(ops([cand(1), cand(2, { accepted: false, selectable: false, reason: 'identity_mismatch', components: [] })]));
    expect(root(el).querySelector('ds-sheet')?.getAttribute('heading')).toBe('Choose a release');
    expect(text(el)).toContain('Heat.1995.1080p.1');
    expect(text(el)).toContain('7.9 GB · 12 seeds · score 12.5');
    expect(text(el)).toContain('Ranks well for: seeders and peers, quality match, file size fit.');
    expect(text(el)).toContain('Rejected: Title does not match');
    expect(root(el).querySelectorAll('.btn.primary').length).toBe(1);
    expect(factsOf(cand(1) as any)).toEqual(['7.9 GB', '12 seeds']);
    expect(whyOf(cand(1) as any)[0]).toBe('Seeders and peers');
});

test('shows loading, empty and error states', async () => {
    const empty = await openPicker(ops([]));
    expect(root(empty).querySelector('ds-state')?.getAttribute('heading')).toBe('No other releases yet');
    document.body.innerHTML = '';
    const failed = await openPicker(new Error('x'));
    expect(root(failed).querySelector('ds-state')?.getAttribute('kind')).toBe('error');
});

test('confirms in the sheet, applies with rank and version, then reports success', async () => {
    const el = await openPicker(ops([cand(1), cand(2)]));
    const operate = spyOn(API.movies, 'operate').mockResolvedValue({} as any);
    let changed = 0;
    el.addEventListener('changed', () => changed++);
    click(el, '.cand .btn.primary', 1);
    await el.updateComplete;
    expect(operate).not.toHaveBeenCalled();
    expect(text(el)).toContain('Use this release for Heat?');
    click(el, '.confirm .btn.primary');
    await settle(el);
    expect(operate).toHaveBeenCalledWith(7, 'choose_candidate', 3, 2);
    expect(changed).toBe(1);
    expect(root(el).querySelector('ds-state')?.getAttribute('heading')).toBe('Release chosen');
});

test('a stale version reloads the releases and says the title changed', async () => {
    const el = await openPicker(ops([cand(1)]));
    spyOn(API.movies, 'operate').mockRejectedValue(new Error('movie operation target is stale'));
    click(el, '.cand .btn.primary');
    await el.updateComplete;
    click(el, '.confirm .btn.primary');
    await settle(el);
    expect(root(el).querySelector('.notice')?.textContent).toContain('changed before your choice was applied');
    expect((API.movies.operations as any).mock.calls.length).toBe(2);
    expect(root(el).querySelector('.confirm')).toBeNull();
});
