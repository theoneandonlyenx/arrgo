import { LitElement, html, css, nothing } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { base } from '../../ds/base';

const TILES = [0, 1, 2, 3, 4].map(n => `var(--tint-${n})`);
export const tileColour = (title: string) => TILES[[...title].reduce((n, c) => n + c.charCodeAt(0), 0) % TILES.length];
const posterUrl = (path: string) => `https://image.tmdb.org/t/p/w342${path}`;

@customElement('title-hero')
export class TitleHero extends LitElement {
    @property() eyebrow = '';
    @property({ type: Boolean }) signal = false;
    @property() heading = '';
    @property() meta = '';
    @property() year: number | string = '';
    @property() poster = '';
    @property() sentence = '';
    @property({ attribute: false }) progress: number | null = null;
    @property() live = '';
    @state() private broken = false;

    protected willUpdate(changed: Map<string, unknown>) { if (changed.has('poster')) this.broken = false; }

    render() {
        const pct = this.progress;
        return html`
            <div class="hero">
                ${this.poster && !this.broken
                    ? html`<img class="tile" src=${posterUrl(this.poster)} alt="${this.heading} poster" loading="lazy" @error=${() => { this.broken = true; }}>`
                    : html`<span class="tile type" style="background:${tileColour(this.heading)}" aria-hidden="true"><span class="mono yr">${this.year}</span><span class="name">${this.heading}</span></span>`}
                <div class="head">
                    <p class="eyebrow ${this.signal ? 'signal' : ''}">${this.eyebrow}</p>
                    <h1 class="display">${this.heading}</h1>
                    ${this.meta ? html`<p class="meta mute">${this.meta}</p>` : nothing}
                </div>
                <div class="body">
                    ${this.sentence ? html`<p class="sentence">${this.sentence}</p>` : nothing}
                    ${pct !== null ? html`
                        <div class="progress">
                            <span class="meter" role="progressbar" aria-valuenow=${pct} aria-valuemin="0" aria-valuemax="100" aria-label="Download progress"><i style="width:${pct}%"></i></span>
                            <span class="mono">${pct}%</span>
                        </div>
                        ${this.live ? html`<p class="mono mute live">${this.live}</p>` : nothing}` : nothing}
                    <slot></slot>
                    <div class="actions"><slot name="actions"></slot></div>
                </div>
            </div>
        `;
    }

    static styles = [base, css`
        .hero { display: grid; grid-template-columns: 112px minmax(0, 1fr); grid-template-areas: "tile head" "body body"; gap: 20px 16px; align-items: end; }
        .tile { grid-area: tile; width: 112px; aspect-ratio: 2 / 3; border-radius: var(--tile); object-fit: cover; background: var(--wash); }
        .type { display: flex; flex-direction: column; justify-content: space-between; padding: 12px; }
        .yr { font-size: 0.6875rem; color: var(--ink-2); }
        .name { font-size: 1.125rem; line-height: 1.05; font-weight: 600; letter-spacing: -0.03em; color: var(--ink); overflow-wrap: anywhere; display: -webkit-box; -webkit-line-clamp: 4; -webkit-box-orient: vertical; overflow: hidden; }
        .head { grid-area: head; min-width: 0; padding-bottom: 4px; }
        .display { margin-top: 6px; font-size: 1.875rem; line-height: 1.02; font-weight: 600; letter-spacing: -0.04em; overflow-wrap: anywhere; }
        .meta { margin-top: 6px; font-size: 0.875rem; }
        .body { grid-area: body; min-width: 0; }
        .sentence { font-size: 1.0625rem; line-height: 1.45; max-width: 36rem; }
        .progress { display: flex; align-items: center; gap: 12px; max-width: 36rem; margin-top: 16px; }
        .progress .meter { flex: 1; }
        .live { margin-top: 6px; font-size: 0.75rem; }
        .actions { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 24px; }
        .actions:not(:has(::slotted(*))) { display: none; }
        .actions ::slotted(.btn) { flex: 1 1 calc(50% - 4px); }
        .actions ::slotted(.primary) { flex-basis: 100%; }
        @media (min-width: 720px) {
            .actions ::slotted(.btn), .actions ::slotted(.primary) { flex: 0 0 auto; }
        }
        @media (min-width: 900px) {
            .hero { grid-template-columns: 176px minmax(0, 1fr); grid-template-areas: "tile head" "tile body"; gap: 0 32px; align-items: start; }
            .tile { width: 176px; grid-row: 1 / span 2; }
            .name { font-size: 1.75rem; }
            .yr { font-size: 0.75rem; }
            .type { padding: 16px; }
            .head { padding-bottom: 0; }
            .display { margin-top: 8px; font-size: 3rem; }
            .meta { margin-top: 10px; font-size: 1rem; }
            .body { margin-top: 20px; }
            .sentence { font-size: 1.125rem; }
        }
    `];
}
