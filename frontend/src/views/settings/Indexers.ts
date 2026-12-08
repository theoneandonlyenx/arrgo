import { LitElement, html, css, nothing } from 'lit';
import { customElement, state, query } from 'lit/decorators.js';
import { API } from '../../services/api';
import type { IndexerDefault, ManagedIndexer, ManagedIndexerInput } from '../../types';
import { base } from '../../ds/base';
import '../../ds/icon';
import '../../ds/sheet';
import '../../ds/state';
import type { DsSheet } from '../../ds/sheet';
import { errorText, isDirty, snapshot, settingsStyles, type Feedback } from './shared';

export const INDEXER_KINDS: Record<string, string> = {
    bitsearch: 'BitSearch',
    torrentdownload: 'TorrentDownload',
    eztv: 'EZTV',
    torznab: 'Torznab',
    nyaa: 'Nyaa (anime)',
};

// Usenet indexers arrive only through Prowlarr sync and are stored but never searched, so they are not offered when adding.
const KIND_LABELS: Record<string, string> = { ...INDEXER_KINDS, newznab: 'Newznab' };
const isUsenet = (indexer: ManagedIndexer) => indexer.kind === 'newznab';
const isProwlarr = (indexer: ManagedIndexer) => indexer.source === 'prowlarr';

// Built-in scrapers need no credentials; Torznab (and future kinds) is paused
// until a key or cookie is saved.
const BUILT_IN_KINDS = new Set(['bitsearch', 'torrentdownload', 'eztv', 'nyaa']);

export const indexerNeedsKey = (indexer: ManagedIndexer) =>
    !indexer.enabled && !BUILT_IN_KINDS.has(indexer.kind) && !indexer.hasApiKey && !indexer.hasCookie;

// The form keeps every field as the operator typed it; numbers and the
// category list are only parsed when saving, so typing never fights the input.
export interface IndexerDraft {
    kind: string;
    name: string;
    baseUrl: string;
    enabled: boolean;
    categories: string;
    rateLimitMs: string;
    timeoutMs: string;
    apiKey: string;
    cookie: string;
}

const NEW_KEY = 'new';

const blankDraft = (def?: IndexerDefault): IndexerDraft => ({
    kind: 'bitsearch', name: def?.name ?? '', baseUrl: def?.baseUrl ?? '', enabled: true,
    categories: 'movies', rateLimitMs: '1000', timeoutMs: '30000', apiKey: '', cookie: '',
});

export function buildIndexerInput(draft: IndexerDraft): { input: ManagedIndexerInput } | { error: string } {
    const name = draft.name.trim();
    const baseUrl = draft.baseUrl.trim();
    if (!name) return { error: 'Give the indexer a name.' };
    if (!baseUrl) return { error: 'A URL is required for this indexer type.' };
    try {
        const url = new URL(baseUrl);
        if (url.protocol !== 'http:' && url.protocol !== 'https:') throw new Error('scheme');
    } catch {
        return { error: 'The URL must start with http:// or https://.' };
    }
    const rateLimitMs = Number(draft.rateLimitMs);
    const timeoutMs = Number(draft.timeoutMs);
    if (!Number.isInteger(rateLimitMs) || !Number.isInteger(timeoutMs) || rateLimitMs < 1 || timeoutMs < 1) {
        return { error: 'Rate limit and timeout must be positive whole milliseconds.' };
    }
    return {
        input: {
            kind: draft.kind, name, baseUrl, enabled: draft.enabled,
            categories: draft.categories.split(',').map(c => c.trim()).filter(Boolean),
            rateLimitMs, timeoutMs, apiKey: draft.apiKey, cookie: draft.cookie,
        },
    };
}

export function indexerStatus(indexer: ManagedIndexer): { text: string; dot: 'ok' | 'signal' | 'mute' } {
    if (!indexer.enabled) return { text: indexerNeedsKey(indexer) ? 'Disabled · Needs key' : 'Disabled', dot: 'mute' };
    if (isUsenet(indexer)) return { text: 'Not searched', dot: 'mute' };
    if (indexer.health === 'healthy') return { text: 'Healthy', dot: 'ok' };
    if (indexer.health === 'degraded') return { text: `Degraded: ${indexer.reason || 'unknown reason'}`, dot: 'signal' };
    return { text: 'Not tested', dot: 'mute' };
}

@customElement('settings-indexers')
export class SettingsIndexers extends LitElement {
    @state() private indexers: ManagedIndexer[] = [];
    @state() private defaults: IndexerDefault[] = [];
    @state() private loading = true;
    @state() private loadError = '';
    @state() private saving = false;
    @state() private testingId: number | null = null;
    @state() private testedAt: Record<number, number> = {};
    @state() private draft: IndexerDraft | null = null;
    @state() private draftKey = '';
    @state() private baseline = '';
    @state() private editorOpen = false;
    @state() private formError = '';
    @state() private notice: Feedback | null = null;
    @state() private deleteTarget: ManagedIndexer | null = null;
    @state() private deleteError = '';
    @query('ds-sheet.editor') private editor!: DsSheet;
    @query('ds-sheet.confirm') private confirm!: DsSheet;

    // Unsaved edits survive closing the sheet; the settings shell asks before leaving.
    get dirty() { return isDirty(this.draft, this.baseline); }

    connectedCallback() {
        super.connectedCallback();
        void this.load();
    }

    async load() {
        this.loading = true;
        this.loadError = '';
        try {
            const [indexers, defaults] = await Promise.all([API.indexers.list(), API.indexers.defaults().catch(() => [] as IndexerDefault[])]);
            this.defaults = defaults;
            this.indexers = indexers.map(i => ({ ...i, categories: Array.isArray(i.categories) ? i.categories : [] }));
        } catch (error) {
            this.loadError = errorText(error, 'Unable to load indexers.');
        } finally {
            this.loading = false;
        }
    }

    private defaultFor(kind: string) { return this.defaults.find(d => d.kind === kind); }
    private kindLabel(kind: string) { return this.defaultFor(kind)?.name ?? KIND_LABELS[kind] ?? kind; }
    private get editing() { return this.draftKey === NEW_KEY ? undefined : this.indexers.find(i => String(i.id) === this.draftKey); }

    private async openDraft() {
        this.formError = '';
        this.editorOpen = true;
        await this.updateComplete;
        this.editor.show();
    }

    openEditor(indexer?: ManagedIndexer) {
        const key = indexer ? String(indexer.id) : NEW_KEY;
        // Never replace unsaved edits to another indexer without being asked.
        if (this.dirty && this.draftKey !== key) { void this.openDraft(); return; }
        if (this.draftKey !== key || !this.draft) {
            this.draft = indexer
                ? { kind: indexer.kind, name: indexer.name, baseUrl: indexer.baseUrl, enabled: indexer.enabled, categories: indexer.categories.join(', '), rateLimitMs: String(indexer.rateLimitMs), timeoutMs: String(indexer.timeoutMs), apiKey: '', cookie: '' }
                : blankDraft(this.defaultFor('bitsearch'));
            this.draftKey = key;
            this.baseline = snapshot(this.draft);
        }
        this.notice = null;
        void this.openDraft();
    }

    private discard() {
        this.draft = null; this.draftKey = ''; this.baseline = ''; this.formError = '';
        this.editorOpen = false;
        this.editor?.close();
    }

    private onEditorClose() {
        this.editorOpen = false;
        if (!this.dirty) { this.draft = null; this.draftKey = ''; }
    }

    private patch(change: Partial<IndexerDraft>) {
        if (this.draft) this.draft = { ...this.draft, ...change };
    }

    private text(field: keyof IndexerDraft) {
        return (event: Event) => this.patch({ [field]: (event.target as HTMLInputElement).value });
    }

    private changeKind(event: Event) {
        const kind = (event.target as HTMLSelectElement).value;
        // When adding, the shipped name and endpoint follow the type.
        if (this.draftKey === NEW_KEY) {
            const def = this.defaultFor(kind);
            this.patch({ kind, name: def?.name ?? '', baseUrl: def?.baseUrl ?? '' });
        } else this.patch({ kind });
    }

    async save() {
        if (!this.draft) return;
        const built = buildIndexerInput(this.draft);
        if ('error' in built) { this.formError = built.error; return; }
        const id = this.editing?.id;
        this.saving = true;
        this.formError = '';
        try {
            const saved = id === undefined ? await API.indexers.create(built.input) : await API.indexers.update(id, built.input);
            this.indexers = id === undefined ? [...this.indexers, saved] : this.indexers.map(i => i.id === saved.id ? saved : i);
            this.notice = { tone: 'ok', text: `${saved.name} ${id === undefined ? 'added' : 'saved'}.` };
            this.discard();
        } catch (error) {
            this.formError = errorText(error, 'Unable to save the indexer.');
        } finally {
            this.saving = false;
        }
    }

    async test(indexer: ManagedIndexer) {
        this.testingId = indexer.id;
        this.notice = null;
        try {
            const tested = await API.indexers.test(indexer.id);
            this.indexers = this.indexers.map(i => i.id === tested.id ? { ...tested, categories: tested.categories ?? [] } : i);
            this.notice = tested.health === 'healthy'
                ? { tone: 'ok', text: `${tested.name} connected.` }
                : { tone: 'fail', text: `${tested.name}: ${indexerStatus(tested).text}.` };
        } catch (error) {
            this.notice = { tone: 'fail', text: `${indexer.name} test failed: ${errorText(error, 'unknown error')}` };
        } finally {
            this.testingId = null;
            this.testedAt = { ...this.testedAt, [indexer.id]: Date.now() };
        }
    }

    private async askDelete() {
        const target = this.editing;
        if (!target) return;
        this.deleteTarget = target;
        this.deleteError = '';
        await this.updateComplete;
        this.confirm.show();
    }

    async removeIndexer() {
        const target = this.deleteTarget;
        if (!target) return;
        this.saving = true;
        this.deleteError = '';
        try {
            await API.indexers.remove(target.id);
            this.indexers = this.indexers.filter(i => i.id !== target.id);
            this.notice = { tone: 'ok', text: `${target.name} removed.` };
            this.confirm.close();
            this.discard();
        } catch (error) {
            this.deleteError = errorText(error, 'Unable to remove the indexer.');
        } finally {
            this.saving = false;
        }
    }

    private summary() {
        const on = this.indexers.filter(i => i.enabled && !isUsenet(i));
        const bad = on.filter(i => i.health === 'degraded').length;
        const good = on.filter(i => i.health === 'healthy').length;
        if (!on.length) return this.indexers.some(i => i.enabled) ? 'No searchable indexers are on.' : 'All indexers are off.';
        return `${good} of ${on.length} healthy${bad ? ` · ${bad} degraded` : ''}`;
    }

    render() {
        return html`
            ${this.renderBody()}
            ${this.renderEditor()}
            ${this.renderConfirm()}
        `;
    }

    private renderBody() {
        if (this.loading) return html`<ds-state kind="loading" heading="Loading indexers"></ds-state>`;
        if (this.loadError) {
            return html`<ds-state kind="error" heading="Indexers unavailable" message=${this.loadError}><button class="btn" @click=${() => this.load()}>Try again</button></ds-state>`;
        }
        return html`
            <div class="bar">
                <span class="summary">${this.indexers.length ? this.summary() : 'Where ArrGo looks for releases.'}</span>
                <button class="btn primary" @click=${() => this.openEditor()}><ds-icon name="plus"></ds-icon>Add indexer</button>
            </div>
            ${this.notice ? html`<p class="notice ${this.notice.tone === 'fail' ? 'signal' : ''}" role=${this.notice.tone === 'fail' ? 'alert' : 'status'}>${this.notice.text}</p>` : nothing}
            ${this.draft && !this.editorOpen && this.dirty ? html`
                <p class="notice" role="status"><span class="grow">Unsaved edits to ${this.draft.name || 'a new indexer'}.</span>
                    <button class="btn sm" @click=${() => void this.openDraft()}>Resume</button>
                    <button class="btn sm ghost" @click=${() => this.discard()}>Discard</button></p>` : nothing}
            ${this.indexers.length === 0
                ? html`<ds-state kind="empty" heading="No indexers yet" message="Add a search source so ArrGo can find releases."></ds-state>`
                : html`<ul class="list" aria-label="Indexers">${this.indexers.map(i => this.renderRow(i))}</ul>`}
        `;
    }

    private renderRow(indexer: ManagedIndexer) {
        const status = indexerStatus(indexer);
        const testing = this.testingId === indexer.id;
        const at = this.testedAt[indexer.id];
        const when = at ? ` · tested ${new Date(at).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}` : '';
        const managed = isProwlarr(indexer);
        const body = html`
            <span class="dot ${status.dot}" aria-hidden="true"></span>
            <span class="stack">
                ${managed ? html`<span class="eyebrow">Managed by Prowlarr</span>` : nothing}
                <span class="name">${indexer.name}</span>
                <span class="meta ${status.dot === 'signal' ? 'signal' : ''}">${status.text}${when} · ${this.kindLabel(indexer.kind)}${indexer.categories.length ? ` · ${indexer.categories.join(', ')}` : ''}</span>
                ${isUsenet(indexer) ? html`<span class="hint">Usenet indexers aren't searched yet.</span>` : nothing}
                ${managed ? html`<span class="hint">Edit, disable or remove it in Prowlarr.</span>` : nothing}
            </span>`;
        return html`
            <li class="item">
                ${managed
                    ? html`<div class="main readonly">${body}</div>`
                    : html`<button class="main" aria-label=${`Edit ${indexer.name}`} @click=${() => this.openEditor(indexer)}>${body}</button>`}
                <span class="end">
                    <button class="btn sm" ?disabled=${!indexer.enabled || testing || this.testingId !== null} aria-label=${`Test ${indexer.name}`} @click=${() => this.test(indexer)}>${testing ? 'Testing…' : 'Test'}</button>
                </span>
            </li>`;
    }

    private renderEditor() {
        const d = this.draft;
        const existing = this.editing;
        const isNew = this.draftKey === NEW_KEY;
        return html`
            <ds-sheet class="editor" heading=${isNew ? 'Add indexer' : 'Edit indexer'} @close=${this.onEditorClose}>
                ${d ? html`
                    <form class="form" novalidate @submit=${(e: Event) => { e.preventDefault(); void this.save(); }}>
                        <label class="label">Type
                            <select class="field" .value=${d.kind} @change=${this.changeKind}>
                                ${Object.entries(INDEXER_KINDS).map(([kind, label]) => html`<option value=${kind} ?selected=${d.kind === kind}>${label}</option>`)}
                            </select>
                        </label>
                        <label class="label">Name<input class="field" name="name" autocomplete="off" .value=${d.name} @input=${this.text('name')}></label>
                        <label class="label">URL<input class="field" name="baseUrl" type="url" inputmode="url" autocomplete="off" autocapitalize="off" spellcheck="false" .value=${d.baseUrl} @input=${this.text('baseUrl')}></label>
                        <label class="label">Categories<input class="field" name="categories" autocomplete="off" autocapitalize="off" .value=${d.categories} @input=${this.text('categories')}>
                            <span class="hint">Comma separated, for example movies, tv. Empty means all.</span></label>
                        <div class="pair">
                            <label class="label">Rate limit (ms)<input class="field" name="rateLimitMs" type="number" inputmode="numeric" min="1" .value=${d.rateLimitMs} @input=${this.text('rateLimitMs')}></label>
                            <label class="label">Timeout (ms)<input class="field" name="timeoutMs" type="number" inputmode="numeric" min="1" .value=${d.timeoutMs} @input=${this.text('timeoutMs')}></label>
                        </div>
                        <label class="check"><input type="checkbox" name="enabled" .checked=${d.enabled} @change=${(e: Event) => this.patch({ enabled: (e.target as HTMLInputElement).checked })}>Enabled</label>
                        <label class="label">API key${existing?.hasApiKey ? ' (configured)' : ''}
                            <input class="field" name="apiKey" type="password" autocomplete="new-password" .value=${d.apiKey} @input=${this.text('apiKey')}>
                            <span class="hint">${existing?.hasApiKey ? 'Leave blank to keep the saved key.' : 'Optional.'} Never shown again after saving.</span></label>
                        <label class="label">Cookie${existing?.hasCookie ? ' (configured)' : ''}
                            <input class="field" name="cookie" type="password" autocomplete="new-password" .value=${d.cookie} @input=${this.text('cookie')}>
                            <span class="hint">${existing?.hasCookie ? 'Leave blank to keep the saved cookie.' : 'Optional.'} Never shown again after saving.</span></label>
                        ${this.formError ? html`<p class="notice signal" role="alert">${this.formError}</p>` : nothing}
                        <div class="actions">
                            <button class="btn primary" type="submit" ?disabled=${this.saving}>${this.saving ? 'Saving…' : 'Save'}</button>
                            <button class="btn" type="button" @click=${() => this.dirty ? this.discard() : this.editor.close()}>${this.dirty ? 'Discard changes' : 'Cancel'}</button>
                            ${existing ? html`<button class="btn danger start" type="button" ?disabled=${this.saving} @click=${() => this.askDelete()}>Remove</button>` : nothing}
                        </div>
                    </form>` : nothing}
            </ds-sheet>`;
    }

    private renderConfirm() {
        const t = this.deleteTarget;
        return html`
            <ds-sheet class="confirm" heading="Remove indexer?">
                ${t ? html`<p>${t.name} will be removed and ArrGo stops searching it. Downloaded media is not touched.</p>` : nothing}
                ${this.deleteError ? html`<p class="notice signal" role="alert">${this.deleteError}</p>` : nothing}
                <div slot="actions" class="actions">
                    <button class="btn primary" ?disabled=${this.saving} @click=${() => this.removeIndexer()}>${this.saving ? 'Removing…' : 'Remove indexer'}</button>
                    <button class="btn" @click=${() => this.confirm.close()}>Keep it</button>
                </div>
            </ds-sheet>`;
    }

    static styles = [base, settingsStyles, css`
        select.field { width: 100%; }
        .item .main.readonly { cursor: default; }
        .item .main.readonly:hover .name { text-decoration: none; }
    `];
}
