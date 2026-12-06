
export interface Call { url: string; method: string; body: unknown }
type Reply = Response | unknown;
export type Route = [method: string, pattern: RegExp, reply: Reply | ((call: Call) => Reply)];

const realFetch = globalThis.fetch;

export const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } });
export const plain = (body: string, status: number) => new Response(body, { status });

// Unmatched requests answer 404, like an endpoint the page did not expect to need.
export function mockFetch(routes: Route[]) {
    const calls: Call[] = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input).replace(/^\/api/, '');
        const method = (init?.method ?? 'GET').toUpperCase();
        const call: Call = { url, method, body: init?.body ? JSON.parse(String(init.body)) : undefined };
        calls.push(call);
        const hit = routes.find(([m, re]) => m === method && re.test(url));
        if (!hit) return plain('not found', 404);
        const reply = typeof hit[2] === 'function' ? (hit[2] as (c: Call) => Reply)(call) : hit[2];
        return reply instanceof Response ? reply : json(reply);
    }) as typeof fetch;
    return calls;
}
export const restoreFetch = () => { globalThis.fetch = realFetch; };

export const settle = async (el?: { updateComplete?: Promise<unknown> }, rounds = 6) => {
    for (let i = 0; i < rounds; i++) { await new Promise(r => setTimeout(r, 0)); await el?.updateComplete; }
};

export function deepAll(root: ParentNode, selector: string): Element[] {
    const found = [...root.querySelectorAll(selector)];
    for (const el of root.querySelectorAll('*')) if (el.shadowRoot) found.push(...deepAll(el.shadowRoot, selector));
    return found;
}
export const deepOne = (root: ParentNode, selector: string) => deepAll(root, selector)[0] ?? null;

// Visible text, shadow roots included. Elements are separated by a space, text nodes inside one element are not.
export function deepText(root: Node): string {
    let out = '';
    const walk = (n: Node) => {
        if (n.nodeType === 3) { out += n.textContent; return; }
        out += ' ';
        const sr = (n as Element).shadowRoot;
        if (sr) walk(sr);
        n.childNodes.forEach(walk);
        out += ' ';
    };
    walk(root);
    return out.replace(/\s+/g, ' ').trim();
}

// Bun ships a real WebSocket; pages must not dial out in tests.
export class FakeSocket {
    static all: FakeSocket[] = [];
    onopen: (() => void) | null = null; onmessage: (() => void) | null = null; onclose: (() => void) | null = null;
    constructor(public url: string) { FakeSocket.all.push(this); }
    close() { /* nothing to close */ }
}
export function installFakeSocket() {
    const original = (globalThis as { WebSocket?: unknown }).WebSocket;
    (globalThis as { WebSocket?: unknown }).WebSocket = FakeSocket;
    FakeSocket.all = [];
    return () => { (globalThis as { WebSocket?: unknown }).WebSocket = original; };
}

export const buttonWith = (root: ParentNode, label: string) =>
    deepAll(root, 'button, a').find(b => (b.textContent ?? '').replace(/\s+/g, ' ').trim() === label) as HTMLElement | undefined;
