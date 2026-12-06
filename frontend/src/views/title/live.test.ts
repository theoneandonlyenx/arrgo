import { afterEach, expect, test } from 'bun:test';
import { watchLive } from './live';

class FakeSocket {
    static all: FakeSocket[] = [];
    onopen: (() => void) | null = null; onmessage: (() => void) | null = null; onclose: (() => void) | null = null;
    closed = false;
    constructor(public url: string) { FakeSocket.all.push(this); }
    close() { this.closed = true; }
}
const original = (globalThis as { WebSocket?: unknown }).WebSocket;
afterEach(() => { (globalThis as { WebSocket?: unknown }).WebSocket = original; FakeSocket.all = []; });
const wait = (ms: number) => new Promise(r => setTimeout(r, ms));

test('a burst of pushes reloads once, and the link state follows the socket', async () => {
    (globalThis as { WebSocket?: unknown }).WebSocket = FakeSocket;
    let events = 0; const link: boolean[] = [];
    const stop = watchLive({ onEvent: () => { events++; }, onLink: up => link.push(up), moving: () => false, coalesceMs: 5, retryMs: 5, pollMs: 100000 });
    const s = FakeSocket.all[0];
    expect(s.url).toBe('ws://localhost/api/admin/ws');
    s.onopen!();
    s.onmessage!(); s.onmessage!(); s.onmessage!();
    await wait(30);
    expect(events).toBe(1);
    s.onclose!();
    expect(link).toEqual([true, false]);
    await wait(30);
    expect(FakeSocket.all).toHaveLength(2);
    stop();
    expect(FakeSocket.all[1].closed).toBe(true);
    FakeSocket.all[1].onmessage?.();
    await wait(20);
    expect(events).toBe(1);
});

test('polls only while a download is moving, and does nothing without a socket', async () => {
    delete (globalThis as { WebSocket?: unknown }).WebSocket;
    let moving = false; let events = 0;
    const stop = watchLive({ onEvent: () => { events++; }, onLink: () => {}, moving: () => moving, pollMs: 5 });
    await wait(25);
    expect(events).toBe(0);
    moving = true;
    await wait(25);
    expect(events).toBeGreaterThan(0);
    stop();
});
