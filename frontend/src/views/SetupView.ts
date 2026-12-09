import { LitElement, html, css, nothing } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { API } from '../services/api';
import { base } from '../ds/base';
import { routes } from '../data/routes';
import '../ds/icon';
import '../ds/state';
import type { QbittorrentConnection } from '../types';
import { errorText, formStyles, hasErrors, result, selectField, textField } from './settings/notifications/form';
import { CLIENTS, CLIENT_OPTIONS, keepsSecret, qbitPayload, qbitSeed, switchClient, validateQbit } from './settings/notifications/model';
import type { ClientType, QbitForm } from './settings/notifications/model';

export type SetupStep = 'admin' | 'tmdb' | 'media' | 'qbittorrent' | 'done';

const DEFAULT_MOVIES = '/media/movies';
const DEFAULT_SHOWS = '/media/tv';

// First-run setup. Only the admin step works signed out (and only while no
// account exists); every later step uses the session the admin step creates.
// Fires `setup-done` when the person finishes.
@customElement('setup-view')
export class SetupView extends LitElement {
    @property({ type: Boolean }) needsAdmin = false;
    @state() step: SetupStep = 'tmdb';
    @state() private loading = false;
    @state() private loadError = '';
    @state() private busy: '' | 'save' | 'test' = '';
    @state() private outcome: { ok: boolean; text: string } | null = null;
    @state() private errors: Record<string, string> = {};
    @state() private revealed = false;

    @state() private username = 'admin';
    @state() private password = '';
    @state() private tmdbKey = '';
    @state() private tmdbSaved = false;
    @state() private moviesPath = '';
    @state() private showsPath = '';
    @state() private qb: QbitForm = qbitSeed();
    @state() private qbSaved?: QbittorrentConnection;
    @state() private apiKey = '';
    @state() private copied = false;

    connectedCallback() {
        super.connectedCallback();
        void this.go(this.needsAdmin ? 'admin' : 'tmdb');
    }

    private get steps(): SetupStep[] {
        return this.needsAdmin ? ['admin', 'tmdb', 'media', 'qbittorrent', 'done'] : ['tmdb', 'media', 'qbittorrent', 'done'];
    }

    async go(step: SetupStep) {
        this.step = step;
        this.outcome = null;
        this.errors = {};
        this.revealed = false;
        this.loadError = '';
        this.loading = step !== 'admin';
        try {
            if (step === 'tmdb') this.tmdbSaved = (await API.settings.tmdb()).configured;
            if (step === 'media') {
                const folders = await API.settings.media();
                this.moviesPath = folders.moviesPath || DEFAULT_MOVIES;
                this.showsPath = folders.showsPath || DEFAULT_SHOWS;
            }
            if (step === 'qbittorrent') {
                const status = await API.qbittorrent.status();
                const seed = qbitSeed(status.connection);
                this.qbSaved = status.connection;
                this.qb = { ...seed, host: seed.host || CLIENTS[seed.clientType].host, enabled: true };
            }
            if (step === 'done') {
                const created = await API.settings.bootstrapAPIKey();
                this.apiKey = created.apiKey ?? '';
            }
        } catch (error) {
            this.loadError = errorText(error, 'Could not load this step.');
        } finally {
            this.loading = false;
        }
    }

    private next() {
        const steps = this.steps;
        void this.go(steps[steps.indexOf(this.step) + 1] ?? 'done');
    }

    private async run(kind: 'save' | 'test', work: () => Promise<void>) {
        if (this.busy) return;
        this.busy = kind;
        this.outcome = null;
        try {
            await work();
        } catch (error) {
            this.outcome = { ok: false, text: errorText(error, 'That did not work. Try again.') };
        } finally {
            this.busy = '';
        }
    }

    private async createAdmin(event: Event) {
        event.preventDefault();
        const errors: Record<string, string> = {};
        if (!this.username.trim()) errors.username = 'Choose a username.';
        if (this.password.length < 8) errors.password = 'Use at least 8 characters.';
        this.errors = errors;
        if (Object.keys(errors).length) return;
        await this.run('save', async () => {
            const response = await API.auth.setup(this.username.trim(), this.password);
            if (!response.success) throw new Error(response.message || 'Could not create the account.');
            this.password = '';
            this.next();
        });
    }

    private async saveTmdb(event: Event) {
        event.preventDefault();
        const key = this.tmdbKey.trim();
        if (!key && this.tmdbSaved) { this.next(); return; }
        this.errors = key ? {} : { tmdbKey: 'Paste your TMDb API key.' };
        if (!key) return;
        await this.run('save', async () => {
            await API.settings.saveTmdb(key);
            this.tmdbKey = '';
            this.next();
        });
    }

    private async saveMedia(event: Event) {
        event.preventDefault();
        const errors: Record<string, string> = {};
        if (!this.moviesPath.trim().startsWith('/')) errors.moviesPath = 'Use a full path that starts with /.';
        if (!this.showsPath.trim().startsWith('/')) errors.showsPath = 'Use a full path that starts with /.';
        this.errors = errors;
        if (Object.keys(errors).length) return;
        await this.run('save', async () => {
            await API.settings.saveMedia({ moviesPath: this.moviesPath.trim(), showsPath: this.showsPath.trim() });
            this.next();
        });
    }

    private checkQbit(): boolean {
        this.errors = validateQbit(this.qb, this.qbSaved);
        return !hasErrors(this.errors);
    }

    private patchQb(patch: Partial<QbitForm>) { this.qb = { ...this.qb, ...patch }; }

    private async testQbit() {
        if (!this.checkQbit()) return;
        await this.run('test', async () => {
            const health = await API.qbittorrent.test(qbitPayload(this.qb));
            const ok = health.state === 'healthy';
            this.outcome = { ok, text: ok ? 'Connected. Press Save to use it.' : health.message || `${CLIENTS[this.qb.clientType].name} did not answer as expected.` };
        });
    }

    private async saveQbit(event: Event) {
        event.preventDefault();
        if (!this.checkQbit()) return;
        await this.run('save', async () => {
            await API.qbittorrent.update({ ...qbitPayload(this.qb), revision: this.qbSaved?.revision ?? 0 });
            this.patchQb({ apiKey: '' });
            this.next();
        });
    }

    private async copyKey() {
        try {
            await navigator.clipboard.writeText(this.apiKey);
            this.copied = true;
        } catch {
            this.outcome = { ok: false, text: 'Could not copy automatically. Select the key and copy it by hand.' };
        }
    }

    private async finish(route?: string) {
        await this.run('save', async () => {
            await API.settings.completeSetup();
            this.dispatchEvent(new CustomEvent('setup-done', { bubbles: true, composed: true, detail: route ? { route } : undefined }));
        });
    }

    private submitLabel(idle: string) {
        return this.busy === 'save' ? 'Saving…' : idle;
    }

    private body() {
        if (this.loading) return html`<ds-state kind="loading" heading="Loading"></ds-state>`;
        if (this.loadError) {
            return html`<ds-state kind="error" heading="Could not load this step" message=${this.loadError}>
                <button class="btn" @click=${() => this.go(this.step)}>Try again</button></ds-state>`;
        }
        const disabled = !!this.busy;
        switch (this.step) {
            case 'admin': return html`
                <h2>Create your admin account</h2>
                <p class="lead">This is the account you sign in with. Only this first account can be created without signing in.</p>
                <form class="form" @submit=${this.createAdmin} novalidate>
                    ${textField({ name: 'username', label: 'Username', value: this.username, error: this.errors.username, onInput: v => { this.username = v; } })}
                    ${textField({ name: 'password', label: 'Password', type: 'password', value: this.password, error: this.errors.password, help: 'At least 8 characters.',
                        revealed: this.revealed, onReveal: () => { this.revealed = !this.revealed; }, onInput: v => { this.password = v; } })}
                    ${result(this.outcome)}
                    <button class="btn primary block" type="submit" ?disabled=${disabled}>${this.busy ? 'Creating…' : 'Create account'}</button>
                </form>`;
            case 'tmdb': return html`
                <h2>Connect TMDb</h2>
                <p class="lead">ArrGo looks up movies and shows on TMDb. A key is free:
                    <a href="https://www.themoviedb.org/settings/api" target="_blank" rel="noopener noreferrer">get one at themoviedb.org</a>
                    (sign in, then Settings › API) and copy the <strong>API Key</strong>.</p>
                <form class="form" @submit=${this.saveTmdb} novalidate>
                    ${textField({ name: 'tmdbKey', label: 'TMDb API key', type: 'password', value: this.tmdbKey, error: this.errors.tmdbKey,
                        placeholder: this.tmdbSaved ? 'Saved. Leave blank to keep it.' : undefined, help: 'ArrGo checks the key with TMDb before saving it.',
                        revealed: this.revealed, onReveal: () => { this.revealed = !this.revealed; }, onInput: v => { this.tmdbKey = v; } })}
                    ${result(this.outcome)}
                    <button class="btn primary block" type="submit" ?disabled=${disabled}>${this.busy ? 'Checking…' : this.tmdbSaved && !this.tmdbKey.trim() ? 'Continue' : 'Check and save'}</button>
                </form>`;
            case 'media': return html`
                <h2>Media folders</h2>
                <p class="lead">Where ArrGo puts finished movies and shows. Point your media server at the same folders.
                    With the Docker setup the defaults are right.</p>
                <form class="form" @submit=${this.saveMedia} novalidate>
                    ${textField({ name: 'moviesPath', label: 'Movies folder', value: this.moviesPath, error: this.errors.moviesPath, onInput: v => { this.moviesPath = v; } })}
                    ${textField({ name: 'showsPath', label: 'TV shows folder', value: this.showsPath, error: this.errors.showsPath, onInput: v => { this.showsPath = v; } })}
                    ${result(this.outcome)}
                    <button class="btn primary block" type="submit" ?disabled=${disabled}>${this.submitLabel('Save and continue')}</button>
                </form>`;
            case 'qbittorrent': {
                const client = CLIENTS[this.qb.clientType];
                const keptSecret = keepsSecret(this.qbSaved, this.qb.clientType);
                return html`
                <h2>Connect your download client</h2>
                <p class="lead">ArrGo downloads through ${client.name}. ${client.help}</p>
                <form class="form" @submit=${this.saveQbit} novalidate>
                    ${selectField({ name: 'clientType', label: 'Download client', value: this.qb.clientType, options: CLIENT_OPTIONS,
                        onChange: v => { this.qb = switchClient(this.qb, v as ClientType); this.errors = {}; this.outcome = null; } })}
                    ${textField({ name: 'host', label: `${client.name} address`, type: 'url', value: this.qb.host, error: this.errors.host, onInput: v => this.patchQb({ host: v }) })}
                    ${this.qb.clientType === 'transmission' ? textField({ name: 'username', label: 'Username', value: this.qb.username, onInput: v => this.patchQb({ username: v }) }) : nothing}
                    ${textField({ name: 'apiKey', label: client.secret, type: 'password', value: this.qb.apiKey, error: this.errors.apiKey,
                        placeholder: keptSecret ? 'Saved. Leave blank to keep it.' : undefined,
                        revealed: this.revealed, onReveal: () => { this.revealed = !this.revealed; }, onInput: v => this.patchQb({ apiKey: v }) })}
                    ${result(this.outcome)}
                    <div class="foot">
                        <button class="btn primary" type="submit" ?disabled=${disabled}>${this.submitLabel('Save and continue')}</button>
                        <button class="btn" type="button" ?disabled=${disabled} @click=${() => this.testQbit()}>${this.busy === 'test' ? 'Testing…' : 'Test'}</button>
                        <button class="btn ghost left" type="button" ?disabled=${disabled} @click=${() => this.next()}>Skip for now</button>
                    </div>
                </form>`;
            }
            default: return html`
                <h2>ArrGo is ready</h2>
                <p class="lead">You can change all of this later under Settings.</p>
                <div class="sec">
                    <span class="eyebrow">Using Seerr?</span>
                    <p>Add ArrGo in Seerr twice: as a <strong>Radarr</strong> server with hostname <code>radarr</code> and as a
                        <strong>Sonarr</strong> server with hostname <code>sonarr</code>. Both use port <code>8090</code> and this API key:</p>
                    ${this.apiKey ? html`
                        <div class="with-btn">
                            <input class="field mono" readonly aria-label="ArrGo API key" .value=${this.apiKey}>
                            <button class="btn sm" type="button" @click=${() => this.copyKey()}>${this.copied ? 'Copied' : 'Copy'}</button>
                        </div>` : html`
                        <p>An API key already exists. Manage or create one under <strong>Settings › API keys</strong>.</p>`}
                    ${result(this.outcome)}
                </div>
                <button class="btn primary block" type="button" ?disabled=${disabled} @click=${() => this.finish()}>${this.busy ? 'Opening…' : 'Open ArrGo'}</button>
                <button class="btn block" type="button" ?disabled=${disabled} @click=${() => this.finish(routes.libraryImport)}>Import existing library</button>`;
        }
    }

    render() {
        const steps = this.steps;
        const at = steps.indexOf(this.step);
        return html`
            <main>
                <div class="col">
                    <img class="logo" src="/static/logo.svg" alt="" width="40" height="40">
                    <p class="eyebrow" aria-live="polite">${this.step === 'done' ? 'Setup complete' : `Setup · step ${at + 1} of ${steps.length - 1}`}</p>
                    ${this.body()}
                    ${this.step !== 'admin' && this.step !== 'done' && at > (this.needsAdmin ? 1 : 0) && !this.loading
                        ? html`<button class="btn ghost back" type="button" ?disabled=${!!this.busy} @click=${() => this.go(steps[at - 1])}>Back</button>` : nothing}
                </div>
            </main>`;
    }

    static styles = [base, formStyles, css`
        :host { display: block; min-height: 100vh; min-height: 100dvh; background: var(--paper); color: var(--ink); }
        main { display: flex; justify-content: center; padding: 32px 16px calc(32px + env(safe-area-inset-bottom)); }
        .col { display: flex; flex-direction: column; gap: 16px; width: 100%; max-width: 440px; min-width: 0; }
        .logo { border-radius: 10px; }
        h2 { font-size: 1.75rem; line-height: 1.1; font-weight: 600; letter-spacing: -0.03em; }
        .lead { color: var(--mute); line-height: 1.5; overflow-wrap: anywhere; }
        .lead a { color: var(--ink); text-decoration: underline; text-underline-offset: 3px; }
        code { font-family: var(--mono); font-size: 0.875em; overflow-wrap: anywhere; }
        .sec p { line-height: 1.5; overflow-wrap: anywhere; }
        .back { align-self: flex-start; }
    `];
}
