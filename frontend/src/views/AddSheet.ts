import { LitElement, html, css, nothing } from 'lit';
import { customElement, query, state } from 'lit/decorators.js';
import { API } from '../services/api';
import type { Movie, QualityProfile, RootFolder, Show } from '../types';
import { base } from '../ds/base';
import '../ds/icon';
import '../ds/state';
import { tmdbImage } from './library/model';
import { addBody, defaultProfileId, fromMovie, fromShow, keyOf, libraryKeys, mergeResults, qualityLabel, type Result, type TmdbMovie } from './library/add';

type Phase = 'idle' | 'loading' | 'done' | 'error';

const DEBOUNCE_MS = 300;
const TINTS = [0, 1, 2, 3].map(n => `var(--tint-${n})`);

// Opened by `open()` or a window `open-add` event.
@customElement('add-sheet')
export class AddSheet extends LitElement {
    @query('dialog') private dialog!: HTMLDialogElement;
    @query('input.search') private input!: HTMLInputElement;

    @state() private term = '';
    @state() private phase: Phase = 'idle';
    @state() private results: Result[] = [];
    @state() private partial = '';
    @state() private profiles: QualityProfile[] = [];
    @state() private profilesState: 'loading' | 'ready' | 'error' = 'loading';
    @state() private inLibrary = new Map<string, string>();
    @state() private openKey: string | null = null;
    @state() private profileId = 0;
    @state() private adding: string | null = null;
    @state() private errors: Record<string, string> = {};
    @state() private added: Record<string, string> = {};

    private timer: ReturnType<typeof setTimeout> | undefined;
    private seq = 0;
    @state() private roots: { movie: RootFolder[]; show: RootFolder[] } = { movie: [], show: [] };
    @state() private chosenRoot = { movie: '', show: '' };
    private readonly onOpenAdd = () => this.open();

    connectedCallback() {
        super.connectedCallback();
        window.addEventListener('open-add', this.onOpenAdd);
    }

    disconnectedCallback() {
        super.disconnectedCallback();
        window.removeEventListener('open-add', this.onOpenAdd);
        clearTimeout(this.timer);
    }

    open() {
        const d = this.dialog;
        if (!d) { void this.updateComplete.then(() => this.open()); return; }
        if (!d.open) {
            this.reset();
            if (typeof d.showModal === 'function') d.showModal(); else d.setAttribute('open', '');
            void this.loadContext();
        }
        void this.updateComplete.then(() => this.input?.focus());
    }

    close() {
        clearTimeout(this.timer);
        this.seq++;
        const d = this.dialog;
        if (typeof d.close === 'function') d.close(); else d.removeAttribute('open');
    }

    private reset() {
        clearTimeout(this.timer);
        this.seq++;
        this.term = '';
        this.phase = 'idle';
        this.results = [];
        this.partial = '';
        this.openKey = null;
        this.errors = {};
        this.added = {};
        this.adding = null;
    }

    // None of these block searching; missing pieces degrade the add step instead.
    private async loadContext() {
        this.profilesState = 'loading';
        const [profiles, movies, shows, media] = await Promise.allSettled([
            API.get<QualityProfile[]>('/admin/quality-profiles'),
            API.get<Movie[]>('/admin/movie'),
            API.shows.list(),
            API.layout.rootFolders(),
        ]);
        if (profiles.status === 'fulfilled' && profiles.value?.length) {
            this.profiles = profiles.value;
            this.profileId = defaultProfileId(profiles.value);
            this.profilesState = 'ready';
        } else this.profilesState = 'error';
        this.inLibrary = libraryKeys(
            movies.status === 'fulfilled' ? movies.value ?? [] : [],
            shows.status === 'fulfilled' ? shows.value ?? [] : [],
        );
        if (media.status === 'fulfilled' && media.value) {
            const of = (type: 'movie' | 'show') => media.value.filter(r => r.mediaType === type);
            this.roots = { movie: of('movie'), show: of('show') };
            const first = (list: RootFolder[]) => (list.find(r => r.isDefault) ?? list[0])?.path ?? '';
            this.chosenRoot = { movie: first(this.roots.movie), show: first(this.roots.show) };
        }
    }

    private onInput(e: Event) {
        this.term = (e.target as HTMLInputElement).value;
        clearTimeout(this.timer);
        if (this.term.trim().length < 2) { this.seq++; this.phase = 'idle'; this.results = []; this.partial = ''; return; }
        this.timer = setTimeout(() => void this.search(), DEBOUNCE_MS);
    }

    private onKey(e: KeyboardEvent) {
        if (e.key !== 'Enter' || this.term.trim().length < 2) return;
        clearTimeout(this.timer);
        void this.search();
    }

    async search() {
        const term = this.term.trim();
        if (term.length < 2) return;
        const seq = ++this.seq;
        this.phase = 'loading';
        const q = encodeURIComponent(term);
        const [movies, shows] = await Promise.allSettled([
            API.get<TmdbMovie[]>(`/admin/movie/lookup?term=${q}`),
            API.shows.lookup(term),
        ]);
        if (seq !== this.seq) return; // a newer search owns the list
        if (movies.status === 'rejected' && shows.status === 'rejected') { this.phase = 'error'; this.results = []; return; }
        this.partial = movies.status === 'rejected' ? 'Movie results are unavailable right now.' : shows.status === 'rejected' ? 'Show results are unavailable right now.' : '';
        this.results = mergeResults(
            movies.status === 'fulfilled' ? (movies.value ?? []).map(fromMovie) : [],
            shows.status === 'fulfilled' ? (shows.value ?? []).map(fromShow) : [],
        );
        this.openKey = null;
        this.phase = 'done';
    }

    private toggle(r: Result) {
        const key = keyOf(r);
        this.openKey = this.openKey === key ? null : key;
    }

    private async add(r: Result) {
        const key = keyOf(r);
        if (this.adding || this.added[key] || this.inLibrary.has(key) || !this.profileId) return;
        this.adding = key;
        this.errors = { ...this.errors, [key]: '' };
        try {
            const body = addBody(r, this.profileId, this.chosenRoot[r.kind]);
            const saved = r.kind === 'movie'
                ? await API.post<Movie>('/admin/movie', body)
                : await API.post<Show>('/admin/shows', body);
            const href = r.kind === 'movie' ? `#movie/${saved.id}` : `#show/${saved.id}`;
            this.added = { ...this.added, [key]: href };
            this.inLibrary = new Map(this.inLibrary).set(key, href);
        } catch (err) {
            console.error(err);
            this.errors = { ...this.errors, [key]: 'Could not add this title. Nothing was added, so you can try again.' };
        } finally {
            this.adding = null;
        }
    }

    private poster(r: Result) {
        const src = tmdbImage(r.poster, 'w92');
        return src
            ? html`<img class="thumb" src=${src} alt="" loading="lazy" />`
            : html`<span class="thumb flat" style="background:${TINTS[r.tmdbId % TINTS.length]}"></span>`;
    }

    private renderQuality(r: Result) {
        if (this.profilesState === 'loading') return html`<p class="small mute">Loading quality options</p>`;
        if (this.profilesState === 'error') {
            return html`<p class="small mute">Could not load quality options.
                <button class="btn ghost sm" type="button" @click=${() => void this.loadContext()}>Retry</button></p>`;
        }
        return html`
            <span class="label" id="q-${keyOf(r)}">Quality</span>
            <div class="seg" role="radiogroup" aria-labelledby="q-${keyOf(r)}">
                ${this.profiles.map(p => html`
                    <button type="button" role="radio" aria-checked=${this.profileId === p.id ? 'true' : 'false'}
                        @click=${() => { this.profileId = p.id; }}>${qualityLabel(p.name)}</button>`)}
            </div>`;
    }

    private renderRootPicker(r: Result) {
        const list = this.roots[r.kind];
        if (list.length < 2) return nothing;
        return html`<label class="label">Root folder
            <select class="root" .value=${this.chosenRoot[r.kind]} @change=${(e: Event) => { this.chosenRoot = { ...this.chosenRoot, [r.kind]: (e.target as HTMLSelectElement).value }; }}>
                ${list.map(f => html`<option value=${f.path} ?selected=${f.path === this.chosenRoot[r.kind]}>${f.path}</option>`)}
            </select></label>`;
    }

    private renderForm(r: Result) {
        const key = keyOf(r);
        const href = this.added[key];
        if (href) {
            return html`<div class="form" role="status">
                <p class="ok"><ds-icon name="check"></ds-icon> Added. ArrGo is searching now and tells you if it needs you.</p>
                <a class="btn block" href=${href} @click=${() => this.close()}>Open ${r.title}</a>
            </div>`;
        }
        const busy = this.adding === key;
        return html`<div class="form">
            ${r.overview ? html`<p class="overview small">${r.overview}</p>` : nothing}
            ${this.renderQuality(r)}
            ${this.renderRootPicker(r)}
            <button class="btn primary block" type="button" ?disabled=${!!this.adding || this.profilesState !== 'ready'} @click=${() => void this.add(r)}>
                ${busy ? 'Adding' : 'Add and search'}
            </button>
            <p class="small mute center">ArrGo searches now and tells you if it needs you.</p>
            ${this.errors[key] ? html`<p class="notice signal" role="alert">${this.errors[key]}</p>` : nothing}
        </div>`;
    }

    private renderRow(r: Result) {
        const key = keyOf(r);
        const href = this.inLibrary.get(key);
        const expanded = this.openKey === key;
        return html`
            <li class="result">
                <div class="line">
                    ${this.poster(r)}
                    <span class="text">
                        <span class="title truncate">${r.title}</span>
                        <span class="small mute">${[r.year, r.kind === 'movie' ? 'Movie' : 'Show'].filter(Boolean).join(' · ')}</span>
                    </span>
                    ${href
                        ? html`<a class="pill in" href=${href} aria-label=${`${r.title}, in library. Open`} @click=${() => this.close()}>In library</a>`
                        : html`<button class="pill" type="button" aria-expanded=${expanded ? 'true' : 'false'} aria-label=${`Add ${r.title}`} @click=${() => this.toggle(r)}>Add</button>`}
                </div>
                ${expanded || this.added[key] ? this.renderForm(r) : nothing}
            </li>`;
    }

    private renderResults() {
        const t = this.term.trim();
        if (this.phase === 'idle') {
            return html`<ds-state kind="empty" heading="Search for a title" message="Movies and shows. Type at least two letters."></ds-state>`;
        }
        if (this.phase === 'error') {
            return html`<ds-state kind="error" heading="Search failed" message="ArrGo could not reach the title database.">
                <button class="btn" type="button" @click=${() => void this.search()}>Try again</button>
            </ds-state>`;
        }
        if (this.phase === 'loading' && this.results.length === 0) return html`<ds-state kind="loading" heading="Searching for ${t}"></ds-state>`;
        if (this.results.length === 0) {
            return html`<ds-state kind="empty" heading="No results for ${t}" message="Check the spelling, or try fewer words."></ds-state>`;
        }
        return html`
            <p class="eyebrow count" aria-live="polite">${this.phase === 'loading' ? 'Searching' : `${this.results.length} result${this.results.length === 1 ? '' : 's'}`}</p>
            ${this.partial ? html`<p class="notice small">${this.partial}</p>` : nothing}
            <ul class="list">${this.results.map(r => this.renderRow(r))}</ul>`;
    }

    render() {
        return html`
            <dialog aria-label="Search and add a title" @click=${(e: MouseEvent) => { if (e.target === this.dialog) this.close(); }}
                @cancel=${(e: Event) => { e.preventDefault(); this.close(); }}>
                <header>
                    <label class="box">
                        <ds-icon name="search"></ds-icon>
                        <input class="search" type="search" autocomplete="off" autocapitalize="off" spellcheck="false" placeholder="Search movies and shows"
                            aria-label="Search titles to add" .value=${this.term} @input=${this.onInput} @keydown=${this.onKey} />
                    </label>
                    <button class="btn ghost" type="button" @click=${() => this.close()}>Cancel</button>
                </header>
                <main aria-busy=${this.phase === 'loading' ? 'true' : 'false'}>${this.renderResults()}</main>
            </dialog>`;
    }

    static styles = [base, css`
        :host { display: contents; }
        dialog { position: fixed; inset: 0; width: 100%; max-width: none; height: 100dvh; max-height: none; margin: 0; padding: 0; border: 0; background: var(--paper); color: var(--ink); font-family: var(--font); overflow: hidden; }
        dialog[open] { display: flex; flex-direction: column; }
        dialog::backdrop { background: rgba(22, 21, 15, 0.45); }
        header { flex: none; display: flex; align-items: center; gap: 4px; padding: 16px 8px 0 16px; }
        .box { flex: 1; min-width: 0; display: flex; align-items: center; gap: 10px; height: 48px; padding: 0 16px; border: 2px solid var(--ink); border-radius: var(--pill); background: var(--raised); }
        .search { flex: 1; min-width: 0; border: 0; outline: 0; background: transparent; font: inherit; font-size: 1.0625rem; color: var(--ink); }
        .search::placeholder { color: var(--mute); }
        main { flex: 1; min-height: 0; overflow-y: auto; padding: 12px 8px calc(24px + env(safe-area-inset-bottom)); }
        .count { padding: 8px 8px 4px; }
        main > .notice { margin: 4px 8px; }
        .list { display: flex; flex-direction: column; }
        .result { border-bottom: 1px solid var(--line); }
        .line { display: flex; align-items: center; gap: 14px; min-height: 76px; padding: 10px 8px; }
        .thumb { flex: none; width: 40px; aspect-ratio: 2 / 3; border-radius: 4px; object-fit: cover; background: var(--wash); }
        .text { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 2px; }
        .title { font-size: 1.0625rem; font-weight: 500; }
        .pill { flex: none; display: inline-flex; align-items: center; min-height: 44px; padding: 0 16px; border: 1px solid var(--line-2); border-radius: var(--pill); background: transparent; color: var(--ink); font-size: 0.875rem; font-weight: 500; cursor: pointer; }
        .pill:hover { background: var(--wash); }
        .pill[aria-expanded="true"] { background: var(--ink); border-color: var(--ink); color: var(--paper); }
        .pill.in { border-color: transparent; color: var(--mute); }
        .form { display: flex; flex-direction: column; gap: 10px; margin: 0 0 16px; padding: 4px 8px 8px; }
        .overview { color: var(--ink-2); display: -webkit-box; -webkit-line-clamp: 3; -webkit-box-orient: vertical; overflow: hidden; }
        .seg { display: flex; flex-wrap: wrap; gap: 4px; padding: 4px; border-radius: var(--pill); background: var(--wash); }
        .seg button { flex: 1 1 auto; min-height: 44px; padding: 0 14px; border: 0; border-radius: var(--pill); background: transparent; color: var(--ink-2); font-size: 0.9375rem; cursor: pointer; }
        .seg button[aria-checked="true"] { background: var(--ink); color: var(--paper); font-weight: 500; }
        .root { width: 100%; min-height: 44px; padding: 0 12px; border: 1px solid var(--line-2); border-radius: 10px; background: var(--paper); color: var(--ink); font: inherit; }
        .center { text-align: center; }
        .ok { display: flex; align-items: center; gap: 8px; color: var(--ok); font-weight: 500; }
        @media (min-width: 720px) {
            dialog { inset: 0; margin: auto; width: 600px; height: min(720px, 86vh); border-radius: 20px; background: var(--raised); box-shadow: 0 24px 60px rgba(22, 21, 15, 0.2); }
            header { padding: 20px 16px 0 24px; }
            main { padding: 16px 16px 24px; }
            .box { background: var(--paper); }
            .pill { min-height: 36px; }
            .seg button { min-height: 40px; }
            .btn.block { align-self: stretch; }
        }
    `];
}
