import { LitElement, html, css, nothing } from 'lit';
import type { TemplateResult } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { base } from '../../ds/base';
import { intentLabel } from '../../services/format';
import type { MovieCandidate } from '../../types';
import { chosenFacts, otherReleases, releaseMeta, say, scoreBreakdown } from './state';
import { touch } from './touch';

// Both elements only render data the page already loaded; the only event is `choose`.

const breakdownStyles = css`
    details.why { margin-top: 6px; }
    details.why > summary { display: inline-flex; align-items: center; min-height: 44px; font-size: 0.8125rem; color: var(--mute); cursor: pointer; }
    details.why > summary:hover { color: var(--ink); }
    .group { margin-top: 8px; }
    .group h4 { margin: 0 0 4px; font-family: var(--mono); font-size: 0.6875rem; font-weight: 500; letter-spacing: 0.06em; text-transform: uppercase; color: var(--mute); }
    .score { display: grid; grid-template-columns: minmax(0, 1fr) auto; column-gap: 12px; padding: 6px 0; border-top: 1px solid var(--line); font-size: 0.875rem; }
    .score:first-of-type { border-top: 0; }
    .score .v { font-family: var(--mono); font-size: 0.8125rem; font-variant-numeric: tabular-nums; }
    .score .v.up { color: var(--ok); }
    .score .d { grid-column: 1 / -1; color: var(--mute); font-size: 0.8125rem; overflow-wrap: anywhere; }
`;

export function breakdown(c: MovieCandidate): TemplateResult | typeof nothing {
    const { search, download } = scoreBreakdown(c);
    if (!search.length && !download.length) return nothing;
    const rows = (list: typeof search) => list.map(r => html`<div class="score"><span>${r.label}</span><span class="v ${r.tone}">${r.value}</span>${r.detail ? html`<span class="d">${r.detail}</span>` : nothing}</div>`);
    return html`<details class="why"><summary>Why this score</summary>
        ${search.length ? html`<div class="group"><h4>Match</h4>${rows(search)}</div>` : nothing}
        ${download.length ? html`<div class="group"><h4>Download ranking</h4>${rows(download)}</div>` : nothing}
    </details>`;
}

@customElement('title-chosen')
export class TitleChosen extends LitElement {
    @property({ attribute: false }) attempt?: Parameters<typeof chosenFacts>[0];
    @property({ attribute: false }) candidates: MovieCandidate[] = [];
    @property({ type: Boolean }) hasFile = false;

    render() {
        const chosen = chosenFacts(this.attempt, this.candidates);
        const a = this.attempt;
        const unhealthy = a?.healthState && a.healthState !== 'healthy';
        if (!chosen) {
            return html`<p class="mute">${this.hasFile ? 'Imported earlier. ArrGo no longer tracks which release it was.' : 'No release has been chosen yet.'}</p>`;
        }
        return html`
            <p class="mono name">${chosen.name}</p>
            ${chosen.facts ? html`<p class="small mute facts">${chosen.facts}</p>` : nothing}
            ${unhealthy ? html`<p class="small signal facts">${intentLabel(a!.healthReason || a!.healthState)}</p>` : nothing}
            ${chosen.candidate ? breakdown(chosen.candidate) : nothing}
        `;
    }

    static styles = [base, breakdownStyles, css`
        .name { line-height: 1.5; word-break: break-all; }
        .facts { margin-top: 6px; }
    `];
}

const VISIBLE = 5;

@customElement('title-releases')
export class TitleReleases extends LitElement {
    @property({ attribute: false }) candidates: MovieCandidate[] = [];
    @property({ attribute: false }) attempt?: Parameters<typeof otherReleases>[1];
    // Whether the server lets you pick a release right now, and why not.
    @property({ type: Boolean }) canChoose = false;
    @property() reason = '';
    // Rank being applied, 0 when idle.
    @property({ type: Number }) running = 0;
    @property({ type: Boolean }) busy = false;

    private choose(c: MovieCandidate) {
        this.dispatchEvent(new CustomEvent('choose', { detail: { rank: c.rank, title: c.title }, bubbles: true, composed: true }));
    }

    private row(c: MovieCandidate) {
        const pickable = this.canChoose && c.selectable;
        return html`<li>
            <div class="main">
                <span class="name">${c.title}</span>
                <span class="small mute">${releaseMeta(c)}</span>
            </div>
            ${pickable ? html`<button class="btn sm" ?disabled=${this.busy} @click=${() => this.choose(c)} aria-label="Use ${c.title}">${this.running === c.rank ? 'Starting…' : 'Use this'}</button>` : nothing}
            ${breakdown(c)}
        </li>`;
    }

    render() {
        const { usable, rejected } = otherReleases(this.candidates, this.attempt);
        if (!usable.length && !rejected.length) {
            return html`<p class="mute">No other releases yet. They appear here once a search finds some.</p>`;
        }
        const first = usable.slice(0, VISIBLE);
        const more = usable.slice(VISIBLE);
        return html`
            ${!this.canChoose && usable.length && this.reason ? html`<p class="small mute why-not">${say(this.reason)}</p>` : nothing}
            ${first.length ? html`<ul>${first.map(c => this.row(c))}</ul>` : html`<p class="mute">Every other release was rejected.</p>`}
            ${more.length ? html`<details class="more"><summary>${more.length} more ${more.length === 1 ? 'release' : 'releases'}</summary><ul>${more.map(c => this.row(c))}</ul></details>` : nothing}
            ${rejected.length ? html`<details class="more"><summary>${rejected.length} rejected</summary><ul>${rejected.map(c => this.row(c))}</ul></details>` : nothing}
        `;
    }

    static styles = [base, touch, breakdownStyles, css`
        ul { display: flex; flex-direction: column; }
        li { display: grid; grid-template-columns: minmax(0, 1fr) auto; align-items: center; column-gap: 12px; padding: 10px 0; border-bottom: 1px solid var(--line); min-height: 56px; }
        li > details { grid-column: 1 / -1; }
        .main { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
        .name { font-size: 0.9375rem; font-weight: 500; overflow-wrap: anywhere; }
        .why-not { margin-bottom: 8px; }
        details.more { margin-top: 8px; }
        details.more > summary { display: flex; align-items: center; min-height: 44px; font-size: 0.875rem; color: var(--mute); cursor: pointer; }
        details.more > summary:hover { color: var(--ink); }
    `];
}
