import { LitElement, html, css, nothing } from 'lit';
import { customElement, state, query } from 'lit/decorators.js';
import { API } from '../../../services/api';
import type { TraktStatus } from '../../../types';
import { base } from '../../../ds/base';
import '../../../ds/sheet';
import '../../../ds/state';
import type { DsSheet } from '../../../ds/sheet';
import { errorText, settingsStyles, type Feedback } from '../shared';

const notice = (n: Feedback | null) => n
    ? html`<p class="notice ${n.tone === 'fail' ? 'signal' : ''}" role=${n.tone === 'fail' ? 'alert' : 'status'}>${n.text}</p>`
    : nothing;

// Parents learn the account state from these events to hint at list kinds that need an account.
const emit = (el: HTMLElement, name: string, detail: unknown) => el.dispatchEvent(new CustomEvent(name, { detail }));

@customElement('lists-trakt')
export class ListsTrakt extends LitElement {
    @state() status: TraktStatus | null = null;
    @state() private loadError = '';
    @state() private clientId = '';
    @state() private secret = '';
    @state() private busy = false;
    @state() private notice: Feedback | null = null;
    @query('ds-sheet') private confirm!: DsSheet;
    private timer?: ReturnType<typeof setTimeout>;

    get dirty() { return !!this.status && (this.clientId.trim() !== this.status.clientId || this.secret !== ''); }

    connectedCallback() {
        super.connectedCallback();
        void this.load();
    }

    disconnectedCallback() {
        super.disconnectedCallback();
        this.stopPolling();
    }

    async load() {
        this.loadError = '';
        try {
            this.apply(await API.importLists.trakt.status());
            this.clientId = this.status!.clientId ?? '';
            // An authorization started before a reload keeps polling until it ends.
            if (this.status!.pending) this.schedule();
        } catch (error) {
            this.loadError = errorText(error, 'Unable to load the Trakt account.');
        }
    }

    private apply(status: TraktStatus) {
        this.status = { ...status, clientId: status.clientId ?? '' };
        emit(this, 'trakt-status', this.status);
    }

    private stopPolling() { clearTimeout(this.timer); this.timer = undefined; }

    private schedule() {
        this.stopPolling();
        this.timer = setTimeout(() => void this.poll(), (this.status?.pollInterval || 5) * 1000);
    }

    async poll() {
        this.timer = undefined;
        if (!this.isConnected) return;
        try {
            const status = await API.importLists.trakt.poll();
            if (!this.isConnected) return;
            this.apply(status);
            if (status.connected) this.notice = { tone: 'ok', text: 'Trakt connected.' };
            else if (status.pending) this.schedule();
        } catch (error) {
            if (this.status) this.apply({ ...this.status, pending: false, userCode: undefined, verificationUrl: undefined });
            this.notice = { tone: 'fail', text: errorText(error, 'Trakt authorization failed.') };
        }
    }

    private async run(work: () => Promise<TraktStatus>, done: string, fallback: string) {
        this.busy = true;
        this.notice = null;
        try {
            this.apply(await work());
            if (done) this.notice = { tone: 'ok', text: done };
            return true;
        } catch (error) {
            this.notice = { tone: 'fail', text: errorText(error, fallback) };
            return false;
        } finally {
            this.busy = false;
        }
    }

    async save() {
        const clientId = this.clientId.trim();
        if (!clientId) { this.notice = { tone: 'fail', text: 'Enter the client ID of your Trakt app.' }; return; }
        if (!this.secret && !this.status?.secretConfigured) { this.notice = { tone: 'fail', text: 'Enter the client secret of your Trakt app.' }; return; }
        if (await this.run(() => API.importLists.trakt.save(clientId, this.secret), 'Trakt app saved.', 'Unable to save the Trakt app.')) {
            this.secret = '';
            this.clientId = this.status!.clientId;
        }
    }

    async connect() {
        if (await this.run(() => API.importLists.trakt.startDevice(), '', 'Unable to start the Trakt authorization.') && this.status?.pending) this.schedule();
    }

    async disconnect() {
        this.stopPolling();
        if (await this.run(() => API.importLists.trakt.disconnect(), 'Trakt disconnected.', 'Unable to disconnect Trakt.')) this.confirm.close();
    }

    render() {
        if (this.loadError) return html`<ds-state kind="error" heading="Trakt unavailable" message=${this.loadError}><button class="btn sm" @click=${() => this.load()}>Try again</button></ds-state>`;
        const s = this.status;
        if (!s) return html`<ds-state kind="loading" heading="Loading Trakt account"></ds-state>`;
        const ready = !!s.clientId && s.secretConfigured;
        return html`
            <p class="hint">Create an app at <a href="https://trakt.tv/oauth/applications" target="_blank" rel="noopener noreferrer">trakt.tv/oauth/applications</a> with the redirect URI <code>urn:ietf:wg:oauth:2.0:oob</code>, then paste its client ID and secret here.</p>
            <form class="form" novalidate @submit=${(e: Event) => { e.preventDefault(); void this.save(); }}>
                <label class="label">Client ID<input class="field" name="traktClientId" autocomplete="off" autocapitalize="off" spellcheck="false" .value=${this.clientId} @input=${(e: Event) => { this.clientId = (e.target as HTMLInputElement).value; }}></label>
                <label class="label">Client secret${s.secretConfigured ? ' (saved)' : ''}
                    <input class="field" name="traktSecret" type="password" autocomplete="new-password" placeholder=${s.secretConfigured ? 'Saved' : ''} .value=${this.secret} @input=${(e: Event) => { this.secret = (e.target as HTMLInputElement).value; }}>
                    <span class="hint">${s.secretConfigured ? 'Leave blank to keep the saved secret.' : 'Never shown again after saving.'}</span></label>
                <div class="row"><button class="btn" type="submit" ?disabled=${this.busy || !this.dirty}>Save app</button></div>
            </form>
            <div class="status">
                ${s.connected ? html`
                    <p class="line"><span class="dot ok" aria-hidden="true"></span>Connected</p>
                    <button class="btn danger" ?disabled=${this.busy} @click=${() => this.confirm.show()}>Disconnect</button>`
                : s.pending && s.userCode ? html`
                    <p>Open <a href=${s.verificationUrl ?? 'https://trakt.tv/activate'} target="_blank" rel="noopener noreferrer">${s.verificationUrl ?? 'trakt.tv/activate'}</a> and enter this code:</p>
                    <p class="code" aria-label="Trakt code">${s.userCode}</p>
                    <p class="hint" role="status">Waiting for Trakt…</p>`
                : html`
                    <p class="line"><span class="dot mute" aria-hidden="true"></span>Not connected</p>
                    <button class="btn primary" ?disabled=${this.busy || !ready} @click=${() => this.connect()}>Connect Trakt</button>
                    ${ready ? nothing : html`<p class="hint">Save a client ID and secret first.</p>`}`}
            </div>
            ${notice(this.notice)}
            <ds-sheet heading="Disconnect Trakt?">
                <p>Trakt watchlists stop syncing until you connect again. Titles already added stay in the library.</p>
                <div slot="actions" class="actions">
                    <button class="btn primary" ?disabled=${this.busy} @click=${() => this.disconnect()}>${this.busy ? 'Disconnecting…' : 'Disconnect Trakt'}</button>
                    <button class="btn" @click=${() => this.confirm.close()}>Keep it</button>
                </div>
            </ds-sheet>`;
    }

    static styles = [base, settingsStyles, accountStyles()];
}

@customElement('lists-plex')
export class ListsPlex extends LitElement {
    @state() configured: boolean | null = null;
    @state() private loadError = '';
    @state() private token = '';
    @state() private busy = false;
    @state() private notice: Feedback | null = null;
    @query('ds-sheet') private confirm!: DsSheet;

    get dirty() { return this.token !== ''; }

    connectedCallback() {
        super.connectedCallback();
        void this.load();
    }

    async load() {
        this.loadError = '';
        try {
            this.apply((await API.importLists.plex.status()).configured);
        } catch (error) {
            this.loadError = errorText(error, 'Unable to load the Plex account.');
        }
    }

    private apply(configured: boolean) {
        this.configured = configured;
        emit(this, 'plex-status', configured);
    }

    private async run(work: () => Promise<{ configured: boolean }>, done: string, fallback: string) {
        this.busy = true;
        this.notice = null;
        try {
            this.apply((await work()).configured);
            this.notice = { tone: 'ok', text: done };
            return true;
        } catch (error) {
            this.notice = { tone: 'fail', text: errorText(error, fallback) };
            return false;
        } finally {
            this.busy = false;
        }
    }

    async save() {
        const token = this.token.trim();
        if (!token) { this.notice = { tone: 'fail', text: 'Enter your Plex token.' }; return; }
        if (await this.run(() => API.importLists.plex.save(token), 'Plex token saved.', 'Unable to save the Plex token.')) this.token = '';
    }

    async removeToken() {
        if (await this.run(() => API.importLists.plex.remove(), 'Plex token removed.', 'Unable to remove the Plex token.')) this.confirm.close();
    }

    render() {
        if (this.loadError) return html`<ds-state kind="error" heading="Plex unavailable" message=${this.loadError}><button class="btn sm" @click=${() => this.load()}>Try again</button></ds-state>`;
        if (this.configured === null) return html`<ds-state kind="loading" heading="Loading Plex account"></ds-state>`;
        return html`
            <p class="line"><span class="dot ${this.configured ? 'ok' : 'mute'}" aria-hidden="true"></span>${this.configured ? 'Token saved' : 'No token saved'}</p>
            <form class="form" novalidate @submit=${(e: Event) => { e.preventDefault(); void this.save(); }}>
                <label class="label">Plex token${this.configured ? ' (saved)' : ''}
                    <input class="field" name="plexToken" type="password" autocomplete="new-password" placeholder=${this.configured ? 'Saved' : ''} .value=${this.token} @input=${(e: Event) => { this.token = (e.target as HTMLInputElement).value; }}>
                    <span class="hint">Used only to read your Plex watchlist. Never shown again after saving.</span></label>
                <div class="row">
                    <button class="btn" type="submit" ?disabled=${this.busy || !this.dirty}>${this.configured ? 'Replace token' : 'Save token'}</button>
                    ${this.configured ? html`<button class="btn danger" type="button" ?disabled=${this.busy} @click=${() => this.confirm.show()}>Remove</button>` : nothing}
                </div>
            </form>
            ${notice(this.notice)}
            <ds-sheet heading="Remove Plex token?">
                <p>Plex watchlists stop syncing until you save a token again. Titles already added stay in the library.</p>
                <div slot="actions" class="actions">
                    <button class="btn primary" ?disabled=${this.busy} @click=${() => this.removeToken()}>${this.busy ? 'Removing…' : 'Remove token'}</button>
                    <button class="btn" @click=${() => this.confirm.close()}>Keep it</button>
                </div>
            </ds-sheet>`;
    }

    static styles = [base, settingsStyles, accountStyles()];
}

function accountStyles() {
    return css`
        :host { display: block; }
        a { text-decoration: underline; text-underline-offset: 3px; overflow-wrap: anywhere; }
        code { font-family: var(--mono); font-size: 0.8125rem; overflow-wrap: anywhere; }
        .row { display: flex; flex-wrap: wrap; gap: 8px; }
        .status { display: flex; flex-direction: column; align-items: flex-start; gap: 8px; margin-top: 16px; }
        .line { display: flex; align-items: center; gap: 10px; margin: 0; }
        .code { margin: 0; font-family: var(--mono); font-size: 1.75rem; font-weight: 600; letter-spacing: 0.12em; overflow-wrap: anywhere; }
    `;
}
