import { LitElement, html, css } from 'lit';
import { customElement, state, query } from 'lit/decorators.js';
import { keyed } from 'lit/directives/keyed.js';
import { API } from './services/api';
import type { DownloadRow } from './types';
import { bucket, loadDownloads } from './data/downloads';
import './ds/icon';
import './ds/sheet';
import './ds/state';
import './shell/AppNav';
import './views/NowView';
import './views/LibraryView';
import './views/LibraryImportView';
import './views/MovieView';
import './views/ShowView';
import './views/ActivityView';
import './views/LogsView';
import './views/SettingsView';
import './views/LoginView';
import './views/SetupView';
import './views/AddSheet';
import './views/ReleasePicker';

interface Opener { open(row?: DownloadRow): void }

@customElement('arrgo-app')
export class ArrgoApp extends LitElement {
    @state() private route = window.location.hash.slice(1) || 'home';
    @state() private authenticated = false;
    @state() private loading = true;
    @state() private username = '';
    // Set while first-run setup is unfinished; it takes over the whole screen.
    @state() private setup: '' | 'admin' | 'settings' = '';
    @state() private attention = 0;
    // Bumped when something outside a view changes data, so the view reloads.
    @state() private epoch = 0;
    @query('release-picker') private picker!: Opener;

    private timer: number | null = null;

    constructor() {
        super();
        window.addEventListener('hashchange', () => {
            this.route = window.location.hash.slice(1) || 'home';
            window.scrollTo(0, 0);
            void this.refreshAttention();
        });
        window.addEventListener('keydown', e => this.onKey(e));
        this.addEventListener('login-success', (e: Event) => {
            this.username = (e as CustomEvent<{ username: string }>).detail.username;
            this.authenticated = true;
            window.location.hash = '#home';
            // Re-check so a signed-in install with missing settings opens setup.
            void this.checkAuth();
        });
        this.addEventListener('logout', () => void this.logout());
        this.addEventListener('setup-done', (e: Event) => {
            this.setup = '';
            window.location.hash = (e as CustomEvent<{ route?: string } | undefined>).detail?.route ?? '#home';
            void this.checkAuth();
        });
        this.addEventListener('choose-release', (e: Event) => this.picker?.open((e as CustomEvent<DownloadRow>).detail));
    }

    async connectedCallback() {
        super.connectedCallback();
        await this.checkAuth();
        this.timer = window.setInterval(() => {
            if (document.visibilityState === 'visible') void this.refreshAttention();
        }, 30000);
    }

    disconnectedCallback() {
        super.disconnectedCallback();
        if (this.timer !== null) window.clearInterval(this.timer);
    }

    private onKey(e: KeyboardEvent) {
        if (e.key !== '/' || e.metaKey || e.ctrlKey || e.altKey || !this.authenticated) return;
        const target = e.composedPath()[0] as HTMLElement | undefined;
        if (target && (/^(input|textarea|select)$/i.test(target.tagName) || target.isContentEditable)) return;
        e.preventDefault();
        window.dispatchEvent(new CustomEvent('open-add'));
    }

    private async checkAuth() {
        this.loading = true;
        try {
            const result = await API.checkAuth();
            this.authenticated = result.authenticated;
            this.username = result.username || '';
            this.setup = result.setup ?? '';
            if (this.setup) return;
            if (!this.authenticated && this.route !== 'login') window.location.hash = '#login';
            else void this.refreshAttention();
        } catch (err) {
            console.error('Auth check failed:', err);
            this.authenticated = false;
            window.location.hash = '#login';
        } finally {
            this.loading = false;
        }
    }

    private async logout() {
        try {
            await API.logout();
            this.authenticated = false;
            this.username = '';
            this.attention = 0;
            window.location.hash = '#login';
        } catch (err) {
            console.error('Logout failed:', err);
        }
    }

    private async refreshAttention() {
        if (!this.authenticated) return;
        try {
            this.attention = bucket(await loadDownloads()).needs.length;
        } catch { /* keep the last count */ }
    }

    private onPickerChanged() {
        this.epoch++;
        void this.refreshAttention();
    }

    private page() {
        const [head, rest] = this.route.split('/');
        const id = Number(rest);
        switch (head) {
            case 'library': return rest === 'import' ? html`<library-import-view></library-import-view>` : html`<catalog-view .kind=${rest === 'shows' ? 'shows' : 'movies'}></catalog-view>`;
            case 'movie': return Number.isInteger(id) && id > 0 ? html`<movie-view .movieId=${id}></movie-view>` : html`<now-view></now-view>`;
            case 'show': return Number.isInteger(id) && id > 0 ? html`<show-view .showId=${id}></show-view>` : html`<now-view></now-view>`;
            case 'activity': return rest === 'logs' ? html`<logs-view></logs-view>` : html`<downloads-view></downloads-view>`;
            case 'settings': return html`<settings-view .section=${rest ?? ''}></settings-view>`;
            default: return html`<now-view></now-view>`;
        }
    }

    render() {
        if (this.loading) return html`<div class="boot"><ds-state kind="loading" heading="Loading"></ds-state></div>`;
        if (this.setup) return html`<setup-view .needsAdmin=${this.setup === 'admin'}></setup-view>`;
        if (!this.authenticated || this.route === 'login') return html`<login-view></login-view>`;
        return html`
            <div class="shell">
                <app-nav .route=${this.route} .attention=${this.attention} .username=${this.username}></app-nav>
                <main>${keyed(this.epoch, this.page())}</main>
            </div>
            <add-sheet></add-sheet>
            <release-picker @changed=${this.onPickerChanged}></release-picker>
        `;
    }

    static styles = css`
        :host { display: block; min-height: 100vh; background: var(--paper); color: var(--ink); font-family: var(--font); }
        main { display: block; min-width: 0; }
        .boot { display: flex; align-items: center; justify-content: center; min-height: 100vh; }
        @media (min-width: 900px) {
            .shell { display: grid; grid-template-columns: var(--rail) minmax(0, 1fr); align-items: start; }
        }
    `;
}
