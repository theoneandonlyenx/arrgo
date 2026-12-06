import { LitElement, html, css, nothing } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import { API } from '../services/api';
import { base } from '../ds/base';
import { routes } from '../data/routes';
import '../ds/icon';
import '../ds/state';
import { filterLogs, stamp, type LogEntry } from './activity/model';

const POLL_MS = 5000;

@customElement('logs-view')
export class LogsView extends LitElement {
    @state() logs: LogEntry[] = [];
    @state() loading = true;
    @state() errorsOnly = false;
    @state() term = '';
    @state() open = new Set<number>();
    @state() error = '';
    private timer?: number;

    connectedCallback() {
        super.connectedCallback();
        void this.fetch();
        this.timer = window.setInterval(() => { if (document.visibilityState === 'visible') void this.fetch(true); }, POLL_MS);
    }

    disconnectedCallback() {
        super.disconnectedCallback();
        window.clearInterval(this.timer);
    }

    async fetch(silent = false) {
        const errorsOnly = this.errorsOnly;
        if (!silent) this.loading = true;
        try {
            const res = await API.get<{ logs: LogEntry[] }>(`/admin/system/logs?level=${errorsOnly ? 'ERROR' : ''}&limit=100`);
            if (errorsOnly !== this.errorsOnly) return;
            this.logs = res?.logs || [];
            this.error = '';
        } catch (err) {
            console.error('Failed to fetch logs:', err);
            this.error = err instanceof Error && err.message ? err.message : 'Request failed';
        } finally {
            if (errorsOnly === this.errorsOnly) this.loading = false;
        }
    }

    private setErrorsOnly(on: boolean) {
        if (on === this.errorsOnly) return;
        this.errorsOnly = on;
        this.logs = [];
        void this.fetch();
    }

    private toggle(id: number) {
        const next = new Set(this.open);
        if (!next.delete(id)) next.add(id);
        this.open = next;
    }

    private entry(log: LogEntry) {
        const err = log.level === 'ERROR';
        const open = this.open.has(log.id);
        const id = `log-${log.id}`;
        const head = html`
            <span class="when mono"><time datetime=${log.created_at}>${stamp(log.created_at)}</time></span>
            <span class="lvl mono ${err ? 'signal' : ''}">${log.level}</span>
            <span class="msg mono">${log.message}</span>
            <span class="who mono mute">${[log.component, log.source].filter(Boolean).join(' · ')}</span>`;
        return html`<li class="entry ${err ? 'err' : ''}">
            ${log.details
                ? html`<button type="button" class="head" aria-expanded=${String(open)} aria-controls=${id} @click=${() => this.toggle(log.id)}>${head}<ds-icon name=${open ? 'close' : 'next'}></ds-icon><span class="sr-only">${open ? 'Hide details' : 'Show details'}</span></button>
                    ${open ? html`<pre id=${id}>${log.details}</pre>` : nothing}`
                : html`<div class="head">${head}</div>`}
        </li>`;
    }

    private body() {
        if (!this.logs.length) {
            if (this.error) return html`<ds-state kind="error" heading="Logs did not load" message=${this.error}><button class="btn" @click=${() => this.fetch()}>Try again</button></ds-state>`;
            if (this.loading) return html`<ds-state kind="loading" heading="Loading logs"></ds-state>`;
            return html`<ds-state kind="empty" heading="No log entries" message=${this.errorsOnly ? 'No errors in the latest 100 entries.' : 'Nothing has been logged yet.'}></ds-state>`;
        }
        const visible = filterLogs(this.logs, this.term);
        return html`
            ${this.error ? html`<p class="notice" role="status"><span class="eyebrow">Reconnecting</span> Showing the last loaded entries while retrying. <button class="btn sm ghost" @click=${() => this.fetch()}>Retry now</button></p>` : nothing}
            ${visible.length
                ? html`<ol aria-label="Log entries">${visible.map(l => this.entry(l))}</ol>`
                : html`<ds-state kind="empty" heading="No matches" message="No entry in the latest 100 matches this search."><button class="btn" @click=${() => { this.term = ''; }}>Clear search</button></ds-state>`}`;
    }

    render() {
        return html`
            <div class="page">
                <div class="top">
                    <h1 class="display">Activity</h1>
                    <button type="button" class="btn round ghost" aria-label="Refresh" aria-busy=${this.loading ? 'true' : 'false'} @click=${() => this.fetch()}><ds-icon name="refresh"></ds-icon></button>
                </div>
                <nav class="tabs" aria-label="Activity sections">
                    <a class="tab" href=${routes.activity}>Downloads</a>
                    <a class="tab" href=${routes.logs} aria-current="page">Logs</a>
                </nav>
                <div class="tools">
                    <div class="chips" role="group" aria-label="Level">
                        <button type="button" class="chip" aria-pressed=${String(!this.errorsOnly)} @click=${() => this.setErrorsOnly(false)}>All</button>
                        <button type="button" class="chip" aria-pressed=${String(this.errorsOnly)} @click=${() => this.setErrorsOnly(true)}>Errors</button>
                    </div>
                    <input class="field" type="search" aria-label="Filter log entries" placeholder="Filter entries" autocomplete="off" .value=${this.term} @input=${(e: Event) => { this.term = (e.target as HTMLInputElement).value; }}>
                </div>
                <p class="eyebrow cap">Latest 100 · every 5 s</p>
                ${this.body()}
            </div>`;
    }

    static styles = [base, css`
        .page { padding: 24px 16px calc(88px + env(safe-area-inset-bottom)); }
        .top { display: flex; align-items: flex-end; justify-content: space-between; gap: 12px; }
        .tabs { margin-top: 20px; }
        .tools { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; margin: 16px 0 12px; }
        .chips { display: flex; gap: 8px; }
        .chip { min-height: 44px; }
        .tools .field { flex: 1 1 220px; min-height: 44px; }
        .cap { margin: 0 0 8px; }
        .notice { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-bottom: 12px; }
        ol { border-top: 1px solid var(--line); }
        .entry { border-bottom: 1px solid var(--line); }
        .head { display: grid; grid-template-columns: auto 1fr auto; gap: 2px 12px; align-items: baseline; width: 100%; padding: 12px 0; border: 0; background: none; text-align: left; }
        button.head { cursor: pointer; min-height: 44px; }
        button.head:hover { background: var(--wash); }
        .when { color: var(--mute); }
        .lvl { font-size: 0.75rem; letter-spacing: 0.06em; color: var(--mute); }
        .lvl.signal { font-weight: 500; }
        .msg { grid-column: 1 / -1; line-height: 1.5; white-space: pre-wrap; overflow-wrap: anywhere; color: var(--ink); }
        .entry.err .msg { color: var(--signal); }
        .who { grid-column: 1 / -1; font-size: 0.75rem; overflow-wrap: anywhere; }
        .head ds-icon { grid-row: 1; grid-column: 3; align-self: center; font-size: 1rem; color: var(--mute); }
        pre { margin: 0 0 12px; padding: 12px 14px; border-radius: var(--tile); background: var(--wash); font-family: var(--mono); font-size: 0.75rem; line-height: 1.5; white-space: pre-wrap; overflow-wrap: anywhere; max-height: 50vh; overflow: auto; }
        @media (min-width: 900px) {
            .page { padding: 28px 40px 40px; }
            .chip { min-height: 36px; }
            .tools .field { min-height: 40px; max-width: 320px; }
            .head { grid-template-columns: 96px 56px minmax(0, 1fr) 200px 24px; align-items: baseline; padding: 10px 8px; }
            .msg { grid-column: auto; }
            .who { grid-column: auto; text-align: right; }
            .head ds-icon { grid-column: 5; }
            .head > .who + ds-icon { grid-row: 1; }
        }
    `];
}
