import { afterEach, expect, test } from 'bun:test';
import type { AppNav } from './AppNav';

await import('./AppNav');
afterEach(() => { document.body.innerHTML = ''; });

async function mount(props: Partial<AppNav> = {}) {
    const el = document.createElement('app-nav') as AppNav;
    Object.assign(el, props);
    document.body.appendChild(el);
    await el.updateComplete;
    return el;
}
const tabs = (el: AppNav) => [...el.shadowRoot!.querySelectorAll<HTMLAnchorElement>('nav.tabs a')];
const current = (el: AppNav) => tabs(el).filter(a => a.getAttribute('aria-current') === 'page').map(a => a.getAttribute('href'));

test('four destinations in order', async () => {
    const el = await mount();
    expect(tabs(el).map(a => a.textContent!.trim())).toEqual(['Now', 'Library', 'Activity', 'Settings']);
});

test('title pages keep Library current, logs keep Activity current, unknown falls back to Now', async () => {
    expect(current(await mount({ route: 'movie/12' }))).toEqual(['#library/movies']);
    expect(current(await mount({ route: 'activity/logs' }))).toEqual(['#activity']);
    expect(current(await mount({ route: 'nope' }))).toEqual(['#home']);
});

test('needs-you badge sits on Now only and hides at zero', async () => {
    expect((await mount()).shadowRoot!.querySelector('.badge')).toBeNull();
    const el = await mount({ attention: 3 });
    const badges = [...el.shadowRoot!.querySelectorAll('nav.tabs .badge')];
    expect(badges.length).toBe(1);
    expect(badges[0].closest('a')!.getAttribute('href')).toBe('#home');
    expect(badges[0].textContent).toBe('3');
});

test('sign out bubbles a logout event, and is absent without a user', async () => {
    const el = await mount({ username: 'admin' });
    let n = 0;
    document.body.addEventListener('logout', () => n++);
    el.shadowRoot!.querySelector<HTMLButtonElement>('.who .signout')!.click();
    expect(n).toBe(1);
    expect((await mount()).shadowRoot!.querySelector('.who')).toBeNull();
});
