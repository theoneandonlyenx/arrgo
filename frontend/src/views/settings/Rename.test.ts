import { afterEach, expect, spyOn, test } from 'bun:test';
import { API } from '../../services/api';
import type { SettingsRename } from './Rename';

await import('./Rename');

const spies: { mockRestore(): void }[] = [];
afterEach(() => { document.body.innerHTML = ''; spies.splice(0).forEach(s => s.mockRestore()); });
const settle = async (el: SettingsRename) => { for (let i = 0; i < 4; i++) { await el.updateComplete; await new Promise(r => setTimeout(r, 0)); } };
const btn = (el: SettingsRename, label: string) => [...el.shadowRoot!.querySelectorAll('button')].find(b => b.textContent?.trim().startsWith(label)) as HTMLButtonElement;
async function mount() {
    const el = document.createElement('settings-rename') as SettingsRename;
    document.body.appendChild(el);
    await settle(el);
    return el;
}

test('previews a diff, flags conflicts, applies only after confirmation, then follows the job', async () => {
    const items = [
        { importedFileId: 1, title: 'A', oldPath: '/a/old.mkv', newPath: '/a/new.mkv', subtitles: [{ old: 'old.en.srt', new: 'new.en.srt' }] },
        { importedFileId: 2, title: 'B', oldPath: '/b/old.mkv', newPath: '/b/new.mkv', conflict: 'exists' },
        { importedFileId: 3, title: 'C', oldPath: '/c.mkv', newPath: '/c.mkv' },
    ];
    spies.push(spyOn(API.layout, 'renamePreview').mockResolvedValue({ items } as never));
    const rename = spyOn(API.layout, 'rename').mockResolvedValue({ id: 7 } as never);
    spies.push(rename);
    spies.push(spyOn(API.layout, 'renameJob').mockResolvedValue({ id: 7, state: 'done', items: items.map(i => ({ ...i, state: 'done' })) } as never));
    const el = await mount();
    btn(el, 'Preview').click();
    await settle(el);
    const text = el.shadowRoot!.textContent!;
    expect(text).toContain('/a/new.mkv');
    expect(text).toContain('Conflict: exists');
    expect(text).not.toContain('/c.mkv');
    btn(el, 'Apply to 1 files').click();
    await settle(el);
    expect(rename).not.toHaveBeenCalled();
    btn(el, 'Rename files').click();
    await settle(el);
    expect(rename).toHaveBeenCalledWith('movie', 0);
    await new Promise(r => setTimeout(r, 1600));
    await settle(el);
    expect(el.shadowRoot!.textContent).toContain('Rename finished.');
});

test('nothing to rename and preview failure are both reported', async () => {
    const preview = spyOn(API.layout, 'renamePreview').mockResolvedValue({ items: [] } as never);
    spies.push(preview);
    const el = await mount();
    btn(el, 'Preview').click();
    await settle(el);
    expect(el.shadowRoot!.textContent).toContain('Nothing to rename');
    preview.mockRejectedValue(new Error('boom'));
    btn(el, 'Preview').click();
    await settle(el);
    expect(el.shadowRoot!.querySelector('[role="alert"]')?.textContent).toContain('boom');
});
