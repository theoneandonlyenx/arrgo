import { LitElement, html, css, nothing } from 'lit';
import { customElement, query, state } from 'lit/decorators.js';
import { API } from '../services/api';
import type { CutoffUnmetRecord, DownloadRow } from '../types';
import { base } from '../ds/base';
import { bucket, titleOf } from '../data/downloads';
import { routes } from '../data/routes';
import '../ds/icon';
import '../ds/sheet';
import '../ds/state';
import type { DsSheet } from '../ds/sheet';
import './IntentDetail';
import { SCOPES, SCOPE_COPY, TERMINAL_ATTEMPT, applyObservation, countsOf, cutoffRowOf, decisionsOf, healthOf, lineOf, markOf, meterOf, telemetryOf, trailOf, type Scope } from './activity/model';

const WIDE = '(min-width: 1100px)';
const POLL_MS = 5000;
const RECONNECT_MS = 5000;

@customElement('downloads-view')
export class ActivityView extends LitElement {
    @state() scope: Scope = 'active';
    @state() rows: DownloadRow[] = [];
    @state() counts: Record<Scope, number> = { active: 0, recent: 0, all: 0, cutoff: 0 };
    @state() cutoff: CutoffUnmetRecord[] = [];
    @state() searching = new Set<number>();   // intent ids, or 0 for "search all"
    @state() outcomes: Record<number, { text: string; bad: boolean }> = {};
    @state() loading = true;
    @state() failed = false;       // first load failed, nothing to show
    @state() stale = false;        // a refresh failed, showing the last known state
    @state() live: 'connecting' | 'live' | 'reconnecting' = 'connecting';
    @state() selected: DownloadRow | null = null;
    @state() wide = false;
    @state() flash = '';
    @state() flashBad = false;
    @query('ds-sheet') private sheet?: DsSheet;

    private loaded = false;
    private socket: WebSocket | null = null;
    private pollTimer?: number;
    private reconnectTimer?: number;
    private reloadTimer?: number;
    private flashTimer?: number;
    private media?: MediaQueryList;
    private readonly onMedia = () => { this.wide = !!this.media?.matches; };
    private readonly onChanged = () => {
        // intent-detail and the release picker both announce `changed`; one reload covers both.
        window.clearTimeout(this.reloadTimer);
        this.reloadTimer = window.setTimeout(() => { void this.load(true); this.say('Updated.'); }, 50);
    };
    // Poll even when nothing is active: new requests and searches only appear through a reload.
    private readonly onVisible = () => { if (document.visibilityState === 'visible') void this.load(true); };

    connectedCallback() {
        super.connectedCallback();
        this.media = window.matchMedia?.(WIDE);
        this.wide = !!this.media?.matches;
        this.media?.addEventListener?.('change', this.onMedia);
        window.addEventListener('changed', this.onChanged);
        document.addEventListener('visibilitychange', this.onVisible);
        void this.load();
        this.connect();
        this.pollTimer = window.setInterval(() => {
            if (document.visibilityState === 'visible') void this.load(true);
        }, POLL_MS);
    }

    disconnectedCallback() {
        super.disconnectedCallback();
        this.media?.removeEventListener?.('change', this.onMedia);
        window.removeEventListener('changed', this.onChanged);
        document.removeEventListener('visibilitychange', this.onVisible);
        for (const t of [this.pollTimer, this.reconnectTimer, this.reloadTimer, this.flashTimer]) window.clearTimeout(t);
        window.clearInterval(this.pollTimer);
        if (this.socket) { this.socket.onclose = null; this.socket.close(); this.socket = null; }
    }

    updated() {
        const sheet = this.sheet;
        if (!sheet) return;
        if (!this.wide && this.selected && !sheet.isOpen) sheet.show();
    }

    private say(text: string, bad = false) {
        this.flash = text;
        this.flashBad = bad;
        window.clearTimeout(this.flashTimer);
        this.flashTimer = window.setTimeout(() => { this.flash = ''; }, 4000);
    }

    private connect() {
        if (typeof WebSocket === 'undefined') return;
        const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
        const socket = new WebSocket(`${protocol}//${window.location.host}/api/admin/ws`);
        this.socket = socket;
        socket.onopen = () => { this.live = 'live'; void this.load(true); };
        socket.onmessage = event => {
            try { this.onMessage(JSON.parse(event.data)); } catch { /* a malformed frame is not worth a state change */ }
        };
        socket.onclose = () => {
            if (!this.isConnected) return;
            this.live = 'reconnecting';
            this.reconnectTimer = window.setTimeout(() => { if (this.isConnected) this.connect(); }, RECONNECT_MS);
        };
    }

    private onMessage(message: any) {
        const type = message?.type;
        if (type !== 'fulfillment.attempt.observed') {
            if (typeof type === 'string' && (type.startsWith('fulfillment.') || type.startsWith('Movie'))) void this.load(true);
            return;
        }
        const payload = message.payload;
        if (!payload?.intentId) return;
        if (TERMINAL_ATTEMPT.includes(payload.state)) { void this.load(true); return; }
        const { rows, matched } = applyObservation(this.rows, payload);
        this.rows = rows;
        this.keepSelection();
        if (!matched) void this.load(true);
    }

    async load(silent = false) {
        const scope = this.scope;
        if (!silent) { this.loading = true; this.failed = false; }
        try {
            // The cutoff chip counts from its own endpoint; outside that scope a failure there only leaves the chip as it was.
            const [list, wanted] = await Promise.all([
                API.downloads.list('all'),
                API.wanted.cutoff().catch(err => { if (scope === 'cutoff') throw err; return null; }),
            ]);
            const all = list || [];
            const rows = scope === 'all' || scope === 'cutoff' ? all : (await API.downloads.list(scope)) || [];
            if (scope !== this.scope) return;
            this.rows = scope === 'cutoff' ? [] : rows;
            if (wanted) this.cutoff = wanted.records || [];
            this.counts = { ...countsOf(all), cutoff: wanted ? wanted.total : this.counts.cutoff };
            this.loaded = true;
            this.failed = false;
            this.stale = false;
            this.keepSelection();
        } catch (err) {
            console.error(err);
            if (this.loaded) this.stale = true; else this.failed = true;
        } finally {
            if (scope === this.scope) this.loading = false;
        }
    }

    // Follow the selected request as it updates, and keep its last state when it leaves this scope.
    private keepSelection() {
        const id = this.selected?.intentId;
        if (id === undefined) return;
        const fresh = this.rows.find(r => r.intentId === id);
        if (fresh) this.selected = fresh;
    }

    private setScope(scope: Scope) {
        if (scope === this.scope) return;
        this.scope = scope;
        this.rows = [];
        this.cutoff = [];
        this.loaded = false;
        void this.load();
    }

    private select(row: DownloadRow) { this.selected = row; }

    private deselect() {
        this.selected = null;
        if (this.sheet?.isOpen) this.sheet.close();
    }

    private busy(id: number, on: boolean) {
        const next = new Set(this.searching);
        if (on) next.add(id); else next.delete(id);
        this.searching = next;
    }

    async searchCutoff(id: number) {
        if (this.searching.has(id)) return;
        this.busy(id, true);
        try {
            const { grabbed } = await API.wanted.searchCutoff(id);
            this.outcomes = { ...this.outcomes, [id]: { text: grabbed ? 'Upgrade grabbed' : 'Nothing better yet', bad: false } };
            void this.load(true);
        } catch {
            this.outcomes = { ...this.outcomes, [id]: { text: 'Search failed. Try again.', bad: true } };
        } finally { this.busy(id, false); }
    }

    async searchAllCutoff() {
        if (this.searching.has(0)) return;
        this.busy(0, true);
        try {
            const { queued } = await API.wanted.searchAllCutoff();
            this.say(`Queued ${queued} ${queued === 1 ? 'search' : 'searches'}`);
        } catch {
            this.say('Could not queue the searches. Try again.', true);
        } finally { this.busy(0, false); }
    }

    private cutoffItem(r: CutoffUnmetRecord) {
        const row = cutoffRowOf(r);
        const busy = this.searching.has(r.intentId);
        const outcome = this.outcomes[r.intentId];
        const body = html`
            <span class="head"><span class="title truncate">${row.title}</span></span>
            ${row.episode ? html`<span class="sub"><span class="line">${row.episode}</span></span>` : nothing}
            <span class="sub"><span class="line mono">${row.quality}</span>${row.profile ? html`<span class="mono">${row.profile}</span>` : nothing}</span>
            ${row.next || outcome ? html`<span class="sub"><span class="line ${outcome?.bad ? 'signal' : ''}" role="status">${outcome?.text ?? ''}</span>${row.next ? html`<span class="mono">${row.next}</span>` : nothing}</span>` : nothing}`;
        return html`<li class="cut">
            ${row.href ? html`<a class="item" href=${row.href}>${body}</a>` : html`<div class="item">${body}</div>`}
            <button type="button" class="btn sm" aria-busy=${busy ? 'true' : 'false'} ?disabled=${busy} aria-label="Search for an upgrade to ${row.title}" @click=${() => this.searchCutoff(r.intentId)}>${busy ? 'Searching…' : 'Search'}</button>
        </li>`;
    }

    private cutoffBody() {
        if (!this.cutoff.length) {
            const copy = SCOPE_COPY.cutoff;
            return html`<ds-state kind="empty" heading=${copy.heading} message=${copy.message}></ds-state>`;
        }
        const all = this.searching.has(0);
        return html`<section aria-label="Cutoff unmet">
            <div class="label-row"><span class="eyebrow">Below cutoff</span>
                <button type="button" class="btn sm ghost" aria-busy=${all ? 'true' : 'false'} ?disabled=${all} @click=${() => this.searchAllCutoff()}>${all ? 'Queuing…' : 'Search all'}</button></div>
            <ul>${this.cutoff.map(r => this.cutoffItem(r))}</ul>
        </section>`;
    }

    private onSheetClose() { if (!this.wide) this.selected = null; }

    private inspector(row: DownloadRow) {
        const health = healthOf(row);
        const telemetry = telemetryOf(row);
        const decisions = decisionsOf(row);
        return html`
            <div class="inspect">
                ${health ? html`<p class="health signal"><span class="eyebrow signal">Health</span> ${health}</p>` : nothing}
                ${telemetry.length ? html`<details>
                    <summary><span class="eyebrow">Transfer details</span></summary>
                    <dl class="kv mono">${telemetry.map(([k, v]) => html`<div><dt>${k}</dt><dd>${v}</dd></div>`)}</dl>
                </details>` : nothing}
                ${decisions.length ? html`<details>
                    <summary><span class="eyebrow">Release decisions</span><span class="eyebrow">${decisions.length}</span></summary>
                    <ol class="decisions">${decisions.map(d => html`<li>
                        <span class="d-kind ${d.hard ? 'signal' : ''}">${d.kind}</span>
                        <span class="d-route mono">${d.route}</span>
                        <span class="d-meta mono">${[d.scores, d.reason, d.state, d.at].filter(Boolean).join(' · ')}</span>
                    </li>`)}</ol>
                </details>` : nothing}
            </div>`;
    }

    private detail(row: DownloadRow) {
        return html`<intent-detail .row=${row}></intent-detail>${this.inspector(row)}`;
    }

    private item(row: DownloadRow) {
        const mark = markOf(row);
        const trail = trailOf(row);
        const meter = meterOf(row);
        const on = this.selected?.intentId === row.intentId;
        const needs = mark === 'signal';
        return html`<li><button type="button" class="item ${on ? 'selected' : ''}" aria-current=${on ? 'true' : 'false'} @click=${() => this.select(row)}>
            <span class="head">
                <i class="dot ${mark === 'signal' ? 'signal' : mark === 'ok' ? 'ok' : mark === 'mute' ? 'mute' : ''}" aria-hidden="true"></i>
                <span class="title truncate">${titleOf(row)}</span>
                ${trail.top ? html`<span class="mono top">${trail.top}</span>` : nothing}
            </span>
            <span class="sub">
                <span class="line ${needs ? 'signal' : ''}">${lineOf(row)}</span>
                ${trail.bottom ? html`<span class="mono">${trail.bottom}</span>` : nothing}
            </span>
            ${meter !== null ? html`<span class="meter" role="progressbar" aria-label="${titleOf(row)} progress" aria-valuemin="0" aria-valuemax="100" aria-valuenow=${meter}><i style="width:${meter}%"></i></span>` : nothing}
        </button></li>`;
    }

    private section(label: string, rows: DownloadRow[], signal = false) {
        if (!rows.length) return nothing;
        return html`<section aria-label=${label}>
            <div class="label-row"><span class="eyebrow ${signal ? 'signal' : ''}">${label}</span><span class="eyebrow ${signal ? 'signal' : ''}">${rows.length}</span></div>
            <ul>${rows.map(r => this.item(r))}</ul>
        </section>`;
    }

    private body() {
        if (this.failed) return html`<ds-state kind="error" heading="Activity did not load" message="Check your connection, then try again."><button class="btn" @click=${() => this.load()}>Try again</button></ds-state>`;
        if (this.loading && !(this.scope === 'cutoff' ? this.cutoff : this.rows).length) return html`<ds-state kind="loading" heading="Loading activity"></ds-state>`;
        if (this.scope === 'cutoff') return this.cutoffBody();
        if (!this.rows.length) {
            const copy = SCOPE_COPY[this.scope];
            return html`<ds-state kind="empty" heading=${copy.heading} message=${copy.message}>
                ${this.scope !== 'all' ? html`<button class="btn" @click=${() => this.setScope('all')}>Show all requests</button>` : nothing}
            </ds-state>`;
        }
        const b = bucket(this.rows);
        return html`${this.section('Needs you', b.needs, true)}${this.section('On its way', b.moving)}${this.section('Finished', b.done)}`;
    }

    private notices() {
        return html`
            ${this.live === 'reconnecting' ? html`<p class="notice" role="status"><span class="eyebrow">Reconnecting</span> Live updates dropped. The list still refreshes every few seconds while something is moving.</p>` : nothing}
            ${this.stale ? html`<p class="notice" role="status">Could not refresh. Showing the last known state. <button class="btn sm ghost" @click=${() => this.load(true)}>Retry</button></p>` : nothing}
            <p class="flash ${this.flashBad ? 'signal' : ''}" role="status" aria-live="polite">${this.flash}</p>`;
    }

    render() {
        const sel = this.selected;
        return html`
            <div class="page ${this.wide ? 'wide' : ''}">
                <main>
                    <div class="top">
                        <h1 class="display">Activity</h1>
                        <button type="button" class="btn round ghost" aria-label="Refresh" aria-busy=${this.loading ? 'true' : 'false'} @click=${() => this.load()}><ds-icon name="refresh"></ds-icon></button>
                    </div>
                    <nav class="tabs" aria-label="Activity sections">
                        <a class="tab" href=${routes.activity} aria-current="page">Downloads</a>
                        <a class="tab" href=${routes.logs}>Logs</a>
                    </nav>
                    <div class="chips" role="group" aria-label="Show">
                        ${SCOPES.map(s => html`<button type="button" class="chip" aria-pressed=${this.scope === s.id ? 'true' : 'false'} @click=${() => this.setScope(s.id)}>${s.label}<span class="mono n">${this.counts[s.id]}</span></button>`)}
                    </div>
                    ${this.notices()}
                    ${this.body()}
                </main>
                ${this.wide ? html`<aside aria-label="Request detail">
                    ${sel ? html`<div class="pane">
                        <button type="button" class="btn round ghost close" aria-label="Close detail" @click=${this.deselect}><ds-icon name="close"></ds-icon></button>
                        ${this.detail(sel)}
                    </div>` : html`<p class="pane hint">Pick a request to see what ArrGo did and what you can do.</p>`}
                </aside>` : html`<ds-sheet heading=${sel ? titleOf(sel) : 'Request'} @close=${this.onSheetClose}>${sel ? this.detail(sel) : nothing}</ds-sheet>`}
            </div>`;
    }

    static styles = [base, css`
        :host { min-height: 100%; }
        .page { padding: 24px 16px calc(88px + env(safe-area-inset-bottom)); }
        .top { display: flex; align-items: flex-end; justify-content: space-between; gap: 12px; }
        .top .btn { margin-bottom: 2px; }
        .tabs { margin-top: 20px; }
        .chips { display: flex; flex-wrap: wrap; gap: 8px; margin: 16px 0 20px; }
        .chip { min-height: 44px; }
        .chip .n { font-size: 0.75rem; opacity: 0.8; }
        section { margin-top: 24px; }
        section:first-of-type { margin-top: 0; }
        li { margin-bottom: 2px; }
        .item { display: block; width: 100%; padding: 12px 16px 14px; border: 1px solid transparent; border-radius: var(--card); background: none; text-align: left; cursor: pointer; }
        .item:hover { background: var(--wash); }
        .item.selected { background: var(--raised); border-color: var(--line-2); }
        .head { display: flex; align-items: center; gap: 12px; min-width: 0; }
        .head .title { flex: 1; display: block; }
        .head .top { font-size: 0.8125rem; color: var(--ink-2); }
        .sub { display: flex; align-items: baseline; justify-content: space-between; gap: 12px; margin: 2px 0 0 20px; font-size: 0.875rem; color: var(--mute); }
        .sub .line { min-width: 0; overflow-wrap: anywhere; }
        .sub .mono { flex: none; font-size: 0.8125rem; }
        .item .meter { margin: 10px 0 0 20px; height: 2px; }
        .notice { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin: 0 0 16px; }
        .flash { min-height: 0; margin: 0; font-size: 0.875rem; color: var(--ok); }
        .flash.signal { color: var(--signal); }
        .flash:empty { display: none; }
        .cut { display: flex; align-items: center; gap: 8px; }
        .cut .item { flex: 1; min-width: 0; }
        .cut .sub { margin-left: 0; }
        .cut .btn { flex: none; margin-right: 8px; }
        .label-row { align-items: center; }
        .hint { color: var(--mute); max-width: 32ch; line-height: 1.45; }

        .inspect { display: grid; gap: 4px; margin-top: 20px; }
        .health { margin: 0 0 8px; font-size: 0.9375rem; }
        details { border-top: 1px solid var(--line); }
        summary { display: flex; justify-content: space-between; align-items: center; min-height: 44px; cursor: pointer; list-style: none; }
        summary::-webkit-details-marker { display: none; }
        summary::after { content: none; }
        .kv { display: grid; padding-bottom: 12px; }
        .kv div { display: flex; justify-content: space-between; gap: 16px; padding: 5px 0; border-bottom: 1px solid var(--line); }
        .kv dt { color: var(--mute); }
        .kv dd { text-align: right; overflow-wrap: anywhere; }
        .decisions { display: grid; gap: 14px; padding: 4px 0 14px; }
        .decisions li { display: grid; gap: 2px; font-size: 0.875rem; }
        .d-kind { font-weight: 500; }
        .d-route { overflow-wrap: anywhere; }
        .d-meta { color: var(--mute); overflow-wrap: anywhere; }

        @media (min-width: 900px) {
            .page { padding: 0; }
            main { padding: 28px 40px 40px; }
            .chip { min-height: 36px; }
        }
        @media (min-width: 1100px) {
            .page.wide { display: grid; grid-template-columns: minmax(0, 1fr) 420px; min-height: 100vh; }
            aside { background: var(--raised); border-left: 1px solid var(--line); }
            .pane { position: sticky; top: 0; max-height: 100vh; overflow: auto; padding: 28px 32px; }
            .close { position: absolute; top: 16px; right: 16px; }
        }
    `];
}
