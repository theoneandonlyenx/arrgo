import { LitElement, html, css, nothing } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { API } from '../services/api';
import type { DownloadRow, Movie, Show } from '../types';
import { base } from '../ds/base';
import '../ds/icon';
import '../ds/state';
import '../ds/search-pill';
import { loadDownloads } from '../data/downloads';
import { routes } from '../data/routes';
import { countOf, tilesOf, visibleTiles, type Filter, type Kind, type Sort, type Tile } from './library/model';

type Item = Movie | Show;
type Live = 'connecting' | 'live' | 'reconnecting';

const FILTERS: Array<{ key: Filter; label: string }> = [
    { key: 'all', label: 'All' },
    { key: 'needs', label: 'Needs you' },
    { key: 'downloading', label: 'Downloading' },
    { key: 'wanted', label: 'Wanted' },
];
const SORTS: Array<{ key: Sort; label: string }> = [
    { key: 'title', label: 'Title' },
    { key: 'year', label: 'Year' },
    { key: 'added', label: 'Recently added' },
];
const RECONNECT_MS = 5000;
const DOWNLOADS_REFRESH_MS = 1500;
const TINTS = 4;

@customElement('catalog-view')
export class LibraryView extends LitElement {
    @property({ type: String }) kind: Kind = 'movies';

    @state() private items: Item[] = [];
    @state() private downloads: DownloadRow[] = [];
    @state() private loading = true;
    @state() private refreshing = false;
    @state() private error = '';
    @state() private staleNote = false;
    @state() private live: Live = 'connecting';
    @state() private query = '';
    @state() private filter: Filter = 'all';
    @state() private sort: Sort = 'title';
    @state() private brokenPosters = new Set<number>();

    private socket: WebSocket | null = null;
    private reconnectTimer: ReturnType<typeof setTimeout> | undefined;
    private downloadsTimer: ReturnType<typeof setTimeout> | undefined;
    private generation = 0;

    connectedCallback() {
        super.connectedCallback();
        this.connect();
    }

    disconnectedCallback() {
        super.disconnectedCallback();
        clearTimeout(this.reconnectTimer);
        clearTimeout(this.downloadsTimer);
        const socket = this.socket;
        this.socket = null;
        if (socket) { socket.onclose = null; socket.close(); }
    }

    updated(changed: Map<string, unknown>) {
        if (!changed.has('kind')) return;
        this.items = [];
        this.query = '';
        this.filter = 'all';
        this.brokenPosters = new Set();
        void this.load();
    }

    // Silent loads (live reconnects, websocket nudges) swap the data in without showing progress.
    private async load(silent = false) {
        const gen = ++this.generation;
        const kind = this.kind;
        if (!silent) { this.loading = this.items.length === 0; this.refreshing = true; this.error = ''; }
        try {
            const [items, downloads] = await Promise.all([
                kind === 'movies' ? API.get<Movie[]>('/admin/movie') : API.shows.list(),
                loadDownloads().catch(() => this.downloads),
            ]);
            if (gen !== this.generation) return;
            this.items = items ?? [];
            this.downloads = downloads;
            this.staleNote = false;
        } catch (err) {
            if (gen !== this.generation) return;
            console.error(err);
            if (this.items.length === 0 && !silent) this.error = `Could not load your ${kind}.`;
            else if (!silent) this.staleNote = true;
        } finally {
            if (gen === this.generation) { this.loading = false; this.refreshing = false; }
        }
    }

    private connect() {
        const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
        const socket = new WebSocket(`${protocol}//${window.location.host}/api/admin/ws`);
        this.socket = socket;
        socket.onopen = () => {
            // After a gap, anything may have changed: pick it all up again.
            const wasDown = this.live === 'reconnecting';
            this.live = 'live';
            if (wasDown) void this.load(true);
        };
        socket.onmessage = event => {
            try { this.onMessage(JSON.parse(String(event.data))); } catch (err) { console.error('Bad library message', err); }
        };
        socket.onclose = () => {
            if (this.socket !== socket) return;
            this.live = 'reconnecting';
            this.reconnectTimer = setTimeout(() => { if (this.isConnected) this.connect(); }, RECONNECT_MS);
        };
    }

    private onMessage(message: { type?: string; payload?: any }) {
        const type = message.type ?? '';
        const mine = this.kind === 'movies' ? 'Movie' : 'Show';
        if (type.startsWith(mine)) {
            if (type.endsWith('Deleted')) this.items = this.items.filter(i => i.id !== message.payload?.id);
            else if (this.kind === 'movies' && message.payload?.id !== undefined) {
                const next = message.payload as Movie;
                this.items = this.items.some(i => i.id === next.id) ? this.items.map(i => (i.id === next.id ? next : i)) : [...this.items, next];
            } else void this.load(true);
        }
        // Progress and "needs you" come from the download rows; debounce their refresh.
        clearTimeout(this.downloadsTimer);
        this.downloadsTimer = setTimeout(() => {
            loadDownloads().then(rows => { this.downloads = rows; }).catch(() => undefined);
        }, DOWNLOADS_REFRESH_MS);
    }

    private openAdd() { window.dispatchEvent(new CustomEvent('open-add')); }

    private clearFilters() { this.query = ''; this.filter = 'all'; }

    private renderTile(tile: Tile) {
        const showImage = tile.poster && !this.brokenPosters.has(tile.id);
        return html`
            <li>
                <a class="tile" href=${tile.href}>
                    ${showImage
                        ? html`<img class="poster" src=${tile.poster!} alt=${tile.title} loading="lazy"
                            @error=${() => { this.brokenPosters = new Set(this.brokenPosters).add(tile.id); }} />`
                        : html`<span class="poster flat t${tile.id % TINTS}">
                            <span class="year mono">${tile.year ?? ''}</span>
                            <span class="name">${tile.title}</span>
                        </span>`}
                    ${tile.state === 'downloading' && tile.progress > 0 ? html`<span class="meter" aria-hidden="true"><i style="width:${tile.progress}%"></i></span>` : nothing}
                    <span class="status ${tile.state}">${tile.label}</span>
                    ${tile.sub ? html`<span class="sub">${tile.sub}</span>` : nothing}
                </a>
            </li>
        `;
    }

    private renderBody(tiles: Tile[]) {
        if (this.loading) return html`<ds-state kind="loading" heading="Loading your ${this.kind}"></ds-state>`;
        if (this.error) {
            return html`<ds-state kind="error" heading=${this.error} message="Check that ArrGo is reachable, then try again.">
                <button class="btn" type="button" @click=${() => void this.load()}>Try again</button>
            </ds-state>`;
        }
        if (this.items.length === 0) {
            return html`<ds-state kind="empty" heading="No ${this.kind} yet" message="Search for a title and ArrGo will find it for you.">
                <button class="btn primary" type="button" @click=${this.openAdd}>Add a title</button>
            </ds-state>`;
        }
        const shown = visibleTiles(tiles, { query: this.query, filter: this.filter, sort: this.sort });
        if (shown.length === 0) {
            return html`<ds-state kind="empty" heading="Nothing matches" message="No ${this.kind} fit this search and filter.">
                <button class="btn" type="button" @click=${this.clearFilters}>Clear filters</button>
            </ds-state>`;
        }
        return html`<ul class="grid" aria-label=${`${this.kind}, ${shown.length} shown`}>${shown.map(t => this.renderTile(t))}</ul>`;
    }

    render() {
        const tiles = tilesOf(this.kind, this.items, this.downloads);
        const needs = countOf(tiles, 'needs');
        return html`
            <header class="head">
                <h1 class="display">Library</h1>
                <div class="head-actions">
                    <a class="btn sm" href=${routes.libraryImport}>Import</a>
                    <search-pill desktop-only></search-pill>
                </div>
            </header>

            <div class="bar">
                <nav class="tabs" aria-label="Library kind">
                    <a class="tab" href=${routes.library('movies')} aria-current=${this.kind === 'movies' ? 'page' : nothing}>Movies</a>
                    <a class="tab" href=${routes.library('shows')} aria-current=${this.kind === 'shows' ? 'page' : nothing}>Shows</a>
                </nav>
            </div>

            ${this.live === 'reconnecting'
                ? html`<p class="live eyebrow" role="status"><span class="dot mute"></span>Reconnecting. Showing the last known library.</p>`
                : nothing}
            ${this.staleNote
                ? html`<p class="notice" role="alert">Could not refresh just now. Showing what we had.</p>`
                : nothing}

            <div class="controls">
                <div class="chips" role="group" aria-label="Filter">
                    ${FILTERS.map(f => html`
                        <button type="button" class="chip ${f.key === 'needs' ? 'signal' : ''}" aria-pressed=${this.filter === f.key ? 'true' : 'false'}
                            @click=${() => { this.filter = f.key; }}>
                            ${f.key === 'needs' && needs > 0 ? html`<span class="dot signal"></span>` : nothing}${f.label}${f.key === 'needs' && needs > 0 ? html` <span class="mono">${needs}</span>` : nothing}
                        </button>`)}
                </div>
                <div class="tools">
                    <input class="field" type="search" placeholder="Filter by title" aria-label="Filter ${this.kind} by title"
                        .value=${this.query} @input=${(e: Event) => { this.query = (e.target as HTMLInputElement).value; }} />
                    <select class="field sort" aria-label="Sort" .value=${this.sort} @change=${(e: Event) => { this.sort = (e.target as HTMLSelectElement).value as Sort; }}>
                        ${SORTS.map(s => html`<option value=${s.key} ?selected=${this.sort === s.key}>${s.label}</option>`)}
                    </select>
                    <button type="button" class="btn ghost round" aria-label="Refresh library" ?disabled=${this.refreshing} aria-busy=${this.refreshing ? 'true' : 'false'}
                        @click=${() => void this.load()}><ds-icon name="refresh"></ds-icon></button>
                </div>
            </div>

            <div class="body" aria-busy=${this.loading ? 'true' : 'false'}>${this.renderBody(tiles)}</div>
        `;
    }

    static styles = [base, css`
        :host { padding: 24px 16px calc(88px + env(safe-area-inset-bottom)); }
        .head { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
        .head-actions { display: flex; align-items: center; gap: 8px; }
        .bar { display: flex; align-items: center; justify-content: space-between; gap: 16px; margin-top: 8px; border-bottom: 1px solid var(--line); }
        .bar .tabs { border-bottom: 0; }
        .live { display: flex; align-items: center; gap: 8px; margin-top: 12px; }
        .notice { margin-top: 12px; }
        .controls { display: flex; flex-direction: column; gap: 10px; margin-top: 12px; }
        .chips { display: flex; gap: 8px; overflow-x: auto; scrollbar-width: none; margin: 0 -16px; padding: 0 16px; }
        .chip { min-height: 44px; flex: none; }
        .tools { display: flex; align-items: center; gap: 8px; }
        .tools .field { min-height: 44px; flex: 1 1 120px; min-width: 0; }
        .tools .sort { flex: 0 0 auto; width: auto; max-width: 150px; }
        .btn.round { flex: none; }
        .body { margin-top: 16px; }
        ds-state { margin: 0 -16px; }
        .grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 24px 14px; }
        .tile { display: block; border-radius: var(--tile); }
        .poster { display: block; width: 100%; aspect-ratio: 2 / 3; border-radius: var(--tile); background: var(--wash); object-fit: cover; }
        .tile:hover .poster { outline: 2px solid var(--ink); outline-offset: 0; }
        .poster.flat { display: flex; flex-direction: column; justify-content: space-between; padding: 12px; }
        .t0 { background: var(--tint-0); } .t1 { background: var(--tint-1); } .t2 { background: var(--tint-2); } .t3 { background: var(--tint-3); }
        .year { color: var(--ink-2); font-size: 0.6875rem; }
        .name { font-size: 1.375rem; line-height: 1.05; font-weight: 600; letter-spacing: -0.03em; overflow-wrap: anywhere; display: -webkit-box; -webkit-line-clamp: 5; -webkit-box-orient: vertical; overflow: hidden; }
        .meter { margin-top: 8px; }
        .status { display: block; margin-top: 8px; font-size: 0.9375rem; font-weight: 500; }
        .status.needs { color: var(--signal); }
        .status.wanted, .status.upcoming, .status.preparing { color: var(--mute); }
        .sub { display: block; font-size: 0.8125rem; color: var(--mute); overflow-wrap: anywhere; }
        @media (min-width: 900px) {
            :host { padding: 28px 40px 48px; }
            .controls { flex-direction: row; align-items: center; justify-content: space-between; gap: 16px; }
            .chips { margin: 0; padding: 0; }
            .chip { min-height: 36px; }
            .tools .field { min-height: 40px; flex: 0 1 220px; }
            .grid { grid-template-columns: repeat(auto-fill, minmax(150px, 1fr)); gap: 24px 20px; }
            .name { font-size: 1.25rem; }
            .status { font-size: 0.875rem; }
            ds-state { margin: 0; }
        }
    `];
}
