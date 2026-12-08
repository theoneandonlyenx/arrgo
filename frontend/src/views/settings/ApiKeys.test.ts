import { afterEach, expect, spyOn, test } from 'bun:test';
import { API } from '../../services/api';
import type { APIKey } from '../../types';
import type { SettingsApiKeys } from './ApiKeys';

await import('./ApiKeys');

const spies: { mockRestore(): void }[] = [];
afterEach(() => { document.body.innerHTML = ''; spies.splice(0).forEach(s => s.mockRestore()); });
const spy = <T extends { mockRestore(): void }>(s: T) => { spies.push(s); return s; };

const settle = async (el: SettingsApiKeys) => { for (let i = 0; i < 4; i++) { await el.updateComplete; await new Promise(r => setTimeout(r)); } };
const root = (el: SettingsApiKeys) => el.shadowRoot!;
const btn = (el: SettingsApiKeys, label: string) => [...root(el).querySelectorAll('button')].find(b => b.textContent?.trim() === label) as HTMLButtonElement;

const keys: APIKey[] = [
    { id: 1, name: 'Seerr', scopes: ['radarr', 'sonarr'], createdAt: '2026-01-02T03:04:05Z', lastUsedAt: '2026-01-03T04:05:06Z' },
    { id: 2, name: 'Homepage', scopes: ['read'], createdAt: '2026-01-04T05:06:07Z' },
    { id: 3, name: 'Old', scopes: ['push'], createdAt: '2026-01-05T06:07:08Z', revokedAt: '2026-01-06T07:08:09Z' },
];

async function mount(error?: Error) {
    spy(spyOn(API.settings, 'apiKeys').mockImplementation((async () => {
        if (error) throw error;
        return { apiKeys: keys };
    }) as never));
    const el = document.createElement('settings-api-keys') as SettingsApiKeys;
    document.body.appendChild(el);
    await settle(el);
    return el;
}

test('lists keys with scopes and times but never a key value', async () => {
    const el = await mount();
    const text = root(el).textContent!;
    expect(text).toContain('Seerr');
    expect(text).toContain('radarr, sonarr');
    expect(text).toContain('Homepage');
    expect(text).toContain('Last used Never');
    expect(text).toContain('Revoked');
    expect(root(el).querySelector('input[aria-label="New API key"]')).toBeNull();
});

test('creates a named key and shows the plaintext once', async () => {
    const el = await mount();
    const create = spy(spyOn(API.settings, 'createAPIKey').mockResolvedValue({ apiKey: 'new-secret-key', key: keys[0] } as never));
    const name = root(el).querySelector('input[name="name"]') as HTMLInputElement;
    name.value = 'Autobrr';
    name.dispatchEvent(new Event('input'));
    (root(el).querySelector('input[name="scope-push"]') as HTMLInputElement).click();
    await settle(el);
    btn(el, 'Create key').click();
    await settle(el);
    expect(create).toHaveBeenCalledWith('Autobrr', ['radarr', 'sonarr', 'push']);
    const shown = root(el).querySelector('input[aria-label="New API key"]') as HTMLInputElement;
    expect(shown.value).toBe('new-secret-key');
    const writeText = spy(spyOn(navigator.clipboard, 'writeText').mockResolvedValue(undefined));
    btn(el, 'Copy').click();
    await settle(el);
    expect(writeText).toHaveBeenCalledWith('new-secret-key');
    expect(btn(el, 'Copied')).toBeDefined();
});

test('refuses a nameless key and explains a load failure', async () => {
    const el = await mount();
    const create = spy(spyOn(API.settings, 'createAPIKey').mockResolvedValue({ apiKey: 'x' } as never));
    btn(el, 'Create key').click();
    await settle(el);
    expect(create).not.toHaveBeenCalled();
    expect(root(el).querySelector('[role="alert"]')?.textContent).toContain('name');

    document.body.innerHTML = '';
    const failed = await mount(new Error('offline'));
    expect(root(failed).querySelector('[role="alert"]')?.textContent).toContain('offline');
    expect(btn(failed, 'Try again')).toBeDefined();
});

test('revokes a key after confirmation', async () => {
    const el = await mount();
    const revoke = spy(spyOn(API.settings, 'revokeAPIKey').mockResolvedValue(undefined as never));
    btn(el, 'Revoke').click();
    await settle(el);
    expect(revoke).not.toHaveBeenCalled();
    btn(el, 'Revoke key').click();
    await settle(el);
    expect(revoke).toHaveBeenCalledWith(1);
    expect(root(el).querySelector('[role="status"]')?.textContent).toContain('Revoked Seerr');
});
