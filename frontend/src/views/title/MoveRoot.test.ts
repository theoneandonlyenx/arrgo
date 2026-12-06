import { afterEach, expect, spyOn, test } from 'bun:test';
import { API } from '../../services/api';
import type { MoveRoot } from './MoveRoot';

await import('./MoveRoot');

const spies: { mockRestore(): void }[] = [];
afterEach(() => { document.body.innerHTML = ''; spies.splice(0).forEach(s => s.mockRestore()); });
const settle = async (el: MoveRoot) => { for (let i = 0; i < 4; i++) { await el.updateComplete; await new Promise(r => setTimeout(r, 0)); } };
async function mount(roots: unknown[]) {
    spies.push(spyOn(API.layout, 'rootFolders').mockResolvedValue(roots as never));
    const el = document.createElement('move-root') as MoveRoot;
    el.titleId = 5;
    document.body.appendChild(el);
    await settle(el);
    return el;
}

test('renders nothing with a single root', async () => {
    expect((await mount([{ path: '/a', isDefault: true }])).shadowRoot!.querySelector('button')).toBeNull();
});

test('with several roots it confirms in a sheet and calls move with the default root', async () => {
    const move = spyOn(API.layout, 'move').mockResolvedValue({ id: 1, state: 'running' } as never);
    spies.push(move);
    const el = await mount([{ path: '/a' }, { path: '/b', isDefault: true }]);
    (el.shadowRoot!.querySelector('button.ghost') as HTMLElement).click();
    expect(move).not.toHaveBeenCalled();
    const go = [...el.shadowRoot!.querySelectorAll('button')].find(b => b.textContent?.trim() === 'Move') as HTMLElement;
    go.click();
    await settle(el);
    expect(move).toHaveBeenCalledWith('movie', 5, '/b');
    expect(el.shadowRoot!.textContent).toContain('Move started');
});
