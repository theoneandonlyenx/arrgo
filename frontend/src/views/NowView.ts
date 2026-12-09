import { LitElement, html, css, nothing, type TemplateResult } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import type { DownloadRow } from '../types';
import { base } from '../ds/base';
import '../ds/icon';
import '../ds/state';
import '../ds/search-pill';
import './IntentDetail';
import { bucket, etaOf, hrefOf, liveMeta, loadDownloads, progressOf, reasonOf, titleOf, type Buckets } from '../data/downloads';
import { routes } from '../data/routes';

const WIDE = '(min-width: 1180px)';

export function summaryOf(b: Buckets): string {
    const need = b.needs.length;
    const first = need === 0 ? 'Nothing needs you.' : need === 1 ? 'One thing needs you.' : `${need} things need you.`;
    const n = b.moving.length;
    const second = n === 0 ? '' : n === 1 ? ' One is on its way.' : ` ${n} are on their way.`;
    return first + second;
}

@customElement('now-view')
export class NowView extends LitElement {
    @state() private rows: DownloadRow[] = [];
    @state() private loading = true;
    @state() private failed = false;
    @state() private selected: number | null = null;
    @state() private wide = false;

    private timer: number | null = null;
    private media = typeof matchMedia === 'function' ? matchMedia(WIDE) : null;
    private onMedia = () => { this.wide = !!this.media?.matches; };

    connectedCallback() {
        super.connectedCallback();
        this.wide = !!this.media?.matches;
        this.media?.addEventListener?.('change', this.onMedia);
        void this.load();
        this.timer = window.setInterval(() => {
            // Poll even when nothing is active: a new request only appears through this reload.
            if (document.visibilityState === 'visible') void this.load(true);
        }, 10000);
    }

    disconnectedCallback() {
        super.disconnectedCallback();
        this.media?.removeEventListener?.('change', this.onMedia);
        if (this.timer !== null) window.clearInterval(this.timer);
    }

    async load(silent = false) {
        if (!silent) { this.loading = true; this.failed = false; }
        try {
            this.rows = await loadDownloads();
            this.failed = false;
        } catch (err) {
            if (!silent) this.failed = true;
            console.error(err);
        } finally {
            this.loading = false;
        }
    }

    private pick(row: DownloadRow) {
        this.selected = this.selected === row.intentId && !this.wide ? null : row.intentId;
    }

    private current(b: Buckets): DownloadRow | undefined {
        const all = [...b.needs, ...b.moving, ...b.done];
        return all.find(r => r.intentId === this.selected) ?? (this.wide ? b.needs[0] ?? b.moving[0] : undefined);
    }

    private label(text: string, count: number, signal = false) {
        return html`<div class="label-row eyebrow ${signal ? 'signal' : ''}"><span>${text}</span><span>${count}</span></div>`;
    }

    private needsRow(row: DownloadRow, open: boolean, inline: boolean): TemplateResult {
        return html`
            <li>
                <button class="row needs" aria-expanded=${open ? 'true' : 'false'} aria-selected=${open && this.wide ? 'true' : 'false'} @click=${() => this.pick(row)}>
                    <span class="dot signal" aria-hidden="true"></span>
                    <span class="main"><span class="title truncate">${titleOf(row)}</span><span class="small signal">${reasonOf(row)}</span></span>
                    <ds-icon name="next"></ds-icon>
                </button>
                ${inline && open ? html`<div class="inline"><intent-detail .row=${row} @changed=${() => this.load(true)}></intent-detail></div>` : nothing}
            </li>`;
    }

    private movingRow(row: DownloadRow, open: boolean, inline: boolean): TemplateResult {
        const pct = progressOf(row);
        return html`
            <li>
                <button class="row moving" aria-expanded=${open ? 'true' : 'false'} aria-selected=${open && this.wide ? 'true' : 'false'} @click=${() => this.pick(row)}>
                    <span class="main">
                        <span class="line"><span class="title truncate">${titleOf(row)}</span><span class="mono">${pct ? `${pct}%` : 'searching'}</span></span>
                        <span class="line small mute"><span class="truncate">${liveMeta(row) || ' '}</span><span>${etaOf(row)}</span></span>
                        ${pct ? html`<span class="meter" aria-hidden="true"><i style="width:${pct}%"></i></span>` : nothing}
                    </span>
                </button>
                ${inline && open ? html`<div class="inline"><intent-detail .row=${row} @changed=${() => this.load(true)}></intent-detail></div>` : nothing}
            </li>`;
    }

    private doneRow(row: DownloadRow): TemplateResult {
        const href = hrefOf(row);
        const when = row.finishedAt ? new Date(row.finishedAt).toLocaleString([], { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' }) : '';
        const inner = html`<ds-icon name="check" class="ok"></ds-icon><span class="title truncate">${titleOf(row)}</span><span class="small mute">${when}</span>`;
        return html`<li>${href ? html`<a class="row done" href=${href}>${inner}</a>` : html`<div class="row done">${inner}</div>`}</li>`;
    }

    render() {
        const b = bucket(this.rows);
        const today = new Date().toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short' });
        const has = this.rows.length > 0;
        const inline = !this.wide;
        const current = this.current(b);
        return html`
            <div class="page">
                <div class="main-col">
                    <header>
                        <div>
                            <p class="eyebrow">${today}</p>
                            <h1 class="display">Now</h1>
                        </div>
                        <search-pill desktop-only></search-pill>
                    </header>
                    ${has ? html`<p class="lead">${summaryOf(b)}</p>` : nothing}

                    ${this.failed ? html`<ds-state kind="error" heading="Now did not load" message="Check your connection, then try again."><button class="btn sm" @click=${() => this.load()}>Try again</button></ds-state>` : nothing}
                    ${this.loading && !has && !this.failed ? html`<ds-state kind="loading" heading="Loading what is going on"></ds-state>` : nothing}
                    ${!this.loading && !this.failed && !has ? html`
                        <ds-state heading="Nothing in motion" message="When ArrGo starts on a movie or episode, it shows up here with what happens next.">
                            <a class="btn primary sm" href=${routes.library('movies')}>Open the library</a>
                        </ds-state>` : nothing}

                    ${b.needs.length ? html`
                        <section aria-label="Needs you">
                            ${this.label('Needs you', b.needs.length, true)}
                            <ul>${b.needs.map(r => this.needsRow(r, current?.intentId === r.intentId, inline))}</ul>
                        </section>` : nothing}
                    ${b.moving.length ? html`
                        <section aria-label="On its way">
                            ${this.label('On its way', b.moving.length)}
                            <ul>${b.moving.map(r => this.movingRow(r, current?.intentId === r.intentId, inline))}</ul>
                        </section>` : nothing}
                    ${b.done.length ? html`
                        <section aria-label="Imported recently">
                            ${this.label('Imported recently', b.done.length)}
                            <ul>${b.done.slice(0, 8).map(r => this.doneRow(r))}</ul>
                            ${b.done.length > 8 ? html`<a class="more small mute" href=${routes.activity}>${b.done.length - 8} more in Activity</a>` : nothing}
                        </section>` : nothing}
                </div>

                ${this.wide ? html`
                    <aside class="pane" aria-label="Details">
                        ${current ? html`<intent-detail .row=${current} @changed=${() => this.load(true)}></intent-detail>` : html`<p class="mute">Nothing selected.</p>`}
                    </aside>` : nothing}
            </div>
        `;
    }

    static styles = [base, css`
        .page { display: flex; min-height: 100%; padding: 20px 12px calc(96px + env(safe-area-inset-bottom)); }
        .main-col { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 24px; }
        header { display: flex; align-items: flex-end; justify-content: space-between; gap: 16px; padding: 0 8px; }
        header .display { margin-top: 6px; }
        .lead { padding: 0 8px; max-width: 34ch; }
        section ul { display: flex; flex-direction: column; gap: 4px; }
        .row { width: 100%; text-align: left; cursor: pointer; background: none; }
        .row.needs { background: var(--raised); border-color: var(--line-2); }
        .row.needs[aria-selected="true"] { border-color: var(--ink); }
        .main { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 2px; }
        .row.moving { display: block; padding: 12px 16px 14px; }
        .row.moving .main { gap: 4px; }
        .line { display: flex; align-items: baseline; justify-content: space-between; gap: 12px; }
        .row.moving .meter { margin-top: 8px; }
        .row.done { min-height: 44px; cursor: default; }
        a.row.done { cursor: pointer; }
        .row.done .title { flex: 1; font-size: 0.9375rem; font-weight: 400; color: var(--ink-2); }
        .ok { color: var(--ok); font-size: 1rem; }
        .inline { padding: 4px 16px 20px; margin: 4px 0 8px; }
        .more { display: block; padding: 8px 16px; text-decoration: underline; }
        .pane { display: none; }

        @media (min-width: 900px) {
            .page { padding: 28px 40px 40px; }
            header, .lead { padding: 0 16px; }
        }
        @media (min-width: 1180px) {
            .page { gap: 48px; }
            .main-col { flex: 1 1 520px; }
            .pane { display: block; flex: 0 0 380px; position: sticky; top: 28px; align-self: flex-start; max-height: calc(100vh - 56px); overflow: auto; padding: 4px 8px 8px 40px; border-left: 1px solid var(--line); }
        }
    `];
}
