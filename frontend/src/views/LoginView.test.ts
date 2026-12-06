import { afterEach, expect, spyOn, test } from 'bun:test';
import { API } from '../services/api';
import type { LoginView } from './LoginView';

await import('./LoginView');

const spies: { mockRestore(): void }[] = [];
afterEach(() => { document.body.innerHTML = ''; spies.splice(0).forEach(s => s.mockRestore()); });

async function mount() {
    const el = document.createElement('login-view') as LoginView;
    document.body.appendChild(el);
    await el.updateComplete;
    return el;
}
const root = (el: LoginView) => el.shadowRoot!;
const settle = async (el: LoginView) => { for (let i = 0; i < 3; i++) { await new Promise(r => setTimeout(r)); await el.updateComplete; } };
function submit(el: LoginView, username: string, password: string) {
    (root(el).querySelector('[name="username"]') as HTMLInputElement).value = username;
    (root(el).querySelector('[name="password"]') as HTMLInputElement).value = password;
    root(el).querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
}

test('renders the wordmark, labelled fields tuned for password managers, and one primary pill', async () => {
    const el = await mount();
    expect(root(el).querySelector('h1')?.textContent).toBe('arrgo');
    expect(root(el).querySelector('[name="username"]')?.getAttribute('autocomplete')).toBe('username');
    expect(root(el).querySelector('[name="password"]')?.getAttribute('autocomplete')).toBe('current-password');
    expect(root(el).querySelectorAll('.btn.primary').length).toBe(1);
    expect(root(el).querySelector('button[type="submit"]')?.textContent).toBe('Sign in');
    expect(root(el).querySelectorAll('label').length).toBe(2);
});

test('signs in through the API and announces login-success with the username', async () => {
    const login = spyOn(API, 'login').mockResolvedValue({ success: true, authenticated: true, username: 'alice' });
    spies.push(login);
    const el = await mount();
    let detail: unknown;
    el.addEventListener('login-success', e => { detail = (e as CustomEvent).detail; });
    submit(el, ' alice ', 'secret');
    await settle(el);
    expect(login).toHaveBeenCalledWith('alice', 'secret');
    expect(detail).toEqual({ username: 'alice' });
    expect(root(el).querySelector('[role="alert"]')).toBeNull();
});

test('shows the loading state while signing in and ignores a second submit', async () => {
    let finish!: (v: never) => void;
    const login = spyOn(API, 'login').mockImplementation(() => new Promise(r => { finish = r as never; }));
    spies.push(login);
    const el = await mount();
    submit(el, 'alice', 'secret');
    await el.updateComplete;
    const button = root(el).querySelector('button[type="submit"]') as HTMLButtonElement;
    expect(button.textContent).toBe('Signing in…');
    expect(button.disabled).toBe(true);
    submit(el, 'alice', 'secret');
    expect(login).toHaveBeenCalledTimes(1);
    finish({ authenticated: false, message: 'Invalid credentials' } as never);
    await settle(el);
    expect(root(el).querySelector('button[type="submit"]')?.textContent).toBe('Sign in');
});

test('shows the server message inline and does not announce a login when rejected', async () => {
    spies.push(spyOn(API, 'login').mockResolvedValue({ authenticated: false, message: 'Invalid credentials' }));
    const el = await mount();
    let announced = false;
    el.addEventListener('login-success', () => { announced = true; });
    submit(el, 'alice', 'wrong');
    await settle(el);
    expect(root(el).querySelector('[role="alert"]')?.textContent).toBe('Invalid credentials');
    expect(announced).toBe(false);
});

test('explains an unreachable server and an empty form without calling the API', async () => {
    const login = spyOn(API, 'login').mockRejectedValue(new Error('down'));
    spies.push(login);
    const el = await mount();
    submit(el, '', '');
    await settle(el);
    expect(login).not.toHaveBeenCalled();
    expect(root(el).querySelector('[role="alert"]')?.textContent).toContain('Enter your username and password');
    submit(el, 'alice', 'x');
    await settle(el);
    expect(root(el).querySelector('[role="alert"]')?.textContent).toContain('Could not reach the server');
});

test('the password can be shown and hidden', async () => {
    const el = await mount();
    const toggle = root(el).querySelector('.reveal') as HTMLButtonElement;
    toggle.click();
    await el.updateComplete;
    expect((root(el).querySelector('[name="password"]') as HTMLInputElement).type).toBe('text');
    expect(toggle.getAttribute('aria-pressed')).toBe('true');
});
