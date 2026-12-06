import { LitElement, css, html, nothing } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { base } from '../ds/base';
import '../ds/icon';
import '../ds/sheet';
import './title/MoveRoot';
import '../ds/state';
import type { DsSheet } from '../ds/sheet';
import { routes } from '../data/routes';
import { API } from '../services/api';
import type { ShowDetail, ShowOperations } from '../types';
import './title/Hero';
import './title/Seasons';
import './title/Subtitles';
import { dropTimeline } from './title/EpisodePanel';
import { watchLive } from './title/live';
import { pageStyles } from './title/page';
import { MONITOR_MODES, historyOf, metaLine, modeLabel, say, showSentence, showStanding, tallyAll, watchOrderLabel } from './title/state';
import { touch } from './title/touch';

type Phase = 'loading' | 'ready' | 'error' | 'missing';
type Readiness = { frontier?: unknown[]; stalled?: unknown[] } | null;
type Sheet = 'monitoring' | 'stop' | 'remove';

@customElement('show-view')
export class ShowView extends LitElement {
    @property({ type: Number }) showId = 0;
    @state() detail: ShowDetail | null = null;
    @state() ops: ShowOperations | null = null;
    @state() opsFailed = false;
    @state() readiness: Readiness = null;
    @state() phase: Phase = 'loading';
    @state() reconnecting = false;
    @state() tick = 0;
    @state() busy = '';
    @state() message = '';
    @state() bad = false;
    @state() removeFiles = true;
    @state() removeSeerr = true;
    @state() removeWarnings: string[] = [];
    @state() sheetError = '';
    @state() mode = 'all';
    @state() fromSeason = '1';
    @state() fromEpisode = '1';
    @state() nextCount = '3';
    private loadedFor = 0;
    private stop?: () => void;

    connectedCallback() {
        super.connectedCallback();
        this.stop = watchLive({
            onEvent: () => void this.load(true),
            onLink: up => { this.reconnecting = !up; },
            moving: () => !!this.detail && tallyAll(this.detail.seasons).downloading > 0,
        });
    }

    disconnectedCallback() {
        this.stop?.();
        this.loadedFor = 0;
        super.disconnectedCallback();
    }

    protected willUpdate(changed: Map<string, unknown>) {
        if (changed.has('showId') && this.showId && this.showId !== this.loadedFor) {
            this.loadedFor = this.showId;
            this.detail = null;
            this.ops = null;
            this.readiness = null;
            this.phase = 'loading';
            this.message = '';
            void this.load();
        }
    }

    async load(silent = false) {
        const id = this.showId;
        if (!id) return;
        if (!silent) this.phase = 'loading';
        try {
            const [detail, ops, readiness] = await Promise.all([
                API.shows.get(id),
                API.shows.showOperations(id).then(o => { this.opsFailed = false; return o; }).catch(() => { this.opsFailed = true; return this.ops; }),
                API.shows.readiness(id).catch(() => this.readiness) as Promise<Readiness>,
            ]);
            if (id !== this.showId) return;
            dropTimeline(id);
            this.detail = detail;
            this.ops = ops;
            this.readiness = readiness;
            this.phase = 'ready';
            this.tick++;
        } catch (err) {
            if (id !== this.showId || (silent && this.detail)) return;
            this.phase = err instanceof Error && /not found/i.test(err.message) ? 'missing' : 'error';
        }
    }

    private sheetOf(name: Sheet) { return this.shadowRoot!.querySelector(`#${name}`) as DsSheet; }

    private openSheet(name: Sheet) {
        const show = this.detail?.show;
        this.sheetError = '';
        if (name === 'monitoring' && show) {
            this.mode = show.monitoringMode ?? 'all';
            this.fromSeason = String(show.startFromSeason ?? this.detail!.seasons[0]?.season.seasonNumber ?? 1);
            this.fromEpisode = String(show.startFromEpisode ?? 1);
            this.nextCount = String(show.nextCount ?? 3);
        }
        this.sheetOf(name).show();
    }

    private async attempt(key: string, work: () => Promise<void>, failure: string, sheet?: Sheet) {
        if (this.busy) return;
        this.busy = key;
        this.message = '';
        this.sheetError = '';
        try { await work(); }
        catch { if (sheet) this.sheetError = failure; else { this.bad = true; this.message = failure; } }
        finally { this.busy = ''; }
    }

    private saveMonitoring(mode = this.mode, from = true) {
        const body: { mode: string; startFromSeason?: number; startFromEpisode?: number; nextCount?: number } = { mode };
        if (mode === 'next') {
            const count = Number(this.nextCount);
            if (!Number.isInteger(count) || count < 1 || count > 100) { this.sheetError = 'Enter how many episodes to keep ready, from 1 to 100.'; return; }
            body.nextCount = count;
        }
        if ((mode === 'start_from' || mode === 'next') && from) {
            const season = Number(this.fromSeason), episode = Number(this.fromEpisode);
            if (!Number.isInteger(season) || season < 0 || !Number.isInteger(episode) || episode < 1) { this.sheetError = 'Enter a season (0 or more) and an episode (1 or more).'; return; }
            body.startFromSeason = season;
            body.startFromEpisode = episode;
        }
        return this.attempt('monitoring', async () => {
            this.detail = await API.shows.monitoring(this.showId, body);
            this.sheetOf('monitoring').close();
            this.bad = false;
            this.message = `Now monitoring: ${modeLabel(mode)}.`;
            await this.load(true);
        }, 'Could not change monitoring. Nothing was changed.', 'monitoring');
    }

    private stopMonitoring() {
        return this.attempt('stop', async () => {
            await API.shows.cancelShow(this.showId);
            this.sheetOf('stop').close();
            this.bad = false;
            this.message = 'Stopped. Nothing was deleted.';
            await this.load(true);
        }, 'Could not stop monitoring. Nothing was changed.', 'stop');
    }

    private removeShow() {
        return this.attempt('remove', async () => {
            const result = await API.shows.remove(this.showId, { deleteFiles: this.removeFiles, cancelSeerr: this.removeSeerr });
            if (result?.warnings?.length) {
                this.removeWarnings = result.warnings;
                return;
            }
            this.sheetOf('remove').close();
            window.location.hash = routes.library('shows');
        }, 'Could not remove the show. Nothing is assumed to be gone.', 'remove');
    }

    render() {
        const back = html`<a class="back" href=${routes.library('shows')}><ds-icon name="back"></ds-icon>Library</a>`;
        if (this.phase === 'loading') return html`${back}<ds-state kind="loading" heading="Loading show…"></ds-state>`;
        if (this.phase !== 'ready' || !this.detail) {
            const missing = this.phase === 'missing';
            return html`${back}<ds-state kind=${missing ? 'empty' : 'error'} heading=${missing ? 'This show is not in ArrGo' : 'Could not load this show'} message=${missing ? 'It may have been removed.' : 'Check your connection and try again.'}>
                ${missing ? html`<a class="btn" href=${routes.library('shows')}>Back to the library</a>` : html`<button class="btn primary" @click=${() => this.load()}>Try again</button>`}
            </ds-state>`;
        }
        const { show, seasons, wanted } = this.detail;
        const t = tallyAll(seasons);
        const stalled = this.readiness?.stalled?.length ?? 0;
        const standing = showStanding(t, stalled);
        const cancel = this.ops?.actions.find(a => a.name === 'cancel_show');
        const canStop = show.monitored && !!cancel?.enabled;
        const history = historyOf(this.ops?.timeline);
        const frontier = (wanted?.frontier ?? []).slice(0, 4);
        const pct = t.total ? Math.round((t.available / t.total) * 100) : 0;
        const meta = metaLine(show.year, 'Show', show.network, show.status);
        return html`
            ${back}
            ${this.reconnecting ? html`<p class="notice live-off" role="status">Reconnecting for live updates. What you see may be a moment behind.</p>` : nothing}
            <title-hero class="stage"
                eyebrow=${standing.eyebrow} ?signal=${standing.signal} heading=${show.title} year=${show.year ?? ''}
                poster=${show.posterPath ?? ''} meta=${meta}
                sentence=${showSentence(t, standing, show.monitored, stalled)}
                .progress=${standing.phase === 'downloading' ? pct : null} live=${`${t.available} of ${t.total} in library`}>
                ${!show.monitored ? html`<button slot="actions" class="btn primary" ?disabled=${!!this.busy} @click=${() => this.saveMonitoring('all', false)}>${this.busy === 'monitoring' ? 'Working…' : 'Start monitoring'}</button>` : nothing}
                <button slot="actions" class="btn" @click=${() => this.openSheet('monitoring')}>Monitoring: ${modeLabel(show.monitoringMode)}</button>
                ${canStop ? html`<button slot="actions" class="btn danger" @click=${() => this.openSheet('stop')}>Stop monitoring…</button>` : nothing}
            </title-hero>
            ${show.monitored && cancel && !cancel.enabled && cancel.disabledReason ? html`<p class="small mute reasons">Not available right now: ${cancel.disabledReason}</p>` : nothing}
            ${this.ops?.degradation ? html`<p class="notice signal msg" role="status">${this.ops.degradation.system} is not responding: ${say(this.ops.degradation.reason).replace(/\.$/, '')}.</p>` : nothing}
            ${this.opsFailed ? html`<p class="notice msg" role="status">Episode activity is unavailable right now. You can still browse; actions come back when it does.</p>` : nothing}
            ${this.message ? html`<p class="notice msg ${this.bad ? 'signal' : ''}" role="status">${this.message}</p>` : nothing}

            <div class="cols">
                <section class="wide" aria-labelledby="h-seasons">
                    <h2 class="eyebrow" id="h-seasons">Seasons</h2>
                    <show-seasons .showId=${show.id} .seasons=${seasons} .rows=${this.ops?.episodes ?? []} ?canCancel=${canStop} .tick=${this.tick} @changed=${() => this.load(true)}></show-seasons>
                </section>
                <section aria-labelledby="h-monitor">
                    <h2 class="eyebrow" id="h-monitor">Monitoring</h2>
                    <p>${show.monitored ? modeLabel(show.monitoringMode) : 'Not monitored'}${wanted ? html`<br><span class="mute small">${wanted.wanted} wanted of ${wanted.total}</span>` : nothing}</p>
                    ${frontier.length ? html`<p class="small mute next">Next up: ${frontier.map(e => `S${String(e.seasonNumber).padStart(2, '0')}E${String(e.episodeNumber).padStart(2, '0')}`).join(', ')}</p>` : nothing}
                    ${stalled > 0 ? html`<p class="small signal">${stalled} ${stalled === 1 ? 'episode is' : 'episodes are'} stalled.</p>` : nothing}
                    <button class="btn sm chg" @click=${() => this.openSheet('monitoring')}>Change…</button>
                </section>
                <section aria-labelledby="h-history">
                    <h2 class="eyebrow" id="h-history">History</h2>
                    ${history.length ? html`<ol class="history">${history.map(h => html`<li><span class="mono mute at">${h.when}</span><span class=${h.bad ? 'signal' : ''}>${h.text}</span></li>`)}</ol>` : html`<p class="mute">${this.opsFailed ? 'History is unavailable right now.' : 'Nothing has happened yet.'}</p>`}
                </section>
                <section aria-labelledby="h-details">
                    <h2 class="eyebrow" id="h-details">Details</h2>
                    ${show.overview ? html`<p class="overview">${show.overview}</p>` : nothing}
                    <dl class="facts">
                        <div><dt>Watch order</dt><dd>${watchOrderLabel(show.watchOrder)}</dd></div>
                        ${show.firstAirDate ? html`<div><dt>First aired</dt><dd>${show.firstAirDate}</dd></div>` : nothing}
                    </dl>
                </section>
                <section class="wide" aria-labelledby="h-subs">
                    <h2 class="eyebrow" id="h-subs">Subtitles</h2>
                    <title-subtitles ownerKind="show" .ownerId=${show.id}></title-subtitles>
                </section>
            </div>
            <p class="remove"><button class="btn ghost sm danger-text" @click=${() => this.openSheet('remove')}>Remove show…</button> <move-root mediaType="show" .titleId=${this.showId}></move-root></p>

            <ds-sheet id="monitoring" heading="What to monitor">
                ${[...MONITOR_MODES, ...(show.monitoringMode === 'seasons' ? [{ value: 'seasons', label: 'Selected seasons', hint: 'The seasons chosen earlier. Pick another option to replace them.' }] : [])].map(m => html`
                    <label class="opt"><input type="radio" name="mode" .checked=${this.mode === m.value} @change=${() => { this.mode = m.value; }}><span><span class="t">${m.label}</span><span class="small mute">${m.hint}</span></span></label>`)}
                ${this.mode === 'next' ? html`<div class="from">
                    <label class="label">Episodes to keep ready<input class="field" type="number" min="1" max="100" inputmode="numeric" .value=${this.nextCount} @input=${(e: Event) => { this.nextCount = (e.target as HTMLInputElement).value; }}></label>
                </div><p class="small mute">If nothing has been watched yet, it starts here:</p>` : nothing}
                ${this.mode === 'start_from' || this.mode === 'next' ? html`<div class="from">
                    <label class="label">Season<input class="field" type="number" min="0" inputmode="numeric" .value=${this.fromSeason} @input=${(e: Event) => { this.fromSeason = (e.target as HTMLInputElement).value; }}></label>
                    <label class="label">Episode<input class="field" type="number" min="1" inputmode="numeric" .value=${this.fromEpisode} @input=${(e: Event) => { this.fromEpisode = (e.target as HTMLInputElement).value; }}></label>
                </div>` : nothing}
                ${this.sheetError ? html`<p class="notice signal" role="alert">${this.sheetError}</p>` : nothing}
                <button slot="actions" class="btn ghost" @click=${() => this.sheetOf('monitoring').close()}>Cancel</button>
                <button slot="actions" class="btn primary" ?disabled=${this.mode === 'seasons' || !!this.busy} @click=${() => this.saveMonitoring()}>${this.busy === 'monitoring' ? 'Saving…' : 'Save'}</button>
            </ds-sheet>

            <ds-sheet id="stop" heading="Stop monitoring ${show.title}?">
                It is unmonitored, its episodes stop being wanted and anything in flight is cancelled. Partial downloads and anything already imported stay where they are.
                ${this.sheetError ? html`<p class="notice signal" role="alert">${this.sheetError}</p>` : nothing}
                <button slot="actions" class="btn ghost" @click=${() => this.sheetOf('stop').close()}>Keep monitoring</button>
                <button slot="actions" class="btn primary" ?disabled=${!!this.busy} @click=${this.stopMonitoring}>${this.busy === 'stop' ? 'Stopping…' : 'Stop monitoring'}</button>
            </ds-sheet>

            <ds-sheet id="remove" heading=${this.removeWarnings.length ? `${show.title} was removed` : `Remove ${show.title}?`}>
                ${this.removeWarnings.length ? html`
                    <p>Some parts could not be finished:</p>
                    <ul class="warnings">${this.removeWarnings.map(w => html`<li>${w}</li>`)}</ul>
                    <a slot="actions" class="btn primary" href=${routes.library('shows')}>Back to the library</a>` : html`
                    <p>ArrGo stops its downloads and forgets the show and its episodes.</p>
                    <label class="opt"><input type="checkbox" .checked=${this.removeFiles} @change=${(e: Event) => { this.removeFiles = (e.target as HTMLInputElement).checked; }}><span><span class="t">Delete files</span><span class="small mute">Episodes, the show folder, its torrents and downloaded data, so the space is freed. This cannot be undone.</span></span></label>
                    <label class="opt"><input type="checkbox" .checked=${this.removeSeerr} @change=${(e: Event) => { this.removeSeerr = (e.target as HTMLInputElement).checked; }}><span><span class="t">Remove from Seerr</span><span class="small mute">Clears its requests so it can be requested again.</span></span></label>
                    ${this.sheetError ? html`<p class="notice signal" role="alert">${this.sheetError}</p>` : nothing}
                    <button slot="actions" class="btn ghost" @click=${() => this.sheetOf('remove').close()}>Keep show</button>
                    <button slot="actions" class="btn primary danger-solid" ?disabled=${!!this.busy} @click=${this.removeShow}>${this.busy === 'remove' ? 'Removing…' : 'Remove show'}</button>`}
            </ds-sheet>
        `;
    }

    static styles = [base, pageStyles, touch, css`
        .remove { margin-top: 40px; padding-top: 20px; border-top: 1px solid var(--line); }
        .btn.ghost.danger-text { color: var(--signal); }
        .chg { margin-top: 12px; }
        .next { margin-top: 6px; }
        .opt { display: flex; gap: 12px; align-items: flex-start; padding: 12px 0; border-top: 1px solid var(--line); cursor: pointer; }
        .opt input { flex: none; width: 22px; height: 22px; margin: 1px 0 0; accent-color: var(--ink); }
        .opt > span { display: flex; flex-direction: column; gap: 2px; }
        .warnings { margin: 8px 0 0; padding-left: 20px; color: var(--mute); }
        .t { color: var(--ink); font-weight: 500; }
        .from { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; margin-top: 8px; }
        ds-sheet .notice { margin-top: 12px; }
        .btn.danger-solid { background: var(--signal); border-color: var(--signal); color: var(--on-signal); }
        .btn.danger-solid:hover:not(:disabled) { background: color-mix(in srgb, var(--signal) 85%, #000); }
    `];
}
