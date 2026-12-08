import { afterEach, expect, spyOn, test } from 'bun:test';
import { API } from '../../services/api';
import type { ManagedIndexer } from '../../types';
import { buildIndexerInput, indexerNeedsKey, indexerStatus, type IndexerDraft } from './Indexers';
import type { SettingsIndexers } from './Indexers';

await import('./Indexers');

const spies: { mockRestore(): void }[] = [];
afterEach(() => { document.body.innerHTML = ''; spies.splice(0).forEach(s => s.mockRestore()); });

const indexer = (o: Partial<ManagedIndexer> = {}): ManagedIndexer => ({ id: 7, kind: 'bitsearch', name: 'Private tracker', baseUrl: 'https://indexer.example', enabled: true, categories: ['movies'], rateLimitMs: 1000, timeoutMs: 30000, hasApiKey: true, hasCookie: false, health: 'unknown', reason: '', ...o });
const defaults = [{ kind: 'bitsearch', name: 'BitSearch', baseUrl: 'https://bitsearch.eu' }, { kind: 'torznab', name: 'Torznab', baseUrl: '' }];
const draft = (o: Partial<IndexerDraft> = {}): IndexerDraft => ({ kind: 'bitsearch', name: 'A', baseUrl: 'https://a.example', enabled: true, categories: 'movies, tv ,', rateLimitMs: '1000', timeoutMs: '30000', apiKey: '', cookie: '', ...o });

async function mount(list: ManagedIndexer[] | Error) {
    spies.push(spyOn(API.indexers, 'list').mockImplementation((async () => { if (list instanceof Error) throw list; return list; }) as never));
    spies.push(spyOn(API.indexers, 'defaults').mockResolvedValue(defaults));
    const el = document.createElement('settings-indexers') as SettingsIndexers;
    document.body.appendChild(el);
    await settle(el);
    return el;
}
const settle = async (el: SettingsIndexers) => { for (let i = 0; i < 3; i++) { await el.updateComplete; await new Promise(r => setTimeout(r, 0)); } };
const root = (el: SettingsIndexers) => el.shadowRoot!;
const text = (el: SettingsIndexers) => root(el).textContent!.replace(/\s+/g, ' ');
const btn = (el: SettingsIndexers, label: string) => [...root(el).querySelectorAll('button')].find(b => b.textContent?.trim() === label || b.getAttribute('aria-label') === label) as HTMLButtonElement;
const type = (el: SettingsIndexers, name: string, value: string) => {
    const input = root(el).querySelector(`[name="${name}"]`) as HTMLInputElement;
    input.value = value;
    input.dispatchEvent(new Event('input', { bubbles: true }));
};

test('validates the form into API input or a readable error', () => {
    expect(buildIndexerInput(draft())).toMatchObject({ input: { name: 'A', categories: ['movies', 'tv'], rateLimitMs: 1000, timeoutMs: 30000 } });
    expect(buildIndexerInput(draft({ name: ' ' }))).toEqual({ error: 'Give the indexer a name.' });
    expect(buildIndexerInput(draft({ baseUrl: '' }))).toEqual({ error: 'A URL is required for this indexer type.' });
    expect(buildIndexerInput(draft({ baseUrl: 'ftp://x' }))).toEqual({ error: 'The URL must start with http:// or https://.' });
    expect(buildIndexerInput(draft({ rateLimitMs: '1.5' }))).toEqual({ error: 'Rate limit and timeout must be positive whole milliseconds.' });
    expect(buildIndexerInput(draft({ timeoutMs: '0' }))).toHaveProperty('error');
});

test('maps health to a dot and words, and disabled wins over health', () => {
    expect(indexerStatus(indexer({ health: 'healthy' }))).toEqual({ text: 'Healthy', dot: 'ok' });
    expect(indexerStatus(indexer({ health: 'degraded', reason: 'timeout' }))).toEqual({ text: 'Degraded: timeout', dot: 'signal' });
    expect(indexerStatus(indexer({ enabled: false, health: 'degraded' }))).toEqual({ text: 'Disabled', dot: 'mute' });
    expect(indexerStatus(indexer())).toEqual({ text: 'Not tested', dot: 'mute' });
});

test('a paused credentialed indexer without a saved key needs one', () => {
    const torznab = indexer({ kind: 'torznab', enabled: false, hasApiKey: false, hasCookie: false });
    expect(indexerNeedsKey(torznab)).toBe(true);
    expect(indexerStatus(torznab)).toEqual({ text: 'Disabled · Needs key', dot: 'mute' });
    expect(indexerNeedsKey(indexer({ kind: 'torznab', enabled: false, hasApiKey: true }))).toBe(false);
    expect(indexerNeedsKey(indexer({ kind: 'torznab', enabled: false, hasCookie: true }))).toBe(false);
    expect(indexerNeedsKey(indexer({ kind: 'torznab', enabled: true, hasApiKey: false }))).toBe(false);
    expect(indexerNeedsKey(indexer({ kind: 'bitsearch', enabled: false, hasApiKey: false, hasCookie: false }))).toBe(false);
});

test('a paused Torznab row says Needs key while enabled and keyed rows do not', async () => {
    const el = await mount([
        indexer({ id: 1, kind: 'torznab', name: 'Private tracker', enabled: false, hasApiKey: false, hasCookie: false }),
        indexer({ id: 2, kind: 'torznab', name: 'Ready tracker', enabled: true, hasApiKey: true }),
        indexer({ id: 3, kind: 'bitsearch', name: 'Scraper', enabled: false, hasApiKey: false, hasCookie: false }),
    ]);
    expect(text(el)).toContain('Disabled · Needs key');
    const rows = [...root(el).querySelectorAll('li.item')].map(li => li.textContent!.replace(/\s+/g, ' '));
    expect(rows[0]).toContain('Needs key');
    expect(rows[1]).not.toContain('Needs key');
    expect(rows[2]).not.toContain('Needs key');
    expect(rows[2]).toContain('Disabled');
});

test('lists indexers as rows with health, and normalises null categories', async () => {
    const el = await mount([indexer({ health: 'healthy' }), indexer({ id: 8, name: 'Slow', health: 'degraded', reason: 'timeout', categories: null as never })]);
    expect(root(el).querySelectorAll('li.item').length).toBe(2);
    expect(text(el)).toContain('1 of 2 healthy · 1 degraded');
    expect(text(el)).toContain('Degraded: timeout');
    expect(root(el).querySelector('.dot.signal')).not.toBeNull();
});

test('shows loading, empty and error with retry', async () => {
    const empty = await mount([]);
    expect(root(empty).querySelector('ds-state')?.getAttribute('heading')).toBe('No indexers yet');
    document.body.innerHTML = '';
    spies.splice(0).forEach(s => s.mockRestore());
    const failed = await mount(new Error('indexer service unavailable'));
    expect(root(failed).querySelector('ds-state')?.getAttribute('kind')).toBe('error');
    expect(root(failed).querySelector('ds-state')?.getAttribute('message')).toBe('indexer service unavailable');
    expect(btn(failed, 'Try again')).toBeDefined();
});

test('adding fills the shipped name and URL, saves, then confirms', async () => {
    const el = await mount([]);
    const create = spyOn(API.indexers, 'create').mockResolvedValue(indexer({ id: 9, name: 'BitSearch', baseUrl: 'https://bitsearch.eu' }));
    spies.push(create);
    btn(el, 'Add indexer').click();
    await settle(el);
    expect((root(el).querySelector('[name="name"]') as HTMLInputElement).value).toBe('BitSearch');
    expect((root(el).querySelector('[name="baseUrl"]') as HTMLInputElement).value).toBe('https://bitsearch.eu');
    btn(el, 'Save').click();
    await settle(el);
    expect(create.mock.calls[0][0]).toMatchObject({ kind: 'bitsearch', name: 'BitSearch', baseUrl: 'https://bitsearch.eu', categories: ['movies'] });
    expect(text(el)).toContain('BitSearch added.');
    expect(root(el).querySelectorAll('li.item').length).toBe(1);
});

test('a kind without an endpoint blocks save until a URL is typed, and nothing is sent', async () => {
    const el = await mount([]);
    const create = spyOn(API.indexers, 'create').mockResolvedValue(indexer());
    spies.push(create);
    btn(el, 'Add indexer').click();
    await settle(el);
    const select = root(el).querySelector('select') as HTMLSelectElement;
    select.value = 'torznab';
    select.dispatchEvent(new Event('change', { bubbles: true }));
    await settle(el);
    btn(el, 'Save').click();
    await settle(el);
    expect(create).not.toHaveBeenCalled();
    expect(root(el).querySelector('[role="alert"]')?.textContent).toContain('A URL is required');
});

test('editing keeps secrets blank, shows they are configured, and keeps unsaved edits when the sheet closes', async () => {
    const el = await mount([indexer()]);
    btn(el, 'Edit Private tracker').click();
    await settle(el);
    expect(text(el)).toContain('API key (configured)');
    expect((root(el).querySelector('[name="apiKey"]') as HTMLInputElement).value).toBe('');
    type(el, 'name', 'Renamed');
    expect(el.dirty).toBe(true);
    root(el).querySelector<HTMLElement>('ds-sheet.editor')!.dispatchEvent(new CustomEvent('close'));
    await settle(el);
    expect(text(el)).toContain('Unsaved edits to Renamed.');
    btn(el, 'Resume').click();
    await settle(el);
    expect((root(el).querySelector('[name="name"]') as HTMLInputElement).value).toBe('Renamed');
    btn(el, 'Discard changes').click();
    await settle(el);
    expect(el.dirty).toBe(false);
});

test('save failure stays in the sheet; success updates the row', async () => {
    const el = await mount([indexer()]);
    const update = spyOn(API.indexers, 'update').mockRejectedValueOnce(new Error('save rejected')).mockResolvedValueOnce(indexer({ name: 'Renamed' }));
    spies.push(update);
    btn(el, 'Edit Private tracker').click();
    await settle(el);
    type(el, 'name', 'Renamed');
    btn(el, 'Save').click();
    await settle(el);
    expect(root(el).querySelector('form [role="alert"]')?.textContent).toContain('save rejected');
    btn(el, 'Save').click();
    await settle(el);
    expect(update.mock.calls[1][0]).toBe(7);
    expect(text(el)).toContain('Renamed saved.');
});

test('testing shows a pending state then healthy or degraded results', async () => {
    const el = await mount([indexer()]);
    let finish!: (i: ManagedIndexer) => void;
    const test_ = spyOn(API.indexers, 'test').mockImplementationOnce(() => new Promise<ManagedIndexer>(r => { finish = r; }));
    spies.push(test_);
    btn(el, 'Test Private tracker').click();
    await el.updateComplete;
    expect(btn(el, 'Test Private tracker').textContent).toContain('Testing');
    finish(indexer({ health: 'degraded', reason: 'timeout' }));
    await settle(el);
    expect(text(el)).toContain('Private tracker: Degraded: timeout.');
    expect(root(el).querySelector('.notice.signal')).not.toBeNull();
});

test('a failed test is reported as an error, disabled indexers cannot be tested', async () => {
    const el = await mount([indexer(), indexer({ id: 8, name: 'Off', enabled: false })]);
    spies.push(spyOn(API.indexers, 'test').mockRejectedValue(new Error('gateway unavailable')));
    expect(btn(el, 'Test Off').disabled).toBe(true);
    btn(el, 'Test Private tracker').click();
    await settle(el);
    expect(text(el)).toContain('Private tracker test failed: gateway unavailable');
});

test('removing asks first and only deletes after confirmation', async () => {
    const el = await mount([indexer()]);
    const remove = spyOn(API.indexers, 'remove').mockResolvedValue(undefined);
    spies.push(remove);
    btn(el, 'Edit Private tracker').click();
    await settle(el);
    btn(el, 'Remove').click();
    await settle(el);
    expect(remove).not.toHaveBeenCalled();
    expect(text(el)).toContain('Private tracker will be removed');
    btn(el, 'Remove indexer').click();
    await settle(el);
    expect(remove).toHaveBeenCalledWith(7);
    expect(text(el)).toContain('Private tracker removed.');
    expect(root(el).querySelectorAll('li.item').length).toBe(0);
});

test('a Prowlarr-synced indexer is read-only but can still be tested', async () => {
    const el = await mount([indexer({ source: 'prowlarr', name: 'Synced' })]);
    expect(text(el)).toContain('Managed by Prowlarr');
    expect(text(el)).toContain('Edit, disable or remove it in Prowlarr.');
    expect(btn(el, 'Edit Synced')).toBeUndefined();
    expect(root(el).querySelector('li.item button.main')).toBeNull();
    const test_ = spyOn(API.indexers, 'test').mockResolvedValue(indexer({ source: 'prowlarr', name: 'Synced', health: 'healthy' }));
    spies.push(test_);
    btn(el, 'Test Synced').click();
    await settle(el);
    expect(test_).toHaveBeenCalledWith(7);
    expect(text(el)).toContain('Synced connected.');
});

test('a Usenet indexer says it is not searched and does not count as healthy', async () => {
    const el = await mount([indexer({ kind: 'newznab', source: 'prowlarr', name: 'Usenet', health: 'healthy' })]);
    expect(text(el)).toContain("Usenet indexers aren't searched yet.");
    expect(text(el)).toContain('Not searched · Newznab');
    expect(text(el)).not.toContain('Healthy');
    expect(root(el).querySelector('.dot.ok')).toBeNull();
    expect(text(el)).toContain('No searchable indexers are on.');
});

test('newznab is not offered when adding an indexer', async () => {
    const el = await mount([]);
    btn(el, 'Add indexer').click();
    await settle(el);
    const kinds = [...root(el).querySelectorAll('select option')].map(o => o.getAttribute('value'));
    expect(kinds).toContain('torznab');
    expect(kinds).not.toContain('newznab');
});

test('a 409 on delete from a stale list shows the server message', async () => {
    const el = await mount([indexer()]);
    spies.push(spyOn(API.indexers, 'remove').mockRejectedValue(new Error(JSON.stringify({ message: 'indexer is managed by Prowlarr' }))));
    btn(el, 'Edit Private tracker').click();
    await settle(el);
    btn(el, 'Remove').click();
    await settle(el);
    btn(el, 'Remove indexer').click();
    await settle(el);
    expect(root(el).querySelector('ds-sheet.confirm [role="alert"]')?.textContent?.trim()).toBe('indexer is managed by Prowlarr');
    expect(root(el).querySelectorAll('li.item').length).toBe(1);
});

test('rows from servers without a source field stay editable', async () => {
    const legacy = indexer();
    delete legacy.source;
    const el = await mount([legacy]);
    expect(btn(el, 'Edit Private tracker')).toBeDefined();
    expect(text(el)).not.toContain('Managed by Prowlarr');
});
