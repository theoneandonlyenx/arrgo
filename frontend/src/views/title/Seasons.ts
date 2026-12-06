import { LitElement, html, css, nothing } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { base } from '../../ds/base';
import '../../ds/icon';
import '../../ds/sheet';
import type { DsSheet } from '../../ds/sheet';
import { API } from '../../services/api';
import type { EpisodeOperationRow, SeasonDetail } from '../../types';
import './EpisodePanel';
import { dropTimeline } from './EpisodePanel';
import { defaultOpenSeason, episodeBadge, episodeCode, metaLine, seasonLabel, seasonSummary, tally } from './state';
import { touch } from './touch';

@customElement('show-seasons')
export class ShowSeasons extends LitElement {
    @property({ type: Number }) showId = 0;
    @property({ attribute: false }) seasons: SeasonDetail[] = [];
    @property({ attribute: false }) rows: EpisodeOperationRow[] = [];
    @property({ type: Boolean }) canCancel = false;
    @property({ type: Number }) tick = 0;
    @state() private open = new Set<number>();
    @state() private expanded = new Set<string>();
    @state() private target: number | null = null;
    @state() private busy = false;
    @state() private error = '';
    @state() private rangeError = '';
    @state() private ranges = new Map<number, { from: string; to: string }>();
    private seeded = 0;

    protected willUpdate(changed: Map<string, unknown>) {
        if (changed.has('showId') && this.showId !== this.seeded) { this.seeded = 0; this.expanded = new Set(); }
        if (!this.seeded && this.seasons.length) {
            this.seeded = this.showId;
            const first = defaultOpenSeason(this.seasons);
            this.open = new Set(first === null ? [] : [first]);
        }
    }

    private flip<T>(set: Set<T>, value: T, on?: boolean) {
        const next = new Set(set);
        if (on ?? !next.has(value)) next.add(value); else next.delete(value);
        return next;
    }

    private get sheet() { return this.shadowRoot!.querySelector('ds-sheet') as DsSheet; }

    private ask(season: number) { this.target = season; this.error = ''; this.sheet.show(); }

    private async cancelSeason() {
        const season = this.target;
        if (season === null || this.busy) return;
        this.busy = true;
        this.error = '';
        try {
            await API.shows.cancelSeason(this.showId, season);
            this.sheet.close();
            dropTimeline(this.showId);
            this.dispatchEvent(new CustomEvent('changed', { bubbles: true, composed: true }));
        } catch { this.error = 'Could not cancel the season. Nothing was changed.'; }
        finally { this.busy = false; }
    }

    private changed() { this.dispatchEvent(new CustomEvent('changed', { bubbles: true, composed: true })); }

    private async want(body: { episodeIds?: number[]; season?: number; from?: number; to?: number; monitored: boolean }) {
        if (this.busy) return;
        this.busy = true;
        this.rangeError = '';
        try {
            await API.shows.monitorEpisodes(this.showId, body);
            this.changed();
        } catch { this.rangeError = 'Could not change which episodes are wanted. Nothing was changed.'; }
        finally { this.busy = false; }
    }

    private range(season: number) { return this.ranges.get(season) ?? { from: '1', to: '10' }; }

    private setRange(season: number, key: 'from' | 'to', value: string) {
        const next = new Map(this.ranges);
        next.set(season, { ...this.range(season), [key]: value });
        this.ranges = next;
    }

    private wantRange(season: number, monitored: boolean) {
        const { from, to } = this.range(season);
        const a = Number(from), b = Number(to);
        if (!Number.isInteger(a) || !Number.isInteger(b) || a < 1 || b < a) { this.rangeError = 'Enter a range like 1 to 10.'; return; }
        return this.want({ season, from: a, to: b, monitored });
    }

    private rowOf(season: number, episode: number) { return this.rows.find(r => r.season === season && r.episode === episode); }

    private episode(season: SeasonDetail, ep: SeasonDetail['episodes'][number]) {
        const n = season.season.seasonNumber;
        const key = `${n}:${ep.episodeNumber}`;
        const on = this.expanded.has(key);
        const badge = episodeBadge(ep.status);
        const quality = this.rowOf(n, ep.episodeNumber)?.currentQuality;
        const panel = `p-${n}-${ep.episodeNumber}`;
        return html`
            <li class="row">
                <input class="pick" type="checkbox" .checked=${ep.monitored} ?disabled=${this.busy} aria-label=${`Want ${episodeCode(n, ep.episodeNumber)}`}
                    @change=${(e: Event) => this.want({ episodeIds: [ep.id], monitored: (e.target as HTMLInputElement).checked })}>
                <button class="ep" type="button" aria-expanded=${on ? 'true' : 'false'} aria-controls=${panel}
                    @click=${() => { this.expanded = this.flip(this.expanded, key); }}>
                    <span class="mono mute num">${episodeCode(n, ep.episodeNumber).slice(3)}</span>
                    <span class="what">
                        <span class="title">${ep.title || `Episode ${ep.episodeNumber}`}</span>
                        <span class="small mute">${metaLine(ep.airDate, quality, !ep.monitored && 'not monitored')}</span>
                    </span>
                    <span class="badge ${badge.tone}"><i class="dot ${badge.tone === 'signal' ? 'signal' : badge.tone === 'ok' ? 'ok' : badge.tone === 'mute' ? 'mute' : ''}"></i>${badge.label}</span>
                    <ds-icon name="next" class=${on ? 'turn' : ''}></ds-icon>
                </button>
                ${on ? html`<div id=${panel} class="panel wide"><episode-panel .showId=${this.showId} .season=${n} .episode=${ep.episodeNumber} .episodeId=${ep.id} .tick=${this.tick}></episode-panel></div>` : nothing}
            </li>`;
    }

    render() {
        if (!this.seasons.length) return html`<p class="mute">No seasons yet. They appear once ArrGo has the show's episode list.</p>`;
        return html`
            ${[...this.seasons].sort((a, b) => a.season.seasonNumber - b.season.seasonNumber).map(s => {
                const n = s.season.seasonNumber;
                const t = tally(s.episodes);
                return html`
                <details ?open=${this.open.has(n)} @toggle=${(e: Event) => { const o = (e.target as HTMLDetailsElement).open; if (o !== this.open.has(n)) this.open = this.flip(this.open, n, o); }}>
                    <summary>
                        <span class="sname">${seasonLabel(n)}</span>
                        <span class="small mute sum">${seasonSummary(t)}${s.season.monitored ? '' : ' · not monitored'}</span>
                        <ds-icon name="next" class="chev"></ds-icon>
                    </summary>
                    ${t.total > 0 ? html`<div class="range">
                        <span class="small mute">Episodes</span>
                        <input class="field num-in" type="number" min="1" inputmode="numeric" aria-label="From episode" .value=${this.range(n).from} @input=${(e: Event) => this.setRange(n, 'from', (e.target as HTMLInputElement).value)}>
                        <span class="small mute">to</span>
                        <input class="field num-in" type="number" min="1" inputmode="numeric" aria-label="To episode" .value=${this.range(n).to} @input=${(e: Event) => this.setRange(n, 'to', (e.target as HTMLInputElement).value)}>
                        <button class="btn sm" ?disabled=${this.busy} @click=${() => this.wantRange(n, true)}>Want</button>
                        <button class="btn sm ghost" ?disabled=${this.busy} @click=${() => this.wantRange(n, false)}>Don't want</button>
                    </div>` : nothing}
                    ${this.rangeError ? html`<p class="notice signal" role="alert">${this.rangeError}</p>` : nothing}
                    ${this.canCancel && t.total > 0 ? html`<div class="season-actions"><button class="btn sm danger" @click=${() => this.ask(n)}>Cancel ${seasonLabel(n).toLowerCase()}…</button></div>` : nothing}
                    ${s.episodes.length ? html`<ul>${[...s.episodes].sort((a, b) => a.episodeNumber - b.episodeNumber).map(ep => this.episode(s, ep))}</ul>` : html`<p class="small mute pad">No episodes listed.</p>`}
                </details>`;
            })}
            <ds-sheet heading=${this.target === null ? '' : `Cancel ${seasonLabel(this.target).toLowerCase()}?`} @close=${() => { this.target = null; this.error = ''; }}>
                Its episodes stop being wanted and anything in flight is cancelled. Partial downloads and anything already imported stay where they are.
                ${this.error ? html`<p class="notice signal" role="alert">${this.error}</p>` : nothing}
                <button slot="actions" class="btn ghost" @click=${() => this.sheet.close()}>Keep it going</button>
                <button slot="actions" class="btn primary" ?disabled=${this.busy} @click=${this.cancelSeason}>${this.busy ? 'Cancelling…' : 'Cancel season'}</button>
            </ds-sheet>
        `;
    }

    static styles = [base, touch, css`
        details { border-top: 1px solid var(--line); }
        details:last-of-type { border-bottom: 1px solid var(--line); }
        summary { display: flex; align-items: center; gap: 12px; min-height: 56px; cursor: pointer; list-style: none; }
        summary::-webkit-details-marker { display: none; }
        .sname { font-size: 1.0625rem; font-weight: 500; flex: none; }
        .sum { flex: 1; min-width: 0; text-align: right; }
        .chev { flex: none; color: var(--mute); transition: transform 0.15s; }
        details[open] > summary .chev { transform: rotate(90deg); }
        .season-actions { padding: 0 0 8px; }
        ul { display: flex; flex-direction: column; padding-bottom: 8px; }
        li { border-top: 1px solid var(--line); }
        li.row { display: grid; grid-template-columns: 28px minmax(0, 1fr); align-items: center; }
        .pick { width: 20px; height: 20px; margin: 0; accent-color: var(--ink); }
        .wide { grid-column: 1 / -1; }
        .range { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; padding: 0 0 12px; }
        .num-in { width: 72px; min-height: 40px; }
        li:first-child { border-top: 0; }
        .ep { display: grid; grid-template-columns: 32px minmax(0, 1fr) auto 20px; align-items: center; gap: 8px; width: 100%; min-height: 56px; padding: 6px 0; border: 0; background: none; text-align: left; cursor: pointer; border-radius: 8px; }
        .ep:hover { background: var(--wash); }
        .num { font-size: 0.75rem; }
        .what { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
        .title { font-size: 0.9375rem; font-weight: 500; overflow-wrap: anywhere; }
        .badge { display: inline-flex; align-items: center; gap: 6px; font-family: var(--mono); font-size: 0.6875rem; letter-spacing: 0.04em; text-transform: uppercase; color: var(--ink-2); white-space: nowrap; }
        .badge.signal { color: var(--signal); }
        .badge.mute { color: var(--mute); }
        .badge.ok { color: var(--ok); }
        .ep ds-icon { color: var(--mute); font-size: 1rem; transition: transform 0.15s; }
        .ep ds-icon.turn { transform: rotate(90deg); }
        .panel { padding: 0 0 4px 40px; }
        .pad { padding: 8px 0; }
        @media (max-width: 480px) { .panel { padding-left: 0; } }
    `];
}
