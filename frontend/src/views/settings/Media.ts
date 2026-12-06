import { LitElement, html, css, nothing } from 'lit';
import { customElement, state, query } from 'lit/decorators.js';
import { API } from '../../services/api';
import { formatBytes } from '../../services/format';
import type { LayoutMediaType, NamingConfig, NamingState, RootFolder } from '../../types';
import { base } from '../../ds/base';
import '../../ds/sheet';
import '../../ds/state';
import type { DsSheet } from '../../ds/sheet';
import './Rename';
import { errorText, isDirty, snapshot, settingsStyles, type Feedback } from './shared';

const PREVIEW_MS = 350;

export const NAMING_FIELDS: { key: keyof NamingConfig; label: string; kind: 'movie' | 'series'; example?: string }[] = [
    { key: 'movieFolder', label: 'Movie folder', kind: 'movie' },
    { key: 'movieFile', label: 'Movie file', kind: 'movie', example: 'movie' },
    { key: 'seriesFolder', label: 'Series folder', kind: 'series' },
    { key: 'seasonFolder', label: 'Season folder', kind: 'series' },
    { key: 'standardEpisode', label: 'Standard episode', kind: 'series', example: 'episode' },
    { key: 'dailyEpisode', label: 'Daily episode', kind: 'series', example: 'daily' },
    { key: 'animeEpisode', label: 'Anime episode', kind: 'series', example: 'anime' },
];
const EXAMPLES = [['movie', 'Movie'], ['standardEpisode', 'Episode'], ['multiEpisode', 'Multi-episode'], ['dailyEpisode', 'Daily'], ['animeEpisode', 'Anime']];

// The API layer throws the response body; a 400 carries field errors, bare or under `errors`.
export function fieldErrors(error: unknown): Record<string, string> {
    try {
        const body = JSON.parse((error as Error).message) as Record<string, unknown>;
        const map = (body.errors && typeof body.errors === 'object' ? body.errors : body) as Record<string, unknown>;
        return Object.fromEntries(Object.entries(map).filter(([, v]) => typeof v === 'string')) as Record<string, string>;
    } catch { return {}; }
}

@customElement('settings-media')
export class SettingsMedia extends LitElement {
    @state() private naming: NamingState | null = null;
    @state() private draft: NamingConfig | null = null;
    @state() private baseline = '';
    @state() private loadError = '';
    @state() private errors: Record<string, string> = {};
    @state() private examples: Record<string, string> = {};
    @state() private saving = false;
    @state() private result: Feedback | null = null;
    @state() private roots: RootFolder[] | null = null;
    @state() private rootsError = '';
    @state() private newType: LayoutMediaType = 'movie';
    @state() private newPath = '';
    @state() private rootBusy = false;
    @state() private rootResult: Feedback | null = null;
    @state() private removing: RootFolder | null = null;
    @query('ds-sheet.remove') private removeSheet!: DsSheet;
    private focused: keyof NamingConfig = 'movieFile';
    private timer?: ReturnType<typeof setTimeout>;
    private seq = 0;

    get dirty() { return isDirty(this.draft, this.baseline); }

    connectedCallback() {
        super.connectedCallback();
        void this.loadNaming();
        void this.loadRoots();
    }

    disconnectedCallback() {
        super.disconnectedCallback();
        clearTimeout(this.timer);
    }

    async loadNaming() {
        this.loadError = '';
        try {
            const naming = await API.layout.naming();
            if (!naming?.config) throw new Error('Unexpected naming response.');
            this.naming = { ...naming, presets: naming.presets ?? [], tokens: naming.tokens ?? { movie: [], series: [] } };
            this.draft = { ...this.naming.config };
            this.baseline = snapshot(this.draft);
            await this.previewNow();
        } catch (error) {
            this.loadError = errorText(error, 'Unable to load the naming settings.');
        }
    }

    async loadRoots() {
        this.rootsError = '';
        try { const list = await API.layout.rootFolders(); if (!Array.isArray(list)) throw new Error('Unexpected root folder response.'); this.roots = list; } catch (error) { this.rootsError = errorText(error, 'Unable to load the root folders.'); }
    }

    private edit(key: keyof NamingConfig, value: string) {
        if (!this.draft) return;
        this.draft = { ...this.draft, [key]: value };
        this.result = null;
        clearTimeout(this.timer);
        this.timer = setTimeout(() => void this.previewNow(), PREVIEW_MS);
    }

    async previewNow() {
        if (!this.draft) return;
        const seq = ++this.seq;
        try {
            const preview = await API.layout.previewNaming(this.draft);
            if (seq !== this.seq) return;
            this.examples = preview.preview ?? {};
            this.errors = preview.errors ?? {};
        } catch (error) {
            if (seq !== this.seq) return;
            this.examples = {};
            this.errors = fieldErrors(error);
        }
    }

    private usePreset(config: NamingConfig) {
        this.draft = { ...config };
        this.result = null;
        void this.previewNow();
    }

    // Tokens go in at the cursor of the field last edited, or at its end when it has no cursor.
    insertToken(token: string) {
        if (!this.draft) return;
        const key = this.focused;
        const input = this.shadowRoot?.querySelector(`input[name="${key}"]`) as HTMLInputElement | null;
        const text = `{${token}}`;
        const value = this.draft[key];
        const start = input && input.selectionStart != null ? input.selectionStart : value.length;
        const end = input && input.selectionEnd != null ? input.selectionEnd : start;
        this.edit(key, value.slice(0, start) + text + value.slice(end));
        if (input) {
            const caret = start + text.length;
            void this.updateComplete.then(() => { input.focus(); input.setSelectionRange?.(caret, caret); });
        }
    }

    async save() {
        if (!this.draft || this.saving) return;
        this.saving = true;
        this.result = null;
        try {
            await API.layout.saveNaming(this.draft);
            this.baseline = snapshot(this.draft);
            this.errors = {};
            this.result = { tone: 'ok', text: 'Naming saved. It applies to new imports; use Rename existing files for what is already in the library.' };
        } catch (error) {
            const fields = fieldErrors(error);
            if (Object.keys(fields).length) this.errors = fields;
            this.result = { tone: 'fail', text: Object.keys(fields).length ? 'Fix the highlighted formats and save again.' : errorText(error, 'Could not save the naming settings.') };
        } finally {
            this.saving = false;
        }
    }

    async addRoot(event: Event) {
        event.preventDefault();
        const path = this.newPath.trim();
        if (!path || this.rootBusy) return;
        this.rootBusy = true;
        this.rootResult = null;
        try {
            await API.layout.addRootFolder(this.newType, path);
            this.newPath = '';
            this.rootResult = { tone: 'ok', text: 'Root folder added.' };
            await this.loadRoots();
        } catch (error) {
            this.rootResult = { tone: 'fail', text: errorText(error, 'Could not add the root folder.') };
        } finally {
            this.rootBusy = false;
        }
    }

    async removeRoot() {
        const root = this.removing;
        if (!root || this.rootBusy) return;
        this.rootBusy = true;
        this.rootResult = null;
        try {
            await API.layout.removeRootFolder(root.id);
            this.removeSheet.close();
            this.rootResult = { tone: 'ok', text: 'Root folder removed. No files were touched.' };
            await this.loadRoots();
        } catch (error) {
            this.removeSheet.close();
            this.rootResult = { tone: 'fail', text: errorText(error, 'Could not remove the root folder.') };
        } finally {
            this.rootBusy = false;
        }
    }

    private renderRoots() {
        if (this.rootsError) return html`<ds-state kind="error" heading="Root folders unavailable" message=${this.rootsError}><button class="btn" @click=${() => this.loadRoots()}>Try again</button></ds-state>`;
        if (!this.roots) return html`<ds-state kind="loading" heading="Loading root folders"></ds-state>`;
        const group = (type: LayoutMediaType, label: string) => {
            const list = this.roots!.filter(r => r.mediaType === type);
            return html`<h4 class="eyebrow">${label}</h4>
                ${list.length ? html`<div class="list">${list.map(r => html`
                    <div class="item"><div class="main stack">
                        <span class="name">${r.path}${r.isDefault ? html` <span class="chip">Default</span>` : nothing}</span>
                        <span class="meta ${r.accessible ? '' : 'signal'}">${r.accessible ? `${formatBytes(r.freeSpace)} free of ${formatBytes(r.totalSpace)}` : 'Not accessible'} · ${r.titleCount} ${r.titleCount === 1 ? 'title' : 'titles'}</span>
                    </div>
                    <div class="end"><button class="btn sm danger" aria-label=${`Remove ${r.path}`} @click=${() => { this.removing = r; this.removeSheet.show(); }}>Remove</button></div></div>`)}</div>`
                    : html`<p class="hint">No ${label.toLowerCase()} folder yet.</p>`}`;
        };
        return html`${group('movie', 'Movies')}${group('show', 'Shows')}`;
    }

    private renderNaming() {
        if (this.loadError) return html`<ds-state kind="error" heading="Naming unavailable" message=${this.loadError}><button class="btn" @click=${() => this.loadNaming()}>Try again</button></ds-state>`;
        if (!this.draft || !this.naming) return html`<ds-state kind="loading" heading="Loading naming"></ds-state>`;
        const draft = this.draft;
        const tokens = this.naming.tokens[NAMING_FIELDS.find(f => f.key === this.focused)?.kind ?? 'movie'] ?? [];
        return html`
            <div class="pills" role="group" aria-label="Presets">
                ${this.naming.presets.map(p => html`<button class="btn sm" @click=${() => this.usePreset(p.config)}>${p.name}</button>`)}
            </div>
            <div class="form">
                ${NAMING_FIELDS.map(f => html`
                    <label class="label">${f.label}
                        <input class="field mono" name=${f.key} .value=${draft[f.key]} autocomplete="off" spellcheck="false"
                            aria-invalid=${this.errors[f.key] ? 'true' : 'false'}
                            @focus=${() => { this.focused = f.key; this.requestUpdate(); }}
                            @input=${(e: Event) => this.edit(f.key, (e.target as HTMLInputElement).value)}>
                        ${this.errors[f.key] ? html`<span class="hint signal" role="alert">${this.errors[f.key]}</span>` : nothing}
                    </label>`)}
            </div>
            <p class="hint">Tokens for ${NAMING_FIELDS.find(x => x.key === this.focused)?.label.toLowerCase()}; tap one to insert it.</p>
            <div class="pills" role="group" aria-label="Tokens">
                ${tokens.map(t => html`<button class="chip" @click=${() => this.insertToken(t)}>${t}</button>`)}
            </div>
            <h4 class="eyebrow">Preview</h4>
            <dl class="examples">
                ${EXAMPLES.map(([k, label]) => this.examples[k] ? html`<dt>${label}</dt><dd class="mono">${this.examples[k]}</dd>` : nothing)}
            </dl>
            ${this.result ? html`<p class="notice ${this.result.tone === 'fail' ? 'signal' : ''}" role=${this.result.tone === 'fail' ? 'alert' : 'status'}>${this.result.text}</p>` : nothing}
            <div class="pills">
                <button class="btn primary" ?disabled=${!this.dirty || this.saving} @click=${() => this.save()}>${this.saving ? 'Saving…' : 'Save naming'}</button>
                ${this.dirty ? html`<button class="btn" @click=${() => this.usePreset(JSON.parse(this.baseline))}>Discard changes</button>` : nothing}
            </div>`;
    }

    render() {
        return html`
            <section class="part" aria-labelledby="t-naming"><h3 id="t-naming">Naming</h3>${this.renderNaming()}</section>
            <section class="part" aria-labelledby="t-roots"><h3 id="t-roots">Root folders</h3>
                ${this.renderRoots()}
                <form class="form" @submit=${this.addRoot} aria-label="Add root folder">
                    <div class="pair">
                        <label class="label">Type
                            <select class="field" .value=${this.newType} @change=${(e: Event) => { this.newType = (e.target as HTMLSelectElement).value as LayoutMediaType; }}>
                                <option value="movie">Movies</option><option value="show">Shows</option>
                            </select>
                        </label>
                        <label class="label">Folder path
                            <input class="field mono" name="path" placeholder="/media/movies" .value=${this.newPath} @input=${(e: Event) => { this.newPath = (e.target as HTMLInputElement).value; }}>
                        </label>
                    </div>
                    ${this.rootResult ? html`<p class="notice ${this.rootResult.tone === 'fail' ? 'signal' : ''}" role=${this.rootResult.tone === 'fail' ? 'alert' : 'status'}>${this.rootResult.text}</p>` : nothing}
                    <div><button class="btn" type="submit" ?disabled=${this.rootBusy || !this.newPath.trim()}>Add root folder</button></div>
                </form>
            </section>
            <section class="part" aria-labelledby="t-rename"><h3 id="t-rename">Rename existing files</h3><settings-rename></settings-rename></section>
            <ds-sheet class="remove" heading="Remove this root folder?" @close=${() => { this.removing = null; }}>
                <p>${this.removing?.path ?? ''} stops being a place ArrGo adds titles. Nothing on disk is deleted or moved. A default root, or one with titles in it, cannot be removed.</p>
                <div slot="actions" class="actions">
                    <button class="btn danger" ?disabled=${this.rootBusy} @click=${() => this.removeRoot()}>${this.rootBusy ? 'Removing…' : 'Remove root folder'}</button>
                    <button class="btn primary" @click=${() => this.removeSheet.close()}>Keep it</button>
                </div>
            </ds-sheet>`;
    }

    static styles = [base, settingsStyles, css`
        .part { display: flex; flex-direction: column; gap: 12px; padding: 20px 0; border-top: 1px solid var(--line); }
        .part:first-child { border-top: 0; padding-top: 0; }
        h3 { margin: 0; font-size: 1.25rem; font-weight: 600; }
        h4 { margin: 8px 0 0; }
        .item .main.stack { flex-direction: column; align-items: flex-start; justify-content: center; gap: 2px; }
        .pills { display: flex; flex-wrap: wrap; gap: 8px; }
        .label { display: flex; flex-direction: column; gap: 6px; }
        .hint.signal { color: var(--signal); }
        .examples { display: grid; gap: 2px 0; margin: 0; }
        dt { font-size: 0.8125rem; color: var(--mute); margin-top: 8px; }
        dd { margin: 0; overflow-wrap: anywhere; font-size: 0.8125rem; }
        .notice { margin: 0; }
    `];
}
