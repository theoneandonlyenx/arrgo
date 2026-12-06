import { LitElement, html, css, nothing } from 'lit';
import { customElement, query, state } from 'lit/decorators.js';
import { API } from '../services/api';
import { formatBytes } from '../services/format';
import type { LibraryImportCandidate, LibraryImportItem, LibraryImportMonitoring, LibraryImportOverview, QualityProfile } from '../types';
import { base } from '../ds/base';
import type { DsSheet } from '../ds/sheet';
import '../ds/icon';
import '../ds/sheet';
import '../ds/state';
import { routes } from '../data/routes';
import { errorText } from './settings/notifications/form';
import { tmdbImage } from './library/model';
import { defaultProfileId, fromMovie, fromShow, qualityLabel, type Result, type TmdbMovie } from './library/add';

type Kind = 'movie' | 'show';
type Item = LibraryImportItem;

export const POLL_MS = 3000;
const TINTS = [0, 1, 2, 3].map(n => `var(--tint-${n})`);
const CONFIDENCE: Record<string, string> = { high: 'Sure', medium: 'Likely', low: 'Unsure', none: 'No match' };
const MODES: Array<{ key: LibraryImportMonitoring; label: string }> = [
    { key: 'all', label: 'All episodes' },
    { key: 'future', label: 'Future episodes' },
    { key: 'missing', label: 'Missing episodes' },
    { key: 'none', label: 'None' },
];
const GROUPS: Array<{ key: string; label: string; hint?: string; collapsed?: boolean; has(i: Item): boolean }> = [
    { key: 'ready', label: 'Ready', has: i => i.state === 'matched' && i.confidence === 'high' },
    { key: 'check', label: 'Check', hint: 'Probably right. Give them a look.', has: i => i.state === 'matched' && i.confidence === 'medium' },
    { key: 'needs', label: 'Needs a match', hint: 'Pick the right title, or skip the folder.', has: i => i.state === 'unmatched' || (i.state === 'matched' && i.confidence !== 'high' && i.confidence !== 'medium') },
    { key: 'queued', label: 'Importing', has: i => i.state === 'queued' },
    { key: 'imported', label: 'Imported', collapsed: true, has: i => i.state === 'imported' },
    { key: 'failed', label: 'Failed', has: i => i.state === 'failed' },
    { key: 'skipped', label: 'Skipped', collapsed: true, has: i => i.state === 'skipped' },
];

const importable = (i: Item) => (i.state === 'matched' || i.state === 'failed') && !!i.match;
const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? '' : 's'}`;
const candidate = (r: Result): LibraryImportCandidate => ({ tmdbId: r.tmdbId, title: r.title, year: r.year ?? 0, posterPath: r.poster });

// Review screen for adopting an existing library: scan, match, fix, then import in place.
@customElement('library-import-view')
export class LibraryImportView extends LitElement {
    @query('ds-sheet') private sheet!: DsSheet;

    @state() private kind: Kind = 'movie';
    @state() private overview: LibraryImportOverview | null = null;
    @state() private loadError = '';
    @state() private rootErrors: Array<{ path: string; message: string }> = [];
    @state() private phase: '' | 'scanning' | 'matching' = '';
    @state() private progress = { done: 0, total: 0 };
    @state() private matchError = '';
    @state() private notice: { ok: boolean; text: string } | null = null;
    @state() private selected = new Set<number>();
    @state() private profiles: QualityProfile[] = [];
    @state() private profilesError = false;
    @state() private profileId = 0;
    @state() private monitored = true;
    @state() private mode: LibraryImportMonitoring = 'all';
    @state() private importing = false;
    @state() private rowBusy: number | null = null;
    @state() private editing: Item | null = null;
    @state() private term = '';
    @state() private results: LibraryImportCandidate[] = [];
    @state() private searchState: '' | 'loading' | 'done' | 'error' = '';
    @state() private sheetError = '';

    // Items queued since polling began, so progress reads "x of y" for this run.
    private batch = new Set<number>();
    private pollTimer: ReturnType<typeof setTimeout> | undefined;
    private seq = 0;

    connectedCallback() {
        super.connectedCallback();
        void this.load();
        void this.loadProfiles();
    }

    disconnectedCallback() {
        super.disconnectedCallback();
        clearTimeout(this.pollTimer);
        this.seq++;
    }

    private get items(): Item[] { return this.overview?.items ?? []; }

    private async load(silent = false) {
        if (!silent) this.loadError = '';
        try {
            this.track(await API.libraryImport.overview());
        } catch (err) {
            if (!this.overview) this.loadError = errorText(err, 'Could not load the import.');
        }
        this.schedulePoll();
    }

    private async loadProfiles() {
        this.profilesError = false;
        try {
            this.profiles = (await API.get<QualityProfile[] | null>('/admin/quality-profiles')) ?? [];
            this.profileId = defaultProfileId(this.profiles);
            this.profilesError = this.profiles.length === 0;
        } catch {
            this.profilesError = true;
        }
    }

    private track(next: LibraryImportOverview) {
        this.overview = next;
        const queued = next.items.filter(i => i.state === 'queued');
        if (queued.length === 0) this.batch.clear();
        else queued.forEach(i => this.batch.add(i.id));
        const keep = new Set(next.items.filter(i => importable(i) && this.selected.has(i.id)).map(i => i.id));
        if (keep.size !== this.selected.size) this.selected = keep;
    }

    private schedulePoll() {
        clearTimeout(this.pollTimer);
        if (this.isConnected && this.items.some(i => i.state === 'queued')) {
            this.pollTimer = setTimeout(() => void this.load(true), POLL_MS);
        }
    }

    private async scan() {
        if (this.phase) return;
        this.phase = 'scanning';
        this.notice = null;
        this.matchError = '';
        try {
            const next = await API.libraryImport.scan();
            this.rootErrors = next.rootErrors ?? [];
            this.track(next);
        } catch (err) {
            this.phase = '';
            this.notice = { ok: false, text: errorText(err, 'Could not scan your folders.') };
            return;
        }
        await this.match();
    }

    private async match() {
        this.phase = 'matching';
        this.matchError = '';
        let done = 0;
        let remaining = this.items.filter(i => i.state === 'unmatched').length;
        this.progress = { done, total: remaining };
        try {
            while (remaining > 0 && this.isConnected) {
                const step = await API.libraryImport.match();
                done += step.matched;
                remaining = step.remaining;
                this.progress = { done, total: done + remaining };
                if (step.matched === 0) break; // nothing moved: stop rather than spin
            }
        } catch (err) {
            this.matchError = errorText(err, 'Matching stopped. Try again.');
        }
        this.phase = '';
        await this.load(true);
    }

    private replace(next: Item) {
        if (!this.overview) return;
        this.track({ ...this.overview, items: this.items.map(i => (i.id === next.id ? next : i)) });
    }

    private async change(item: Item, change: { tmdbId?: number; skip?: boolean }): Promise<string> {
        this.rowBusy = item.id;
        try {
            this.replace(await API.libraryImport.update(item.id, change));
            return '';
        } catch (err) {
            return errorText(err, 'Could not save that change.');
        } finally {
            this.rowBusy = null;
        }
    }

    private async skip(item: Item, skip: boolean) {
        this.notice = null;
        const error = await this.change(item, { skip });
        if (error) this.notice = { ok: false, text: error };
    }

    private async openMatch(item: Item) {
        this.editing = item;
        this.term = item.match?.title ?? item.name;
        this.results = [];
        this.searchState = '';
        this.sheetError = '';
        await this.updateComplete;
        this.sheet.show();
    }

    private async pick(c: LibraryImportCandidate) {
        if (!this.editing || this.rowBusy) return;
        this.sheetError = await this.change(this.editing, { tmdbId: c.tmdbId });
        if (!this.sheetError) this.sheet.close();
    }

    private async search(e: Event) {
        e.preventDefault();
        const term = this.term.trim();
        const item = this.editing;
        if (term.length < 2 || !item) return;
        const seq = ++this.seq;
        this.searchState = 'loading';
        try {
            const found = item.mediaType === 'movie'
                ? ((await API.get<TmdbMovie[] | null>(`/admin/movie/lookup?term=${encodeURIComponent(term)}`)) ?? []).map(fromMovie)
                : ((await API.shows.lookup(term)) ?? []).map(fromShow);
            if (seq !== this.seq) return;
            this.results = found.slice(0, 10).map(candidate);
            this.searchState = 'done';
        } catch {
            if (seq === this.seq) this.searchState = 'error';
        }
    }

    private setKind(kind: Kind) {
        if (kind === this.kind) return;
        this.kind = kind;
        this.selected = new Set();
    }

    private toggle(item: Item, on: boolean) {
        const next = new Set(this.selected);
        if (on) next.add(item.id); else next.delete(item.id);
        this.selected = next;
    }

    private toggleReady(ready: Item[]) {
        const all = ready.every(i => this.selected.has(i.id));
        const next = new Set(this.selected);
        ready.forEach(i => (all ? next.delete(i.id) : next.add(i.id)));
        this.selected = next;
    }

    private async startImport() {
        const itemIds = this.items.filter(i => i.mediaType === this.kind && importable(i) && this.selected.has(i.id)).map(i => i.id);
        if (!itemIds.length || !this.profileId || this.importing) return;
        this.importing = true;
        this.notice = null;
        const movie = this.kind === 'movie';
        try {
            const { queued } = await API.libraryImport.import({
                itemIds,
                qualityProfileId: this.profileId,
                monitored: movie ? this.monitored : this.mode !== 'none',
                monitoringMode: movie ? 'all' : this.mode,
            });
            this.selected = new Set();
            this.notice = { ok: true, text: `Importing ${plural(queued, 'title')}. Your files stay where they are.` };
            await this.load(true);
        } catch (err) {
            this.notice = { ok: false, text: errorText(err, 'Could not start the import. Nothing was queued.') };
        } finally {
            this.importing = false;
        }
    }

    private thumb(c: LibraryImportCandidate | null, id: number) {
        const src = tmdbImage(c?.posterPath, 'w92');
        return src
            ? html`<img class="thumb" src=${src} alt="" loading="lazy" />`
            : html`<span class="thumb" style="background:${TINTS[(c?.tmdbId ?? id) % TINTS.length]}"></span>`;
    }

    private renderRow(item: Item) {
        const busy = this.rowBusy === item.id;
        const label = item.match ? `${item.match.title}${item.match.year ? ` (${item.match.year})` : ''}` : item.name;
        const badge = item.state === 'unmatched' ? 'Not matched yet' : item.state === 'matched' ? CONFIDENCE[item.confidence ?? 'none'] : '';
        const editable = item.state === 'unmatched' || item.state === 'matched' || item.state === 'failed';
        return html`
            <li class="item">
                <span class="pick">${importable(item)
                    ? html`<input type="checkbox" aria-label=${`Select ${label}`} .checked=${this.selected.has(item.id)}
                        @change=${(e: Event) => this.toggle(item, (e.target as HTMLInputElement).checked)} />`
                    : nothing}</span>
                ${this.thumb(item.match, item.id)}
                <span class="text">
                    ${item.match
                        ? html`<span class="title truncate">${item.match.title} <span class="mono mute">${item.match.year || ''}</span></span>`
                        : html`<span class="title mute">No match</span>`}
                    <span class="small mute truncate" title=${item.path}>${item.name}</span>
                    <span class="meta small mute">
                        ${plural(item.fileCount, 'file')} · ${formatBytes(item.sizeBytes)}
                        ${badge ? html`<span class="badge ${item.state === 'unmatched' ? 'none' : item.confidence ?? 'none'}">${badge}</span>` : nothing}
                    </span>
                    ${item.state === 'failed' && item.reason ? html`<span class="small signal">${item.reason}</span>` : nothing}
                    ${item.state === 'imported' && item.reason ? html`<span class="small mute">${item.reason}</span>` : nothing}
                </span>
                ${editable || item.state === 'skipped' ? html`
                    <span class="actions">
                        ${editable ? html`
                            <button class="btn sm" type="button" ?disabled=${busy} aria-label=${`Change match for ${item.name}`} @click=${() => void this.openMatch(item)}>Change match</button>
                            <button class="btn ghost sm" type="button" ?disabled=${busy} aria-label=${`Skip ${item.name}`} @click=${() => void this.skip(item, true)}>Skip</button>`
                        : html`<button class="btn sm" type="button" ?disabled=${busy} aria-label=${`Restore ${item.name}`} @click=${() => void this.skip(item, false)}>Restore</button>`}
                    </span>` : nothing}
            </li>`;
    }

    private renderGroups(items: Item[]) {
        return GROUPS.map(g => {
            const list = items.filter(g.has);
            if (!list.length) return nothing;
            const head = html`<h2 class="eyebrow" id="g-${g.key}">${g.label} <span class="mono">${list.length}</span></h2>`;
            const rows = html`<ul aria-labelledby="g-${g.key}">${list.map(i => this.renderRow(i))}</ul>`;
            if (g.collapsed) return html`<details class="group"><summary>${head}</summary>${rows}</details>`;
            const ready = g.key === 'ready' ? list.filter(importable) : [];
            const all = ready.length > 0 && ready.every(i => this.selected.has(i.id));
            return html`<section class="group">
                <div class="group-head">
                    ${head}
                    ${ready.length ? html`<button class="btn ghost sm" type="button" @click=${() => this.toggleReady(ready)}>${all ? 'Clear selection' : 'Select all ready'}</button>` : nothing}
                </div>
                ${g.hint ? html`<p class="small mute">${g.hint}</p>` : nothing}
                ${rows}
            </section>`;
        });
    }

    private renderStatus() {
        const unmatched = this.items.filter(i => i.state === 'unmatched').length;
        const queued = this.items.filter(i => i.state === 'queued').length;
        const total = this.batch.size;
        return html`
            <div class="status" role="status" aria-live="polite">
                ${this.phase === 'scanning' ? html`<p>Scanning your folders</p>` : nothing}
                ${this.phase === 'matching' ? html`<p>Matching ${this.progress.done} of ${this.progress.total}</p>
                    <span class="meter" aria-hidden="true"><i style="width:${this.progress.total ? (100 * this.progress.done) / this.progress.total : 0}%"></i></span>` : nothing}
                ${queued > 0 && total > 0 ? html`<p>Importing ${total - queued} of ${total}</p>
                    <span class="meter" aria-hidden="true"><i style="width:${(100 * (total - queued)) / total}%"></i></span>` : nothing}
                ${this.notice ? html`<p class="notice ${this.notice.ok ? '' : 'signal'}">${this.notice.text}</p>` : nothing}
            </div>
            ${this.matchError ? html`<div class="notice signal row-note" role="alert">
                <span>${this.matchError}</span>
                <button class="btn sm" type="button" ?disabled=${!!this.phase} @click=${() => void this.match()}>Try again</button>
            </div>` : unmatched > 0 && !this.phase ? html`<div class="notice row-note">
                <span>${plural(unmatched, 'folder')} not matched yet.</span>
                <button class="btn sm" type="button" @click=${() => void this.match()}>Match now</button>
            </div>` : nothing}
            ${this.rootErrors.map(e => html`<p class="notice signal" role="alert">Could not read <span class="mono">${e.path}</span>: ${e.message}</p>`)}`;
    }

    private renderBulk(count: number) {
        if (count === 0) return nothing;
        const ready = !this.profilesError && this.profileId > 0;
        return html`
            <div class="bulk" role="group" aria-label="Import selected">
                ${this.profilesError
                    ? html`<p class="small mute">Could not load quality options.
                        <button class="btn ghost sm" type="button" @click=${() => void this.loadProfiles()}>Retry</button></p>`
                    : html`<select class="field" aria-label="Quality profile" @change=${(e: Event) => { this.profileId = Number((e.target as HTMLSelectElement).value); }}>
                        ${this.profiles.map(p => html`<option value=${p.id} ?selected=${p.id === this.profileId}>${qualityLabel(p.name)}</option>`)}
                    </select>`}
                ${this.kind === 'movie'
                    ? html`<label class="check"><input type="checkbox" .checked=${this.monitored}
                        @change=${(e: Event) => { this.monitored = (e.target as HTMLInputElement).checked; }} />Monitored</label>`
                    : html`<select class="field" aria-label="Monitor episodes" @change=${(e: Event) => { this.mode = (e.target as HTMLSelectElement).value as LibraryImportMonitoring; }}>
                        ${MODES.map(m => html`<option value=${m.key} ?selected=${m.key === this.mode}>${m.label}</option>`)}
                    </select>`}
                <button class="btn primary" type="button" ?disabled=${!ready || this.importing} @click=${() => void this.startImport()}>
                    ${this.importing ? 'Starting…' : `Import ${count}`}
                </button>
            </div>`;
    }

    private renderChoices(list: LibraryImportCandidate[]) {
        return html`<ul class="choices">${list.map(c => html`<li>
            <button class="choice" type="button" ?disabled=${this.rowBusy !== null} aria-label=${`Match to ${c.title}${c.year ? ` (${c.year})` : ''}`} @click=${() => void this.pick(c)}>
                ${this.thumb(c, c.tmdbId)}
                <span class="text"><span class="title truncate">${c.title}</span><span class="small mute">${c.year || ''}</span></span>
                ${this.editing?.match?.tmdbId === c.tmdbId ? html`<ds-icon name="check"></ds-icon>` : nothing}
            </button></li>`)}</ul>`;
    }

    private renderSheet() {
        const item = this.editing;
        const noun = item?.mediaType === 'show' ? 'show' : 'movie';
        return html`<ds-sheet heading="Change match" @close=${() => { this.editing = null; this.seq++; }}>
            ${item ? html`
                <p class="small mute truncate">${item.name}</p>
                ${item.alternatives.length ? html`<p class="eyebrow sub">Other likely titles</p>${this.renderChoices(item.alternatives)}` : nothing}
                <form class="find" @submit=${this.search}>
                    <input class="field" type="search" autocomplete="off" aria-label=${`Search TMDb for a ${noun}`} placeholder=${`Search for a ${noun}`}
                        .value=${this.term} @input=${(e: Event) => { this.term = (e.target as HTMLInputElement).value; }} />
                    <button class="btn" type="submit" ?disabled=${this.searchState === 'loading'}>Search</button>
                </form>
                ${this.searchState === 'loading' ? html`<ds-state kind="loading" heading="Searching"></ds-state>` : nothing}
                ${this.searchState === 'error' ? html`<ds-state kind="error" heading="Search failed" message="ArrGo could not reach TMDb. Try again."></ds-state>` : nothing}
                ${this.searchState === 'done' && !this.results.length ? html`<ds-state kind="empty" heading="No results" message="Try fewer words, or the original title."></ds-state>` : nothing}
                ${this.searchState === 'done' ? this.renderChoices(this.results) : nothing}
                ${this.sheetError ? html`<p class="notice signal" role="alert">${this.sheetError}</p>` : nothing}` : nothing}
        </ds-sheet>`;
    }

    private renderBody() {
        if (this.loadError) {
            return html`<ds-state kind="error" heading="Could not load the import" message=${this.loadError}>
                <button class="btn" type="button" @click=${() => void this.load()}>Try again</button>
            </ds-state>`;
        }
        const o = this.overview;
        if (!o) return html`<ds-state kind="loading" heading="Loading"></ds-state>`;
        const roots = [...o.roots.movies.map(p => ['Movies', p]), ...o.roots.shows.map(p => ['TV', p])];
        if (o.items.length === 0) {
            if (!roots.length) {
                return html`<ds-state kind="empty" heading="No media folders yet" message="Set your movies and TV folders in Settings, then come back to scan them.">
                    <a class="btn primary" href=${routes.settings('media')}>Open Settings</a>
                </ds-state>`;
            }
            return html`
                <ds-state kind="empty" heading="Scan your library" message="ArrGo reads these folders and matches each title on TMDb. Nothing is moved or changed.">
                    <button class="btn primary" type="button" ?disabled=${!!this.phase} @click=${() => void this.scan()}>${this.phase ? 'Scanning…' : 'Scan'}</button>
                </ds-state>
                <dl class="roots">${roots.map(([k, p]) => html`<dt class="eyebrow">${k}</dt><dd class="mono">${p}</dd>`)}</dl>`;
        }
        const mine = o.items.filter(i => i.mediaType === this.kind);
        const count = mine.filter(i => importable(i) && this.selected.has(i.id)).length;
        if (!mine.length) {
            return html`<ds-state kind="empty" heading=${`No ${this.kind === 'movie' ? 'movies' : 'shows'} found`} message="The last scan found none in these folders."></ds-state>`;
        }
        return html`<div class="groups">${this.renderGroups(mine)}</div>${this.renderBulk(count)}`;
    }

    render() {
        const o = this.overview;
        const count = (k: Kind) => this.items.filter(i => i.mediaType === k).length;
        return html`
            <header class="head">
                <a class="btn ghost sm back" href=${routes.library()}><ds-icon name="back"></ds-icon>Library</a>
                <div class="title-row">
                    <h1 class="display">Import</h1>
                    ${o?.items.length ? html`<button class="btn sm" type="button" ?disabled=${!!this.phase} @click=${() => void this.scan()}>
                        <ds-icon name="refresh"></ds-icon>${this.phase === 'scanning' ? 'Scanning…' : 'Scan again'}</button>` : nothing}
                </div>
                <p class="mute">Bring titles already on disk into ArrGo. Files stay where they are.</p>
            </header>
            ${o?.items.length ? html`<div class="tabs" role="tablist" aria-label="Media type">
                ${(['movie', 'show'] as Kind[]).map(k => html`<button class="tab" type="button" role="tab" aria-selected=${this.kind === k ? 'true' : 'false'}
                    @click=${() => this.setKind(k)}>${k === 'movie' ? 'Movies' : 'Shows'} <span class="count">${count(k)}</span></button>`)}
            </div>` : nothing}
            ${this.renderStatus()}
            <div class="body" aria-busy=${!o && !this.loadError ? 'true' : 'false'}>${this.renderBody()}</div>
            ${this.renderSheet()}
        `;
    }

    static styles = [base, css`
        :host { padding: 24px 16px calc(88px + env(safe-area-inset-bottom)); }
        .head { display: flex; flex-direction: column; gap: 8px; margin-bottom: 12px; }
        .back { align-self: flex-start; margin-left: -14px; }
        .title-row { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
        .status { display: flex; flex-direction: column; gap: 8px; margin-top: 12px; }
        .status:empty { display: none; }
        .row-note { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 8px; margin-top: 12px; }
        .notice + .notice { margin-top: 8px; }
        .body { margin-top: 16px; }
        ds-state { margin: 0 -16px; }
        .roots { display: grid; grid-template-columns: auto minmax(0, 1fr); gap: 6px 12px; align-items: baseline; }
        .roots dd { overflow-wrap: anywhere; }
        .groups { display: flex; flex-direction: column; gap: 28px; }
        .group-head { display: flex; align-items: center; justify-content: space-between; gap: 12px; min-height: 44px; }
        details.group summary { display: flex; align-items: center; min-height: 44px; cursor: pointer; }
        .item { display: grid; grid-template-columns: 44px 40px minmax(0, 1fr); align-items: center; gap: 6px 12px; padding: 10px 0; border-bottom: 1px solid var(--line); }
        .pick { display: flex; align-items: center; justify-content: center; width: 44px; height: 44px; }
        .pick input { width: 20px; height: 20px; margin: 0; accent-color: var(--ink); }
        .thumb { display: block; width: 40px; aspect-ratio: 2 / 3; border-radius: 4px; object-fit: cover; background: var(--wash); }
        .text { min-width: 0; display: flex; flex-direction: column; gap: 2px; }
        .meta { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; }
        .badge { display: inline-flex; align-items: center; padding: 1px 8px; border: 1px solid var(--line-2); border-radius: var(--pill); font-family: var(--mono); font-size: 0.6875rem; text-transform: uppercase; letter-spacing: 0.04em; }
        .badge.high { color: var(--ok); }
        .badge.medium { color: var(--ink-2); }
        .badge.low, .badge.none { color: var(--signal); border-color: currentColor; }
        .actions { grid-column: 2 / -1; display: flex; flex-wrap: wrap; gap: 8px; }
        .bulk { position: sticky; bottom: calc(76px + env(safe-area-inset-bottom)); z-index: 10; display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-top: 16px; padding: 12px; border: 1px solid var(--line-2); border-radius: var(--card); background: var(--raised); }
        .bulk .field { flex: 1 1 140px; width: auto; min-width: 0; min-height: 44px; }
        .bulk .btn.primary { flex: 1 1 100%; }
        .sub { margin-top: 12px; }
        .choices { display: flex; flex-direction: column; margin-top: 4px; }
        .choice { display: flex; align-items: center; gap: 12px; width: 100%; min-height: 64px; padding: 8px; border: 0; border-bottom: 1px solid var(--line); background: none; text-align: left; cursor: pointer; }
        .choice:hover:not(:disabled) { background: var(--wash); }
        .find { display: flex; gap: 8px; margin-top: 16px; }
        .find .field { flex: 1; min-width: 0; }
        @media (min-width: 720px) {
            .item { grid-template-columns: 44px 40px minmax(0, 1fr) auto; }
            .actions { grid-column: auto; justify-content: flex-end; }
        }
        @media (min-width: 900px) {
            :host { padding: 28px 40px 48px; }
            ds-state { margin: 0; }
            .bulk { bottom: 16px; }
            .bulk .btn.primary { flex: none; }
        }
    `];
}
