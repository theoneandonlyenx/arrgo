import { LitElement, html, css, nothing } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import { base } from '../../ds/base';
import { API } from '../../services/api';
import { errorText } from './notifications/form';

type Status = 'checking' | 'unsupported' | 'blocked' | 'off' | 'on';

// Web Push needs a service worker and the Notification API. On iPhone both
// only exist once ArrGo is opened from the home screen (iOS 16.4 or later).
export const pushSupported = () =>
    typeof window !== 'undefined' && 'serviceWorker' in navigator && 'PushManager' in window && 'Notification' in window;

// The server hands out the VAPID key as base64url; the browser wants bytes.
export function keyBytes(key: string): Uint8Array {
    const raw = atob(key.replace(/-/g, '+').replace(/_/g, '/').padEnd(Math.ceil(key.length / 4) * 4, '='));
    return Uint8Array.from(raw, c => c.charCodeAt(0));
}

function sameBytes(a: ArrayBuffer, b: Uint8Array): boolean {
    const x = new Uint8Array(a);
    return x.length === b.length && x.every((v, i) => v === b[i]);
}

// A browser keeps its subscription when the server forgets it, for example a
// fresh database with new VAPID keys. Such a subscription looks "on" but never
// receives anything. 'on' means the server can reach this device, 'off' means
// there is no subscription, and 'reset' means a stale one was dropped and could
// not be replaced without the person turning alerts on again.
export async function reconcileSubscription(pushManager: PushManager): Promise<'on' | 'off' | 'reset'> {
    const sub = await pushManager.getSubscription();
    if (!sub) return 'off';
    const { publicKey } = await API.get<{ publicKey: string }>('/admin/push/key');
    const serverKey = keyBytes(publicKey);
    const current = sub.options.applicationServerKey;
    if (!current || sameBytes(current, serverKey)) {
        const { known } = await API.post<{ known: boolean }>('/admin/push/registered', { endpoint: sub.endpoint });
        if (known) return 'on';
        // Same key, so the subscription still works; the server just lost it.
        if (current) {
            await API.post('/admin/push/subscribe', sub.toJSON());
            return 'on';
        }
    }
    await sub.unsubscribe();
    try {
        const fresh = await pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: serverKey as BufferSource });
        await API.post('/admin/push/subscribe', fresh.toJSON());
        return 'on';
    } catch {
        // iOS only subscribes inside a tap, so the person has to press Turn on.
        return 'reset';
    }
}

// Nothing is requested until the button is pressed.
@customElement('settings-phone-alerts')
export class SettingsPhoneAlerts extends LitElement {
    @state() status: Status = 'checking';
    @state() busy = false;
    @state() message: { ok: boolean; text: string } | null = null;

    connectedCallback() {
        super.connectedCallback();
        void this.refresh();
    }

    async refresh() {
        if (!pushSupported()) { this.status = 'unsupported'; return; }
        if (Notification.permission === 'denied') { this.status = 'blocked'; return; }
        try {
            const reg = await navigator.serviceWorker.getRegistration();
            const state = reg ? await reconcileSubscription(reg.pushManager) : 'off';
            this.status = state === 'on' ? 'on' : 'off';
            if (state === 'reset') this.message = { ok: false, text: 'ArrGo was reset since alerts were turned on here. Turn them on again.' };
        } catch {
            this.status = 'off';
        }
    }

    private async run(task: () => Promise<string>) {
        this.busy = true;
        this.message = null;
        try {
            this.message = { ok: true, text: await task() };
        } catch (e) {
            this.message = { ok: false, text: errorText(e, 'Something went wrong.') };
        } finally {
            this.busy = false;
            await this.refresh();
        }
    }

    enable() {
        return this.run(async () => {
            // Ask inside the tap: iOS only shows the prompt for a user gesture.
            if ((await Notification.requestPermission()) !== 'granted') throw new Error('Notifications were not allowed. You can allow them in the iPhone Settings for ArrGo.');
            const reg = await navigator.serviceWorker.ready;
            const { publicKey } = await API.get<{ publicKey: string }>('/admin/push/key');
            const serverKey = keyBytes(publicKey);
            let sub = await reg.pushManager.getSubscription();
            const key = sub?.options.applicationServerKey;
            if (sub && key && !sameBytes(key, serverKey)) { await sub.unsubscribe(); sub = null; }
            sub ??= await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: serverKey as BufferSource });
            await API.post('/admin/push/subscribe', sub.toJSON());
            await API.post('/admin/push/test', {});
            return 'On. A test notification is on its way.';
        });
    }

    disable() {
        return this.run(async () => {
            const sub = await (await navigator.serviceWorker.ready).pushManager.getSubscription();
            if (sub) {
                await API.post('/admin/push/unsubscribe', { endpoint: sub.endpoint });
                await sub.unsubscribe();
            }
            return 'Off for this device.';
        });
    }

    test() {
        return this.run(async () => {
            const { sent } = await API.post<{ sent: number }>('/admin/push/test', {});
            if (!sent) throw new Error('No device accepted the notification. Turn alerts off and on again.');
            return 'Sent.';
        });
    }

    private detail(): string {
        switch (this.status) {
            case 'checking': return 'Checking this device.';
            case 'unsupported': return 'Open ArrGo from the home screen to turn this on. On iPhone, add it with Share, then Add to Home Screen.';
            case 'blocked': return 'Blocked. Allow notifications for ArrGo in the iPhone Settings.';
            case 'on': return 'On for this device. You hear when a title is ready or needs you.';
            default: return 'Hear when a title is ready or needs you.';
        }
    }

    render() {
        const s = this.status;
        return html`
            <div class="group">
                <div class="head"><h3 class="eyebrow">Phone alerts</h3></div>
                <div class="item"><div class="open" style="cursor:default">
                    <span class="main"><span class="t">This device</span><span class="s">${this.detail()}</span></span></div>
                    ${s === 'off' ? html`<button type="button" class="btn sm primary" ?disabled=${this.busy} @click=${() => this.enable()}>Turn on</button>` : nothing}
                    ${s === 'on' ? html`<button type="button" class="btn sm" ?disabled=${this.busy} @click=${() => this.test()}>Test</button>
                        <button type="button" class="btn sm" ?disabled=${this.busy} @click=${() => this.disable()}>Turn off</button>` : nothing}
                </div>
                ${this.message ? html`<p class="help ${this.message.ok ? '' : 'signal'}" role="status">${this.message.text}</p>` : nothing}
            </div>`;
    }

    static styles = [base, css`
        .group { margin-bottom: 32px; }
        .head { display: flex; align-items: center; min-height: 44px; padding: 0 16px; }
        .eyebrow { margin: 0; font-weight: 500; }
        .item { display: flex; align-items: center; gap: 8px; padding-right: 8px; }
        .open { flex: 1; min-width: 0; display: flex; align-items: center; gap: 12px; padding: 10px 16px; }
        .main { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 2px; }
        .t { font-size: 1.0625rem; font-weight: 500; }
        .s { font-size: 0.875rem; color: var(--mute); overflow-wrap: anywhere; }
        .help { margin: 4px 16px 0; font-size: 0.875rem; color: var(--mute); }
        .signal { color: var(--signal, var(--ink)); }
    `];
}
