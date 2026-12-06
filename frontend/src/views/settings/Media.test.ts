import { afterEach, expect, spyOn, test } from 'bun:test';
import { API } from '../../services/api';
import type { SettingsMedia } from './Media';
import { fieldErrors } from './Media';

await import('./Media');

const cfg = { movieFolder: 'MF', movieFile: 'MFile', seriesFolder: 'SF', seasonFolder: 'S', standardEpisode: 'E', dailyEpisode: 'D', animeEpisode: 'A' };
const naming = { config: cfg, presets: [{ name: 'Other', config: { ...cfg, movieFolder: 'Preset' } }], tokens: { movie: ['Movie Title'], series: ['Series Title'] } };
const root = (id: number, over = {}) => ({ id, mediaType: 'movie', path: `/m${id}`, accessible: true, freeSpace: 2 * 2 ** 30, totalSpace: 4 * 2 ** 30, isDefault: id === 1, titleCount: id, ...over });

const spies: { mockRestore(): void }[] = [];
afterEach(() => { document.body.innerHTML = ''; spies.splice(0).forEach(s => s.mockRestore()); });
const settle = async (el: SettingsMedia) => { for (let i = 0; i < 4; i++) { await el.updateComplete; await new Promise(r => setTimeout(r, 0)); } };
async function mount(roots: unknown = [root(1), root(2, { accessible: false })]) {
    spies.push(spyOn(API.layout, 'naming').mockResolvedValue(naming as never));
    spies.push(spyOn(API.layout, 'rootFolders').mockImplementation((async () => { if (roots instanceof Error) throw roots; return roots; }) as never));
    spies.push(spyOn(API.layout, 'previewNaming').mockResolvedValue({ preview: { movie: 'MF/MFile.mkv' } } as never));
    const el = document.createElement('settings-media') as SettingsMedia;
    document.body.appendChild(el);
    await settle(el);
    return el;
}
const r = (el: SettingsMedia) => el.shadowRoot!;
const btn = (el: SettingsMedia, label: string) => [...r(el).querySelectorAll('button')].find(b => b.textContent?.trim() === label) as HTMLButtonElement;
const input = (el: SettingsMedia, name: string) => r(el).querySelector(`input[name="${name}"]`) as HTMLInputElement;

test('shows naming, the preview, and root folders with free space and warnings', async () => {
    const el = await mount();
    expect(input(el, 'movieFolder').value).toBe('MF');
    expect(r(el).textContent).toContain('MF/MFile.mkv');
    expect(r(el).textContent).toContain('2.0 GB free of 4.0 GB');
    expect(r(el).textContent).toContain('Not accessible');
    expect(r(el).textContent).toContain('Default');
    expect(el.dirty).toBe(false);
});

test('editing marks dirty and previews; presets and tokens fill fields; save clears dirty', async () => {
    const el = await mount();
    input(el, 'movieFile').value = 'X';
    input(el, 'movieFile').dispatchEvent(new Event('input'));
    await settle(el);
    expect(el.dirty).toBe(true);
    el.insertToken('Movie Title');
    await settle(el);
    expect(input(el, 'movieFile').value).toBe('X{Movie Title}');
    btn(el, 'Other').click();
    await settle(el);
    expect(input(el, 'movieFolder').value).toBe('Preset');
    const put = spyOn(API.layout, 'saveNaming').mockResolvedValue({} as never);
    spies.push(put);
    btn(el, 'Save naming').click();
    await settle(el);
    expect(put).toHaveBeenCalled();
    expect(el.dirty).toBe(false);
});

test('a 400 with field errors is shown next to the field', async () => {
    const el = await mount();
    input(el, 'movieFile').value = '{Nope}';
    input(el, 'movieFile').dispatchEvent(new Event('input'));
    spies.push(spyOn(API.layout, 'saveNaming').mockRejectedValue(new Error(JSON.stringify({ errors: { movieFile: 'unknown token {Nope}' } })) as never));
    await settle(el);
    btn(el, 'Save naming').click();
    await settle(el);
    expect(r(el).textContent).toContain('unknown token {Nope}');
    expect(fieldErrors(new Error('plain text'))).toEqual({});
});

test('removing a root asks first and reports a refusal', async () => {
    const el = await mount();
    const del = spyOn(API.layout, 'removeRootFolder').mockRejectedValue(new Error('root folder is the default'));
    spies.push(del);
    (r(el).querySelector('button[aria-label="Remove /m1"]') as HTMLElement).click();
    await settle(el);
    expect(del).not.toHaveBeenCalled();
    btn(el, 'Remove root folder').click();
    await settle(el);
    expect(del).toHaveBeenCalledWith(1);
    expect(r(el).querySelector('[role="alert"]')?.textContent).toContain('is the default');
});

test('adds a root folder and a load failure offers retry', async () => {
    const el = await mount();
    const add = spyOn(API.layout, 'addRootFolder').mockResolvedValue({} as never);
    spies.push(add);
    input(el, 'path').value = ' /new ';
    input(el, 'path').dispatchEvent(new Event('input'));
    await settle(el);
    btn(el, 'Add root folder').click();
    await settle(el);
    expect(add).toHaveBeenCalledWith('movie', '/new');
    document.body.innerHTML = '';
    const bad = await mount(new Error('down'));
    expect(r(bad).querySelector('ds-state')?.getAttribute('heading')).toBe('Root folders unavailable');
});
