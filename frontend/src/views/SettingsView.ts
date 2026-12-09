import { LitElement, html, css, nothing } from 'lit';
import type { TemplateResult } from 'lit';
import { customElement, property, state, query } from 'lit/decorators.js';
import { API } from '../services/api';
import { routes } from '../data/routes';
import { base } from '../ds/base';
import '../ds/icon';
import '../ds/sheet';
import type { DsSheet } from '../ds/sheet';
import './settings/Account';
import './settings/ApiKeys';
import './settings/Availability';
import './settings/Indexers';
import './settings/Lists';
import './settings/Quality';
import './settings/Notifications';
import './settings/Subtitles';
import './settings/Media';
import './settings/Backups';
import './settings/Migration';

interface SectionDef { id: string; label: string; lead: string }

export const SECTIONS: SectionDef[] = [
    { id: 'connections', label: 'Connections', lead: 'Seerr, your download client and the services ArrGo talks to.' },
    { id: 'notifications', label: 'Notifications', lead: 'Phone alerts, and the apps ArrGo tells about new media.' },
    { id: 'indexers', label: 'Indexers', lead: 'Where ArrGo looks for releases.' },
    { id: 'lists', label: 'Lists', lead: 'Trakt, IMDb, TMDb and Plex lists that add titles on a schedule.' },
    { id: 'quality', label: 'Quality', lead: 'Which releases ArrGo accepts, and when it upgrades.' },
    { id: 'subtitles', label: 'Subtitles', lead: 'Languages, providers and what counts as found.' },
    { id: 'media', label: 'Media management', lead: 'File naming and the folders your library lives in.' },
    { id: 'migration', label: 'Migration', lead: 'Bring your libraries, settings and history over from Radarr, Sonarr, Prowlarr, Bazarr or qBittorrent.' },
    { id: 'backups', label: 'Backups', lead: 'Back up and restore ArrGo.' },
    { id: 'api-keys', label: 'API keys', lead: 'Named keys that let Seerr, autobrr and widgets talk to ArrGo.' },
    { id: 'account', label: 'Account', lead: 'Your sign-in and password.' },
];

export const sectionFor = (id: string): SectionDef | undefined => SECTIONS.find(s => s.id === id);

type Editable = Element & { dirty?: boolean };

@customElement('settings-view')
export class SettingsView extends LitElement {
    @property({ type: String }) section = '';
    @state() private username = '';
    @state() private pending = '';
    @query('[data-section]') private sectionEl?: Editable | null;
    @query('ds-sheet.leave') private leave!: DsSheet;

    private readonly beforeUnload = (event: BeforeUnloadEvent) => {
        if (this.sectionEl?.dirty) { event.preventDefault(); event.returnValue = ''; }
    };

    connectedCallback() {
        super.connectedCallback();
        window.addEventListener('beforeunload', this.beforeUnload);
        API.checkAuth().then(r => { this.username = r.username ?? ''; }).catch(() => { this.username = ''; });
    }

    disconnectedCallback() {
        super.disconnectedCallback();
        window.removeEventListener('beforeunload', this.beforeUnload);
    }

    private get current(): SectionDef | undefined { return sectionFor(this.section); }

    // Leaving a section with unsaved edits asks first; edits are never dropped silently.
    private guard(event: MouseEvent, id: string) {
        if (!this.sectionEl?.dirty || id === (this.current ?? SECTIONS[0]).id) return;
        event.preventDefault();
        this.pending = id;
        this.leave.show();
    }

    private leaveNow() {
        const target = this.pending;
        this.leave.close();
        this.pending = '';
        window.location.hash = target ? routes.settings(target) : routes.settings();
    }

    private body(id: string): TemplateResult {
        switch (id) {
            case 'indexers': return html`<settings-indexers data-section></settings-indexers>`;
            case 'lists': return html`<settings-lists data-section></settings-lists>`;
            case 'quality': return html`<settings-quality data-section></settings-quality><settings-availability></settings-availability>`;
            case 'subtitles': return html`<settings-subtitles data-section></settings-subtitles>`;
            case 'media': return html`<settings-media data-section></settings-media>`;
            case 'migration': return html`<settings-migration data-section .api=${API.migration}></settings-migration>`;
            case 'backups': return html`<settings-backups data-section></settings-backups>`;
            case 'api-keys': return html`<settings-api-keys data-section></settings-api-keys>`;
            case 'account': return html`<settings-account data-section .username=${this.username}></settings-account>`;
            case 'notifications': return html`<settings-notifications data-section view="notifications"></settings-notifications>`;
            default: return html`<settings-notifications data-section view="connections"></settings-notifications>`;
        }
    }

    render() {
        const chosen = this.current;
        const shown = chosen ?? SECTIONS[0];
        return html`
            <div class="page" data-detail=${chosen ? 'true' : 'false'}>
                <h1 class="display">Settings</h1>
                <div class="cols">
                    <nav class="index" aria-label="Settings sections">
                        <ul>
                            ${SECTIONS.map(s => html`
                                <li><a href=${routes.settings(s.id)} aria-current=${s.id === shown.id ? 'page' : nothing} @click=${(e: MouseEvent) => this.guard(e, s.id)}>
                                    <span class="mark" aria-hidden="true"></span>
                                    <span class="text"><span class="label">${s.label}</span><span class="lead">${s.lead}</span></span>
                                    <ds-icon class="chev" name="next"></ds-icon>
                                </a></li>`)}
                        </ul>
                    </nav>
                    <section class="detail" aria-labelledby="section-title">
                        <a class="back" href=${routes.settings()} @click=${(e: MouseEvent) => this.guard(e, '')}><ds-icon name="back"></ds-icon>Settings</a>
                        <h2 id="section-title" class="sectitle">${shown.label}</h2>
                        <p class="lead">${shown.lead}</p>
                        <div class="content">${this.body(shown.id)}</div>
                    </section>
                </div>
            </div>
            <ds-sheet class="leave" heading="Leave without saving?" @close=${() => { this.pending = ''; }}>
                <p>You have edits that are not saved. Leaving drops them.</p>
                <div slot="actions" class="actions">
                    <button class="btn primary" @click=${() => this.leave.close()}>Keep editing</button>
                    <button class="btn danger" @click=${() => this.leaveNow()}>Leave and discard</button>
                </div>
            </ds-sheet>`;
    }

    static styles = [base, css`
        :host { padding: 24px 16px calc(88px + env(safe-area-inset-bottom)); }
        .display { margin-bottom: 20px; }
        .cols { display: block; }
        .index li a { display: flex; align-items: center; gap: 12px; min-height: 64px; padding: 12px 0; border-bottom: 1px solid var(--line); }
        .index ul { border-top: 1px solid var(--line); }
        .text { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 2px; }
        .label { font-size: 1.0625rem; font-weight: 500; }
        .index .lead { font-size: 0.875rem; line-height: 1.35; color: var(--mute); }
        .mark { display: none; }
        .chev { color: var(--mute); }
        .back { display: inline-flex; align-items: center; gap: 6px; min-height: 44px; margin-left: -6px; padding-right: 12px; font-size: 0.9375rem; color: var(--mute); }
        .back:hover { color: var(--ink); }
        .sectitle { font-size: 2rem; line-height: 1.05; font-weight: 600; letter-spacing: -0.03em; }
        .detail > .lead { margin: 8px 0 20px; font-size: 1rem; line-height: 1.45; color: var(--mute); max-width: 52ch; }
        .detail { min-width: 0; }
        .content { min-width: 0; }
        .actions { display: flex; flex-direction: column; gap: 8px; width: 100%; }

        @media (max-width: 899px) {
            .page[data-detail="false"] .detail { display: none; }
            .page[data-detail="true"] .index, .page[data-detail="true"] .display { display: none; }
        }
        @media (min-width: 900px) {
            :host { padding: 28px 40px; }
            .display { margin-bottom: 28px; }
            .cols { display: flex; gap: 56px; align-items: flex-start; }
            .index { flex: none; width: 216px; position: sticky; top: 28px; }
            .index ul { border-top: 0; }
            .index li a { min-height: 40px; padding: 6px 0; border-bottom: 0; color: var(--mute); }
            .index li a:hover { color: var(--ink); }
            .index .lead, .chev { display: none; }
            .label { font-size: 1rem; font-weight: 400; }
            .mark { display: block; flex: none; width: 6px; height: 6px; border-radius: 50%; background: transparent; }
            .index a[aria-current="page"] { color: var(--ink); }
            .index a[aria-current="page"] .label { font-weight: 600; }
            .index a[aria-current="page"] .mark { background: var(--ink); }
            .detail { flex: 1; max-width: 640px; }
            .back { display: none; }
            .sectitle { font-size: 1.75rem; }
            .actions { flex-direction: row-reverse; }
        }
    `];
}
