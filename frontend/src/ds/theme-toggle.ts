import { LitElement, html, css } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import './icon';
import { currentTheme, setTheme, type Theme } from './theme';

// The icon shows the theme a click switches to.
@customElement('theme-toggle')
export class ThemeToggle extends LitElement {
    @state() private theme: Theme = currentTheme();
    private sync = (e: Event) => { this.theme = (e as CustomEvent<Theme>).detail; };

    connectedCallback() { super.connectedCallback(); window.addEventListener('theme-change', this.sync); }
    disconnectedCallback() { super.disconnectedCallback(); window.removeEventListener('theme-change', this.sync); }

    render() {
        const dark = this.theme === 'dark';
        return html`<button type="button" aria-label=${dark ? 'Switch to light theme' : 'Switch to dark theme'} aria-pressed=${dark ? 'true' : 'false'} @click=${() => setTheme(dark ? 'light' : 'dark')}><ds-icon name=${dark ? 'sun' : 'moon'}></ds-icon></button>`;
    }

    static styles = css`
        :host { display: inline-flex; }
        button { display: inline-flex; align-items: center; justify-content: center; width: 44px; height: 44px; border: 0; border-radius: var(--pill); background: none; color: var(--mute); cursor: pointer; }
        button:hover { background: var(--wash); color: var(--ink); }
        @media (min-width: 900px) { button { width: 36px; height: 36px; } }
    `;
}
