import { afterEach, expect, spyOn, test } from 'bun:test';
import { API } from '../../services/api';
import type { SettingsAccount } from './Account';

await import('./Account');

const spies: { mockRestore(): void }[] = [];
afterEach(() => { document.body.innerHTML = ''; spies.splice(0).forEach(s => s.mockRestore()); });

const settle = async (el: SettingsAccount) => { for (let i = 0; i < 3; i++) { await el.updateComplete; await new Promise(r => setTimeout(r, 0)); } };
async function mount() {
    const el = document.createElement('settings-account') as SettingsAccount;
    el.username = 'alice';
    document.body.appendChild(el);
    await settle(el);
    return el;
}
const root = (el: SettingsAccount) => el.shadowRoot!;
const btn = (el: SettingsAccount, label: string) => [...root(el).querySelectorAll('button')].find(b => b.textContent?.trim() === label) as HTMLButtonElement;

test('shows the signed-in username', async () => {
    const el = await mount();
    expect(root(el).textContent).toContain('alice');
});

test('sign out announces a logout event', async () => {
    const el = await mount();
    let fired = false;
    document.body.addEventListener('logout', () => { fired = true; });
    btn(el, 'Sign out').click();
    expect(fired).toBe(true);
});

function fillPassword(el: SettingsAccount, current: string, next: string, again: string) {
    const set = (name: string, value: string) => {
        const input = root(el).querySelector(`input[name="${name}"]`) as HTMLInputElement;
        input.value = value;
        input.dispatchEvent(new Event('input'));
    };
    set('current-password', current);
    set('new-password', next);
    set('confirm-password', again);
}

test('changes the password and says other devices were signed out', async () => {
    const change = spyOn(API.auth, 'changePassword').mockResolvedValue({ authenticated: true, success: true });
    spies.push(change);
    const el = await mount();
    fillPassword(el, 'old-password', 'new-password', 'new-password');
    await settle(el);
    btn(el, 'Change password').click();
    await settle(el);
    expect(change).toHaveBeenCalledWith('old-password', 'new-password');
    expect(root(el).querySelector('[role="status"]')?.textContent).toContain('Other devices were signed out');
    expect((root(el).querySelector('input[name="new-password"]') as HTMLInputElement).value).toBe('');
});

test('refuses mismatched or short passwords and shows a wrong current password', async () => {
    const change = spyOn(API.auth, 'changePassword').mockResolvedValue({ authenticated: false, message: 'Your current password is not right' });
    spies.push(change);
    const el = await mount();
    fillPassword(el, 'old-password', 'new-password', 'other-password');
    await settle(el);
    btn(el, 'Change password').click();
    await settle(el);
    expect(change).not.toHaveBeenCalled();
    expect(root(el).querySelector('[role="alert"]')?.textContent).toContain('do not match');

    fillPassword(el, 'old-password', 'short', 'short');
    await settle(el);
    btn(el, 'Change password').click();
    await settle(el);
    expect(change).not.toHaveBeenCalled();

    fillPassword(el, 'wrong', 'new-password', 'new-password');
    await settle(el);
    btn(el, 'Change password').click();
    await settle(el);
    expect(change).toHaveBeenCalledTimes(1);
    expect(root(el).querySelector('[role="alert"]')?.textContent).toContain('current password is not right');
});
