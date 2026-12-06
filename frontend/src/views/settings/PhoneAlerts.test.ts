import { afterEach, expect, spyOn, test } from 'bun:test';
import { API } from '../../services/api';

const { keyBytes, pushSupported, reconcileSubscription } = await import('./PhoneAlerts');

test('keyBytes decodes a base64url VAPID key', () => {
    // 0xfb 0xff is "-_8" in base64url and "+/8=" in base64.
    expect(Array.from(keyBytes('-_8'))).toEqual([0xfb, 0xff]);
});

test('push is unsupported without a service worker (plain browser tab, tests)', () => {
    expect(pushSupported()).toBe(false);
});


const spies: { mockRestore(): void }[] = [];
afterEach(() => spies.splice(0).forEach(s => s.mockRestore()));

// Server key "AQID" is bytes [1, 2, 3].
function fakeBrowser(key: number[] | null, opts: { subscribeFails?: boolean } = {}) {
    const calls = { unsubscribed: 0, subscribed: 0 };
    const sub = (k: number[] | null, endpoint: string) => ({
        endpoint,
        options: { applicationServerKey: k ? new Uint8Array(k).buffer : null },
        toJSON: () => ({ endpoint, keys: { p256dh: 'p', auth: 'a' } }),
        unsubscribe: async () => { calls.unsubscribed++; return true; },
    });
    let current: ReturnType<typeof sub> | null = sub(key, 'https://push.example/old');
    const pm = {
        getSubscription: async () => current,
        subscribe: async () => {
            if (opts.subscribeFails) throw new Error('needs a user gesture');
            calls.subscribed++;
            current = sub([1, 2, 3], 'https://push.example/new');
            return current;
        },
    };
    return { pm: pm as unknown as PushManager, calls };
}

function fakeServer(known: boolean) {
    const posts: { path: string; body: unknown }[] = [];
    spies.push(spyOn(API, 'get').mockResolvedValue({ publicKey: 'AQID' } as never));
    spies.push(spyOn(API, 'post').mockImplementation((async (path: string, body: unknown) => {
        posts.push({ path, body });
        return path === '/admin/push/registered' ? { known } : undefined;
    }) as never));
    return posts;
}

test('a subscription the server knows, with the current key, stays on untouched', async () => {
    const posts = fakeServer(true);
    const { pm, calls } = fakeBrowser([1, 2, 3]);
    expect(await reconcileSubscription(pm)).toBe('on');
    expect(calls).toEqual({ unsubscribed: 0, subscribed: 0 });
    expect(posts.map(p => p.path)).toEqual(['/admin/push/registered']);
});

test('a subscription made with an old VAPID key is replaced and registered', async () => {
    const posts = fakeServer(false);
    const { pm, calls } = fakeBrowser([9, 9, 9]);
    expect(await reconcileSubscription(pm)).toBe('on');
    expect(calls).toEqual({ unsubscribed: 1, subscribed: 1 });
    expect(posts.at(-1)).toEqual({ path: '/admin/push/subscribe', body: { endpoint: 'https://push.example/new', keys: { p256dh: 'p', auth: 'a' } } });
});

test('a current-key subscription the server forgot is registered again', async () => {
    const posts = fakeServer(false);
    const { pm, calls } = fakeBrowser([1, 2, 3]);
    expect(await reconcileSubscription(pm)).toBe('on');
    expect(calls).toEqual({ unsubscribed: 0, subscribed: 0 });
    expect(posts.map(p => p.path)).toEqual(['/admin/push/registered', '/admin/push/subscribe']);
});

test('a stale subscription that cannot be replaced without a tap shows off', async () => {
    fakeServer(false);
    const { pm, calls } = fakeBrowser([9, 9, 9], { subscribeFails: true });
    expect(await reconcileSubscription(pm)).toBe('reset');
    expect(calls.unsubscribed).toBe(1);
});

test('no subscription means off, without asking the server', async () => {
    const posts = fakeServer(true);
    const pm = { getSubscription: async () => null } as unknown as PushManager;
    expect(await reconcileSubscription(pm)).toBe('off');
    expect(posts).toEqual([]);
});
