import { LitElement, html, css, nothing } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { base } from '../../ds/base';
import '../../ds/sheet';
import '../../ds/state';
import type { DsSheet } from '../../ds/sheet';
import { API } from '../../services/api';
import type { EpisodeOperationAction, EpisodeOperations, EpisodeTimeline, ShowTimeline } from '../../types';
import './Releases';
import './Search';
import './Subtitles';
import { actionLabel, confirmCopy, doneText, episodeFulfilment, historyOf, isStale, liveLine, mergeHistory, needsConfirm, planActions, progressOf, say, sentenceOf, standingOf, versionLines } from './state';
import { touch } from './touch';

// `tick` bumps when the show reloaded; the panel refreshes itself to match.

// One show timeline serves every open episode. Dropped whenever the show reloads.
const timelines = new Map<number, Promise<ShowTimeline>>();
export const dropTimeline = (showId: number) => timelines.delete(showId);
function timelineFor(showId: number) {
    let p = timelines.get(showId);
    if (!p) { p = API.shows.showTimeline(showId); p.catch(() => timelines.delete(showId)); timelines.set(showId, p); }
    return p;
}

@customElement('episode-panel')
export class EpisodePanel extends LitElement {
    @property({ type: Number }) showId = 0;
    @property({ type: Number }) season = 0;
    @property({ type: Number }) episode = 0;
    @property({ type: Number }) episodeId = 0;
    @property({ type: Number }) tick = 0;
    @state() private ops: EpisodeOperations | null = null;
    @state() private line: EpisodeTimeline | null = null;
    @state() private loading = true;
    @state() private error = '';
    @state() private running = '';
    @state() private message = '';
    @state() private bad = false;
    @state() private pending: EpisodeOperationAction | null = null;
    @state() private subsOpen = false;
    private key = '';

    protected willUpdate(changed: Map<string, unknown>) {
        const key = `${this.showId}/${this.season}/${this.episode}`;
        if (key !== this.key && this.showId) { this.key = key; this.ops = null; this.line = null; this.loading = true; void this.load(); }
        else if (changed.has('tick') && changed.get('tick') !== undefined) void this.load(true);
    }

    private async load(quiet = false) {
        const key = this.key;
        if (!quiet) { this.loading = true; this.error = ''; }
        try {
            const ops = await API.shows.episodeOperations(this.showId, this.season, this.episode);
            if (key !== this.key) return;
            this.ops = ops;
            this.error = '';
            timelineFor(this.showId).then(t => { if (key === this.key) this.line = t.episodes?.find(e => e.season === this.season && e.episode === this.episode) ?? null; }).catch(() => { /* history just shows what it has */ });
        } catch {
            if (key === this.key && !this.ops) this.error = 'Could not load this episode. Try again.';
        } finally { if (key === this.key) this.loading = false; }
    }

    private async run(name: string, rank?: number) {
        const o = this.ops;
        if (!o || this.running) return;
        this.running = rank ? `choose:${rank}` : name;
        this.message = '';
        try {
            this.ops = await API.shows.applyEpisodeOperation(this.showId, this.season, this.episode, name, o.version ?? 0, rank);
            this.bad = false;
            this.message = doneText[name] ?? 'Done.';
        } catch (err) {
            this.bad = true;
            this.message = isStale(err) ? 'This episode changed while you were looking. Showing the latest.' : 'That did not go through. Nothing was changed.';
            await this.load(true);
        } finally {
            this.running = '';
            dropTimeline(this.showId);
            this.dispatchEvent(new CustomEvent('changed', { bubbles: true, composed: true }));
        }
    }

    private act(a: EpisodeOperationAction) {
        if (needsConfirm(a.name)) { this.pending = a; this.sheet.show(); } else void this.run(a.name);
    }
    private get sheet() { return this.shadowRoot!.querySelector('ds-sheet') as DsSheet; }
    private async confirmed() {
        const a = this.pending;
        this.sheet.close();
        this.pending = null;
        if (a) await this.run(a.name);
    }

    private pill(a: EpisodeOperationAction, cls = '') {
        return html`<button class="btn sm ${cls}" ?disabled=${!!this.running} @click=${() => this.act(a)}>${this.running === a.name ? 'Working…' : actionLabel(a)}</button>`;
    }

    render() {
        if (this.loading && !this.ops) return html`<ds-state kind="loading" heading="Loading episode…"></ds-state>`;
        if (!this.ops) {
            return html`<ds-state kind="error" heading="Episode unavailable" message=${this.error}><button class="btn sm" @click=${() => this.load()}>Try again</button></ds-state>`;
        }
        const o = this.ops;
        const f = episodeFulfilment(o);
        const standing = standingOf(f);
        const plan = planActions(o.actions, standing.phase);
        const pct = progressOf(f);
        const choose = o.actions.find(a => a.name === 'choose_candidate');
        const history = mergeHistory(historyOf(o.timeline), versionLines(this.line?.versions, o.episode.currentQuality));
        const copy = this.pending ? confirmCopy[this.pending.name] : null;
        return html`
            <p class="eyebrow ${standing.signal ? 'signal' : ''}">${standing.eyebrow}</p>
            <p class="sentence">${sentenceOf(f, 'episode')}</p>
            ${pct !== null ? html`<div class="progress"><span class="meter" role="progressbar" aria-valuenow=${pct} aria-valuemin="0" aria-valuemax="100" aria-label="Episode download progress"><i style="width:${pct}%"></i></span><span class="mono">${pct}%</span></div>${liveLine(o.attempt) ? html`<p class="mono mute small">${liveLine(o.attempt)}</p>` : nothing}` : nothing}
            ${this.line?.retryNext ? html`<p class="small mute">Next: ${say(this.line.retryNext)}</p>` : nothing}
            <div class="pills">
                ${plan.primary ? this.pill(plan.primary, 'primary') : nothing}
                ${plan.secondary.map(a => this.pill(a))}
                ${plan.danger ? this.pill(plan.danger, 'danger') : nothing}
            </div>
            ${plan.reasons.length ? html`<p class="small mute">Not available right now: ${plan.reasons.join(' ')}</p>` : nothing}
            ${this.message ? html`<p class="notice small ${this.bad ? 'signal' : ''}" role="status">${this.message}</p>` : nothing}

            <details ?open=${standing.phase !== 'library' && o.candidates.length > 0}>
                <summary>Releases${o.candidates.length ? ` (${o.candidates.length})` : ''}</summary>
                <h4 class="eyebrow">Chosen</h4>
                <title-chosen .attempt=${o.attempt} .candidates=${o.candidates} ?hasFile=${f.hasFile}></title-chosen>
                <h4 class="eyebrow gap">Others</h4>
                <title-releases .candidates=${o.candidates} .attempt=${o.attempt} ?canChoose=${!!choose?.enabled} reason=${choose && !choose.enabled ? say(choose.disabledReason) : ''}
                    .running=${this.running.startsWith('choose:') ? Number(this.running.slice(7)) : 0} ?busy=${!!this.running}
                    @choose=${(e: CustomEvent<{ rank: number }>) => this.run('choose_candidate', e.detail.rank)}></title-releases>
                <title-search .intentId=${this.line?.intentId ?? 0} @changed=${() => { dropTimeline(this.showId); void this.load(true); }}></title-search>
            </details>

            <details>
                <summary>History${history.length ? ` (${history.length})` : ''}</summary>
                ${history.length ? html`<ol class="history">${history.map(h => html`<li><span class="mono mute at">${h.when}</span><span class=${h.bad ? 'signal' : ''}>${h.text}</span></li>`)}</ol>` : html`<p class="small mute pad">Nothing has happened for this episode yet.</p>`}
            </details>

            <details @toggle=${(e: Event) => { if ((e.target as HTMLDetailsElement).open) this.subsOpen = true; }}>
                <summary>Subtitles</summary>
                ${this.subsOpen && this.episodeId ? html`<title-subtitles ownerKind="episode" .ownerId=${this.episodeId}></title-subtitles>` : nothing}
            </details>

            <ds-sheet heading=${copy?.heading ?? ''} @close=${() => { this.pending = null; }}>
                ${copy?.body ?? ''}
                <button slot="actions" class="btn ghost" @click=${() => this.sheet.close()}>${copy?.keep ?? 'Keep'}</button>
                <button slot="actions" class="btn primary" @click=${this.confirmed}>${copy?.go ?? 'Confirm'}</button>
            </ds-sheet>
        `;
    }

    static styles = [base, touch, css`
        :host { display: flex; flex-direction: column; gap: 10px; padding: 6px 0 18px; }
        .sentence { font-size: 0.9375rem; line-height: 1.5; max-width: 40rem; }
        .progress { display: flex; align-items: center; gap: 12px; max-width: 28rem; }
        .progress .meter { flex: 1; }
        .pills { display: flex; flex-wrap: wrap; gap: 8px; }
        .pills:not(:has(*)) { display: none; }
        details > summary { display: flex; align-items: center; min-height: 44px; font-size: 0.875rem; color: var(--mute); cursor: pointer; border-top: 1px solid var(--line); }
        details > summary:hover { color: var(--ink); }
        h4 { margin: 4px 0 6px; }
        h4.gap { margin-top: 16px; }
        .pad { padding: 4px 0 8px; }
        .history { display: flex; flex-direction: column; gap: 12px; padding: 4px 0 8px; font-size: 0.875rem; }
        .history li { display: flex; gap: 14px; }
        .history .at { flex: none; width: 48px; padding-top: 2px; font-size: 0.75rem; }
        ds-state { margin: 0 -16px; }
    `];
}
