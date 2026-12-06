import { afterEach, expect, spyOn, test } from 'bun:test';
import { API } from '../../services/api';
import type { SettingsBackups } from './Backups';

await import('./Backups');

const list = { backups: [{ name: 'a.zip', kind: 'manual', size: 2048, createdAt: '2026-01-02T03:04:05Z' }], settings: { intervalHours: 24, retentionDays: 7 }, directory: '/data/backups' };
const spies: { mockRestore(): void }[] = [];
afterEach(() => { document.body.innerHTML = ''; spies.splice(0).forEach(s => s.mockRestore()); });
const settle = async (el: SettingsBackups) => { for (let i = 0; i < 4; i++) { await el.updateComplete; await new Promise(r => setTimeout(r, 0)); } };
async function mount(data: unknown = list) {
    spies.push(spyOn(API.layout, 'backups').mockImplementation((async () => { if (data instanceof Error) throw data; return data; }) as never));
    const el = document.createElement('settings-backups') as SettingsBackups;
    document.body.appendChild(el);
    await settle(el);
    return el;
}
const r = (el: SettingsBackups) => el.shadowRoot!;
const btn = (el: SettingsBackups, label: string) => [...r(el).querySelectorAll('button')].find(b => b.textContent?.trim() === label) as HTMLButtonElement;

test('lists backups with a download link, and the empty and error states', async () => {
    const el = await mount();
    expect(r(el).textContent).toContain('a.zip');
    expect(r(el).querySelector('a[download]')?.getAttribute('href')).toBe('/api/admin/backups/a.zip/download');
    document.body.innerHTML = '';
    expect(r(await mount({ ...list, backups: [] })).textContent).toBeDefined();
    const empty = await mount({ ...list, backups: [] });
    expect(r(empty).querySelector('ds-state')?.getAttribute('heading')).toBe('No backups yet');
    const bad = await mount(new Error('nope'));
    expect(r(bad).querySelector('ds-state')?.getAttribute('heading')).toBe('Backups unavailable');
});

test('creates a backup and saves the schedule with dirty tracking', async () => {
    const el = await mount();
    const create = spyOn(API.layout, 'createBackup').mockResolvedValue({} as never);
    const save = spyOn(API.layout, 'saveBackupSettings').mockResolvedValue({} as never);
    spies.push(create, save);
    btn(el, 'Back up now').click();
    await settle(el);
    expect(create).toHaveBeenCalled();
    const hours = r(el).querySelector('input[name="intervalHours"]') as HTMLInputElement;
    hours.value = '12';
    hours.dispatchEvent(new Event('input'));
    await settle(el);
    expect(el.dirty).toBe(true);
    btn(el, 'Save schedule').click();
    await settle(el);
    expect(save).toHaveBeenCalledWith({ intervalHours: 12, retentionDays: 7 });
    expect(el.dirty).toBe(false);
});

test('deleting asks first', async () => {
    const el = await mount();
    const del = spyOn(API.layout, 'deleteBackup').mockResolvedValue({} as never);
    spies.push(del);
    (r(el).querySelector('button[aria-label="Delete a.zip"]') as HTMLElement).click();
    await settle(el);
    expect(del).not.toHaveBeenCalled();
    btn(el, 'Delete backup').click();
    await settle(el);
    expect(del).toHaveBeenCalledWith('a.zip');
});

test('restore needs a file and confirmation, shows server refusals, and waits for the restart', async () => {
    const el = await mount();
    const restore = spyOn(API.layout, 'restoreBackup').mockRejectedValueOnce(new Error('not a backup')).mockResolvedValue({ restarting: true });
    spies.push(restore);
    const picker = r(el).querySelector('input[type="file"]') as HTMLInputElement;
    Object.defineProperty(picker, 'files', { value: [new File(['x'], 'b.zip')] });
    picker.dispatchEvent(new Event('change'));
    await settle(el);
    expect(restore).not.toHaveBeenCalled();
    btn(el, 'Restore and restart').click();
    await settle(el);
    expect(r(el).textContent).toContain('not a backup');
    btn(el, 'Restore and restart').click();
    await settle(el);
    expect(r(el).querySelector('ds-state')?.getAttribute('heading')).toBe('ArrGo is restarting');
});
