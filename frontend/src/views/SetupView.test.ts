import { afterEach, expect, spyOn, test } from 'bun:test';
import { API } from '../services/api';
import type { SetupView } from './SetupView';

await import('./SetupView');

const spies: { mockRestore(): void }[] = [];
afterEach(() => { document.body.innerHTML = ''; spies.splice(0).forEach(s => s.mockRestore()); });
const spy = <T extends { mockRestore(): void }>(s: T) => { spies.push(s); return s; };

const root = (el: SetupView) => el.shadowRoot!;
const settle = async (el: SetupView) => { for (let i = 0; i < 4; i++) { await new Promise(r => setTimeout(r)); await el.updateComplete; } };
const btn = (el: SetupView, label: string) => [...root(el).querySelectorAll('button')].find(b => b.textContent?.trim() === label) as HTMLButtonElement;
const heading = (el: SetupView) => root(el).querySelector('h2')?.textContent;
function type(el: SetupView, name: string, value: string) {
    const input = root(el).querySelector(`[name="${name}"]`) as HTMLInputElement;
    input.value = value;
    input.dispatchEvent(new Event('input'));
}
const submit = (el: SetupView) => root(el).querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));

function stubSettings(bootstrap: { created?: boolean; apiKey?: string } = { created: true, apiKey: 'arrgo-key' }) {
    spy(spyOn(API.settings, 'tmdb').mockResolvedValue({ configured: false }));
    spy(spyOn(API.settings, 'media').mockResolvedValue({ moviesPath: '', showsPath: '' }));
    spy(spyOn(API.qbittorrent, 'status').mockResolvedValue({ configured: false }));
    spy(spyOn(API.settings, 'bootstrapAPIKey').mockResolvedValue(bootstrap as never));
    spy(spyOn(API.settings, 'completeSetup').mockResolvedValue(undefined));
}

async function mount(needsAdmin: boolean) {
    const el = document.createElement('setup-view') as SetupView;
    el.needsAdmin = needsAdmin;
    document.body.appendChild(el);
    await settle(el);
    return el;
}

test('walks a fresh install from the admin account to done, with Docker defaults prefilled', async () => {
    stubSettings();
    const setup = spy(spyOn(API.auth, 'setup').mockResolvedValue({ authenticated: false, success: true, username: 'me' }));
    const saveTmdb = spy(spyOn(API.settings, 'saveTmdb').mockResolvedValue({ configured: true }));
    const saveMedia = spy(spyOn(API.settings, 'saveMedia').mockImplementation(async f => f));
    const el = await mount(true);

    expect(heading(el)).toBe('Create your admin account');
    expect(API.settings.tmdb).not.toHaveBeenCalled();
    type(el, 'password', 'short');
    submit(el);
    await settle(el);
    expect(setup).not.toHaveBeenCalled();
    expect(root(el).querySelector('.err')?.textContent).toContain('8 characters');
    type(el, 'username', 'me');
    type(el, 'password', 'long-enough');
    submit(el);
    await settle(el);
    expect(setup).toHaveBeenCalledWith('me', 'long-enough');

    expect(heading(el)).toBe('Connect TMDb');
    expect(root(el).querySelector('a[href^="https://www.themoviedb.org/"]')).not.toBeNull();
    type(el, 'tmdbKey', ' tmdb-key ');
    submit(el);
    await settle(el);
    expect(saveTmdb).toHaveBeenCalledWith('tmdb-key');

    expect(heading(el)).toBe('Media folders');
    expect((root(el).querySelector('[name="moviesPath"]') as HTMLInputElement).value).toBe('/media/movies');
    expect((root(el).querySelector('[name="showsPath"]') as HTMLInputElement).value).toBe('/media/tv');
    submit(el);
    await settle(el);
    expect(saveMedia).toHaveBeenCalledWith({ moviesPath: '/media/movies', showsPath: '/media/tv' });

    expect(heading(el)).toBe('Connect your download client');
    expect((root(el).querySelector('[name="host"]') as HTMLInputElement).value).toBe('http://qbittorrent:8080');
    btn(el, 'Skip for now').click();
    await settle(el);

    expect(heading(el)).toBe('ArrGo is ready');
    expect(root(el).textContent).toContain('radarr');
    expect(root(el).textContent).toContain('sonarr');
    expect(root(el).textContent).toContain('8090');
    expect((root(el).querySelector('input[aria-label="ArrGo API key"]') as HTMLInputElement).value).toBe('arrgo-key');
    let done = false;
    el.addEventListener('setup-done', () => { done = true; });
    btn(el, 'Open ArrGo').click();
    await settle(el);
    expect(API.settings.completeSetup).toHaveBeenCalledTimes(1);
    expect(done).toBe(true);
});

test('the done step never rotates an existing key and points to Settings', async () => {
    stubSettings({ created: false });
    const el = await mount(false);
    await el.go('done');
    await settle(el);
    expect(heading(el)).toBe('ArrGo is ready');
    expect(root(el).querySelector('input[aria-label="ArrGo API key"]')).toBeNull();
    expect(root(el).textContent).toContain('Settings › API keys');
});

test('a signed-in install starts at TMDb and shows a rejected key without moving on', async () => {
    stubSettings();
    spy(spyOn(API.settings, 'saveTmdb').mockRejectedValue(new Error('TMDb did not accept that key.')));
    const el = await mount(false);
    expect(heading(el)).toBe('Connect TMDb');
    expect(root(el).textContent).toContain('step 1 of 3');
    type(el, 'tmdbKey', 'bad');
    submit(el);
    await settle(el);
    expect(heading(el)).toBe('Connect TMDb');
    expect(root(el).querySelector('[role="alert"]')?.textContent).toContain('did not accept');
});

test('tests and saves qBittorrent with the typed key', async () => {
    stubSettings();
    (API.qbittorrent.status as unknown as { mockResolvedValue(v: unknown): void }).mockResolvedValue({
        configured: true, connection: { id: 1, clientType: 'qbittorrent', host: 'http://qbittorrent:8080', username: '', hasApiKey: false, trackerListUrl: '', enabled: true, revision: 4 },
    });
    const test = spy(spyOn(API.qbittorrent, 'test').mockResolvedValue({ state: 'healthy' }));
    const update = spy(spyOn(API.qbittorrent, 'update').mockResolvedValue({} as never));
    const el = await mount(false);
    await el.go('qbittorrent');
    await settle(el);

    submit(el);
    await settle(el);
    expect(update).not.toHaveBeenCalled();
    expect(root(el).querySelector('.err')?.textContent).toContain('API key');

    type(el, 'apiKey', 'qbt-key');
    btn(el, 'Test').click();
    await settle(el);
    expect(test).toHaveBeenCalledWith({ clientType: 'qbittorrent', host: 'http://qbittorrent:8080', username: '', apiKey: 'qbt-key', enabled: true, trackerListUrl: '' });
    expect(root(el).querySelector('[role="status"]')?.textContent).toContain('Connected');

    submit(el);
    await settle(el);
    expect(update).toHaveBeenCalledWith({ clientType: 'qbittorrent', host: 'http://qbittorrent:8080', username: '', apiKey: 'qbt-key', enabled: true, trackerListUrl: '', revision: 4 });
    expect(heading(el)).toBe('ArrGo is ready');
});

function choose(el: SetupView, value: string) {
    const select = root(el).querySelector('[name="clientType"]') as HTMLSelectElement;
    select.value = value;
    select.dispatchEvent(new Event('change'));
}
const field = (el: SetupView, name: string) => root(el).querySelector(`[name="${name}"]`) as HTMLInputElement | null;
const label = (el: SetupView, name: string) => root(el).querySelector(`label[for="f-${name}"]`)?.textContent;

test('switching the download client swaps defaults, labels and the username field', async () => {
    stubSettings();
    const el = await mount(false);
    await el.go('qbittorrent');
    await settle(el);
    expect(label(el, 'host')).toBe('qBittorrent address');
    expect(label(el, 'apiKey')).toBe('API key');
    expect(field(el, 'username')).toBeNull();
    expect(root(el).textContent).toContain('Tools › Options › Web UI');

    choose(el, 'transmission');
    await settle(el);
    expect(field(el, 'host')!.value).toBe('http://transmission:9091');
    expect(label(el, 'apiKey')).toBe('Password');
    expect(field(el, 'username')).not.toBeNull();
    expect(root(el).textContent).toContain('RPC username and password');

    choose(el, 'deluge');
    await settle(el);
    expect(field(el, 'host')!.value).toBe('http://deluge:8112');
    expect(label(el, 'host')).toBe('Deluge address');
    expect(field(el, 'username')).toBeNull();
    expect(root(el).textContent).toContain('connected to a Deluge daemon');

    type(el, 'host', 'http://nas:8112');
    choose(el, 'qbittorrent');
    await settle(el);
    expect(field(el, 'host')!.value).toBe('http://nas:8112');
});

test('Transmission saves without a password and sends clientType and username', async () => {
    stubSettings();
    const test = spy(spyOn(API.qbittorrent, 'test').mockResolvedValue({ state: 'healthy' }));
    const update = spy(spyOn(API.qbittorrent, 'update').mockResolvedValue({} as never));
    const el = await mount(false);
    await el.go('qbittorrent');
    await settle(el);
    choose(el, 'transmission');
    await settle(el);
    type(el, 'username', ' me ');
    btn(el, 'Test').click();
    await settle(el);
    expect(test).toHaveBeenCalledWith({ clientType: 'transmission', host: 'http://transmission:9091', username: 'me', apiKey: '', enabled: true, trackerListUrl: '' });
    submit(el);
    await settle(el);
    expect(update).toHaveBeenCalledWith({ clientType: 'transmission', host: 'http://transmission:9091', username: 'me', apiKey: '', enabled: true, trackerListUrl: '', revision: 0 });
    expect(heading(el)).toBe('ArrGo is ready');
});

test('Deluge needs its password before saving', async () => {
    stubSettings();
    const update = spy(spyOn(API.qbittorrent, 'update').mockResolvedValue({} as never));
    const el = await mount(false);
    await el.go('qbittorrent');
    await settle(el);
    choose(el, 'deluge');
    await settle(el);
    submit(el);
    await settle(el);
    expect(update).not.toHaveBeenCalled();
    expect(root(el).querySelector('.err')?.textContent).toContain('Deluge password');
});

test('shows a retryable error when a step cannot load', async () => {
    stubSettings();
    (API.settings.tmdb as unknown as { mockRejectedValue(v: unknown): void }).mockRejectedValue(new Error('offline'));
    const el = await mount(false);
    expect(root(el).querySelector('ds-state[kind="error"]')).not.toBeNull();
    (API.settings.tmdb as unknown as { mockResolvedValue(v: unknown): void }).mockResolvedValue({ configured: true });
    btn(el, 'Try again').click();
    await settle(el);
    expect(heading(el)).toBe('Connect TMDb');
    expect(btn(el, 'Continue')).toBeDefined();
});
