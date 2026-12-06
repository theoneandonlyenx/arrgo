// The admin socket only says "something changed"; while a download moves, a 5 s poll covers a quiet socket.
// Pushes are coalesced so a burst reloads once. Returns a stop function.
export interface LiveOptions {
    onEvent: () => void;
    onLink: (up: boolean) => void;
    moving: () => boolean;
    coalesceMs?: number;
    pollMs?: number;
    retryMs?: number;
}

export function watchLive(opts: LiveOptions): () => void {
    const { coalesceMs = 400, pollMs = 5000, retryMs = 5000 } = opts;
    let stopped = false;
    let socket: WebSocket | null = null;
    let pending: ReturnType<typeof setTimeout> | undefined;
    let retry: ReturnType<typeof setTimeout> | undefined;

    const fire = () => {
        if (pending !== undefined || stopped) return;
        pending = setTimeout(() => { pending = undefined; if (!stopped) opts.onEvent(); }, coalesceMs);
    };

    const connect = () => {
        if (stopped || typeof WebSocket === 'undefined') return;
        try {
            const scheme = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
            socket = new WebSocket(`${scheme}//${window.location.host}/api/admin/ws`);
        } catch { opts.onLink(false); retry = setTimeout(connect, retryMs); return; }
        socket.onopen = () => { opts.onLink(true); fire(); };
        socket.onmessage = fire;
        socket.onclose = () => {
            if (stopped) return;
            opts.onLink(false);
            retry = setTimeout(connect, retryMs);
        };
    };

    connect();
    const poll = setInterval(() => {
        if (opts.moving() && document.visibilityState !== 'hidden') opts.onEvent();
    }, pollMs);

    return () => {
        stopped = true;
        clearInterval(poll);
        clearTimeout(pending);
        clearTimeout(retry);
        const s = socket;
        if (s) { s.onclose = null; s.onmessage = null; s.onopen = null; try { s.close(); } catch { /* already closed */ } }
    };
}
