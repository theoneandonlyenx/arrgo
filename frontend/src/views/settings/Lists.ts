import { LitElement, html, css, nothing } from 'lit';
import { customElement, state, query } from 'lit/decorators.js';
import { API } from '../../services/api';
import type { ImportList, ImportListInput, QualityProfile, TraktStatus } from '../../types';
import { base } from '../../ds/base';
import '../../ds/icon';
import '../../ds/sheet';
import '../../ds/state';
import type { DsSheet } from '../../ds/sheet';
import { errorText, isDirty, snapshot, settingsStyles, type Feedback } from './shared';
import { INTERVALS, LIST_KINDS, MONITOR_OPTIONS, PROVIDERS, accountHint, blankList, buildListInput, listStatus, nextSync, normalizeDraft, toInput, type ListErrors } from './lists/model';
import './lists/accounts';
import './lists/exclusions';

const NEW_KEY = 'new';
const SYNC_POLL_MS = 2000;
// About two minutes of checks before the row stops waiting.
const SYNC_POLL_LIMIT = 60;
type Editable = Element & { dirty?: boolean };

@customElement('settings-lists')
export class SettingsLists extends LitElement {
    @state() private lists: ImportList[] = [];
    @state() private profiles: QualityProfile[] = [];
    @state() private loading = true;
    @state() private loadError = '';
    @state() private draft: ImportListInput | null = null;
    @state() private draftKey = '';
    @state() private baseline = '';
    @state() private editorOpen = false;
    @state() private errors: ListErrors = {};
    @state() private formError = '';
    @state() private saving = false;
    @state() private syncingId: number | null = null;
    @state() private notice: Feedback | null = null;
    @state() private deleteError = '';
    @state() private trakt: TraktStatus | null = null;
    @state() private plexConfigured: boolean | null = null;
    private syncWatch: { id: number; before: string; checks: number } | null = null;
    private syncTimer?: ReturnType<typeof setTimeout>;
    @query('ds-sheet.editor') private editor!: DsSheet;
    @query('ds-sheet.confirm') private confirm!: DsSheet;

    // Unsaved list edits and typed account fields both count; the settings shell asks before leaving.
    get dirty() {
        const children = [...(this.shadowRoot?.querySelectorAll<Editable>('lists-trakt, lists-plex, lists-exclusions') ?? [])];
        return isDirty(this.draft, this.baseline) || children.some(c => c.dirty);
    }

    connectedCallback() {
        super.connectedCallback();
        void this.load();
    }

    disconnectedCallback() {
        super.disconnectedCallback();
        this.stopSyncWatch();
        this.syncingId = null;
    }

    async load() {
        this.loading = true;
        this.loadError = '';
        try {
            const [lists, profiles] = await Promise.all([
                API.importLists.list(),
                API.get<QualityProfile[] | null>('/admin/quality-profiles').catch(() => null),
            ]);
            this.lists = lists;
            this.profiles = profiles ?? [];
        } catch (error) {
            this.loadError = errorText(error, 'Unable to load lists.');
        } finally {
            this.loading = false;
        }
    }

    private get editing() { return this.draftKey === NEW_KEY ? undefined : this.lists.find(l => String(l.id) === this.draftKey); }
    private get listDirty() { return isDirty(this.draft, this.baseline); }

    private async showEditor() {
        this.editorOpen = true;
        await this.updateComplete;
        this.editor.show();
    }

    openEditor(list?: ImportList) {
        const key = list ? String(list.id) : NEW_KEY;
        // Never replace unsaved edits to another list without being asked.
        if (this.listDirty && this.draftKey !== key) { void this.showEditor(); return; }
        if (this.draftKey !== key || !this.draft) {
            this.draft = list ? toInput(list) : blankList();
            this.draftKey = key;
            this.baseline = snapshot(this.draft);
            this.errors = {};
            this.formError = '';
        }
        this.notice = null;
        void this.showEditor();
    }

    private discard() {
        this.draft = null; this.draftKey = ''; this.baseline = ''; this.errors = {}; this.formError = '';
        this.editorOpen = false;
        this.editor?.close();
    }

    private onEditorClose() {
        this.editorOpen = false;
        if (!this.listDirty) { this.draft = null; this.draftKey = ''; }
    }

    private patch(change: Partial<ImportListInput>) {
        if (!this.draft) return;
        this.draft = normalizeDraft({ ...this.draft, ...change });
        if (Object.keys(this.errors).length) {
            const built = buildListInput(this.draft);
            this.errors = 'errors' in built ? built.errors : {};
        }
    }

    private text(field: 'name' | 'source' | 'rootFolderPath') {
        return (event: Event) => this.patch({ [field]: (event.target as HTMLInputElement).value });
    }

    private pick(field: 'kind' | 'mediaType' | 'monitor' | 'qualityProfileId' | 'syncIntervalMinutes') {
        return (event: Event) => {
            const value = (event.target as HTMLSelectElement).value;
            this.patch({ [field]: field === 'qualityProfileId' || field === 'syncIntervalMinutes' ? Number(value) : value });
        };
    }

    async save() {
        if (!this.draft) return;
        const built = buildListInput(this.draft);
        if ('errors' in built) { this.errors = built.errors; this.formError = ''; return; }
        const id = this.editing?.id;
        this.saving = true;
        this.errors = {};
        this.formError = '';
        try {
            const saved = id === undefined ? await API.importLists.create(built.input) : await API.importLists.update(id, built.input);
            this.lists = id === undefined ? [...this.lists, saved] : this.lists.map(l => l.id === saved.id ? saved : l);
            this.notice = { tone: 'ok', text: `${saved.name} ${id === undefined ? 'added' : 'saved'}.` };
            this.discard();
        } catch (error) {
            this.formError = errorText(error, 'Unable to save the list.');
        } finally {
            this.saving = false;
        }
    }

    // The server queues the sync and answers at once; the outcome lands in lastSyncAt later.
    async sync(list: ImportList) {
        this.stopSyncWatch();
        this.syncingId = list.id;
        this.notice = null;
        try {
            const queued = await API.importLists.sync(list.id);
            this.lists = this.lists.map(l => l.id === queued.id ? queued : l);
            this.syncWatch = { id: list.id, before: list.lastSyncAt, checks: 0 };
            this.syncTimer = setTimeout(() => void this.checkSync(), SYNC_POLL_MS);
        } catch (error) {
            this.notice = { tone: 'fail', text: `${list.name} sync failed: ${errorText(error, 'unknown error')}` };
            this.syncingId = null;
        }
    }

    async checkSync() {
        const watch = this.syncWatch;
        this.syncTimer = undefined;
        if (!watch || !this.isConnected) return;
        watch.checks++;
        try {
            this.lists = await API.importLists.list();
        } catch (error) {
            this.finishSync({ tone: 'fail', text: `Could not check the sync: ${errorText(error, 'unknown error')}` });
            return;
        }
        const list = this.lists.find(l => l.id === watch.id);
        if (!list) { this.finishSync(null); return; }
        if (list.lastSyncAt !== watch.before) {
            const status = listStatus(list);
            this.finishSync({ tone: status.tone === 'signal' ? 'fail' : 'ok', text: `${list.name}: ${status.text}.` });
        } else if (watch.checks >= SYNC_POLL_LIMIT) {
            this.finishSync({ tone: 'ok', text: `${list.name} is still syncing. Its status updates here when it finishes.` });
        } else {
            this.syncTimer = setTimeout(() => void this.checkSync(), SYNC_POLL_MS);
        }
    }

    private finishSync(notice: Feedback | null) {
        this.stopSyncWatch();
        this.syncingId = null;
        this.notice = notice;
    }

    private stopSyncWatch() {
        clearTimeout(this.syncTimer);
        this.syncTimer = undefined;
        this.syncWatch = null;
    }

    private async askDelete() {
        this.deleteError = '';
        await this.updateComplete;
        this.confirm.show();
    }

    async removeList() {
        const target = this.editing;
        if (!target) return;
        this.saving = true;
        this.deleteError = '';
        try {
            await API.importLists.remove(target.id);
            this.lists = this.lists.filter(l => l.id !== target.id);
            this.notice = { tone: 'ok', text: `${target.name} removed.` };
            this.confirm.close();
            this.discard();
        } catch (error) {
            this.deleteError = errorText(error, 'Unable to remove the list.');
        } finally {
            this.saving = false;
        }
    }

    render() {
        return html`
            <div class="group">
                <div class="head"><h3 class="eyebrow">Lists</h3>
                    ${this.lists.length ? html`<button class="btn sm primary" @click=${() => this.openEditor()}><ds-icon name="plus"></ds-icon>Add list</button>` : nothing}</div>
                ${this.renderLists()}
            </div>
            <div class="group">
                <div class="head"><h3 class="eyebrow">Trakt account</h3></div>
                <lists-trakt @trakt-status=${(e: CustomEvent<TraktStatus>) => { this.trakt = e.detail; }}></lists-trakt>
            </div>
            <div class="group">
                <div class="head"><h3 class="eyebrow">Plex</h3></div>
                <lists-plex @plex-status=${(e: CustomEvent<boolean>) => { this.plexConfigured = e.detail; }}></lists-plex>
            </div>
            <div class="group">
                <div class="head"><h3 class="eyebrow">Exclusions</h3></div>
                <lists-exclusions></lists-exclusions>
            </div>
            ${this.renderEditor()}
            ${this.renderConfirm()}`;
    }

    private renderLists() {
        if (this.loading) return html`<ds-state kind="loading" heading="Loading lists"></ds-state>`;
        if (this.loadError) return html`<ds-state kind="error" heading="Lists unavailable" message=${this.loadError}><button class="btn" @click=${() => this.load()}>Try again</button></ds-state>`;
        return html`
            ${this.notice ? html`<p class="notice ${this.notice.tone === 'fail' ? 'signal' : ''}" role=${this.notice.tone === 'fail' ? 'alert' : 'status'}>${this.notice.text}</p>` : nothing}
            ${this.draft && !this.editorOpen && this.listDirty ? html`
                <p class="notice" role="status"><span class="grow">Unsaved edits to ${this.draft.name || 'a new list'}.</span>
                    <button class="btn sm" @click=${() => void this.showEditor()}>Resume</button>
                    <button class="btn sm ghost" @click=${() => this.discard()}>Discard</button></p>` : nothing}
            ${this.lists.length === 0
                ? html`<ds-state kind="empty" heading="No lists yet" message="Add a Trakt, IMDb, TMDb or Plex list and ArrGo adds its titles on a schedule."><button class="btn primary" @click=${() => this.openEditor()}><ds-icon name="plus"></ds-icon>Add list</button></ds-state>`
                : html`<ul class="list" aria-label="Lists">${this.lists.map(l => this.renderRow(l))}</ul>`}`;
    }

    private renderRow(list: ImportList) {
        const status = listStatus(list);
        const syncing = this.syncingId === list.id;
        const facts = [LIST_KINDS[list.kind]?.label ?? list.kind, list.mediaType === 'show' ? 'Shows' : 'Movies', list.enabled ? nextSync(list) : 'Off'].filter(Boolean).join(' · ');
        return html`
            <li class="item">
                <button class="main" aria-label=${`Edit ${list.name}`} @click=${() => this.openEditor(list)}>
                    <span class="dot ${list.enabled ? status.tone : 'mute'}" aria-hidden="true"></span>
                    <span class="stack">
                        <span class="name">${list.name}</span>
                        <span class="meta">${facts}</span>
                        <span class="meta status ${status.tone === 'signal' ? 'signal' : ''}">${status.text}</span>
                    </span>
                </button>
                <span class="end">
                    <button class="btn sm" ?disabled=${this.syncingId !== null} aria-label=${`Sync ${list.name} now`} @click=${() => this.sync(list)}>${syncing ? 'Syncing…' : 'Sync now'}</button>
                </span>
            </li>`;
    }

    private renderEditor() {
        const d = this.draft;
        const isNew = this.draftKey === NEW_KEY;
        const def = d ? LIST_KINDS[d.kind] : undefined;
        const hint = d ? accountHint(d.kind, this.trakt, this.plexConfigured) : '';
        const intervals = d && !INTERVALS.some(([m]) => m === d.syncIntervalMinutes) ? [...INTERVALS, [d.syncIntervalMinutes, `${d.syncIntervalMinutes} min`] as [number, string]] : INTERVALS;
        const err = (field: keyof ListErrors) => this.errors[field] ? html`<span class="hint signal" id=${`${field}-error`}>${this.errors[field]}</span>` : nothing;
        return html`
            <ds-sheet class="editor" heading=${isNew ? 'Add list' : 'Edit list'} @close=${this.onEditorClose}>
                ${d ? html`
                    <form class="form" novalidate @submit=${(e: Event) => { e.preventDefault(); void this.save(); }}>
                        <label class="label">Name<input class="field" name="name" autocomplete="off" maxlength="100" aria-invalid=${this.errors.name ? 'true' : 'false'} aria-describedby="name-error" .value=${d.name} @input=${this.text('name')}>${err('name')}</label>
                        <label class="label">Type
                            <select class="field" name="kind" @change=${this.pick('kind')}>
                                ${PROVIDERS.map(p => html`<optgroup label=${p}>${Object.entries(LIST_KINDS).filter(([, k]) => k.provider === p).map(([kind, k]) => html`<option value=${kind} ?selected=${d.kind === kind}>${k.label}</option>`)}</optgroup>`)}
                            </select>
                            ${hint ? html`<span class="hint">${hint}</span>` : nothing}${err('kind')}</label>
                        ${def?.source ? html`
                            <label class="label">${def.source.label}
                                <input class="field" name="source" autocomplete="off" autocapitalize="off" spellcheck="false" placeholder=${def.source.placeholder} aria-invalid=${this.errors.source ? 'true' : 'false'} aria-describedby="source-error" .value=${d.source} @input=${this.text('source')}>
                                <span class="hint">${def.source.hint}</span>${err('source')}</label>` : nothing}
                        <label class="label">Media type
                            <select class="field" name="mediaType" ?disabled=${!!def?.movieOnly} @change=${this.pick('mediaType')}>
                                <option value="movie" ?selected=${d.mediaType === 'movie'}>Movies</option>
                                <option value="show" ?selected=${d.mediaType === 'show'}>Shows</option>
                            </select>
                            ${def?.movieOnly ? html`<span class="hint">Collections only hold movies.</span>` : nothing}</label>
                        <label class="label">Quality profile
                            <select class="field" name="qualityProfileId" @change=${this.pick('qualityProfileId')}>
                                <option value="0" ?selected=${d.qualityProfileId === 0}>Default</option>
                                ${this.profiles.map(p => html`<option value=${String(p.id)} ?selected=${d.qualityProfileId === p.id}>${p.name}</option>`)}
                            </select></label>
                        <label class="label">Root folder
                            <input class="field" name="rootFolderPath" autocomplete="off" autocapitalize="off" spellcheck="false" placeholder="Default folder" aria-invalid=${this.errors.rootFolderPath ? 'true' : 'false'} aria-describedby="rootFolderPath-error" .value=${d.rootFolderPath} @input=${this.text('rootFolderPath')}>
                            <span class="hint">Optional. Leave blank to use the default ${d.mediaType === 'show' ? 'shows' : 'movies'} folder.</span>${err('rootFolderPath')}</label>
                        <label class="label">Monitor
                            <select class="field" name="monitor" @change=${this.pick('monitor')}>
                                ${MONITOR_OPTIONS[d.mediaType].map(([v, l]) => html`<option value=${v} ?selected=${d.monitor === v}>${l}</option>`)}
                            </select></label>
                        <label class="label">Sync every
                            <select class="field" name="syncIntervalMinutes" @change=${this.pick('syncIntervalMinutes')}>
                                ${intervals.map(([m, l]) => html`<option value=${String(m)} ?selected=${d.syncIntervalMinutes === m}>${l}</option>`)}
                            </select></label>
                        <label class="check"><input type="checkbox" name="searchOnAdd" .checked=${d.searchOnAdd} @change=${(e: Event) => this.patch({ searchOnAdd: (e.target as HTMLInputElement).checked })}>Search when added</label>
                        <label class="check"><input type="checkbox" name="enabled" .checked=${d.enabled} @change=${(e: Event) => this.patch({ enabled: (e.target as HTMLInputElement).checked })}>Enabled</label>
                        ${this.formError ? html`<p class="notice signal" role="alert">${this.formError}</p>` : nothing}
                        <div class="actions">
                            <button class="btn primary" type="submit" ?disabled=${this.saving}>${this.saving ? 'Saving…' : 'Save'}</button>
                            <button class="btn" type="button" @click=${() => this.listDirty ? this.discard() : this.editor.close()}>${this.listDirty ? 'Discard changes' : 'Cancel'}</button>
                            ${this.editing ? html`<button class="btn danger start" type="button" ?disabled=${this.saving} @click=${() => this.askDelete()}>Remove</button>` : nothing}
                        </div>
                    </form>` : nothing}
            </ds-sheet>`;
    }

    private renderConfirm() {
        const t = this.editing;
        return html`
            <ds-sheet class="confirm" heading="Remove list?">
                ${t ? html`<p>${t.name} will be removed and stops adding titles. Titles it already added stay in the library.</p>` : nothing}
                ${this.deleteError ? html`<p class="notice signal" role="alert">${this.deleteError}</p>` : nothing}
                <div slot="actions" class="actions">
                    <button class="btn primary" ?disabled=${this.saving} @click=${() => this.removeList()}>${this.saving ? 'Removing…' : 'Remove list'}</button>
                    <button class="btn" @click=${() => this.confirm.close()}>Keep it</button>
                </div>
            </ds-sheet>`;
    }

    static styles = [base, settingsStyles, css`
        .group + .group { margin-top: 24px; }
        .head { display: flex; align-items: center; justify-content: space-between; gap: 12px; flex-wrap: wrap; min-height: 44px; }
        .eyebrow { margin: 0; }
        select.field { width: 100%; }
    `];
}
