import { afterEach, expect, spyOn, test } from 'bun:test';
import { API } from '../../../services/api';
import type { CustomFormat } from '../../../types';
import { blankSpec, fileName, formatBody, formatMeta, newFormat, optionsFor, withImplementation } from './formats';
import type { SettingsCustomFormats } from './CustomFormats';

await import('./CustomFormats');

const spies: { mockRestore(): void }[] = [];
afterEach(() => { document.body.innerHTML = ''; spies.splice(0).forEach(s => s.mockRestore()); });
const spy = <T extends { mockRestore(): void }>(s: T) => { spies.push(s); return s; };

const x265: CustomFormat = {
    id: 7, name: 'x265 (HD)', includeCustomFormatWhenRenaming: false, specifications: [
        { name: 'x265', implementation: 'ReleaseTitleSpecification', negate: false, required: true, value: '\\bx265\\b' },
        { name: 'Not 2160p', implementation: 'ResolutionSpecification', negate: true, required: true, value: '2160' },
    ],
};

test('formatBody validates and keeps only the fields a condition type uses', () => {
    expect(formatBody(newFormat())).toEqual({ error: 'Give the format a name.' });
    expect(formatBody({ ...newFormat(), name: 'A', specifications: [] })).toEqual({ error: 'Add at least one condition.' });
    expect(formatBody({ ...newFormat(), name: 'A' })).toEqual({ error: 'Condition 1 needs a value.' });
    const size = { ...blankSpec('SizeSpecification'), min: 5, max: 2 };
    expect(formatBody({ ...newFormat(), name: 'A', specifications: [size] })).toEqual({ error: 'Condition 1: the maximum size must be at least the minimum.' });
    const ok = formatBody({ ...newFormat(), name: ' Big ', specifications: [{ ...size, max: 0, value: 'stale' }, { ...blankSpec('LanguageSpecification'), exceptLanguage: true, min: 3 }] });
    expect(ok).toEqual({ body: { id: 0, name: 'Big', includeCustomFormatWhenRenaming: false, specifications: [
        { name: 'Size', implementation: 'SizeSpecification', negate: false, required: false, min: 5, max: 0 },
        { name: 'Language', implementation: 'LanguageSpecification', negate: false, required: false, value: 'Any', exceptLanguage: true },
    ] } });
});

test('changing a condition type resets its value but keeps a typed name and flags', () => {
    const typed = withImplementation({ ...blankSpec(), name: 'HEVC', value: 'x265', negate: true }, 'SourceSpecification');
    expect(typed).toEqual({ name: 'HEVC', implementation: 'SourceSpecification', negate: true, required: false, value: 'cam' });
    expect(withImplementation(blankSpec(), 'SizeSpecification')).toEqual({ name: 'Size', implementation: 'SizeSpecification', negate: false, required: false });
    expect(optionsFor({ ...blankSpec('SourceSpecification'), value: 'hddvd' }).at(-1)).toEqual(['hddvd', 'hddvd']);
    expect(formatMeta(x265)).toBe('2 conditions · Release title, Resolution');
    expect(fileName('a/b: c')).toBe('a_b_ c.json');
});

async function mount(formats: CustomFormat[]) {
    const el = document.createElement('settings-custom-formats') as SettingsCustomFormats;
    el.formats = formats;
    document.body.appendChild(el);
    await settle(el);
    return el;
}
const settle = async (el: SettingsCustomFormats) => { for (let i = 0; i < 3; i++) { await el.updateComplete; await new Promise(r => setTimeout(r, 0)); } };
const root = (el: SettingsCustomFormats) => el.shadowRoot!;
const text = (el: SettingsCustomFormats) => root(el).textContent!.replace(/\s+/g, ' ');
const btn = (el: SettingsCustomFormats, label: string) => [...root(el).querySelectorAll('button')].find(b => b.textContent?.trim() === label || b.getAttribute('aria-label') === label) as HTMLButtonElement;
const all = (el: SettingsCustomFormats, selector: string) => [...root(el).querySelectorAll(selector)] as HTMLInputElement[];
const set = (input: HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement, value: string, type = 'input') => { input.value = value; input.dispatchEvent(new Event(type, { bubbles: true })); };
const changed = (el: SettingsCustomFormats) => { let n = 0; el.addEventListener('formats-changed', () => n++); return () => n; };

test('shows the empty state and lists formats', async () => {
    expect(root(await mount([])).querySelector('ds-state')?.getAttribute('heading')).toBe('No custom formats');
    document.body.innerHTML = '';
    const el = await mount([x265]);
    expect(text(el)).toContain('x265 (HD)');
    expect(text(el)).toContain('2 conditions · Release title, Resolution');
});

test('adds a format with several conditions', async () => {
    const el = await mount([]);
    const count = changed(el);
    const request = spy(spyOn(API, 'request').mockResolvedValue({} as never));
    btn(el, 'Add format').click();
    await settle(el);
    btn(el, 'Save format').click();
    await settle(el);
    expect(request).not.toHaveBeenCalled();
    expect(root(el).querySelector('form [role="alert"]')?.textContent).toContain('Give the format a name.');
    set(root(el).querySelector('[name="name"]') as HTMLInputElement, 'x265 (HD)');
    set(all(el, '[name="value"]')[0], '\\bx265\\b');
    btn(el, 'Add condition').click();
    await settle(el);
    set(all(el, 'select[name="implementation"]')[1], 'ResolutionSpecification', 'change');
    await settle(el);
    set(all(el, 'select[name="value"]')[0], '2160', 'change');
    all(el, '[name="negate"]')[1].click();
    btn(el, 'Add condition').click();
    await settle(el);
    btn(el, 'Remove condition 3').click();
    await settle(el);
    btn(el, 'Save format').click();
    await settle(el);
    expect(request.mock.calls[0][0]).toBe('/admin/custom-formats');
    expect(request.mock.calls[0][1]).toMatchObject({ method: 'POST' });
    expect(JSON.parse(String(request.mock.calls[0][1]?.body)).specifications).toEqual([
        { name: 'Release title', implementation: 'ReleaseTitleSpecification', negate: false, required: false, value: '\\bx265\\b' },
        { name: 'Resolution', implementation: 'ResolutionSpecification', negate: true, required: false, value: '2160' },
    ]);
    expect(text(el)).toContain('x265 (HD) created.');
    expect(count()).toBe(1);
});

test('edits a format and shows a server error', async () => {
    const el = await mount([x265]);
    const request = spy(spyOn(API, 'request').mockRejectedValueOnce(new Error('a custom format named LQ already exists')).mockResolvedValue({} as never));
    btn(el, 'Edit x265 (HD)').click();
    await settle(el);
    set(root(el).querySelector('[name="name"]') as HTMLInputElement, 'LQ');
    btn(el, 'Save format').click();
    await settle(el);
    expect(root(el).querySelector('form [role="alert"]')?.textContent).toContain('already exists');
    set(root(el).querySelector('[name="name"]') as HTMLInputElement, 'HEVC');
    btn(el, 'Save format').click();
    await settle(el);
    expect(request.mock.calls[1][0]).toBe('/admin/custom-formats/7');
    expect(JSON.parse(String(request.mock.calls[1][1]?.body))).toMatchObject({ id: 7, name: 'HEVC', specifications: x265.specifications });
    expect(text(el)).toContain('HEVC saved.');
});

test('deleting a format asks first', async () => {
    const el = await mount([x265]);
    const count = changed(el);
    const del = spy(spyOn(API, 'delete').mockResolvedValue(undefined as never));
    btn(el, 'Edit x265 (HD)').click();
    await settle(el);
    btn(el, 'Delete').click();
    await settle(el);
    expect(del).not.toHaveBeenCalled();
    btn(el, 'Delete format').click();
    await settle(el);
    expect(del).toHaveBeenCalledWith('/admin/custom-formats/7');
    expect(text(el)).toContain('x265 (HD) deleted.');
    expect(count()).toBe(1);
});

test('imports pasted JSON for the chosen app and reports the count', async () => {
    const el = await mount([]);
    const count = changed(el);
    const request = spy(spyOn(API, 'request').mockResolvedValue([x265, { ...x265, id: 8, name: 'LQ' }] as never));
    btn(el, 'Import TRaSH JSON').click();
    await settle(el);
    const box = root(el).querySelector('[name="json"]') as HTMLTextAreaElement;
    set(box, '{ "name": ');
    await settle(el);
    btn(el, 'Import').click();
    await settle(el);
    expect(request).not.toHaveBeenCalled();
    expect(text(el)).toContain('Paste the JSON of one format or an array of formats.');
    const json = '[{"name":"x265 (HD)","specifications":[]}]';
    set(box, json);
    set(root(el).querySelector('[name="app"]') as HTMLSelectElement, 'sonarr', 'change');
    await settle(el);
    btn(el, 'Import').click();
    await settle(el);
    expect(request).toHaveBeenCalledWith('/admin/custom-formats/import?app=sonarr', { method: 'POST', body: json });
    expect(text(el)).toContain('Imported 2 formats: x265 (HD), LQ.');
    expect(count()).toBe(1);
});

test('exports a format as a JSON download and reports a failure', async () => {
    const el = await mount([x265]);
    const get = spy(spyOn(API, 'get').mockResolvedValue({ name: 'x265 (HD)', specifications: [] } as never));
    const blobs: Blob[] = [];
    spy(spyOn(URL, 'createObjectURL').mockImplementation(((b: Blob) => { blobs.push(b); return 'blob:x'; }) as never));
    spy(spyOn(URL, 'revokeObjectURL').mockImplementation(() => {}));
    const anchor = Object.getPrototypeOf(document.createElement('a'));
    const downloads: string[] = [];
    spy(spyOn(anchor, 'click').mockImplementation(function (this: HTMLAnchorElement) { downloads.push(this.download); }));
    btn(el, 'Export x265 (HD)').click();
    await settle(el);
    expect(get).toHaveBeenCalledWith('/admin/custom-formats/7/export?app=radarr');
    expect(downloads).toEqual(['x265 (HD).json']);
    expect(JSON.parse(await blobs[0].text())).toEqual({ name: 'x265 (HD)', specifications: [] });
    get.mockRejectedValue(new Error('format not found'));
    btn(el, 'Export x265 (HD)').click();
    await settle(el);
    expect(root(el).querySelector('[role="alert"]')?.textContent).toContain('format not found');
});

test('exports a format using a release type specification as a Sonarr file', async () => {
    const el = await mount([{ ...x265, specifications: [{ name: 't', implementation: 'ReleaseTypeSpecification', negate: false, required: false, value: 'season_pack' }] }]);
    const get = spy(spyOn(API, 'get').mockResolvedValue({ name: 'x265 (HD)', specifications: [] } as never));
    spy(spyOn(URL, 'createObjectURL').mockImplementation((() => 'blob:x') as never));
    spy(spyOn(URL, 'revokeObjectURL').mockImplementation(() => {}));
    spy(spyOn(Object.getPrototypeOf(document.createElement('a')), 'click').mockImplementation(() => {}));
    btn(el, 'Export x265 (HD)').click();
    await settle(el);
    expect(get).toHaveBeenCalledWith('/admin/custom-formats/7/export?app=sonarr');
});
