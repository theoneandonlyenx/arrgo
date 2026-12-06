import { afterEach, expect, spyOn, test } from 'bun:test';
import { API } from '../../services/api';
import type { PathCheck, PathMapping } from '../../types';
import type { SettingsPathMappings } from './PathMappings';

await import('./PathMappings');

const spies: { mockRestore(): void }[] = [];
const originalError = console.error;
afterEach(() => { document.body.replaceChildren(); spies.splice(0).forEach(s => s.mockRestore()); console.error = originalError; });
const spy = <T extends { mockRestore(): void }>(s: T) => { spies.push(s); return s; };

const mapping: PathMapping = { host: 'qbit', remotePath: '/downloads', localPath: '/data/downloads' };
const check = (over: Partial<PathCheck> = {}): PathCheck => ({ state: 'ok', remotePath: '/downloads', localPath: '/data/downloads', message: '', ...over });

function stub(mappings: PathMapping[] | Promise<never>, pathCheck: PathCheck = check()) {
    const list = spy(spyOn(API.downloader, 'pathMappings'));
    if (Array.isArray(mappings)) list.mockResolvedValue({ mappings }); else list.mockImplementation(() => mappings);
    spy(spyOn(API.downloader, 'pathCheck').mockResolvedValue(pathCheck));
    return spy(spyOn(API.downloader, 'savePathMappings').mockImplementation(async list => ({ mappings: list })));
}

async function mount(host = 'qbit') {
    const el = document.createElement('settings-path-mappings') as SettingsPathMappings;
    el.host = host;
    document.body.append(el);
    await settle(el);
    return el;
}
const settle = async (el: SettingsPathMappings) => { for (let i = 0; i < 4; i++) { await new Promise(r => setTimeout(r)); await el.updateComplete; } };
const root = (el: SettingsPathMappings) => el.shadowRoot!;
const press = async (el: SettingsPathMappings, label: string) => {
    const b = [...root(el).querySelectorAll('button')].find(b => b.textContent?.trim() === label || b.getAttribute('aria-label') === label);
    if (!b) throw new Error(`no button ${label}`);
    b.click();
    await settle(el);
};
const value = (el: SettingsPathMappings, id: string) => (root(el).getElementById(id) as HTMLInputElement | null)?.value;
async function type(el: SettingsPathMappings, id: string, v: string) {
    const input = root(el).getElementById(id) as HTMLInputElement;
    input.value = v;
    input.dispatchEvent(new Event('input'));
    await settle(el);
}

test('loads and lists the saved mappings', async () => {
    stub([mapping]);
    const el = await mount();
    expect(root(el).textContent).toContain('another container or machine');
    expect(value(el, 'f-host-1')).toBe('qbit');
    expect(value(el, 'f-remotePath-1')).toBe('/downloads');
    expect(value(el, 'f-localPath-1')).toBe('/data/downloads');
    expect(root(el).textContent).not.toContain('Save mappings');
});

test('empty list offers the first mapping, prefilled with the client host', async () => {
    const save = stub([]);
    const el = await mount('nas');
    expect(root(el).querySelector('ds-state[kind="empty"]')).not.toBeNull();
    await press(el, 'Add mapping');
    expect(value(el, 'f-host-1')).toBe('nas');
    await type(el, 'f-remotePath-1', ' /downloads ');
    await type(el, 'f-localPath-1', '/data');
    await press(el, 'Save mappings');
    expect(save).toHaveBeenCalledWith([{ host: 'nas', remotePath: '/downloads', localPath: '/data' }]);
    expect(root(el).textContent).toContain('Path mappings saved.');
    expect(API.downloader.pathCheck).toHaveBeenCalledTimes(2);
});

test('a load failure shows the error with a retry', async () => {
    console.error = () => undefined;
    stub(Promise.reject(new Error('boom')));
    const el = await mount();
    expect(root(el).querySelector('ds-state[kind="error"]')?.getAttribute('message')).toBe('boom');
    (API.downloader.pathMappings as unknown as { mockResolvedValue(v: unknown): void }).mockResolvedValue({ mappings: [mapping] });
    await press(el, 'Retry');
    expect(value(el, 'f-host-1')).toBe('qbit');
});

test('remove asks first and the list is only saved on Save', async () => {
    const save = stub([mapping, { ...mapping, remotePath: '/other' }]);
    const el = await mount();
    await press(el, 'Remove mapping 1');
    expect(root(el).querySelector('[role="alertdialog"]')?.textContent).toContain('/downloads');
    await press(el, 'Keep it');
    expect(value(el, 'f-remotePath-1')).toBe('/downloads');
    await press(el, 'Remove mapping 1');
    await press(el, 'Remove mapping');
    expect(value(el, 'f-remotePath-1')).toBe('/other');
    expect(save).not.toHaveBeenCalled();
    await press(el, 'Save mappings');
    expect(save).toHaveBeenCalledWith([{ ...mapping, remotePath: '/other' }]);
});

test('a rejected save shows the server message and keeps the edits', async () => {
    const save = stub([]);
    save.mockRejectedValue(new Error('local path must be absolute'));
    const el = await mount();
    await press(el, 'Add mapping');
    await type(el, 'f-localPath-1', 'data');
    await press(el, 'Save mappings');
    expect(root(el).querySelector('.result.bad')?.textContent).toContain('local path must be absolute');
    expect(value(el, 'f-localPath-1')).toBe('data');
});

test('not visible warns and adds the suggested mapping with an editable local path', async () => {
    stub([], check({ state: 'not_visible', message: 'ArrGo cannot see /downloads.', suggestion: { host: 'qbit', remotePath: '/downloads', localPath: '' } }));
    const el = await mount();
    expect(root(el).querySelector('.result.bad')?.textContent).toContain('cannot see /downloads');
    await press(el, 'Add suggested mapping');
    expect(value(el, 'f-remotePath-1')).toBe('/downloads');
    expect(value(el, 'f-localPath-1')).toBe('');
    await type(el, 'f-localPath-1', '/data/downloads');
    expect(value(el, 'f-localPath-1')).toBe('/data/downloads');
    expect(root(el).textContent).toContain('Save mappings');
});

test('path check states: ok confirms, others are quiet, no suggestion means no action', async () => {
    stub([], check({ state: 'ok', message: '' }));
    let el = await mount();
    expect(root(el).querySelector('.result.ok')?.textContent).toContain('can see the download folder');
    document.body.replaceChildren();
    spies.splice(0).forEach(s => s.mockRestore());

    for (const state of ['unreachable', 'not_configured', 'unsupported'] as const) {
        stub([], check({ state, message: `state is ${state}` }));
        el = await mount();
        expect(root(el).querySelector('.result')).toBeNull();
        expect(root(el).textContent).toContain(`state is ${state}`);
        document.body.replaceChildren();
        spies.splice(0).forEach(s => s.mockRestore());
    }

    stub([], check({ state: 'not_visible', message: 'not visible' }));
    el = await mount();
    expect(root(el).querySelector('.result.bad')).not.toBeNull();
    expect(root(el).textContent).not.toContain('Add suggested mapping');
});

test('the suggested mapping is offered once, not again after it is added', async () => {
    stub([], check({ state: 'not_visible', message: 'x', suggestion: { host: 'qbit', remotePath: '/downloads', localPath: '' } }));
    const el = await mount();
    await press(el, 'Add suggested mapping');
    expect(root(el).textContent).not.toContain('Add suggested mapping');
    expect(root(el).querySelectorAll('li.row').length).toBe(1);
});

test('a failed path check shows a quiet error and retries', async () => {
    stub([]);
    const failing = spy(spyOn(API.downloader, 'pathCheck').mockRejectedValue(new Error('down')));
    const el = await mount();
    expect(root(el).textContent).toContain('Could not check');
    failing.mockResolvedValue(check());
    await press(el, 'Retry');
    expect(root(el).textContent).not.toContain('Could not check');
    expect(root(el).querySelector('.result.ok')).not.toBeNull();
});
