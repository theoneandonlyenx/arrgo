import { LitElement, html, css, nothing } from 'lit';
import { customElement, state, query } from 'lit/decorators.js';
import { API } from '../../../services/api';
import type { ImportListExclusion, ImportListMediaType } from '../../../types';
import { base } from '../../../ds/base';
import '../../../ds/sheet';
import '../../../ds/state';
import type { DsSheet } from '../../../ds/sheet';
import { errorText, settingsStyles, type Feedback } from '../shared';

@customElement('lists-exclusions')
export class ListsExclusions extends LitElement {
    @state() private items: ImportListExclusion[] = [];
    @state() private loading = true;
    @state() private loadError = '';
    @state() private mediaType: ImportListMediaType = 'movie';
    @state() private tmdbId = '';
    @state() private tvdbId = '';
    @state() private titleText = '';
    @state() private idError = '';
    @state() private busy = false;
    @state() private notice: Feedback | null = null;
    @state() private target: ImportListExclusion | null = null;
    @query('ds-sheet') private confirm!: DsSheet;

    get dirty() { return this.tmdbId.trim() !== '' || this.tvdbId.trim() !== '' || this.titleText.trim() !== ''; }

    connectedCallback() {
        super.connectedCallback();
        void this.load();
    }

    async load() {
        this.loading = true;
        this.loadError = '';
        try {
            this.items = await API.importLists.exclusions.list();
        } catch (error) {
            this.loadError = errorText(error, 'Unable to load exclusions.');
        } finally {
            this.loading = false;
        }
    }

    async add() {
        const raw = [this.tmdbId.trim(), this.tvdbId.trim()];
        if (raw.some(v => v !== '' && !/^[0-9]{1,10}$/.test(v)) || raw.every(v => !v || Number(v) < 1)) { this.idError = 'Enter a numeric TMDb ID, a TVDB ID, or both.'; return; }
        const [tmdbId, tvdbId] = raw.map(v => Number(v) || 0);
        this.idError = '';
        this.busy = true;
        this.notice = null;
        try {
            const saved = await API.importLists.exclusions.add({ mediaType: this.mediaType, tmdbId, tvdbId, title: this.titleText.trim() });
            // Adding is idempotent on the server, so an existing row is replaced rather than repeated.
            this.items = [saved, ...this.items.filter(e => e.id !== saved.id)];
            this.tmdbId = '';
            this.tvdbId = '';
            this.titleText = '';
            this.notice = { tone: 'ok', text: `${label(saved)} excluded.` };
        } catch (error) {
            this.notice = { tone: 'fail', text: errorText(error, 'Unable to add the exclusion.') };
        } finally {
            this.busy = false;
        }
    }

    private async ask(item: ImportListExclusion) {
        this.target = item;
        await this.updateComplete;
        this.confirm.show();
    }

    async removeExclusion() {
        const t = this.target;
        if (!t) return;
        this.busy = true;
        this.notice = null;
        try {
            await API.importLists.exclusions.remove(t.id);
            this.items = this.items.filter(e => e.id !== t.id);
            this.notice = { tone: 'ok', text: `${label(t)} can be added by lists again.` };
            this.confirm.close();
        } catch (error) {
            this.notice = { tone: 'fail', text: errorText(error, 'Unable to remove the exclusion.') };
            this.confirm.close();
        } finally {
            this.busy = false;
        }
    }

    render() {
        return html`
            ${this.loading ? html`<ds-state kind="loading" heading="Loading exclusions"></ds-state>`
                : this.loadError ? html`<ds-state kind="error" heading="Exclusions unavailable" message=${this.loadError}><button class="btn sm" @click=${() => this.load()}>Try again</button></ds-state>`
                : this.items.length === 0 ? html`<p class="hint">Titles you exclude are never added by a list.</p>`
                : html`<ul class="list" aria-label="Exclusions">${this.items.map(e => html`
                    <li class="item">
                        <span class="main"><span class="stack">
                            <span class="name">${label(e)}</span>
                            <span class="meta">${[e.mediaType === 'show' ? 'Show' : 'Movie', e.tmdbId ? `TMDb ${e.tmdbId}` : '', e.tvdbId ? `TVDB ${e.tvdbId}` : ''].filter(Boolean).join(' · ')}</span>
                        </span></span>
                        <span class="end"><button class="btn sm danger" aria-label=${`Remove exclusion ${label(e)}`} ?disabled=${this.busy} @click=${() => this.ask(e)}>Remove</button></span>
                    </li>`)}</ul>`}
            ${this.notice ? html`<p class="notice ${this.notice.tone === 'fail' ? 'signal' : ''}" role=${this.notice.tone === 'fail' ? 'alert' : 'status'}>${this.notice.text}</p>` : nothing}
            <form class="form" novalidate aria-label="Add exclusion" @submit=${(e: Event) => { e.preventDefault(); void this.add(); }}>
                <label class="label">Type
                    <select class="field" name="exclusionMediaType" @change=${(e: Event) => { this.mediaType = (e.target as HTMLSelectElement).value as ImportListMediaType; }}>
                        <option value="movie" ?selected=${this.mediaType === 'movie'}>Movie</option>
                        <option value="show" ?selected=${this.mediaType === 'show'}>Show</option>
                    </select></label>
                <label class="label">TMDb ID (optional)
                    <input class="field" name="exclusionTmdbId" inputmode="numeric" autocomplete="off" aria-invalid=${this.idError ? 'true' : 'false'} .value=${this.tmdbId} @input=${(e: Event) => { this.tmdbId = (e.target as HTMLInputElement).value; }}>
                </label>
                <label class="label">TVDB ID (optional)
                    <input class="field" name="exclusionTvdbId" inputmode="numeric" autocomplete="off" aria-invalid=${this.idError ? 'true' : 'false'} .value=${this.tvdbId} @input=${(e: Event) => { this.tvdbId = (e.target as HTMLInputElement).value; }}>
                    ${this.idError ? html`<span class="hint signal" role="alert">${this.idError}</span>` : nothing}</label>
                <label class="label">Title (optional)
                    <input class="field" name="exclusionTitle" autocomplete="off" .value=${this.titleText} @input=${(e: Event) => { this.titleText = (e.target as HTMLInputElement).value; }}></label>
                <div><button class="btn" type="submit" ?disabled=${this.busy}>Exclude title</button></div>
            </form>
            <ds-sheet heading="Remove exclusion?">
                ${this.target ? html`<p>Lists can add ${label(this.target)} again on their next sync.</p>` : nothing}
                <div slot="actions" class="actions">
                    <button class="btn primary" ?disabled=${this.busy} @click=${() => this.removeExclusion()}>${this.busy ? 'Removing…' : 'Remove exclusion'}</button>
                    <button class="btn" @click=${() => this.confirm.close()}>Keep it</button>
                </div>
            </ds-sheet>`;
    }

    static styles = [base, settingsStyles, css`
        :host { display: block; }
        .item .main { cursor: default; }
        select.field { width: 100%; }
    `];
}

const label = (e: ImportListExclusion) => `${e.title || (e.tmdbId ? `TMDb ${e.tmdbId}` : `TVDB ${e.tvdbId}`)}${e.year ? ` (${e.year})` : ''}`;
