import { LitElement, html, css, nothing } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { API } from '../services/api';
import { intentLabel } from '../services/format';
import type { DownloadRow, MovieOperationAction, SearchQueryAttempt } from '../types';
import { base } from '../ds/base';
import '../ds/icon';
import '../ds/sheet';
import type { DsSheet } from '../ds/sheet';
import { etaOf, findAction, hrefOf, kindLabel, liveMeta, needsYou, nextStepOf, progressOf, reasonOf, runAction, titleOf } from '../data/downloads';

// Fires `changed` after an action ran and `choose-release` to ask the shell for the release picker.

const FIX_ACTIONS = ['try_another_release', 'retry', 'verify_again', 'import_again', 'resolve_needs_attention'];

interface Step { at: number; text: string; bad?: boolean }

const clock = (ms: number) => new Date(ms).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', hour12: false });

export function stepsOf(row: DownloadRow, searches: SearchQueryAttempt[]): Step[] {
    const steps: Step[] = [];
    for (const s of searches) {
        const at = Date.parse(s.finishedAt || s.startedAt) || 0;
        const n = s.indexers?.length ?? 0;
        steps.push({
            at,
            text: s.candidateCount > 0
                ? `Searched ${n} ${n === 1 ? 'indexer' : 'indexers'}, found ${s.candidateCount} ${s.candidateCount === 1 ? 'release' : 'releases'}.`
                : `Searched ${n} ${n === 1 ? 'indexer' : 'indexers'}, found nothing.`,
        });
    }
    for (const d of row.switchDecisions ?? []) {
        steps.push({ at: Date.parse(d.occurredAt) || 0, text: d.toRelease ? `Switched to ${d.toRelease}.` : 'Switched to another release.' });
    }
    const a = row.attempt;
    if (a?.observedAt) {
        const bad = needsYou(row);
        steps.push({ at: Date.parse(a.observedAt) || 0, text: `${bad ? reasonOf(row) : intentLabel(a.state)}.`, bad });
    }
    return steps.filter(s => s.at > 0).sort((x, y) => x.at - y.at).slice(-8);
}

export function sentenceOf(row: DownloadRow): string {
    if (needsYou(row)) return `${reasonOf(row)}. Nothing was imported, so your library is untouched.`;
    if (row.active) {
        const eta = etaOf(row);
        return `${intentLabel(row.attempt?.state || row.state)}${eta ? `, about ${eta} left` : ''}. When it finishes ArrGo checks the file, then imports it.`;
    }
    return row.finishedAt ? `Finished ${new Date(row.finishedAt).toLocaleString()}.` : intentLabel(row.state) + '.';
}

@customElement('intent-detail')
export class IntentDetail extends LitElement {
    @property({ attribute: false }) row: DownloadRow | null = null;
    @state() private searches: SearchQueryAttempt[] = [];
    @state() private historyFailed = false;
    @state() private running = '';
    @state() private message = '';
    @state() private messageBad = false;
    private loadedFor = -1;

    protected willUpdate() {
        const id = this.row?.intentId ?? -1;
        if (id !== this.loadedFor) {
            this.loadedFor = id;
            this.searches = [];
            this.historyFailed = false;
            this.message = '';
            if (id >= 0) void this.loadHistory(id);
        }
    }

    private async loadHistory(id: number) {
        try {
            const history = (await API.fulfillment.history(id)) ?? [];
            if (this.loadedFor === id) this.searches = history;
        } catch {
            if (this.loadedFor === id) this.historyFailed = true;
        }
    }

    private async act(action: MovieOperationAction) {
        const row = this.row;
        if (!row || this.running) return;
        this.running = action.name;
        this.message = '';
        try {
            await runAction(row, action.name);
            this.messageBad = false;
            this.message = 'Done.';
        } catch (err) {
            this.messageBad = true;
            this.message = err instanceof Error && err.message === 'stale' ? 'This changed before the command ran. Showing the latest.' : 'That did not go through.';
        } finally {
            this.running = '';
            this.dispatchEvent(new CustomEvent('changed', { bubbles: true, composed: true }));
        }
    }

    private confirmCancel() {
        (this.shadowRoot!.querySelector('#cancel') as DsSheet).show();
    }

    private async doCancel() {
        const sheet = this.shadowRoot!.querySelector('#cancel') as DsSheet;
        sheet.close();
        const action = findAction(this.row!, 'cancel_intent');
        if (action) await this.act(action);
    }

    render() {
        const row = this.row;
        if (!row) return nothing;
        const bad = needsYou(row);
        const pct = progressOf(row);
        const href = hrefOf(row);
        const fix = row.actions?.find(a => FIX_ACTIONS.includes(a.name) && a.enabled);
        const pause = findAction(row, 'pause_automation', 'resume_automation');
        const cancel = findAction(row, 'cancel_intent');
        const steps = stepsOf(row, this.searches);
        const stateWord = bad ? 'Needs you' : row.active ? intentLabel(row.attempt?.state || row.state).split(' ')[0] : 'Done';
        const meta = liveMeta(row);
        const next = nextStepOf(row);
        return html`
            <article>
                <p class="eyebrow ${bad ? 'signal' : ''}">${stateWord}</p>
                <h2 class="name">${href ? html`<a href=${href}>${titleOf(row)}</a>` : titleOf(row)}</h2>
                <p class="mute kind">${kindLabel(row)}</p>
                <p class="sentence">${sentenceOf(row)}</p>
                ${row.active && !bad ? html`
                    <div class="progress">
                        <span class="meter" role="progressbar" aria-valuenow=${pct} aria-valuemin="0" aria-valuemax="100" aria-label="Download progress"><i style="width:${pct}%"></i></span>
                        <span class="mono">${pct}%</span>
                    </div>
                    ${meta ? html`<p class="mono mute">${meta}</p>` : nothing}` : nothing}
                ${next && !row.finishedAt ? html`<p class="small mute next">Next: ${next}</p>` : nothing}

                ${row.version !== undefined ? html`
                    <div class="actions">
                        ${fix ? html`<button class="btn primary" ?disabled=${!!this.running} @click=${() => this.act(fix)}>${this.running === fix.name ? 'Working…' : fix.label || intentLabel(fix.name)}</button>` : nothing}
                        <button class="btn" @click=${() => this.dispatchEvent(new CustomEvent('choose-release', { detail: row, bubbles: true, composed: true }))}>Choose a release…</button>
                        ${pause?.enabled ? html`<button class="btn ghost" ?disabled=${!!this.running} @click=${() => this.act(pause)}>${pause.label || intentLabel(pause.name)}</button>` : nothing}
                        ${cancel?.enabled ? html`<button class="btn danger" ?disabled=${!!this.running} @click=${this.confirmCancel}>Cancel fulfillment</button>` : nothing}
                    </div>` : nothing}
                ${this.message ? html`<p class="notice ${this.messageBad ? 'signal' : ''}" role="status">${this.message}</p>` : nothing}

                <h3 class="eyebrow section">What happened</h3>
                ${steps.length ? html`
                    <ol class="steps">
                        ${steps.map(s => html`<li><span class="mono mute at">${clock(s.at)}</span><span class=${s.bad ? 'signal' : ''}>${s.text}</span></li>`)}
                    </ol>` : html`<p class="small mute">${this.historyFailed ? 'History is unavailable right now.' : 'Nothing recorded yet.'}</p>`}
            </article>

            <ds-sheet id="cancel" heading="Cancel fulfillment?">
                This stops ArrGo automation for this title. It does not delete partial downloads or anything already imported.
                <button slot="actions" class="btn ghost" @click=${() => (this.shadowRoot!.querySelector('#cancel') as DsSheet).close()}>Keep it going</button>
                <button slot="actions" class="btn primary" @click=${this.doCancel}>Cancel fulfillment</button>
            </ds-sheet>
        `;
    }

    static styles = [base, css`
        article { display: flex; flex-direction: column; align-items: flex-start; gap: 0; }
        .name { margin-top: 8px; font-size: 2rem; line-height: 1.05; font-weight: 600; letter-spacing: -0.03em; overflow-wrap: anywhere; }
        .name a:hover { text-decoration: underline; }
        .kind { margin-top: 6px; font-size: 0.9375rem; }
        .sentence { margin-top: 20px; font-size: 1.0625rem; line-height: 1.45; }
        .progress { display: flex; align-items: center; gap: 14px; width: 100%; margin-top: 16px; }
        .progress .meter { flex: 1; }
        .next { margin-top: 10px; }
        .actions { display: flex; flex-direction: column; gap: 8px; width: 100%; margin-top: 24px; }
        .actions .btn { width: 100%; }
        .notice { width: 100%; margin-top: 12px; }
        .section { margin-top: 32px; }
        .steps { display: flex; flex-direction: column; gap: 14px; margin-top: 12px; width: 100%; font-size: 0.9375rem; }
        .steps li { display: flex; gap: 14px; }
        .at { flex: none; width: 44px; padding-top: 2px; }
        @media (min-width: 720px) {
            .actions { flex-direction: row; flex-wrap: wrap; }
            .actions .btn { width: auto; }
        }
    `];
}
