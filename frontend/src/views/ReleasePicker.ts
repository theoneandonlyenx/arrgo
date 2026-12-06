import { LitElement, html, css, nothing } from 'lit';
import { customElement, query, state } from 'lit/decorators.js';
import { API } from '../services/api';
import type { DownloadRow, EpisodeOperations, MovieCandidate, MovieOperations, SearchQueryAttempt } from '../types';
import { candidateReason, downloadComponentLabel, downloadDispositionLabel, durationLabel, errorKindLabel, fmtScore, formatETA, nextActionLabel, scoreLabel } from '../services/format';
import { titleOf } from '../data/downloads';
import { base } from '../ds/base';
import '../ds/icon';
import '../ds/sheet';
import '../ds/state';
import type { DsSheet } from '../ds/sheet';

type Ops = MovieOperations | EpisodeOperations;

const signed = (n: number) => `${n > 0 ? '+' : ''}${fmtScore(n)}`;

// Size and seeds ride in the details of those score components.
export function factsOf(c: MovieCandidate): string[] {
    return (c.components ?? []).filter(x => ['size', 'swarm', 'swarm_viability'].includes(x.name) && x.detail).map(x => x.detail);
}

export function whyOf(c: MovieCandidate): string[] {
    return [...(c.components ?? [])].filter(x => x.score > 0).sort((a, b) => b.score - a.score).slice(0, 3).map(x => scoreLabel(x.name));
}

const isEpisode = (row: DownloadRow) => !row.movie && !!(row.show && row.episode);
const loadOps = (row: DownloadRow): Promise<Ops> => row.movie
    ? API.movies.operations(row.movie.id)
    : API.shows.episodeOperations(row.show!.id, row.episode!.season, row.episode!.episode);

// Singleton: picker.open(row); fires `changed` (bubbles, composed) after a release was applied.
@customElement('release-picker')
export class ReleasePicker extends LitElement {
    @state() row: DownloadRow | null = null;
    @state() ops: Ops | null = null;
    @state() loading = false;
    @state() error = '';          // the releases could not load
    @state() notice = '';         // an apply failed or the title moved on
    @state() confirming: number | null = null;   // candidate rank awaiting confirmation
    @state() applying: number | null = null;
    @state() done = false;
    @state() history: SearchQueryAttempt[] | null = null;
    @state() historyError = false;
    @query('ds-sheet') private sheet!: DsSheet;
    private token = 0;

    async open(row: DownloadRow) {
        this.row = row;
        this.ops = null; this.error = ''; this.notice = ''; this.confirming = null; this.applying = null; this.done = false;
        this.history = null; this.historyError = false;
        await this.updateComplete;
        await this.sheet.updateComplete;
        this.sheet.show();
        await this.load();
    }

    private async load() {
        const row = this.row;
        if (!row) return;
        if (!row.movie && !isEpisode(row)) { this.error = 'This request has no title to choose a release for.'; return; }
        const token = ++this.token;
        this.loading = true; this.error = '';
        try {
            const [ops, history] = await Promise.all([
                loadOps(row),
                API.fulfillment.history(row.intentId).catch(() => { if (token === this.token) this.historyError = true; return null; }),
            ]);
            if (token !== this.token) return;
            this.ops = ops;
            this.history = history || [];
        } catch {
            if (token === this.token) this.error = 'Could not load release options.';
        } finally {
            if (token === this.token) this.loading = false;
        }
    }

    private onClose() { this.token++; this.row = null; this.ops = null; this.confirming = null; this.loading = false; }

    private async apply(rank: number) {
        const row = this.row, ops = this.ops;
        if (!row || !ops || this.applying !== null) return;
        this.applying = rank; this.notice = '';
        const version = ops.version ?? 0;
        try {
            if (row.movie) await API.movies.operate(row.movie.id, 'choose_candidate', version, rank);
            else await API.shows.applyEpisodeOperation(row.show!.id, row.episode!.season, row.episode!.episode, 'choose_candidate', version, rank);
            this.done = true; this.confirming = null;
            this.dispatchEvent(new CustomEvent('changed', { bubbles: true, composed: true }));
        } catch (err) {
            const stale = err instanceof Error && err.message.includes('stale');
            this.notice = stale
                ? `This ${row.movie ? 'movie' : 'episode'} changed before your choice was applied. These are the current releases.`
                : 'That did not go through. Nothing was assumed.';
            this.confirming = null;
            await this.load();
            this.dispatchEvent(new CustomEvent('changed', { bubbles: true, composed: true }));
        } finally { this.applying = null; }
    }

    private score(c: MovieCandidate) {
        const parts = (c.components ?? []).filter(x => x.score !== 0);
        const dl = (c.downloadComponents ?? []).filter(x => x.score !== 0);
        const hasDl = c.downloadScore !== undefined || dl.length || c.downloadDisposition;
        if (!parts.length && !hasDl) return nothing;
        return html`<details>
            <summary><span class="eyebrow">Score ${fmtScore(c.score)}</span></summary>
            <dl class="kv">${parts.map(x => html`<div><dt>${scoreLabel(x.name)}</dt><dd>${signed(x.score)}</dd></div>`)}</dl>
            ${hasDl ? html`<div class="dl">
                <p class="mono">${c.downloadDisposition ? downloadDispositionLabel(c.downloadDisposition) : ''}${c.downloadScore !== undefined ? ` · download score ${fmtScore(c.downloadScore)}` : ''}</p>
                ${c.cooldownUntil ? html`<p class="mono mute">Can be reused after ${new Date(c.cooldownUntil).toLocaleString()}</p>` : nothing}
                ${c.predictedRemainingSeconds ? html`<p class="mono mute">Would finish in about ${formatETA(c.predictedRemainingSeconds)}</p>` : nothing}
                <dl class="kv">${dl.map(x => html`<div><dt>${downloadComponentLabel(x.name)}</dt><dd>${signed(x.score)}</dd></div>`)}</dl>
            </div>` : nothing}
        </details>`;
    }

    private candidate(c: MovieCandidate) {
        const facts = factsOf(c);
        const why = whyOf(c);
        const row = this.row!;
        const busy = this.applying !== null;
        return html`<li class="cand">
            <p class="name mono">${c.title}</p>
            <p class="facts mono mute">${[...facts, `score ${fmtScore(c.score)}`].join(' · ')}</p>
            ${c.accepted
                ? html`<p class="why small">${why.length ? `Ranks well for: ${why.join(', ').toLowerCase()}.` : 'Matches your quality profile.'}</p>`
                : html`<p class="why small mute">Rejected: ${candidateReason(c.reason)}</p>`}
            ${this.score(c)}
            ${c.selectable ? (this.confirming === c.rank
                ? html`<div class="confirm" role="group" aria-label="Confirm release">
                    <p class="small">Use this release for ${titleOf(row)}? ArrGo will switch to it.</p>
                    <div class="acts">
                        <button type="button" class="btn primary" ?disabled=${busy} @click=${() => this.apply(c.rank)}>${busy ? 'Applying…' : 'Confirm'}</button>
                        <button type="button" class="btn ghost" ?disabled=${busy} @click=${() => { this.confirming = null; }}>Not now</button>
                    </div></div>`
                : html`<div class="acts"><button type="button" class="btn primary sm" ?disabled=${busy} @click=${() => { this.confirming = c.rank; }}>Use this release</button></div>`)
                : nothing}
        </li>`;
    }

    private runs() {
        if (this.historyError) return html`<p class="small mute">Could not load search history.</p>`;
        if (!this.history) return nothing;
        if (!this.history.length) return html`<details class="top"><summary><span class="eyebrow">Search runs</span><span class="eyebrow">0</span></summary><p class="small mute pad">No searches recorded yet.</p></details>`;
        return html`<details class="top">
            <summary><span class="eyebrow">Search runs</span><span class="eyebrow">${this.history.length}</span></summary>
            <ol class="runs">${[...this.history].reverse().map(a => {
                const errs = Object.entries(a.errors ?? {});
                return html`<li>
                    <p class="mono">${a.query}${a.page > 1 ? ` · page ${a.page}` : ''} <span class="mute">${durationLabel(a.durationMs)}</span></p>
                    <p class="small mute">${a.indexers.length ? a.indexers.join(', ') : 'No indexers contacted'} · ${a.candidateCount} ${a.candidateCount === 1 ? 'candidate' : 'candidates'}${a.nextAction ? ` · ${nextActionLabel(a.nextAction)}` : ''}</p>
                    ${errs.length ? html`<p class="small mute">${errs.map(([n, k]) => `${n} ${errorKindLabel(k)}`).join(' · ')}</p>` : nothing}
                </li>`;
            })}</ol>
        </details>`;
    }

    private body() {
        if (this.done) return html`<ds-state kind="empty" heading="Release chosen" message="ArrGo is switching to it. Progress shows up in Activity."><button type="button" class="btn primary" @click=${() => this.sheet.close()}>Done</button></ds-state>`;
        if (this.error) return html`<ds-state kind="error" heading="Releases did not load" message=${this.error}><button type="button" class="btn" @click=${() => this.load()}>Try again</button></ds-state>`;
        if (this.loading && !this.ops) return html`<ds-state kind="loading" heading="Finding releases"></ds-state>`;
        const ops = this.ops;
        if (!ops) return nothing;
        const q = ops.quality?.profile;
        const picks = ops.candidates ?? [];
        return html`
            ${this.notice ? html`<p class="notice" role="alert">${this.notice}</p>` : nothing}
            ${q ? html`<p class="small mute">Quality target: ${q}.${ops.quality.explanation ? ` ${ops.quality.explanation}` : ''}</p>` : nothing}
            ${ops.attempt?.release ? html`<p class="small">Now: <span class="mono">${ops.attempt.release}</span></p>` : nothing}
            ${picks.length
                ? html`<ul class="cands" aria-label="Releases">${picks.map(c => this.candidate(c))}</ul>`
                : html`<ds-state kind="empty" heading="No other releases yet" message="ArrGo keeps searching. Come back after the next search."></ds-state>`}
            ${this.runs()}`;
    }

    render() {
        return html`<ds-sheet heading="Choose a release" @close=${this.onClose}>
            ${this.row ? html`<p class="what title">${titleOf(this.row)}</p>` : nothing}
            ${this.body()}
        </ds-sheet>`;
    }

    static styles = [base, css`
        :host { display: contents; }
        .what { margin-bottom: 8px; color: var(--ink); }
        .small { font-size: 0.875rem; line-height: 1.45; }
        .notice { margin: 8px 0; }
        .cands { display: grid; margin-top: 12px; border-top: 1px solid var(--line); }
        .cand { display: grid; gap: 6px; padding: 16px 0; border-bottom: 1px solid var(--line); }
        .name { font-size: 0.8125rem; line-height: 1.45; color: var(--ink); overflow-wrap: anywhere; }
        .facts { font-size: 0.75rem; }
        .acts { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 4px; }
        .confirm { display: grid; gap: 8px; margin-top: 4px; padding: 12px 14px; border-radius: var(--card); background: var(--wash); }
        details { border-top: 1px solid var(--line); }
        .cand details { border: 0; }
        summary { display: flex; justify-content: space-between; align-items: center; min-height: 36px; cursor: pointer; list-style: none; }
        summary::-webkit-details-marker { display: none; }
        .kv { display: grid; padding-bottom: 8px; font-size: 0.8125rem; }
        .kv div { display: flex; justify-content: space-between; gap: 16px; padding: 4px 0; border-bottom: 1px solid var(--line); }
        .kv dt { color: var(--mute); }
        .kv dd { font-family: var(--mono); font-variant-numeric: tabular-nums; text-align: right; }
        .dl { display: grid; gap: 2px; padding-bottom: 8px; }
        .runs { display: grid; gap: 12px; padding: 4px 0 12px; }
        .pad { padding: 0 0 12px; }
        details.top { margin-top: 16px; }
    `];
}
