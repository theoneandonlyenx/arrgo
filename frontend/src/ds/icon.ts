import { LitElement, html, css, svg, nothing } from 'lit';
import { customElement, property } from 'lit/decorators.js';

// Size with font-size; colour with currentColor.
const ICONS: Record<string, ReturnType<typeof svg>> = {
    now: svg`<circle cx="12" cy="12" r="4"/><circle cx="12" cy="12" r="9"/>`,
    library: svg`<rect x="4" y="4" width="7" height="7" rx="1.5"/><rect x="13" y="4" width="7" height="7" rx="1.5"/><rect x="4" y="13" width="7" height="7" rx="1.5"/><rect x="13" y="13" width="7" height="7" rx="1.5"/>`,
    activity: svg`<path d="M3 12h4l3-7 4 14 3-7h4"/>`,
    settings: svg`<path d="M4 7h10M18 7h2M4 17h2M10 17h10"/><circle cx="16" cy="7" r="2"/><circle cx="8" cy="17" r="2"/>`,
    search: svg`<circle cx="11" cy="11" r="6"/><path d="M20 20l-4.5-4.5"/>`,
    plus: svg`<path d="M12 5v14M5 12h14"/>`,
    check: svg`<path d="M5 12.5l4.5 4.5L19 7.5"/>`,
    close: svg`<path d="M6 6l12 12M18 6L6 18"/>`,
    back: svg`<path d="M15 6l-6 6 6 6"/>`,
    next: svg`<path d="M9 6l6 6-6 6"/>`,
    more: svg`<circle cx="5" cy="12" r="1.2"/><circle cx="12" cy="12" r="1.2"/><circle cx="19" cy="12" r="1.2"/>`,
    refresh: svg`<path d="M20 12a8 8 0 1 1-2.5-5.8M20 4v5h-5"/>`,
    pause: svg`<path d="M9 5v14M15 5v14"/>`,
    play: svg`<path d="M8 5l11 7-11 7z"/>`,
    alert: svg`<path d="M12 8v5M12 16.5v.01"/><circle cx="12" cy="12" r="9"/>`,
    sun: svg`<circle cx="12" cy="12" r="4"/><path d="M12 3v2M12 19v2M3 12h2M19 12h2M5.6 5.6L7 7M17 17l1.4 1.4M5.6 18.4L7 17M17 7l1.4-1.4"/>`,
    moon: svg`<path d="M20 14.5A8 8 0 0 1 9.5 4 8 8 0 1 0 20 14.5z"/>`,
    user: svg`<circle cx="12" cy="8" r="4"/><path d="M4 21c0-4 3.5-6 8-6s8 2 8 6"/>`,
};

@customElement('ds-icon')
export class DsIcon extends LitElement {
    @property({ type: String }) name = '';

    render() {
        const body = ICONS[this.name];
        if (!body) return nothing;
        return html`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${body}</svg>`;
    }

    static styles = css`
        :host { display: inline-flex; width: 1em; height: 1em; font-size: 1.25rem; flex: none; }
        svg { width: 100%; height: 100%; }
    `;
}
