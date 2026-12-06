import { LitElement, html, css, nothing } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import '../ds/icon';
import '../ds/search-pill';
import '../ds/theme-toggle';
import { destinationOf, routes, type Destination } from '../data/routes';

const ITEMS: { dest: Destination; label: string; href: string; icon: string }[] = [
    { dest: 'home', label: 'Now', href: routes.home, icon: 'now' },
    { dest: 'library', label: 'Library', href: routes.library('movies'), icon: 'library' },
    { dest: 'activity', label: 'Activity', href: routes.activity, icon: 'activity' },
    { dest: 'settings', label: 'Settings', href: routes.settings(), icon: 'settings' },
];

@customElement('app-nav')
export class AppNav extends LitElement {
    @property({ type: String }) route = 'home';
    @property({ type: Number }) attention = 0;
    @property({ type: String }) username = '';

    private logout() { this.dispatchEvent(new CustomEvent('logout', { bubbles: true, composed: true })); }

    render() {
        const active = destinationOf(this.route);
        const badge = (dest: Destination) => dest === 'home' && this.attention > 0
            ? html`<span class="badge" aria-label=${`${this.attention} need you`}>${this.attention}</span>` : nothing;
        return html`
            <aside class="rail">
                <a class="brand" href=${routes.home}><img class="logo" src="/static/logo.svg" alt="" width="28" height="28">arrgo</a>
                <nav aria-label="Main">
                    ${ITEMS.map(i => html`
                        <a class="link" href=${i.href} aria-current=${active === i.dest ? 'page' : 'false'}>
                            <span class="mark" aria-hidden="true"></span><span class="grow">${i.label}</span>${badge(i.dest)}
                        </a>`)}
                </nav>
                ${this.username ? html`
                    <div class="who">
                        <span class="avatar" aria-hidden="true">${this.username.charAt(0).toUpperCase()}</span>
                        <span class="account">
                            <span class="user truncate">${this.username}</span>
                            <button type="button" class="signout" @click=${this.logout}>Sign out</button>
                        </span>
                        <theme-toggle></theme-toggle>
                    </div>` : nothing}
            </aside>

            <header class="top">
                <a class="brand" href=${routes.home}><img class="logo" src="/static/logo.svg" alt="" width="28" height="28">arrgo</a>
                <span class="end"><theme-toggle></theme-toggle><search-pill></search-pill></span>
            </header>

            <nav class="tabs" aria-label="Main">
                ${ITEMS.map(i => html`
                    <a class="tab" href=${i.href} aria-current=${active === i.dest ? 'page' : 'false'}>
                        <ds-icon name=${i.icon}></ds-icon>
                        <span>${i.label}</span>
                        ${badge(i.dest)}
                    </a>`)}
            </nav>
        `;
    }

    static styles = css`
        :host { display: block; font-family: var(--font); color: var(--ink); }
        * { box-sizing: border-box; }
        a { color: inherit; text-decoration: none; }
        .brand { display: inline-flex; align-items: center; min-height: 44px; font-size: 1.375rem; font-weight: 600; letter-spacing: -0.03em; }
        .brand .logo { margin-right: 10px; border-radius: 7px; flex: none; }
        .badge { display: inline-flex; align-items: center; justify-content: center; min-width: 18px; height: 18px; padding: 0 5px; border-radius: 9px; background: var(--signal); color: var(--on-signal); font-family: var(--mono); font-size: 0.6875rem; font-weight: 500; }

        .rail { display: none; }
        .end { display: flex; align-items: center; gap: 4px; }
        .top { position: sticky; top: 0; z-index: 40; display: flex; align-items: center; justify-content: space-between; min-height: 60px; padding: 8px 12px 8px 20px; background: var(--paper); }
        .tabs { position: fixed; left: 0; right: 0; bottom: 0; z-index: 50; display: grid; grid-template-columns: repeat(4, 1fr); padding-bottom: env(safe-area-inset-bottom); background: var(--paper); border-top: 1px solid var(--line); }
        .tab { position: relative; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 4px; min-height: 64px; color: var(--mute); font-size: 0.75rem; }
        .tab ds-icon { font-size: 1.5rem; }
        .tab[aria-current="page"] { color: var(--ink); font-weight: 600; }
        .tab .badge { position: absolute; top: 8px; left: calc(50% + 8px); }

        @media (min-width: 900px) {
            :host { position: sticky; top: 0; height: 100vh; }
            .top, .tabs { display: none; }
            .rail { display: flex; flex-direction: column; height: 100%; padding: 24px 24px 20px; border-right: 1px solid var(--line); }
            .rail .brand { margin-bottom: 28px; }
            .rail nav { display: flex; flex-direction: column; gap: 2px; }
            .link { display: flex; align-items: center; gap: 10px; min-height: 40px; color: var(--mute); font-size: 1rem; }
            .link:hover { color: var(--ink); }
            .mark { width: 6px; height: 6px; border-radius: 50%; background: transparent; }
            .link[aria-current="page"] { color: var(--ink); font-weight: 600; }
            .link[aria-current="page"] .mark { background: var(--ink); }
            .grow { flex: 1; }
            .who { display: flex; align-items: center; gap: 10px; margin: auto -4px 0 0; padding-top: 16px; border-top: 1px solid var(--line); }
            .avatar { flex: none; display: inline-flex; align-items: center; justify-content: center; width: 32px; height: 32px; border-radius: 50%; background: var(--wash); color: var(--ink); font-size: 0.875rem; font-weight: 600; }
            .account { flex: 1; min-width: 0; display: flex; flex-direction: column; align-items: flex-start; }
            .user { max-width: 100%; font-size: 0.9375rem; font-weight: 500; line-height: 1.3; }
            .signout { padding: 0; border: 0; background: none; color: var(--mute); font: inherit; font-size: 0.8125rem; line-height: 1.4; cursor: pointer; }
            .signout:hover { color: var(--ink); text-decoration: underline; text-underline-offset: 3px; }
            .truncate { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
        }
    `;
}
