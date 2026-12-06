import { afterEach, expect, spyOn, test } from 'bun:test';
import { API } from '../services/api';
import type { LogsView } from './LogsView';

await import('./LogsView');
afterEach(() => { document.body.innerHTML = ''; spyOn(API, 'get').mockRestore(); });

const log = (id: number, level: string, message: string, details = '') => ({ id, level, component: 'indexer', message, source: 'x.go', details, created_at: '2026-01-01T10:00:00Z' });
const settle = async (el: LogsView) => { await el.updateComplete; await new Promise(r => setTimeout(r, 0)); await el.updateComplete; };

async function mount(impl: (url: string) => any) {
    spyOn(API, 'get').mockImplementation((async (url: string) => impl(url)) as any);
    const el = document.createElement('logs-view') as LogsView;
    document.body.appendChild(el);
    await settle(el);
    return el;
}
const root = (el: LogsView) => el.shadowRoot!;
const text = (el: LogsView) => root(el).textContent!.replace(/\s+/g, ' ');

test('lists entries with errors marked in signal and details behind a toggle', async () => {
    const el = await mount(() => ({ logs: [log(1, 'ERROR', 'qbit down', 'dial tcp: timeout'), log(2, 'INFO', 'synced')] }));
    expect(root(el).querySelector('.lvl.signal')?.textContent).toBe('ERROR');
    expect(root(el).querySelectorAll('li.entry').length).toBe(2);
    expect(root(el).querySelector('pre')).toBeNull();
    const toggle = root(el).querySelector('button.head') as HTMLElement;
    expect(toggle.getAttribute('aria-expanded')).toBe('false');
    toggle.click();
    await el.updateComplete;
    expect(root(el).querySelector('pre')?.textContent).toBe('dial tcp: timeout');
    expect(root(el).querySelectorAll('button.head').length).toBe(1);
});

test('errors filter asks the server for ERROR and the text filter narrows locally', async () => {
    const urls: string[] = [];
    const el = await mount(url => { urls.push(url); return { logs: [log(1, 'ERROR', 'boom'), log(2, 'INFO', 'synced')] }; });
    expect(urls[0]).toBe('/admin/system/logs?level=&limit=100');
    (root(el).querySelectorAll('.chip')[1] as HTMLElement).click();
    await settle(el);
    expect(urls.at(-1)).toBe('/admin/system/logs?level=ERROR&limit=100');
    el.term = 'boom';
    await el.updateComplete;
    expect(root(el).querySelectorAll('li.entry').length).toBe(1);
    el.term = 'nothing like it';
    await el.updateComplete;
    expect(root(el).querySelector('ds-state')?.getAttribute('heading')).toBe('No matches');
});

test('empty, error and reconnecting states', async () => {
    const empty = await mount(() => ({ logs: [] }));
    expect(root(empty).querySelector('ds-state')?.getAttribute('heading')).toBe('No log entries');
    document.body.innerHTML = '';
    const failed = await mount(() => { throw new Error('offline'); });
    expect(root(failed).querySelector('ds-state')?.getAttribute('kind')).toBe('error');
    document.body.innerHTML = '';
    let fail = false;
    const el = await mount(() => { if (fail) throw new Error('blip'); return { logs: [log(1, 'INFO', 'hello')] }; });
    fail = true;
    await el.fetch(true);
    await el.updateComplete;
    expect(text(el)).toContain('Reconnecting');
    expect(text(el)).toContain('hello');
});
