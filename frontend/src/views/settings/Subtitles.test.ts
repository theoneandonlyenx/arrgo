import { afterEach, expect, test } from 'bun:test';
import type { SubtitleProfile, SubtitleProvider } from '../../types';

await import('./Subtitles');
const { parseLanguages, profilePayload, profileSeed, providerState, validateProfile, validateProvider, newProfileForm, providerSeed } = await import('./subtitles/model');
const originalFetch = globalThis.fetch;
const originalError = console.error;

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } });
const profile = (over: Partial<SubtitleProfile> = {}): SubtitleProfile => ({
    id: 1, name: 'English', languages: [{ code: 'en' }], kinds: ['full'], enabled: true, monitored: true, hearingImpaired: false,
    originalAudioAware: false, allowFallback: true, embeddedPolicy: 'allowed', isDefault: true, revision: 1, createdAt: '', updatedAt: '', ...over,
});
const provider = (over: Partial<SubtitleProvider> = {}): SubtitleProvider => ({
    id: 3, name: 'OpenSubtitles', kind: 'opensubtitles', baseUrl: 'https://api.opensubtitles.com', enabled: true, hasCredentials: true, health: 'unknown', healthMessage: '', ...over,
});

type Handler = (method: string, url: string, body: any) => Response | Promise<Response> | undefined;
const calls: string[] = [];

async function mount(profiles: SubtitleProfile[], providers: SubtitleProvider[], extra: Handler = () => undefined, status: unknown = null) {
    calls.length = 0;
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input).replace('/api', '');
        const method = init?.method ?? 'GET';
        const body = init?.body ? JSON.parse(String(init.body)) : undefined;
        calls.push(`${method} ${url}`);
        const custom = extra(method, url, body);
        if (custom) return custom;
        if (url === '/admin/subtitles/status') return status ? json(status) : new Response('nope', { status: 500 });
        if (method === 'GET' && url === '/admin/subtitles/profiles') return json(profiles);
        if (method === 'GET' && url === '/admin/subtitles/providers') return json(providers);
        return json({});
    }) as unknown as typeof fetch;
    console.error = () => undefined;
    const page = document.createElement('settings-subtitles') as any;
    document.body.append(page);
    await settle(page);
    return page;
}
async function settle(page: any) { for (let i = 0; i < 4; i++) { await new Promise(r => setTimeout(r)); await page.updateComplete; } }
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

test('empty and null responses show empty states', async () => {
    const page = await mount([], []);
    const headings = [...root(page).querySelectorAll('ds-state[kind="empty"]')].map(el => el.getAttribute('heading'));
    expect(headings).toEqual(['No subtitle profiles', 'No subtitle providers']);
});

test('load failure offers retry', async () => {
    const page = await mount([], [], (method, url) => url === '/admin/subtitles/profiles' ? new Response('down', { status: 500 }) : undefined);
    expect(root(page).querySelector('ds-state[kind="error"]')?.getAttribute('message')).toBe('down');
    await press(page, 'Retry');
    expect(calls.filter(c => c === 'GET /admin/subtitles/profiles').length).toBe(2);
});

test('readiness lists blockers with their fix, and says ready when clear', async () => {
    const blockers = [{ code: 'no_provider', severity: 'blocking', summary: 'No provider is configured.', action: 'Add the OpenSubtitles provider.' }];
    const page = await mount([profile()], [provider()], undefined, { blockers });
    expect(root(page).textContent).toContain('No provider is configured.');
    expect(root(page).textContent).toContain('Add the OpenSubtitles provider.');
    expect(root(page).textContent).toContain('Blocking');
    document.body.replaceChildren();
    const ready = await mount([profile()], [provider()], undefined, { blockers: [] });
    expect(root(ready).textContent).toContain('Everything automatic subtitles need is in place.');
});

test('provider rows show credential state and quota but never secrets', async () => {
    const page = await mount([], [provider({ apiKey: 'LEAK', quotaRemaining: 17 }), provider({ id: 4, name: 'Podnapisi', hasCredentials: false })]);
    const text = root(page).textContent!;
    expect(text).toContain('Credentials saved');
    expect(text).toContain('No credentials');
    expect(text).toContain('Quota left 17');
    expect(text).not.toContain('LEAK');
    await press(page, 'OpenSubtitles');
    for (const id of ['f-apiKey', 'f-username', 'f-password']) {
        const input = root(page).getElementById(id) as HTMLInputElement;
        expect(input.type).toBe('password');
        expect(input.value).toBe('');
    }
});

test('saving a provider with blank credentials keeps stored secrets', async () => {
    let sent: any;
    const page = await mount([], [provider()], (method, url, body) => { if (method === 'PUT' && url === '/admin/subtitles/providers') { sent = body; return json(provider()); } });
    await press(page, 'OpenSubtitles');
    await press(page, 'Save');
    expect(sent).toMatchObject({ id: 3, apiKey: '', username: '', password: '' });
    expect(root(page).textContent).toContain('OpenSubtitles saved.');
});

test('save and test stores the typed key first, then reports health inline', async () => {
    const order: string[] = [];
    const page = await mount([], [provider({ hasCredentials: false })], (method, url, body) => {
        if (method === 'PUT' && url === '/admin/subtitles/providers') { order.push(`save:${body.apiKey}`); return json(provider()); }
        if (url.endsWith('/test')) { order.push('test'); return json({ provider: 'opensubtitles', healthy: true, message: 'authenticated', quotaRemaining: 9 }); }
    });
    await press(page, 'OpenSubtitles');
    await type(page, 'f-apiKey', 'pasted');
    await press(page, 'Save and test');
    expect(order).toEqual(['save:pasted', 'test']);
    expect(root(page).querySelector('.result.ok')?.textContent).toContain('Healthy: authenticated');
    expect((root(page).getElementById('f-apiKey') as HTMLInputElement).value).toBe('');
    expect(page.providers[0].quotaRemaining).toBe(9);
});

test('a failed test from the list is explicit and marks the row', async () => {
    const page = await mount([], [provider()], (method, url) => url.endsWith('/test') ? json({ provider: 'x', healthy: false, message: 'quota exhausted' }) : undefined);
    await press(page, 'Test OpenSubtitles');
    expect(root(page).querySelector('.note.signal')?.textContent).toContain('Unhealthy: quota exhausted');
    expect(root(page).textContent).toContain('Unhealthy');
});

test('profile form validates languages next to the field and sends nothing', async () => {
    const page = await mount([], []);
    await press(page, 'Add profile');
    await type(page, 'f-name', 'Spanish');
    await type(page, 'f-languages', 'es, !!');
    await press(page, 'Save');
    expect(root(page).getElementById('f-languages-e')?.textContent).toContain('"!!"');
    expect(calls.some(c => c.startsWith('POST'))).toBe(false);
});

test('creating a profile from chips and text posts the parsed languages', async () => {
    let sent: any;
    const page = await mount([], [], (method, url, body) => { if (method === 'POST' && url === '/admin/subtitles/profiles') { sent = body; return json(profile({ id: 5, name: 'Spanish' })); } });
    await press(page, 'Add profile');
    await type(page, 'f-name', 'Spanish');
    await press(page, 'es');
    await type(page, 'f-languages', 'es, pt-BR');
    await press(page, 'Save');
    expect(sent.languages).toEqual([{ code: 'es' }, { code: 'pt-BR' }]);
    expect(sent.kinds).toEqual(['full']);
    expect(root(page).textContent).toContain('Spanish created.');
    expect(page.profiles.map((p: SubtitleProfile) => p.id)).toEqual([5]);
});

test('make default promotes another profile from its row', async () => {
    const spanish = profile({ id: 2, name: 'Spanish', isDefault: false });
    const page = await mount([profile(), spanish], [], (method, url) => url === '/admin/subtitles/profiles/2/default' ? json([profile({ isDefault: false }), { ...spanish, isDefault: true }]) : undefined);
    await press(page, 'Make Spanish the default profile');
    expect(page.profiles.find((p: SubtitleProfile) => p.id === 2).isDefault).toBe(true);
    expect(root(page).textContent).toContain('Spanish is now the default profile.');
});

test('deleting asks first, then offers a replacement when titles still use the profile', async () => {
    const deletes: string[] = [];
    const page = await mount([profile(), profile({ id: 2, name: 'Spanish', isDefault: false })], [], (method, url) => {
        if (method === 'DELETE') {
            deletes.push(url);
            return url.includes('reassignTo') ? new Response(null, { status: 204 }) : new Response('subtitle profile is assigned and cannot be deleted without reassignment', { status: 400 });
        }
    });
    await press(page, 'English');
    await press(page, 'Delete');
    expect(deletes).toEqual([]);
    await press(page, 'Delete profile');
    expect(deletes).toEqual(['/admin/subtitles/profiles/1']);
    expect(root(page).querySelector('.result.bad')?.textContent).toContain('assigned');
    const select = root(page).getElementById('f-replacement') as HTMLSelectElement;
    expect([...select.options].map(o => o.value)).toEqual(['2']);
    await press(page, 'Move and delete');
    expect(deletes).toContain('/admin/subtitles/profiles/1?reassignTo=2');
    expect(root(page).textContent).toContain('English deleted.');
    expect(page.profiles.map((p: SubtitleProfile) => p.name)).toEqual(['Spanish']);
});

test('closing with edits keeps a draft; reopening offers to discard it', async () => {
    const page = await mount([profile()], []);
    await press(page, 'English');
    await type(page, 'f-name', 'English (UK)');
    await press(page, 'Cancel');
    expect(root(page).textContent).toContain('Your edits were not saved');
    await press(page, 'English');
    expect((root(page).getElementById('f-name') as HTMLInputElement).value).toBe('English (UK)');
    await press(page, 'Discard edits');
    expect((root(page).getElementById('f-name') as HTMLInputElement).value).toBe('English');
});

test('model: languages, payload and provider state', () => {
    expect(parseLanguages('en, es  fr,en')).toEqual(['en', 'es', 'fr']);
    const seed = profileSeed(profile({ cutoffLanguage: 'en', languages: [{ code: 'en' }, { code: 'es' }] }));
    expect(seed.languages).toBe('en, es');
    expect(profilePayload({ ...seed, cutoffLanguage: ' ' }).cutoffLanguage).toBeUndefined();
    expect(validateProfile(newProfileForm())).toMatchObject({ name: expect.any(String), languages: expect.any(String) });
    expect(validateProfile({ ...newProfileForm(), name: 'x', languages: 'en', kinds: [] })).toHaveProperty('kinds');
    expect(validateProvider({ ...providerSeed(provider()), baseUrl: 'api' })).toHaveProperty('baseUrl');
    expect(providerState(provider({ enabled: false })).label).toBe('Disabled');
    expect(providerState(provider({ health: 'healthy' })).tone).toBe('ok');
    expect(providerState(provider({ health: 'error' })).bad).toBe(true);
});
