import { expect, spyOn, test } from 'bun:test';
import { API } from '../services/api';

// A component method named like a built-in DOM method (remove, append, ...)
// replaces it. Lit calls element.remove() when it swaps views, so a delete
// handler named remove() ran on navigation and could delete user data.
await import('../App');

const builtIns = new Set<string>();
for (let proto: object | null = HTMLElement.prototype; proto; proto = Object.getPrototypeOf(proto)) {
    for (const name of Object.getOwnPropertyNames(proto)) builtIns.add(name);
}
const allowed = new Set(['constructor', 'connectedCallback', 'disconnectedCallback', 'attributeChangedCallback', 'adoptedCallback']);

test('no ArrGo component overrides a built-in element method', () => {
    const tags: string[] = [];
    const registry = (globalThis as { customElements: CustomElementRegistry }).customElements;
    const offenders: string[] = [];
    for (const tag of knownTags()) {
        const ctor = registry.get(tag);
        if (!ctor) continue;
        tags.push(tag);
        for (const name of Object.getOwnPropertyNames(ctor.prototype)) {
            if (builtIns.has(name) && !allowed.has(name) && typeof Object.getOwnPropertyDescriptor(ctor.prototype, name)?.value === 'function') {
                offenders.push(`${tag}.${name}()`);
            }
        }
    }
    expect(tags.length).toBeGreaterThan(10);
    expect(offenders).toEqual([]);
});

test('removing the quality and indexer sections never calls the API', async () => {
    const del = spyOn(API, 'delete').mockResolvedValue(undefined as never);
    const removeIndexer = spyOn(API.indexers, 'remove').mockResolvedValue(undefined);
    const get = spyOn(API, 'get').mockResolvedValue([] as never);
    try {
        for (const tag of ['settings-quality', 'settings-indexers']) {
            const el = document.createElement(tag);
            document.body.append(el);
            await (el as HTMLElement & { updateComplete?: Promise<unknown> }).updateComplete;
            el.remove();
            expect(el.isConnected).toBe(false);
        }
        expect(del).not.toHaveBeenCalled();
        expect(removeIndexer).not.toHaveBeenCalled();
    } finally {
        [del, removeIndexer, get].forEach(s => s.mockRestore());
        document.body.innerHTML = '';
    }
});

function knownTags(): string[] {
    // Every custom element tag that appears in the built app's templates.
    const glob = new Bun.Glob('**/*.ts');
    const found = new Set<string>();
    for (const file of glob.scanSync({ cwd: `${import.meta.dir}/..` })) {
        if (file.endsWith('.test.ts')) continue;
        const text = require('fs').readFileSync(`${import.meta.dir}/../${file}`, 'utf8') as string;
        for (const m of text.matchAll(/@customElement\('([a-z0-9-]+)'\)/g)) found.add(m[1]);
    }
    return [...found];
}
