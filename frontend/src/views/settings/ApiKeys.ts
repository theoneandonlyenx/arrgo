import { LitElement, html, css, nothing } from 'lit';
import { customElement, state, query } from 'lit/decorators.js';
import { API } from '../../services/api';
import type { APIKey, APIKeyScope } from '../../types';
import { base } from '../../ds/base';
import '../../ds/icon';
import '../../ds/sheet';
import type { DsSheet } from '../../ds/sheet';
import { errorText, settingsStyles, type Feedback } from './shared';

const SCOPES: { id: APIKeyScope; label: string; help: string }[] = [
    { id: 'radarr', label: 'Radarr', help: 'The Radarr-compatible API, for Seerr and other tools.' },
    { id: 'sonarr', label: 'Sonarr', help: 'The Sonarr-compatible API, for Seerr and other tools.' },
    { id: 'read', label: 'Read only', help: 'Safe admin requests such as Homepage widgets.' },
    { id: 'push', label: 'Autobrr push', help: 'Only the release push endpoint autobrr uses.' },
    { id: 'admin', label: 'Admin', help: 'The whole admin API, including changes.' },
];

const when = (iso?: string) => {
    if (!iso) return 'Never';
    const date = new Date(iso);
    return Number.isNaN(date.getTime()) ? iso : date.toLocaleString();
};

@customElement('settings-api-keys')
export class SettingsApiKeys extends LitElement {
    @state() private keys: APIKey[] = [];
    @state() private loading = true;
    @state() private loadError = '';
    @state() private name = '';
    @state() private selected: APIKeyScope[] = ['radarr', 'sonarr'];
    @state() private creating = false;
    @state() private createdKey = '';
    @state() private copied = false;
    @state() private feedback: Feedback | null = null;
    @state() private revoking: APIKey | null = null;
    @query('ds-sheet.revoke') private revokeSheet!: DsSheet;
    private copyTimer?: ReturnType<typeof setTimeout>;

    connectedCallback() {
        super.connectedCallback();
        void this.load();
    }

    disconnectedCallback() {
        super.disconnectedCallback();
        clearTimeout(this.copyTimer);
    }

    async load() {
        this.loadError = '';
        try {
            const data = await API.settings.apiKeys();
            if (!Array.isArray(data?.apiKeys)) throw new Error('Unexpected API keys response.');
            this.keys = data.apiKeys;
        } catch (error) {
            this.loadError = errorText(error, 'Unable to load API keys.');
        } finally {
            this.loading = false;
        }
    }

    private toggle(scope: APIKeyScope) {
        this.selected = this.selected.includes(scope)
            ? this.selected.filter(s => s !== scope)
            : [...this.selected, scope];
    }

    private async create(event: Event) {
        event.preventDefault();
        if (this.creating) return;
        const name = this.name.trim();
        if (!name) { this.feedback = { tone: 'fail', text: 'Give the key a name.' }; return; }
        if (!this.selected.length) { this.feedback = { tone: 'fail', text: 'Choose at least one scope.' }; return; }
        this.creating = true;
        this.feedback = null;
        try {
            const created = await API.settings.createAPIKey(name, this.selected);
            this.createdKey = created.apiKey;
            this.name = '';
            this.feedback = { tone: 'ok', text: 'Key created. Copy it now.' };
            await this.load();
        } catch (error) {
            this.feedback = { tone: 'fail', text: errorText(error, 'Could not create the key.') };
        } finally {
            this.creating = false;
        }
    }

    private async copy() {
        try {
            await navigator.clipboard.writeText(this.createdKey);
            this.copied = true;
            this.copyTimer = setTimeout(() => { this.copied = false; }, 2000);
            this.feedback = null;
        } catch {
            this.feedback = { tone: 'fail', text: 'Could not copy automatically. Select the key and copy it by hand.' };
        }
    }

    private confirmRevoke(key: APIKey) {
        this.revoking = key;
        this.revokeSheet.show();
    }

    private async revoke() {
        const key = this.revoking;
        if (!key) return;
        this.revokeSheet.close();
        this.feedback = null;
        try {
            await API.settings.revokeAPIKey(key.id);
            this.feedback = { tone: 'ok', text: `Revoked ${key.name}.` };
            await this.load();
        } catch (error) {
            this.feedback = { tone: 'fail', text: errorText(error, 'Could not revoke the key.') };
        } finally {
            this.revoking = null;
        }
    }

    private list() {
        if (this.loading) return html`<p class="summary">Loading…</p>`;
        if (this.loadError) {
            return html`<p class="notice signal" role="alert"><span class="grow">${this.loadError}</span><button class="btn sm" @click=${() => { this.loading = true; void this.load(); }}>Try again</button></p>`;
        }
        if (!this.keys.length) return html`<p class="summary">No API keys yet. Create one below.</p>`;
        return html`
            <div class="list">
                ${this.keys.map(key => html`
                    <div class="item">
                        <div class="stack">
                            <span class="name">${key.name}</span>
                            <span class="meta">${key.scopes.join(', ')} · Created ${when(key.createdAt)}</span>
                            <span class="meta">Last used ${when(key.lastUsedAt)}</span>
                        </div>
                        ${key.revokedAt
                            ? html`<span class="meta">Revoked ${when(key.revokedAt)}</span>`
                            : html`<button class="btn sm danger" @click=${() => this.confirmRevoke(key)}>Revoke</button>`}
                    </div>`)}
            </div>`;
    }

    render() {
        return html`
            ${this.list()}
            ${this.createdKey ? html`
                <div class="notice created">
                    <div class="stack">
                        <span class="eyebrow">Copy this key now</span>
                        <span class="hint">It is shown once and never stored in readable form.</span>
                    </div>
                    <div class="with-btn">
                        <input class="field mono" readonly aria-label="New API key" .value=${this.createdKey}>
                        <button class="btn sm" type="button" @click=${() => this.copy()}>${this.copied ? 'Copied' : 'Copy'}</button>
                    </div>
                </div>` : nothing}
            ${this.feedback ? html`<p class="notice ${this.feedback.tone === 'fail' ? 'signal' : ''}" role=${this.feedback.tone === 'fail' ? 'alert' : 'status'}>${this.feedback.text}</p>` : nothing}
            <form class="form" aria-label="Create API key" @submit=${this.create} novalidate>
                <label class="label">Name
                    <input class="field" name="name" autocomplete="off" placeholder="Seerr" .value=${this.name}
                        @input=${(event: Event) => { this.name = (event.target as HTMLInputElement).value; }}>
                </label>
                <fieldset>
                    <legend class="eyebrow">Scopes</legend>
                    <div class="checks">
                        ${SCOPES.map(scope => html`
                            <label class="check">
                                <input type="checkbox" name="scope-${scope.id}" .checked=${this.selected.includes(scope.id)}
                                    @change=${() => this.toggle(scope.id)}>
                                <span class="stack"><span class="name">${scope.label}</span><span class="hint">${scope.help}</span></span>
                            </label>`)}
                    </div>
                </fieldset>
                <span class="hint">Each key is allowed only on the routes its scopes cover.</span>
                <button class="btn primary" type="submit" ?disabled=${this.creating}>${this.creating ? 'Creating…' : 'Create key'}</button>
            </form>
            <ds-sheet class="revoke" heading="Revoke this key?">
                <p>${this.revoking?.name || 'This key'} stops working on its next request. Clients using it will be disconnected.</p>
                <div slot="actions" class="actions">
                    <button class="btn danger" @click=${() => this.revoke()}>Revoke key</button>
                    <button class="btn" @click=${() => this.revokeSheet.close()}>Keep key</button>
                </div>
            </ds-sheet>`;
    }

    static styles = [base, settingsStyles, css`
        .created { display: flex; flex-direction: column; gap: 10px; padding: 14px; border: 1px solid var(--line); }
        .with-btn { display: flex; flex-direction: column; gap: 8px; }
        .field { width: 100%; max-width: 480px; }
        .form .label { display: flex; flex-direction: column; gap: 6px; }
        .checks { border-top: 1px solid var(--line); }
        .check { display: flex; align-items: flex-start; gap: 10px; min-height: 44px; padding: 10px 0; border-bottom: 1px solid var(--line); }
        .check input { margin-top: 3px; }
        .item { align-items: flex-start; padding: 12px 0; }
        @media (min-width: 720px) {
            .with-btn { flex-direction: row; align-items: center; }
            .item { align-items: center; }
        }
    `];
}
