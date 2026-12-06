import { LitElement, html, css } from 'lit';
import { customElement, property } from 'lit/decorators.js';

export type StateKind = 'loading' | 'empty' | 'error' | 'offline';

@customElement('ds-state')
export class DsState extends LitElement {
    @property({ type: String, reflect: true }) kind: StateKind = 'empty';
    @property({ type: String }) heading = '';
    @property({ type: String }) message = '';

    render() {
        const role = this.kind === 'error' ? 'alert' : 'status';
        return html`
            <div class="wrap" role=${role}>
                ${this.kind === 'loading' ? html`<span class="bar" aria-hidden="true"></span>` : ''}
                ${this.kind === 'offline' ? html`<span class="eyebrow">Reconnecting</span>` : ''}
                ${this.heading ? html`<strong>${this.heading}</strong>` : ''}
                ${this.message ? html`<span class="msg">${this.message}</span>` : ''}
                <div class="actions"><slot></slot></div>
            </div>
        `;
    }

    static styles = css`
        :host { display: block; min-width: 0; font-family: var(--font); }
        .wrap { display: flex; flex-direction: column; align-items: flex-start; gap: 6px; padding: 24px 16px; }
        strong { font-size: 1.125rem; font-weight: 600; letter-spacing: -0.01em; }
        .msg { max-width: 46ch; color: var(--mute); line-height: 1.45; }
        .eyebrow { font-family: var(--mono); font-size: 0.75rem; letter-spacing: 0.06em; text-transform: uppercase; color: var(--mute); }
        .actions { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 8px; }
        .actions:not(:has(*)) { display: none; }
        :host([kind="error"]) strong { color: var(--signal); }
        .bar { width: 96px; height: 3px; border-radius: 2px; background: var(--wash-2); overflow: hidden; position: relative; }
        .bar::after { content: ""; position: absolute; inset: 0 auto 0 0; width: 40%; background: var(--ink); animation: slide 1.2s ease-in-out infinite; }
        @keyframes slide { from { transform: translateX(-100%); } to { transform: translateX(250%); } }
    `;
}
