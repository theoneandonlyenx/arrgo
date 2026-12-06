import { afterEach, expect, spyOn, test } from 'bun:test';
import { API } from '../../services/api';
import type { CustomFormat, QualityDefinition, QualityProfile } from '../../types';
import { cleanPolicy, parseCodecs, profileBody, profileDraft, withCodecs, withFormatScore, withFormats, withMinSeeders, withPolicy, withPolicyJSON, withSizeGB } from './Quality';
import type { SettingsQuality } from './Quality';

await import('./Quality');

const spies: { mockRestore(): void }[] = [];
afterEach(() => { document.body.innerHTML = ''; spies.splice(0).forEach(s => s.mockRestore()); });

const defs: QualityDefinition[] = [{ id: 2, name: '1080p', rank: 20 }, { id: 1, name: '720p', rank: 10 }, { id: 3, name: '2160p', rank: 30 }];
const profile = (o: Partial<QualityProfile> = {}): QualityProfile => ({ id: 5, name: 'HD', upgradeAllowed: true, cutoff: 2, policyVersion: 3, policy: { allowMultiLanguage: true, ageWeight: 4 } as never, items: [{ qualityId: 2, allowed: true, quality: defs[0] }, { qualityId: 1, allowed: false }], ...o });

test('cleanPolicy drops retired weights and refuses non-objects', () => {
    expect(cleanPolicy({ ageWeight: 1, blockHdr: true })).toEqual({ blockHdr: true });
    expect(() => cleanPolicy([])).toThrow();
    expect(() => cleanPolicy(null)).toThrow();
    expect(parseCodecs(' X264, ,x265 ')).toEqual(['x264', 'x265']);
});

test('an existing profile draft lists every quality by rank with data restored', () => {
    const d = profileDraft(profile(), defs);
    expect(d.items.map(i => [i.qualityId, i.allowed])).toEqual([[3, false], [2, true], [1, false]]);
    expect(d.items.find(i => i.qualityId === 1)?.quality?.name).toBe('720p');
    expect(d.policy).toEqual({ allowMultiLanguage: true });
    expect(profileDraft(null, defs)).toMatchObject({ name: '', cutoff: 2, upgradeAllowed: true });
});

test('field edits and the JSON box describe one policy', () => {
    let d = profileDraft(null, defs);
    d = withCodecs(d, 'blockedCodecs', 'AV1, hevc');
    expect(d.policy.blockedCodecs).toEqual(['av1', 'hevc']);
    expect(JSON.parse(d.policyJSON).blockedCodecs).toEqual(['av1', 'hevc']);
    d = withCodecs(d, 'blockedCodecs', '');
    expect(d.policy.blockedCodecs).toBeUndefined();
    d = withSizeGB(d, '4.5');
    expect(d.policy.preferredSizeBytes).toBe(Math.round(4.5 * 2 ** 30));
    d = withPolicy(d, { ...d.policy, blockHdr: true });
    expect(JSON.parse(d.policyJSON).blockHdr).toBe(true);
    const typed = withPolicyJSON(d, '{ "block10Bit": true }');
    expect(typed.policy).toEqual({ block10Bit: true });
    const broken = withPolicyJSON(typed, '{ "block');
    expect(broken.policy).toEqual({ block10Bit: true });
    expect(broken.policyJSON).toBe('{ "block');
});

test('profileBody needs a name and a valid policy object', () => {
    const d = profileDraft(null, defs);
    expect(profileBody(d)).toEqual({ error: 'Give the profile a name.' });
    expect(profileBody({ ...d, name: 'X', policyJSON: '[1]' })).toEqual({ error: 'Policy JSON must be a valid object.' });
    const ok = profileBody({ ...d, name: ' X ', cutoff: '2' as never }) as { body: Record<string, unknown> };
    expect(ok.body.name).toBe('X');
    expect(ok.body.cutoff).toBe(2);
    expect(ok.body).not.toHaveProperty('policyJSON');
});

const formats: CustomFormat[] = [
    { id: 1, name: 'x265', includeCustomFormatWhenRenaming: false, specifications: [{ name: 'x265', implementation: 'ReleaseTitleSpecification', negate: false, required: false, value: 'x265' }] },
    { id: 2, name: 'LQ', includeCustomFormatWhenRenaming: false, specifications: [{ name: 'group', implementation: 'ReleaseGroupSpecification', negate: false, required: false, value: 'YIFY' }] },
];

test('a draft scores every custom format and minimum seeders stays in the policy', () => {
    const d = profileDraft(profile({ formatItems: [{ format: 2, name: 'LQ', score: -100 }], minFormatScore: 5 }), defs, formats);
    expect(d.formatItems).toEqual([{ format: 1, name: 'x265', score: 0 }, { format: 2, name: 'LQ', score: -100 }]);
    expect(d).toMatchObject({ minFormatScore: 5, cutoffFormatScore: 0 });
    expect(profileDraft(null, defs, formats).formatItems.map(i => i.score)).toEqual([0, 0]);
    expect(withFormatScore(d, 1, '25').formatItems[0].score).toBe(25);
    const zero = withMinSeeders(d, '0');
    expect(zero.policy.minSeeders).toBe(0);
    expect(JSON.parse(zero.policyJSON).minSeeders).toBe(0);
    expect(withMinSeeders(zero, '').policy.minSeeders).toBeUndefined();
    expect(profileBody({ ...withPolicy(d, { minSeeders: -1 }), name: 'X' })).toEqual({ error: 'Minimum seeders must be a whole number, 0 or more.' });
});

async function mount(profiles: QualityProfile[] | Error) {
    spies.push(spyOn(API, 'get').mockImplementation((async (path: string) => {
        if (profiles instanceof Error) throw profiles;
        if (path === '/admin/custom-formats') return formats;
        return path.endsWith('/definitions') ? defs : profiles;
    }) as never));
    const el = document.createElement('settings-quality') as SettingsQuality;
    document.body.appendChild(el);
    await settle(el);
    return el;
}
const settle = async (el: SettingsQuality) => { for (let i = 0; i < 3; i++) { await el.updateComplete; await new Promise(r => setTimeout(r, 0)); } };
const root = (el: SettingsQuality) => el.shadowRoot!;
const text = (el: SettingsQuality) => root(el).textContent!.replace(/\s+/g, ' ');
const btn = (el: SettingsQuality, label: string) => [...root(el).querySelectorAll('button')].find(b => b.textContent?.trim() === label || b.getAttribute('aria-label') === label) as HTMLButtonElement;

test('lists profiles and shows empty and error states', async () => {
    const el = await mount([profile()]);
    expect(text(el)).toContain('HD');
    expect(text(el)).toContain('1 quality · upgrades to 1080p');
    document.body.innerHTML = '';
    spies.splice(0).forEach(s => s.mockRestore());
    expect(root(await mount([])).querySelector('ds-state')?.getAttribute('heading')).toBe('No quality profiles');
    document.body.innerHTML = '';
    spies.splice(0).forEach(s => s.mockRestore());
    const failed = await mount(new Error('boom'));
    expect(root(failed).querySelector('ds-state')?.getAttribute('kind')).toBe('error');
});

test('creates a profile, blocks an empty name, then reloads and confirms', async () => {
    const el = await mount([]);
    const request = spyOn(API, 'request').mockResolvedValue({} as never);
    spies.push(request);
    btn(el, 'Add profile').click();
    await settle(el);
    btn(el, 'Save profile').click();
    await settle(el);
    expect(request).not.toHaveBeenCalled();
    expect(root(el).querySelector('form [role="alert"]')?.textContent).toContain('Give the profile a name.');
    const name = root(el).querySelector('[name="name"]') as HTMLInputElement;
    name.value = 'Movies HD';
    name.dispatchEvent(new Event('input', { bubbles: true }));
    btn(el, 'Save profile').click();
    await settle(el);
    expect(request.mock.calls[0][0]).toBe('/admin/quality-profiles');
    expect(request.mock.calls[0][1]).toMatchObject({ method: 'POST' });
    expect(JSON.parse(String(request.mock.calls[0][1]?.body)).name).toBe('Movies HD');
    expect(text(el)).toContain('Movies HD created.');
});

test('deleting a profile asks first', async () => {
    const el = await mount([profile()]);
    const del = spyOn(API, 'delete').mockResolvedValue(undefined as never);
    spies.push(del);
    btn(el, 'Edit HD').click();
    await settle(el);
    btn(el, 'Delete').click();
    await settle(el);
    expect(del).not.toHaveBeenCalled();
    btn(el, 'Delete profile').click();
    await settle(el);
    expect(del).toHaveBeenCalledWith('/admin/quality-profiles/5');
    expect(text(el)).toContain('HD deleted.');
});

test('unsaved edits are kept after closing the sheet and flagged as dirty', async () => {
    const el = await mount([profile()]);
    btn(el, 'Edit HD').click();
    await settle(el);
    const name = root(el).querySelector('[name="name"]') as HTMLInputElement;
    name.value = 'HD v2';
    name.dispatchEvent(new Event('input', { bubbles: true }));
    expect(el.dirty).toBe(true);
    root(el).querySelector<HTMLElement>('ds-sheet.editor')!.dispatchEvent(new CustomEvent('close'));
    await settle(el);
    expect(text(el)).toContain('Unsaved edits to HD v2.');
    expect(el.dirty).toBe(true);
});

const change = (input: HTMLInputElement, value: string) => { input.value = value; input.dispatchEvent(new Event('change', { bubbles: true })); };

test('the profile editor saves format scores, format score limits and minimum seeders', async () => {
    const el = await mount([profile({ formatItems: [{ format: 1, name: 'x265', score: 0 }, { format: 2, name: 'LQ', score: 0 }] })]);
    const request = spyOn(API, 'request').mockResolvedValue({} as never);
    spies.push(request);
    btn(el, 'Edit HD').click();
    await settle(el);
    const field = (selector: string) => root(el).querySelector(selector) as HTMLInputElement;
    expect(field('[name="minSeeders"]').placeholder).toBe('1');
    change(field('[aria-label="Score for LQ"]'), '-10000');
    change(field('[name="minFormatScore"]'), '10');
    change(field('[name="cutoffFormatScore"]'), '500');
    change(field('[name="minSeeders"]'), '0');
    await settle(el);
    btn(el, 'Save profile').click();
    await settle(el);
    expect(request.mock.calls[0][0]).toBe('/admin/quality-profiles/5');
    const body = JSON.parse(String(request.mock.calls[0][1]?.body));
    expect(body.formatItems).toEqual([{ format: 1, name: 'x265', score: 0 }, { format: 2, name: 'LQ', score: -10000 }]);
    expect(body).toMatchObject({ minFormatScore: 10, cutoffFormatScore: 500, policy: { minSeeders: 0 } });
});

test('the custom formats panel lists formats and a change reloads without a loading flash', async () => {
    const el = await mount([profile()]);
    const panel = root(el).querySelector('settings-custom-formats')!;
    expect(panel.shadowRoot!.textContent).toContain('LQ');
    const get = API.get as unknown as { mock: { calls: unknown[][] } };
    const before = get.mock.calls.length;
    panel.dispatchEvent(new CustomEvent('formats-changed', { bubbles: true, composed: true }));
    expect(root(el).querySelector('ds-state[kind="loading"]')).toBeNull();
    await settle(el);
    expect(get.mock.calls.slice(before).map(c => c[0])).toContain('/admin/custom-formats');
});

test('reloaded formats merge into an open draft without losing scores', () => {
    const d = withFormatScore(profileDraft(profile(), defs, formats), 2, '-50');
    const merged = withFormats(d, [formats[1], { ...formats[0], id: 3, name: 'new' }]);
    expect(merged.formatItems).toEqual([{ format: 2, name: 'LQ', score: -50 }, { format: 3, name: 'new', score: 0 }]);
});
