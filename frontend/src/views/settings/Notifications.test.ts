import { afterEach, expect, test } from 'bun:test';
import type { Notification } from '../../types';

await import('./Notifications');
const { channelSeed, hostOf, keepsSecret, newChannel, qbitPayload, qbitRow, qbitSeed, seerrPayload, seerrSeed, switchClient, validateChannel, validateQbit, validateSeerr } = await import('./notifications/model');
const originalFetch = globalThis.fetch;
const originalError = console.error;

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } });
const channel = (over: Partial<Notification> = {}): Notification => ({
    ...newChannel('Jellyfin'), id: 7, name: 'Living room', config: { serverType: 'jellyfin', host: 'jellyfin:8096', apiKey: 'SECRET-KEY', updateLibrary: false }, savedSecrets: ['apiKey'], ...over,
});
const seerrState = { configured: true, integration: { baseUrl: 'https://seerr.example', hasApiKey: true, enabled: true, timeoutSeconds: 20, minimumVersionMajor: 3, rateLimitSeconds: 4, revision: 3 }, health: { state: 'healthy', version: '3.0.1' } };
const qbitState = { configured: true, connection: { id: 1, host: 'http://qbit:8080', hasApiKey: true, trackerListUrl: '', enabled: true, revision: 2 } };

type Handler = (method: string, url: string, body: any) => Response | undefined;
const calls: string[] = [];

async function mount(extra: Handler = () => undefined, channels: Notification[] = [channel()], view: 'connections' | 'notifications' = 'notifications') {
    calls.length = 0;
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input).replace('/api', '');
        const method = init?.method ?? 'GET';
        const body = init?.body ? JSON.parse(String(init.body)) : undefined;
        calls.push(`${method} ${url}`);
        const custom = extra(method, url, body);
        if (custom) return custom;
        if (method === 'GET' && url === '/admin/notification') return json(channels);
        if (url === '/admin/seerr') return json(seerrState);
        if (url === '/admin/seerr/diagnostics') return json([{ id: 1, category: 'rate_limited', message: 'retry later', createdAt: '' }, { id: 2, category: '', message: '', createdAt: '' }]);
        if (url === '/admin/qbittorrent') return json(qbitState);
        return json({});
    }) as unknown as typeof fetch;
    const page = document.createElement('settings-notifications') as any;
    page.view = view;
    document.body.append(page);
    await settle(page);
    return page;
}

async function settle(page: any) {
    for (let i = 0; i < 4; i++) { await new Promise(r => setTimeout(r)); await page.updateComplete; }
}
const root = (page: any) => page.shadowRoot as ShadowRoot;
const button = (scope: ParentNode, label: string) => [...scope.querySelectorAll('button')].find(b => b.textContent?.trim() === label || b.querySelector('.t')?.textContent === label || b.getAttribute('aria-label') === label) as HTMLButtonElement;
const press = async (page: any, label: string) => { const b = button(root(page), label); if (!b) throw new Error(`no button ${label}`); b.click(); await settle(page); };
const type = async (page: any, id: string, value: string) => {
    const input = root(page).getElementById(id) as HTMLInputElement;
    input.value = value;
    input.dispatchEvent(new Event('input', { bubbles: true }));
    await settle(page);
};

afterEach(() => { globalThis.fetch = originalFetch; console.error = originalError; document.body.replaceChildren(); });

test('connections lists the services with plain status words', async () => {
    const page = await mount(undefined, undefined, 'connections');
    const text = root(page).textContent!;
    expect(text).toContain('Seerr');
    expect(text).toContain('Healthy');
    expect(text).toContain('qBittorrent');
    expect(text).toContain('Tracker sync off');
    expect(text).not.toContain('Living room');
    expect(root(page).querySelector('settings-phone-alerts')).toBeNull();
});

test('notifications lists phone alerts and the channels', async () => {
    const page = await mount();
    const text = root(page).textContent!;
    expect(root(page).querySelector('settings-phone-alerts')).not.toBeNull();
    expect(text).toContain('Living room');
    expect(text).toContain('jellyfin:8096');
    expect(text).not.toContain('SECRET-KEY');
    expect(text).not.toContain('qBittorrent');
});

test('empty channel list offers the first add; load failure offers retry', async () => {
    const empty = await mount(() => undefined, []);
    expect(root(empty).querySelector('ds-state[kind="empty"]')).not.toBeNull();
    document.body.replaceChildren();

    console.error = () => undefined;
    const broken = await mount((method, url) => method === 'GET' && url === '/admin/notification' ? new Response('boom', { status: 500 }) : undefined);
    expect(root(broken).querySelector('ds-state[kind="error"]')?.getAttribute('message')).toBe('boom');
    expect(button(root(broken), 'Retry')).toBeDefined();
});

test('editing a channel never shows the stored secret and keeps blank as "keep"', async () => {
    let sent: any;
    const page = await mount((method, url, body) => { if (method === 'PUT' && url === '/admin/notification/7') { sent = body; return json({}); } });
    await press(page, 'Living room');
    const key = root(page).getElementById('f-apiKey') as HTMLInputElement;
    expect(key.type).toBe('password');
    expect(key.value).toBe('');
    expect(key.placeholder).toContain('Saved');
    await press(page, 'Save');
    expect(sent.config.apiKey).toBe('');
    expect(sent.name).toBe('Living room');
    expect(root(page).textContent).toContain('Living room saved.');
});

test('validation shows a message next to the field and sends nothing', async () => {
    const page = await mount();
    await press(page, 'Add channel');
    await press(page, 'Save');
    expect(root(page).getElementById('f-name-e')?.textContent).toContain('name');
    expect(root(page).getElementById('f-name')?.getAttribute('aria-invalid')).toBe('true');
    expect(calls.some(c => c.startsWith('POST'))).toBe(false);
});

test('creating a Radarr/Sonarr webhook channel posts the typed form', async () => {
    let sent: any;
    const page = await mount((method, url, body) => { if (method === 'POST' && url === '/admin/notification') { sent = body; return json({}); } }, []);
    await press(page, 'Add channel');
    await press(page, 'Radarr/Sonarr webhook');
    await type(page, 'f-name', 'Subs');
    await type(page, 'f-url', 'http://bazarr:6767/api/webhooks/radarr');
    await press(page, 'Save');
    expect(sent).toMatchObject({ name: 'Subs', implementation: 'ArrWebhook', onMovieAdded: true, onGrab: true, onApplicationUpdate: true });
    expect(sent.enabled).toBe(true);
    expect(sent.config).toEqual({ url: 'http://bazarr:6767/api/webhooks/radarr', method: 'POST', username: '', password: '' });
    expect(sent).not.toHaveProperty('savedSecrets');
});

test('send a test reports success and failure inline without saving', async () => {
    let fail = false;
    const page = await mount((method, url) => {
        if (url === '/admin/notification/test') return fail ? new Response('connection refused', { status: 502 }) : json({});
    });
    await press(page, 'Living room');
    await press(page, 'Send a test');
    expect(root(page).querySelector('.result.ok')?.textContent).toContain('Test sent to Jellyfin');
    fail = true;
    console.error = () => undefined;
    await press(page, 'Send a test');
    expect(root(page).querySelector('.result.bad')?.textContent).toContain('connection refused');
    expect(calls.filter(c => c.startsWith('PUT') || c === 'POST /admin/notification')).toEqual([]);
});

test('delete asks first and only then sends DELETE', async () => {
    const page = await mount();
    await press(page, 'Living room');
    await press(page, 'Delete');
    expect(calls.some(c => c.startsWith('DELETE'))).toBe(false);
    expect(root(page).querySelector('[role="alertdialog"]')?.textContent).toContain('Living room');
    await press(page, 'Keep it');
    expect(root(page).getElementById('f-name')).not.toBeNull();
    await press(page, 'Delete');
    await press(page, 'Delete channel');
    expect(calls).toContain('DELETE /admin/notification/7');
    expect(root(page).textContent).toContain('Living room deleted.');
});

test('closing a sheet with edits keeps them as a draft that comes back', async () => {
    const page = await mount();
    await press(page, 'Living room');
    await type(page, 'f-name', 'Den');
    await press(page, 'Cancel');
    expect(root(page).textContent).toContain('Your edits were not saved');
    expect(root(page).textContent).toContain('Edited');
    await press(page, 'Living room');
    expect((root(page).getElementById('f-name') as HTMLInputElement).value).toBe('Den');
    expect(root(page).textContent).toContain('unsaved edits are back');
    await press(page, 'Discard edits');
    expect((root(page).getElementById('f-name') as HTMLInputElement).value).toBe('Living room');
});

test('Seerr test sends the typed form as numbers and reports the result', async () => {
    let sent: any;
    const page = await mount((method, url, body) => { if (url === '/admin/seerr/test') { sent = body; return json({ state: 'healthy', version: '3.0.1' }); } }, undefined, 'connections');
    await press(page, 'Seerr');
    await type(page, 'f-apiKey', 'typed-token');
    await press(page, 'Test connection');
    expect(sent).toMatchObject({ baseUrl: 'https://seerr.example', apiKey: 'typed-token', timeoutSeconds: 20, rateLimitSeconds: 4 });
    expect(root(page).querySelector('.result.ok')?.textContent).toContain('Seerr 3.0.1');
    expect(root(page).textContent).toContain('rate_limited: retry later');
    expect(root(page).textContent).not.toContain('::');
});

test('a stale Seerr save reloads and asks the person to save again', async () => {
    const page = await mount((method, url) => { if (method === 'PUT' && url === '/admin/seerr') return new Response('stale revision', { status: 409 }); }, undefined, 'connections');
    console.error = () => undefined;
    await press(page, 'Seerr');
    await press(page, 'Save');
    expect(root(page).querySelector('.result.bad')?.textContent).toContain('press Save again');
    expect(calls.filter(c => c === 'GET /admin/seerr').length).toBe(2);
});

test('model: validation and seeds', () => {
    expect(validateChannel({ ...newChannel('Jellyfin'), name: '' })).toHaveProperty('name');
    expect(validateChannel({ ...newChannel('ArrWebhook'), name: 'x' })).toHaveProperty('url');
    expect(validateChannel({ ...newChannel('Jellyfin'), name: 'x', config: { ...newChannel('Jellyfin').config, host: 'jellyfin:8096', apiKey: 'k' } })).toEqual({});
    expect(channelSeed(channel()).config.apiKey).toBe('');
    const f = { ...seerrSeed(), baseUrl: 'seerr', timeoutSeconds: '0', minimumVersionMajor: '2', rateLimitSeconds: 'x' };
    expect(Object.keys(validateSeerr(f)).sort()).toEqual(['baseUrl', 'minimumVersionMajor', 'rateLimitSeconds', 'timeoutSeconds']);
    expect(seerrPayload({ ...seerrSeed(), timeoutSeconds: '9' }).timeoutSeconds).toBe(9);
    expect(validateQbit({ ...qbitSeed(), host: 'qbit', trackerListUrl: 'x' })).toHaveProperty('trackerListUrl');
});

test('model: download client seed, secret rules and payload per client type', () => {
    const saved = { ...qbitState.connection, clientType: 'qbittorrent' as const, username: '' };
    expect(qbitSeed()).toMatchObject({ clientType: 'qbittorrent', host: '', username: '', apiKey: '' });
    expect(qbitSeed({ ...saved, clientType: 'transmission', username: 'tr' })).toMatchObject({ clientType: 'transmission', username: 'tr', apiKey: '' });
    expect(qbitSeed({ ...saved, clientType: 'rtorrent' as never }).clientType).toBe('qbittorrent');

    const blank = { ...qbitSeed(), host: 'http://box:1' };
    expect(validateQbit(blank)).toHaveProperty('apiKey');
    expect(validateQbit(blank).apiKey).toContain('API key');
    expect(validateQbit(blank, saved)).toEqual({});
    expect(validateQbit({ ...blank, clientType: 'deluge' })).toHaveProperty('apiKey');
    expect(validateQbit({ ...blank, clientType: 'deluge' }, saved).apiKey).toContain('Deluge password');
    expect(validateQbit({ ...blank, clientType: 'deluge' }, { ...saved, clientType: 'deluge' })).toEqual({});
    expect(validateQbit({ ...blank, clientType: 'transmission' })).toEqual({});
    expect(validateQbit({ ...blank, clientType: 'transmission', trackerListUrl: 'x' })).toEqual({});

    expect(switchClient(qbitSeed(), 'deluge').host).toBe('http://deluge:8112');
    expect(switchClient({ ...qbitSeed(), host: 'http://qbittorrent:8080' }, 'transmission').host).toBe('http://transmission:9091');
    expect(switchClient({ ...qbitSeed(), host: 'http://nas:9091' }, 'deluge').host).toBe('http://nas:9091');

    const form = { ...qbitSeed(), clientType: 'transmission' as const, host: ' http://tr:9091 ', username: ' me ', apiKey: 'pw' };
    expect(qbitPayload(form)).toMatchObject({ clientType: 'transmission', host: 'http://tr:9091', username: 'me', apiKey: 'pw' });
    expect(qbitPayload({ ...form, clientType: 'deluge' }).username).toBe('');
    expect(qbitRow({ ...saved, clientType: 'deluge' }).label).toBe('Enabled');
    expect(hostOf('http://qbit:8080/x')).toBe('qbit');
    expect(hostOf('nope')).toBe('');
});

test('switching client clears a typed secret, keepsSecret follows the saved type, and tracker url is qBittorrent-only', () => {
    expect(switchClient({ ...qbitSeed(), apiKey: 'typed' }, 'deluge').apiKey).toBe('');
    expect(keepsSecret({ hasApiKey: true, clientType: 'deluge' } as any, 'deluge')).toBe(true);
    expect(keepsSecret({ hasApiKey: true, clientType: 'deluge' } as any, 'qbittorrent')).toBe(false);
    expect(keepsSecret(undefined, 'qbittorrent')).toBe(false);
    expect(qbitPayload({ ...qbitSeed(), clientType: 'deluge', trackerListUrl: 'http://t' }).trackerListUrl).toBe('');
    expect(qbitPayload({ ...qbitSeed(), trackerListUrl: ' http://t ' }).trackerListUrl).toBe('http://t');
});

test('dirty reflects unsaved path-mapping edits', async () => {
    const page = await mount(undefined, [], 'connections');
    expect(page.dirty).toBe(false);
    const pm = page.shadowRoot.querySelector('settings-path-mappings');
    pm.rows = [{ host: 'h', remotePath: '/a', localPath: '' }];
    expect(page.dirty).toBe(true);
});

test('the download client editor switches type and sends clientType and username', async () => {
    let sent: any;
    const page = await mount((method, url, body) => { if (method === 'PUT' && url === '/admin/qbittorrent') { sent = body; return json({}); } }, undefined, 'connections');
    await press(page, 'qBittorrent');
    expect(root(page).querySelector('ds-sheet')?.getAttribute('heading')).toBe('Download client');
    expect(root(page).getElementById('f-username')).toBeNull();
    expect(root(page).textContent).toContain('Tracker list');
    const select = root(page).getElementById('f-clientType') as HTMLSelectElement;
    select.value = 'transmission';
    select.dispatchEvent(new Event('change'));
    await settle(page);
    expect((root(page).getElementById('f-host') as HTMLInputElement).value).toBe('http://qbit:8080');
    expect(root(page).querySelector('label[for="f-apiKey"]')?.textContent).toBe('Password');
    expect((root(page).getElementById('f-apiKey') as HTMLInputElement).placeholder).toBe('');
    expect(root(page).textContent).not.toContain('Tracker list');
    await type(page, 'f-username', 'me');
    await press(page, 'Save');
    expect(sent).toMatchObject({ clientType: 'transmission', host: 'http://qbit:8080', username: 'me', apiKey: '', revision: 2 });
    expect(root(page).textContent).toContain('Transmission saved.');
});

test('switching to Deluge needs a new password even when another secret is stored', async () => {
    const page = await mount(undefined, undefined, 'connections');
    await press(page, 'qBittorrent');
    const select = root(page).getElementById('f-clientType') as HTMLSelectElement;
    select.value = 'deluge';
    select.dispatchEvent(new Event('change'));
    await settle(page);
    await press(page, 'Save');
    expect(root(page).getElementById('f-apiKey-e')?.textContent).toContain('Deluge password');
    expect(calls.some(c => c === 'PUT /admin/qbittorrent')).toBe(false);
});

test('the connections row names the saved client type', async () => {
    const page = await mount((method, url) => url === '/admin/qbittorrent' ? json({ configured: true, connection: { ...qbitState.connection, clientType: 'transmission', username: '' } }) : undefined, undefined, 'connections');
    const text = root(page).textContent!;
    expect(text).toContain('Transmission');
    expect(text).not.toContain('qBittorrent');
    expect(text).toContain('Remote path mappings');
    expect(root(page).querySelector('settings-path-mappings')).not.toBeNull();
});

const checkbox = (page: any, key: string) => root(page).getElementById(`c-${key}`) as HTMLInputElement | null;

test('the type picker groups all ten channel types and explains the chosen one', async () => {
    const page = await mount(() => undefined, []);
    await press(page, 'Add channel');
    const groups = [...root(page).querySelectorAll('.chips[role="group"]')].map(g => [...g.querySelectorAll('button')].map(b => b.textContent?.trim()));
    expect(groups).toEqual([
        ['Discord', 'Telegram', 'ntfy', 'Pushover', 'Gotify', 'Apprise'],
        ['Jellyfin / Emby', 'Plex'],
        ['Webhook', 'Radarr/Sonarr webhook'],
    ]);
    const text = root(page).textContent!;
    for (const g of ['Apps and chat', 'Media servers', 'Automation']) expect(text).toContain(g);
    expect(button(root(page), 'Discord').getAttribute('aria-pressed')).toBe('true');
    await press(page, 'Telegram');
    expect(button(root(page), 'Telegram').getAttribute('aria-pressed')).toBe('true');
    expect(root(page).textContent).toContain('Telegram bot');
    expect((root(page).getElementById('f-botToken') as HTMLInputElement).type).toBe('password');
    expect(root(page).getElementById('f-chatId')).not.toBeNull();
    expect(root(page).getElementById('f-webhookUrl')).toBeNull();
});

test('changing the type resets the config but keeps the name', async () => {
    const page = await mount(() => undefined, []);
    await press(page, 'Add channel');
    await press(page, 'ntfy');
    await type(page, 'f-name', 'Phone');
    await type(page, 'f-topic', 'my-topic');
    await press(page, 'Gotify');
    expect(page.channelForm.name).toBe('Phone');
    expect(page.channelForm.config).toEqual({ serverUrl: '', appToken: '', priority: 5 });
    expect(root(page).getElementById('f-topic')).toBeNull();
});

test('media servers only offer the events they act on', async () => {
    const page = await mount(() => undefined, []);
    await press(page, 'Add channel');
    await press(page, 'Plex');
    for (const hidden of ['onGrab', 'onMovieAdded', 'onDownloadFailure', 'onManualInteractionRequired', 'onHealthIssue', 'includeHealthWarnings', 'onApplicationUpdate']) {
        expect(checkbox(page, hidden)).toBeNull();
    }
    for (const on of ['onImport', 'onUpgrade', 'onRename', 'onMovieDelete', 'onMovieFileDelete']) expect(checkbox(page, on)?.checked).toBe(true);
    await press(page, 'Discord');
    expect(checkbox(page, 'onGrab')?.checked).toBe(true);
    expect(checkbox(page, 'onManualInteractionRequired')?.checked).toBe(true);
    expect(root(page).textContent).not.toMatch(/movie/i);
});

test('a test of a saved channel sends its id and blank secrets, never savedSecrets', async () => {
    let sent: any;
    const page = await mount((method, url, body) => { if (url === '/admin/notification/test') { sent = body; return json({}); } });
    await press(page, 'Living room');
    await press(page, 'Send a test');
    expect(sent.id).toBe(7);
    expect(sent.config.apiKey).toBe('');
    expect(sent).not.toHaveProperty('savedSecrets');
});

test('a saved secret is optional on edit and says it is kept', async () => {
    let sent: any;
    const pushover: Notification = { ...newChannel('Pushover'), id: 3, name: 'Phones', savedSecrets: ['apiToken', 'userKey'] };
    const page = await mount((method, url, body) => { if (method === 'PUT') { sent = body; return json({}); } }, [pushover]);
    await press(page, 'Phones');
    for (const id of ['f-apiToken', 'f-userKey']) expect((root(page).getElementById(id) as HTMLInputElement).placeholder).toBe('Saved. Leave blank to keep it.');
    await press(page, 'Save');
    expect(sent.config).toMatchObject({ apiToken: '', userKey: '', priority: 0 });
});

test('channel rows show the type and a non-secret target, or Incomplete', async () => {
    const rows: Notification[] = [
        { ...newChannel('Discord'), id: 1, name: 'Chat', config: { webhookUrl: '', username: '', avatarUrl: '' }, savedSecrets: ['webhookUrl'] },
        { ...newChannel('Telegram'), id: 2, name: 'Tg', config: { ...newChannel('Telegram').config, botToken: 'BOT-SECRET', chatId: '-100123' }, savedSecrets: ['botToken'] },
        { ...newChannel('Webhook'), id: 3, name: 'Hook', config: { url: 'https://user:PASS@hooks.example/x?token=URL-SECRET', method: 'POST', username: '', password: 'PW-SECRET' }, savedSecrets: ['password'] },
        { ...newChannel('Ntfy'), id: 4, name: 'Push', config: { ...newChannel('Ntfy').config, topic: 'arrgo', token: 'NTFY-SECRET' } },
        { ...newChannel('Discord'), id: 5, name: 'Unfinished', config: { webhookUrl: '', username: '', avatarUrl: '' } },
    ];
    const page = await mount(() => undefined, rows);
    const items = [...root(page).querySelectorAll('.list .open')].map(b => b.textContent!.replace(/\s+/g, ' ').trim());
    expect(items[0]).toBe('ChatDiscord 6 events');
    expect(items[1]).toContain('Telegram · -100123');
    expect(items[2]).toContain('Webhook · hooks.example');
    expect(items[3]).toContain('ntfy · arrgo');
    expect(items[4]).toContain('Incomplete');
    const text = root(page).textContent!;
    expect(text).not.toMatch(/SECRET|PASS/);
});

test('the empty state mentions the new kinds of channel', async () => {
    const page = await mount(() => undefined, []);
    const message = root(page).querySelector('ds-state[kind="empty"]')?.getAttribute('message') ?? '';
    for (const word of ['Discord', 'Telegram', 'ntfy', 'Plex', 'Bazarr']) expect(message).toContain(word);
});

test('turning a channel off keeps every event subscription', async () => {
    let sent: any;
    const page = await mount((method, url, body) => { if (method === 'PUT' && url === '/admin/notification/7') { sent = body; return json({}); } });
    await press(page, 'Living room');
    const enabled = root(page).getElementById('c-enabled') as HTMLInputElement;
    expect(enabled.checked).toBe(true);
    enabled.checked = false;
    enabled.dispatchEvent(new Event('change'));
    await settle(page);
    await press(page, 'Save');
    expect(sent.enabled).toBe(false);
    expect(sent).toMatchObject({ onImport: true, onUpgrade: true, onRename: true, onMovieDelete: true, onMovieFileDelete: true });
});

test('a paused channel without saved secrets shows Off and Needs secret', async () => {
    const paused: Notification = { ...newChannel('Discord'), id: 1, name: 'Migrated webhook', enabled: false, config: { webhookUrl: '', username: '', avatarUrl: '' } };
    const page = await mount(() => undefined, [paused]);
    const row = root(page).querySelector('.list .open')!.textContent!.replace(/\s+/g, ' ').trim();
    expect(row).toContain('Off · Needs secret');
    expect(row).toContain('Incomplete');
});

test('a paused channel that has its secret only says Off', async () => {
    const paused: Notification = { ...newChannel('Telegram'), id: 2, name: 'Paused bot', enabled: false, config: { ...newChannel('Telegram').config, chatId: '-100123' }, savedSecrets: ['botToken'] };
    const page = await mount(() => undefined, [paused]);
    const row = root(page).querySelector('.list .open')!.textContent!.replace(/\s+/g, ' ').trim();
    expect(row).toContain('Off');
    expect(row).not.toContain('Needs secret');
});
