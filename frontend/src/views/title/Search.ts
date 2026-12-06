import { LitElement, html, css, nothing } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { base } from '../../ds/base';
import '../../ds/state';
import { API } from '../../services/api';
import { candidateReason, durationLabel, errorKindLabel, fmtScore, nextActionLabel } from '../../services/format';
import type { CandidateReservoirEntry, SearchQueryAttempt } from '../../types';
import { whenLabel } from './state';
import { touch } from './touch';

export function searchSummary(a: SearchQueryAttempt): string {
    const n = a.indexers?.length ?? 0;
    const where = `${n} ${n === 1 ? 'indexer' : 'indexers'}`;
    const found = a.candidateCount > 0 ? `${a.candidateCount} ${a.candidateCount === 1 ? 'release' : 'releases'}` : 'nothing';
    return `Searched ${where}, found ${found}.`;
}

export const searchFailures = (a: SearchQueryAttempt): string[] =>
    Object.entries(a.errors ?? {}).map(([indexer, kind]) => `${indexer} ${errorKindLabel(kind) || 'reported an error'}`);

type Load<T> = { status: 'idle' | 'loading' | 'error' | 'ready'; items: T[] };
const idle = <T>(): Load<T> => ({ status: 'idle', items: [] });

@customElement('title-search')
export class TitleSearch extends LitElement {
    @property({ type: Number }) intentId = 0;
    @state() private running: '' | 'search' | 'refresh' = '';
    @state() private message = '';
    @state() private bad = false;
    @state() private history: Load<SearchQueryAttempt> = idle();
    @state() private pool: Load<CandidateReservoirEntry> = idle();
    private seen = 0;

    protected willUpdate(changed: Map<string, unknown>) {
        if (changed.has('intentId') && this.intentId !== this.seen) {
            this.seen = this.intentId;
            this.history = idle();
            this.pool = idle();
            this.message = '';
        }
    }

    private async run(kind: 'search' | 'refresh') {
        if (this.running || !this.intentId) return;
        this.running = kind;
        this.message = '';
        try {
            await (kind === 'search' ? API.fulfillment.search(this.intentId) : API.fulfillment.refresh(this.intentId));
            this.bad = false;
            this.message = kind === 'search' ? 'Searching again. New releases show up above.' : 'Checked the known releases again.';
            if (this.history.status !== 'idle') void this.loadHistory();
            if (this.pool.status !== 'idle') void this.loadPool();
        } catch {
            this.bad = true;
            this.message = 'That did not go through. Nothing was changed.';
        } finally {
            this.running = '';
            this.dispatchEvent(new CustomEvent('changed', { bubbles: true, composed: true }));
        }
    }

    private async loadHistory() {
        const id = this.intentId;
        this.history = { status: 'loading', items: this.history.items };
        try { const items = (await API.fulfillment.history(id)) ?? []; if (id === this.intentId) this.history = { status: 'ready', items }; }
        catch { if (id === this.intentId) this.history = { status: 'error', items: [] }; }
    }

    private async loadPool() {
        const id = this.intentId;
        this.pool = { status: 'loading', items: this.pool.items };
        try { const items = (await API.fulfillment.reservoir(id)) ?? []; if (id === this.intentId) this.pool = { status: 'ready', items }; }
        catch { if (id === this.intentId) this.pool = { status: 'error', items: [] }; }
    }

    private opened(event: Event, load: Load<unknown>, fn: () => void) {
        if ((event.target as HTMLDetailsElement).open && load.status === 'idle') fn();
    }

    private region<T>(load: Load<T>, retry: () => void, empty: string, body: (items: T[]) => unknown) {
        if (load.status === 'loading' && !load.items.length) return html`<ds-state kind="loading" heading="Loading…"></ds-state>`;
        if (load.status === 'error') return html`<ds-state kind="error" heading="Could not load this"><button class="btn sm" @click=${retry}>Try again</button></ds-state>`;
        if (load.status === 'ready' && !load.items.length) return html`<p class="small mute pad">${empty}</p>`;
        return body(load.items);
    }

    render() {
        if (!this.intentId) return nothing;
        return html`
            <div class="tools">
                <button class="btn sm" ?disabled=${!!this.running} @click=${() => this.run('search')}>${this.running === 'search' ? 'Searching…' : 'Search again'}</button>
                <button class="btn sm ghost" ?disabled=${!!this.running} @click=${() => this.run('refresh')}>${this.running === 'refresh' ? 'Checking…' : 'Re-check releases'}</button>
            </div>
            ${this.message ? html`<p class="notice small ${this.bad ? 'signal' : ''}" role="status">${this.message}</p>` : nothing}

            <details @toggle=${(e: Event) => this.opened(e, this.history, () => this.loadHistory())}>
                <summary>Search history</summary>
                ${this.region(this.history, () => this.loadHistory(), 'ArrGo has not searched yet.', items => html`<ol class="log">${[...items].reverse().map(a => html`
                    <li>
                        <span class="mono mute when">${whenLabel(a.finishedAt || a.startedAt)}</span>
                        <span class="what">
                            <span class="mono q">${a.query}</span>
                            <span class="small">${searchSummary(a)}${a.nextAction ? ` ${nextActionLabel(a.nextAction)}.` : ''}</span>
                            ${searchFailures(a).map(f => html`<span class="small mute">${f}.</span>`)}
                            <span class="small mute">${durationLabel(a.durationMs)}</span>
                        </span>
                    </li>`)}</ol>`)}
            </details>

            <details @toggle=${(e: Event) => this.opened(e, this.pool, () => this.loadPool())}>
                <summary>Releases ArrGo is keeping</summary>
                ${this.region(this.pool, () => this.loadPool(), 'No releases are being kept yet.', items => html`<ol class="log">${items.map(r => html`
                    <li>
                        <span class="mono mute when">#${r.rank}</span>
                        <span class="what">
                            <span class="q mono">${r.title}</span>
                            <span class="small mute">score ${fmtScore(r.score)}${r.accepted ? '' : ` · ${candidateReason(r.rejectReason)}`}${r.indexers?.length ? ` · ${r.indexers.join(', ')}` : ''}</span>
                        </span>
                    </li>`)}</ol>`)}
            </details>
        `;
    }

    static styles = [base, touch, css`
        .tools { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 14px; }
        .notice { margin-top: 10px; }
        details { margin-top: 6px; }
        summary { display: flex; align-items: center; min-height: 44px; font-size: 0.875rem; color: var(--mute); cursor: pointer; }
        summary:hover { color: var(--ink); }
        .pad { padding: 4px 0 8px; }
        ds-state { margin: 0 -16px; }
        .log { display: flex; flex-direction: column; gap: 12px; padding: 4px 0 8px; }
        .log li { display: flex; gap: 12px; }
        .when { flex: none; width: 48px; padding-top: 2px; font-size: 0.75rem; }
        .what { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
        .q { overflow-wrap: anywhere; font-size: 0.8125rem; }
    `];
}
