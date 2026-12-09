import { LitElement, css, html, nothing } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { live } from 'lit/directives/live.js';
import { base } from '../ds/base';
import '../ds/icon';
import '../ds/sheet';
import './title/MoveRoot';
import '../ds/state';
import type { DsSheet } from '../ds/sheet';
import { routes } from '../data/routes';
import { API } from '../services/api';
import { intentLabel } from '../services/format';
import type { MinimumAvailability, Movie, MovieOperationAction, MovieOperations } from '../types';
import './title/Hero';
import './title/Releases';
import './title/Removal';
import './title/Search';
import './title/Subtitles';
import type { MovieRemoval } from './title/Removal';
import { watchLive } from './title/live';
import { pageStyles } from './title/page';
import { AVAILABILITY, actionLabel, confirmCopy, doneText, historyOf, isStale, liveLine, metaLine, needsConfirm, planActions, progressOf, say, searchStartOf, sentenceOf, standingOf } from './title/state';
import type { Fulfilment } from './title/state';
import { touch } from './title/touch';

export const fulfilmentOf = (o: MovieOperations): Fulfilment => ({
    state: o.state, hasFile: o.movie.hasFile, attempt: o.attempt, degradation: o.degradation,
    automationPaused: o.automationPaused, nextAction: o.nextAction, nextActionAt: o.nextActionAt, reason: o.reason,
});

type Phase = 'loading' | 'ready' | 'error' | 'missing';

const HISTORY_VISIBLE = 5;

@customElement('movie-view')
export class MovieView extends LitElement {
    @property({ type: Number }) movieId = 0;
    @state() ops: MovieOperations | null = null;
    @state() info: Movie | null = null;
    @state() phase: Phase = 'loading';
    @state() reconnecting = false;
    @state() running = '';
    @state() message = '';
    @state() bad = false;
    @state() pending: MovieOperationAction | null = null;
    @state() seerrBusy = false;
    @state() availabilityBusy = false;
    private loadedFor = 0;
    private stop?: () => void;

    connectedCallback() {
        super.connectedCallback();
        this.stop = watchLive({
            onEvent: () => void this.load(true),
            onLink: up => { this.reconnecting = !up; },
            // Wanted and needs-you titles change too (a search grabs, a retry fires), so only settled ones stop polling.
            moving: () => !!this.ops && !['library', 'cancelled'].includes(standingOf(fulfilmentOf(this.ops)).phase),
        });
    }

    disconnectedCallback() {
        this.stop?.();
        this.loadedFor = 0;
        super.disconnectedCallback();
    }

    protected willUpdate(changed: Map<string, unknown>) {
        if (changed.has('movieId') && this.movieId && this.movieId !== this.loadedFor) {
            this.loadedFor = this.movieId;
            this.ops = null;
            this.info = null;
            this.phase = 'loading';
            this.message = '';
            void this.load();
        }
    }

    async load(silent = false) {
        const id = this.movieId;
        if (!id) return;
        if (!silent) this.phase = 'loading';
        try {
            const wasInLibrary = this.ops?.movie.hasFile;
            const ops = await API.movies.operations(id);
            if (id !== this.movieId) return;
            this.ops = ops;
            this.phase = 'ready';
            if (!this.info) API.get<Movie>(`/admin/movie/${id}`).then(m => { if (id === this.movieId) this.info = m; }).catch(() => { /* search tools just stay hidden */ });
            if (wasInLibrary === false && ops.movie.hasFile) (this.renderRoot.querySelector('title-subtitles') as { load?: (q: boolean) => void } | null)?.load?.(true);
        } catch (err) {
            if (id !== this.movieId || (silent && this.ops)) return;
            this.phase = err instanceof Error && /not found/i.test(err.message) ? 'missing' : 'error';
        }
    }

    private async run(name: string, rank?: number) {
        const o = this.ops;
        if (!o || this.running) return;
        this.running = rank ? `choose:${rank}` : name;
        this.message = '';
        try {
            this.ops = await API.movies.operate(this.movieId, name, o.version, rank);
            this.bad = false;
            this.message = doneText[name] ?? 'Done.';
        } catch (err) {
            this.bad = true;
            this.message = isStale(err) ? 'This movie changed while you were looking. Showing the latest.' : 'That did not go through. Nothing was changed.';
            await this.load(true);
        } finally { this.running = ''; }
    }

    private act(action: MovieOperationAction) {
        if (needsConfirm(action.name)) { this.pending = action; this.confirmSheet.show(); }
        else void this.run(action.name);
    }

    private get confirmSheet() { return this.shadowRoot!.querySelector('#confirm') as DsSheet; }
    private async confirmed() {
        const action = this.pending;
        this.confirmSheet.close();
        this.pending = null;
        if (action) await this.run(action.name);
    }

    private async refreshSeerr() {
        if (this.seerrBusy) return;
        this.seerrBusy = true;
        this.message = '';
        try { await API.seerr.reconcile(); await this.load(true); this.bad = false; this.message = 'Seerr request refreshed.'; }
        catch { this.bad = true; this.message = 'Could not refresh from Seerr. What ArrGo verified is unchanged.'; }
        finally { this.seerrBusy = false; }
    }

    async setAvailability(value: MinimumAvailability) {
        if (this.availabilityBusy || value === this.info?.minimumAvailability) return;
        const id = this.movieId;
        this.availabilityBusy = true;
        this.message = '';
        try {
            const movie = await API.movies.setAvailability(id, value);
            if (id !== this.movieId) return;
            this.info = movie;
            this.bad = false;
            this.message = `Searches now wait until the movie is ${AVAILABILITY.find(a => a.value === value)?.label.toLowerCase()}.`;
            await this.load(true);
        } catch {
            this.bad = true;
            this.message = 'Could not change minimum availability. Nothing was changed.';
        } finally { this.availabilityBusy = false; }
    }

    private jumpToReleases() {
        const target = this.shadowRoot!.querySelector('#others') as HTMLElement | null;
        const fold = target?.querySelector('details');
        if (fold) fold.open = true;
        target?.scrollIntoView?.({ behavior: 'smooth', block: 'start' });
        target?.focus?.({ preventScroll: true });
    }

    private button(action: MovieOperationAction, cls = '') {
        const busy = this.running === action.name;
        return html`<button slot="actions" class="btn ${cls}" ?disabled=${!!this.running} @click=${() => this.act(action)}>${busy ? 'Working…' : actionLabel(action)}</button>`;
    }

    render() {
        const back = html`<a class="back" href=${routes.library('movies')}><ds-icon name="back"></ds-icon>Library</a>`;
        if (this.phase === 'loading') return html`${back}<ds-state kind="loading" heading="Loading movie…"></ds-state>`;
        if (this.phase === 'error' || !this.ops) {
            return html`${back}<ds-state kind="${this.phase === 'missing' ? 'empty' : 'error'}" heading=${this.phase === 'missing' ? 'This movie is not in ArrGo' : 'Could not load this movie'} message=${this.phase === 'missing' ? 'It may have been removed.' : 'Check your connection and try again.'}>
                ${this.phase === 'missing' ? html`<a class="btn" href=${routes.library('movies')}>Back to the library</a>` : html`<button class="btn primary" @click=${() => this.load()}>Try again</button>`}
            </ds-state>`;
        }
        const o = this.ops;
        const f = fulfilmentOf(o);
        const standing = standingOf(f);
        const plan = planActions(o.actions, standing.phase);
        const choose = o.actions.find(a => a.name === 'choose_candidate');
        const canChoose = !!choose?.enabled;
        const hasOthers = o.candidates.some(c => c.selectable && c.title !== o.attempt?.release);
        const history = historyOf(o.timeline).filter((h, i, all) => i === 0 || h.text !== all[i - 1].text);
        const external = o.external ?? [];
        const intentId = this.info?.fulfillmentIntentId ?? 0;
        const c = this.pending ? confirmCopy[this.pending.name] : null;
        const inLibrary = o.movie.hasFile;
        const info = this.info;
        const waiting = info && !inLibrary ? searchStartOf(info) : '';
        const releasesBody = html`
            <title-releases .candidates=${o.candidates} .attempt=${o.attempt} ?canChoose=${canChoose} reason=${choose && !choose.enabled ? say(choose.disabledReason) : ''}
                .running=${this.running.startsWith('choose:') ? Number(this.running.slice(7)) : 0} ?busy=${!!this.running}
                @choose=${(e: CustomEvent<{ rank: number }>) => this.run('choose_candidate', e.detail.rank)}></title-releases>
            <title-search .intentId=${intentId} @changed=${() => this.load(true)}></title-search>`;
        // The page follows the movie's state: once it is in the library, the file
        // and its subtitles lead and other releases fold away; before that, the
        // download and the releases to choose from lead.
        const copy = html`<section class="wide" aria-labelledby="h-chosen">
            <h2 class="eyebrow" id="h-chosen">${inLibrary ? 'Your copy' : 'Download'}</h2>
            <title-chosen .attempt=${o.attempt} .candidates=${o.candidates} ?hasFile=${o.movie.hasFile}></title-chosen>
        </section>`;
        const releases = html`<section class="wide" id="others" tabindex="-1" aria-labelledby="h-others">
            <h2 class="eyebrow" id="h-others">Other releases</h2>
            ${inLibrary ? html`<details class="fold"><summary>Find a different release</summary>${releasesBody}</details>` : releasesBody}
        </section>`;
        const subtitles = html`<section class="wide" aria-labelledby="h-subs">
            <h2 class="eyebrow" id="h-subs">Subtitles</h2>
            <title-subtitles ownerKind="movie" .ownerId=${o.movie.id}></title-subtitles>
        </section>`;
        const details = html`<section class="wide" aria-labelledby="h-details">
            <h2 class="eyebrow" id="h-details">Request and settings</h2>
            <dl class="facts">
                ${external.map(link => html`<div><dt>Seerr request</dt><dd>
                    ${link.url ? html`<a class="link" href=${link.url} target="_blank" rel="noreferrer">Open in Seerr</a><br>` : nothing}
                    <span class="mute small">${[link.requester ? `Requested by ${link.requester}` : '', link.status, link.lastSyncAt ? `synced ${new Date(link.lastSyncAt).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' })}` : 'not synced yet'].filter(Boolean).join(' · ')}</span>
                    ${link.divergence?.map(d => html`<br><span class="signal small">${d.detail || intentLabel(d.code)}</span>`)}
                </dd></div>`)}
                <div><dt>Quality profile</dt><dd>${o.quality.profile || 'Not set'}${o.quality.explanation ? html`<br><span class="mute small">${o.quality.explanation}</span>` : nothing}</dd></div>
                ${info?.minimumAvailability ? html`<div><dt><label for="availability">Minimum availability</label></dt><dd>
                    <select id="availability" class="field" ?disabled=${this.availabilityBusy} aria-busy=${this.availabilityBusy ? 'true' : 'false'}
                        @change=${(e: Event) => this.setAvailability((e.target as HTMLSelectElement).value as MinimumAvailability)}>
                        ${AVAILABILITY.map(a => html`<option value=${a.value} .selected=${live(a.value === info.minimumAvailability)}>${a.label}</option>`)}
                    </select>
                    <span class="mute small">ArrGo searches once the movie is at least this far along.</span>
                </dd></div>` : nothing}
                <div><dt>Monitoring</dt><dd>${o.movie.monitored ? 'Monitored' : 'Not monitored'} · ${o.automationPaused ? 'automation paused' : 'automation on'}</dd></div>
                ${o.nextAction ? html`<div><dt>Next</dt><dd>${intentLabel(o.nextAction)}${o.nextActionAt ? ` at ${new Date(o.nextActionAt).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' })}` : ''}</dd></div>` : nothing}
            </dl>
            ${external.length ? html`<button class="btn sm refresh" ?disabled=${this.seerrBusy} @click=${this.refreshSeerr}>${this.seerrBusy ? 'Refreshing…' : 'Refresh from Seerr'}</button>` : nothing}
        </section>`;
        const recent = history.slice(0, HISTORY_VISIBLE);
        const historyRow = (h: typeof history[number]) => html`<li><span class="mono mute at">${h.when}</span><span class=${h.bad ? 'signal' : ''}>${h.text}</span></li>`;
        const historySection = html`<section class="wide" aria-labelledby="h-history">
            <h2 class="eyebrow" id="h-history">History</h2>
            ${history.length ? html`<ol class="history">${recent.map(historyRow)}</ol>
                ${history.length > recent.length ? html`<details class="fold"><summary>Show all ${history.length} events</summary><ol class="history">${history.slice(HISTORY_VISIBLE).map(historyRow)}</ol></details>` : nothing}`
            : html`<p class="mute">Nothing has happened yet.</p>`}
        </section>`;
        return html`
            ${back}
            ${this.reconnecting ? html`<p class="notice live-off" role="status">Reconnecting for live updates. What you see may be a moment behind.</p>` : nothing}
            <title-hero class="stage"
                eyebrow=${standing.eyebrow} ?signal=${standing.signal} heading=${o.movie.title} year=${o.movie.year}
                poster=${o.movie.posterPath ?? ''} meta=${metaLine(o.movie.year, 'Movie', o.quality.profile && `${o.quality.profile} profile`)}
                sentence=${sentenceOf(f)} .progress=${progressOf(f)} live=${liveLine(o.attempt)}>
                ${plan.primary ? this.button(plan.primary, 'primary') : nothing}
                ${canChoose && hasOthers ? html`<button slot="actions" class="btn" @click=${this.jumpToReleases}>Choose a release…</button>` : nothing}
                ${plan.secondary.map(a => this.button(a))}
                ${plan.danger ? this.button(plan.danger, 'danger') : nothing}
            </title-hero>
            ${waiting ? html`<p class="small mute reasons" role="status">${waiting}</p>` : nothing}
            ${plan.reasons.length ? html`<p class="small mute reasons">Not available right now: ${plan.reasons.join(' ')}</p>` : nothing}
            ${this.message ? html`<p class="notice msg ${this.bad ? 'signal' : ''}" role="status">${this.message}</p>` : nothing}

            ${o.movie.overview ? html`<p class="overview lede">${o.movie.overview}</p>` : nothing}

            <div class="cols">
                ${(inLibrary ? [copy, subtitles, details, historySection, releases] : [copy, releases, details, historySection, subtitles])}
            </div>
            <p class="remove"><button class="btn ghost sm danger-text" @click=${() => (this.shadowRoot!.querySelector('movie-removal') as MovieRemoval).show()}>Remove movie…</button> <move-root mediaType="movie" .titleId=${o.movie.id}></move-root></p>

            <ds-sheet id="confirm" heading=${c?.heading ?? ''} @close=${() => { this.pending = null; }}>
                ${c?.body ?? ''}
                <button slot="actions" class="btn ghost" @click=${() => this.confirmSheet.close()}>${c?.keep ?? 'Keep'}</button>
                <button slot="actions" class="btn primary" @click=${this.confirmed}>${c?.go ?? 'Confirm'}</button>
            </ds-sheet>
            <movie-removal .movieId=${o.movie.id} heading="Remove ${o.movie.title}?" @removed=${() => { window.location.hash = routes.library('movies'); }} @changed=${() => this.load(true)}></movie-removal>
        `;
    }

    static styles = [base, pageStyles, touch, css`
        .link { text-decoration: underline; text-underline-offset: 3px; }
        .refresh { margin-top: 16px; }
        .remove { margin-top: 40px; padding-top: 20px; border-top: 1px solid var(--line); }
        .btn.ghost.danger-text { color: var(--signal); }
        .lede { margin-top: 20px; max-width: 65ch; color: var(--ink-2); line-height: 1.5; }
        .fold > summary { cursor: pointer; min-height: 44px; display: flex; align-items: center; color: var(--mute); }
        .fold[open] > summary { margin-bottom: 8px; }
        #others:focus { outline: none; }
        #availability { margin-bottom: 6px; }
    `];
}
