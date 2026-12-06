import { LitElement, html, css } from 'lit';
import { customElement } from 'lit/decorators.js';
import './icon';

// Fires `open-add` on window; the app's add sheet does the searching.
@customElement('search-pill')
export class SearchPill extends LitElement {
    private open() { window.dispatchEvent(new CustomEvent('open-add')); }

    render() {
        return html`
            <button type="button" @click=${this.open} aria-label="Search or add a title">
                <ds-icon name="search"></ds-icon>
                <span class="text">Search or add a title</span>
                <kbd aria-hidden="true">/</kbd>
            </button>
        `;
    }

    static styles = css`
        :host { display: inline-block; font-family: var(--font); }
        button { display: flex; align-items: center; gap: 10px; width: 100%; min-width: 280px; height: 44px; padding: 0 8px 0 16px; border: 1px solid var(--line-2); border-radius: var(--pill); background: var(--raised); color: var(--mute); font: inherit; font-size: 0.9375rem; cursor: pointer; }
        button:hover { background: var(--wash); }
        .text { flex: 1; text-align: left; }
        kbd { padding: 4px 9px; border-radius: var(--pill); background: var(--wash); font-family: var(--mono); font-size: 0.75rem; }
        @media (max-width: 899px) {
            button { width: 44px; min-width: 0; padding: 0; justify-content: center; }
            .text, kbd { display: none; }
            :host([desktop-only]) { display: none; }
        }
    `;
}
