import { afterEach, beforeEach, expect, spyOn, test } from 'bun:test';
import { API } from '../services/api';
import { SECTIONS, sectionFor } from './SettingsView';
import type { SettingsView } from './SettingsView';

await import('./SettingsView');

const realFetch = globalThis.fetch;
const spies: { mockRestore(): void }[] = [];
beforeEach(() => {
    // Sections load their own data; every call fails quietly unless a test cares.
    globalThis.fetch = (async () => new Response('[]', { status: 200, headers: { 'content-type': 'application/json' } })) as never;
    spies.push(spyOn(API, 'checkAuth').mockResolvedValue({ authenticated: true, username: 'alice' }));
    spies.push(spyOn(API, 'get').mockResolvedValue([] as never));
});
afterEach(() => { document.body.innerHTML = ''; globalThis.fetch = realFetch; spies.splice(0).forEach(s => s.mockRestore()); });

async function mount(section = '') {
    const el = document.createElement('settings-view') as SettingsView;
    el.section = section;
    document.body.appendChild(el);
    await settle(el);
    return el;
}
const settle = async (el: SettingsView) => { for (let i = 0; i < 3; i++) { await el.updateComplete; await new Promise(r => setTimeout(r, 0)); } };
const root = (el: SettingsView) => el.shadowRoot!;
const body = (el: SettingsView) => root(el).querySelector('[data-section]')!;
const markDirty = (el: SettingsView) => Object.defineProperty(body(el), 'dirty', { value: true, configurable: true });

test('lists every section as a real link and marks the current one', async () => {
    const el = await mount('indexers');
    const links = [...root(el).querySelectorAll('nav a')] as HTMLAnchorElement[];
    expect(links.map(a => a.getAttribute('href'))).toEqual(SECTIONS.map(s => `#settings/${s.id}`));
    expect(links.filter(a => a.getAttribute('aria-current') === 'page').map(a => a.textContent)).toEqual([expect.stringContaining('Indexers')]);
    expect(body(el).tagName).toBe('SETTINGS-INDEXERS');
    expect(root(el).querySelector('h2')?.textContent).toBe('Indexers');
});

test('hosts every section element, including the connections and subtitles elements', async () => {
    const tags: Record<string, string> = { connections: 'SETTINGS-NOTIFICATIONS', notifications: 'SETTINGS-NOTIFICATIONS', indexers: 'SETTINGS-INDEXERS', lists: 'SETTINGS-LISTS', quality: 'SETTINGS-QUALITY', subtitles: 'SETTINGS-SUBTITLES', account: 'SETTINGS-ACCOUNT', media: 'SETTINGS-MEDIA', migration: 'SETTINGS-MIGRATION', backups: 'SETTINGS-BACKUPS' };
    for (const [id, tag] of Object.entries(tags)) {
        document.body.innerHTML = '';
        expect(body(await mount(id)).tagName).toBe(tag);
    }
});

test('notifications is its own section with phone alerts; connections shows only services', async () => {
    expect(SECTIONS.map(s => s.label)).toContain('Notifications');
    expect(sectionFor('notifications')?.id).toBe('notifications');
    const notifications = await mount('notifications');
    expect(root(notifications).querySelector('h2')?.textContent).toBe('Notifications');
    const n = body(notifications) as HTMLElement & { updateComplete: Promise<unknown> };
    await n.updateComplete;
    expect(n.shadowRoot!.querySelector('settings-phone-alerts')).not.toBeNull();
    expect(n.shadowRoot!.textContent).toContain('Notification channels');
    expect(n.shadowRoot!.textContent).not.toContain('Services');
    document.body.innerHTML = '';
    const connections = await mount('connections');
    const c = body(connections) as HTMLElement & { updateComplete: Promise<unknown> };
    await c.updateComplete;
    expect(c.shadowRoot!.querySelector('settings-phone-alerts')).toBeNull();
    expect(c.shadowRoot!.textContent).toContain('Services');
    expect(c.shadowRoot!.textContent).not.toContain('Notification channels');
});

test('unknown sections show the index', async () => {
    const el = await mount('nonsense');
    expect(root(el).querySelector('.page')?.getAttribute('data-detail')).toBe('false');
});

test('passes the signed-in user to the account section', async () => {
    const el = await mount('account');
    expect((body(el) as unknown as { username: string }).username).toBe('alice');
});

test('the migration section mounts the migration view with the API client', async () => {
    const el = await mount('migration');
    const migration = body(el) as HTMLElement & { api?: unknown; updateComplete: Promise<unknown> };
    expect(migration.tagName).toBe('SETTINGS-MIGRATION');
    expect(migration.api).toBe(API.migration);
    expect(sectionFor('migration')).toMatchObject({ id: 'migration', label: 'Migration' });
});

test('with no section the index leads (mobile) and the first section previews beside it (desktop)', async () => {
    const el = await mount('');
    expect(root(el).querySelector('.page')?.getAttribute('data-detail')).toBe('false');
    expect(root(el).querySelector('h1')?.textContent).toBe('Settings');
    expect(body(el).tagName).toBe('SETTINGS-NOTIFICATIONS');
    const mobileDetail = await mount('quality');
    expect(root(mobileDetail).querySelector('.page')?.getAttribute('data-detail')).toBe('true');
    expect(root(mobileDetail).querySelector('a.back')?.getAttribute('href')).toBe('#settings');
});

test('leaving a section with unsaved edits asks first and can be cancelled', async () => {
    const el = await mount('quality');
    markDirty(el);
    const link = [...root(el).querySelectorAll('nav a')].find(a => a.getAttribute('href') === '#settings/indexers') as HTMLAnchorElement;
    const event = new Event('click', { bubbles: true, cancelable: true });
    link.dispatchEvent(event);
    await settle(el);
    expect(event.defaultPrevented).toBe(true);
    expect(root(el).querySelector('ds-sheet.leave')?.getAttribute('heading')).toBe('Leave without saving?');
    const keep = [...root(el).querySelectorAll('ds-sheet.leave button')].find(b => b.textContent === 'Keep editing') as HTMLButtonElement;
    keep.click();
    expect(window.location.hash).not.toBe('#settings/indexers');
});

test('a clean section lets links through, and so does a link to the same section', async () => {
    const el = await mount('quality');
    const link = [...root(el).querySelectorAll('nav a')].find(a => a.getAttribute('href') === '#settings/indexers') as HTMLAnchorElement;
    const clean = new Event('click', { bubbles: true, cancelable: true });
    link.dispatchEvent(clean);
    expect(clean.defaultPrevented).toBe(false);
    markDirty(el);
    const same = [...root(el).querySelectorAll('nav a')].find(a => a.getAttribute('href') === '#settings/quality') as HTMLAnchorElement;
    const stay = new Event('click', { bubbles: true, cancelable: true });
    same.dispatchEvent(stay);
    expect(stay.defaultPrevented).toBe(false);
});

test('leaving and discarding navigates to the chosen section', async () => {
    const el = await mount('quality');
    markDirty(el);
    const link = [...root(el).querySelectorAll('nav a')].find(a => a.getAttribute('href') === '#settings/account') as HTMLAnchorElement;
    link.dispatchEvent(new Event('click', { bubbles: true, cancelable: true }));
    const leave = [...root(el).querySelectorAll('ds-sheet.leave button')].find(b => b.textContent === 'Leave and discard') as HTMLButtonElement;
    leave.click();
    expect(window.location.hash).toBe('#settings/account');
});
