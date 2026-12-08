import { LitElement, html, css, nothing } from 'lit';
import type { TemplateResult } from 'lit';
import { customElement, property, state, query } from 'lit/decorators.js';
import { base } from '../../ds/base';
import '../../ds/icon';
import '../../ds/sheet';
import '../../ds/state';
import './PhoneAlerts';
import './PathMappings';
import type { SettingsPathMappings } from './PathMappings';
import type { DsSheet } from '../../ds/sheet';
import { API } from '../../services/api';
import type { Notification, NotificationConfig, QbittorrentConnection, SeerrHealth, SeerrIntegration, SeerrIntegrationDiagnostic } from '../../types';
import { Drafts, checkField, errorText, formStyles, hasErrors, isOffline, result, selectField, textField } from './notifications/form';
import type { Errors } from './notifications/form';
import {
    CLIENTS, CLIENT_OPTIONS, CORE_EVENTS, MORE_EVENTS, channelSeed, channelTarget, clientOf, eventCount, hostOf, keepsSecret, newChannel, qbitPayload, qbitRow, qbitSeed, seerrPayload, seerrRow, seerrSeed, switchClient, validateChannel, validateQbit, validateSeerr, channelComplete, channelCue, channelLabel, channelPayload, numberInput, visibleEvents,
} from './notifications/model';
import type { ChannelType, ClientType, EventDef, QbitForm, Row, SeerrForm } from './notifications/model';
import { CHANNELS, CHANNEL_GROUPS, fieldDefault, isSavedSecret, typesIn } from './notifications/channels';
import type { FieldDef } from './notifications/channels';

type Load = 'loading' | 'ready' | 'error' | 'offline';
type Edit = { kind: 'channel'; key: string } | { kind: 'seerr' } | { kind: 'qbit' };
type Busy = '' | 'save' | 'test' | 'delete' | 'reconcile';

@customElement('settings-notifications')
export class SettingsNotifications extends LitElement {
    // 'connections' shows the services ArrGo talks to; 'notifications' shows phone alerts and channels.
    @property({ type: String }) view: 'connections' | 'notifications' = 'connections';
    @state() channels: Notification[] = [];
    @state() channelsLoad: Load = 'loading';
    @state() channelsError = '';
    @state() seerr?: SeerrIntegration;
    @state() seerrHealth?: SeerrHealth;
    @state() seerrDiagnostics: SeerrIntegrationDiagnostic[] = [];
    @state() seerrLoad: Load = 'loading';
    @state() qbit?: QbittorrentConnection;
    @state() qbitLoad: Load = 'loading';
    @state() edit: Edit | null = null;
    @state() restored = false;
    @state() showErrors = false;
    @state() busy: Busy = '';
    @state() confirmingDelete = false;
    @state() outcome: { ok: boolean; text: string } | null = null;
    @state() notice: { ok: boolean; text: string } | null = null;
    @state() revealed = new Set<string>();
    @query('ds-sheet') sheet!: DsSheet;

    private channelDrafts = new Drafts<Notification>();
    private seerrDrafts = new Drafts<SeerrForm>();
    private qbitDrafts = new Drafts<QbitForm>();

    connectedCallback() {
        super.connectedCallback();
        void this.loadAll();
    }

    loadAll() { return Promise.all([this.loadChannels(), this.loadSeerr(), this.loadQbit()]); }

    async loadChannels() {
        try {
            this.channels = (await API.get<Notification[] | null>('/admin/notification')) ?? [];
            this.channelsLoad = 'ready';
        } catch (e) {
            this.channelsError = errorText(e, 'Could not load channels.');
            this.channelsLoad = isOffline(e) ? 'offline' : 'error';
        }
    }

    async loadSeerr() {
        try {
            const status = await API.seerr.status();
            this.seerr = status.integration;
            this.seerrHealth = status.health;
            this.seerrDiagnostics = await API.seerr.diagnostics().catch(() => []);
            this.seerrLoad = 'ready';
        } catch (e) {
            this.seerrLoad = isOffline(e) ? 'offline' : 'error';
        }
    }

    async loadQbit() {
        try {
            this.qbit = (await API.qbittorrent.status()).connection;
            this.qbitLoad = 'ready';
        } catch (e) {
            this.qbitLoad = isOffline(e) ? 'offline' : 'error';
        }
    }

    private get key() { return this.edit?.kind === 'channel' ? this.edit.key : ''; }
    get channelForm() { return this.channelDrafts.get(this.key); }
    get seerrForm() { return this.seerrDrafts.get('seerr'); }
    get qbitForm() { return this.qbitDrafts.get('qbit'); }

    private errors(): Errors {
        if (!this.showErrors) return {};
        if (this.edit?.kind === 'channel' && this.channelForm) return validateChannel(this.channelForm);
        if (this.edit?.kind === 'seerr' && this.seerrForm) return validateSeerr(this.seerrForm);
        if (this.edit?.kind === 'qbit' && this.qbitForm) return validateQbit(this.qbitForm, this.qbit);
        return {};
    }

    private patchChannel(patch: Partial<Notification>) {
        this.channelDrafts.set(this.key, { ...this.channelForm!, ...patch });
        this.requestUpdate();
    }
    private patchConfig(patch: NotificationConfig) { this.patchChannel({ config: { ...this.channelForm!.config, ...patch } }); }
    private patchSeerr(patch: Partial<SeerrForm>) { this.seerrDrafts.set('seerr', { ...this.seerrForm!, ...patch }); this.requestUpdate(); }
    private patchQbit(patch: Partial<QbitForm>) { this.qbitDrafts.set('qbit', { ...this.qbitForm!, ...patch }); this.requestUpdate(); }
    private reveal = (name: string) => () => {
        const next = new Set(this.revealed);
        next.has(name) ? next.delete(name) : next.add(name);
        this.revealed = next;
    };

    private async present(edit: Edit, restored: boolean) {
        this.edit = edit;
        this.restored = restored;
        this.showErrors = false;
        this.busy = '';
        this.confirmingDelete = false;
        this.outcome = null;
        this.notice = null;
        this.revealed = new Set();
        await this.updateComplete;
        this.sheet.show();
    }

    openChannel(n?: Notification) {
        const key = n ? String(n.id) : 'new';
        const { restored } = this.channelDrafts.start(key, () => n ? channelSeed(n) : newChannel());
        return this.present({ kind: 'channel', key }, restored);
    }
    openSeerr() { return this.present({ kind: 'seerr' }, this.seerrDrafts.start('seerr', () => seerrSeed(this.seerr)).restored); }
    openQbit() { return this.present({ kind: 'qbit' }, this.qbitDrafts.start('qbit', () => qbitSeed(this.qbit)).restored); }

    // Edits that differ from the saved values stay as a draft when the sheet closes.
    onClose = () => {
        const edit = this.edit;
        if (!edit) return;
        const kept = edit.kind === 'channel' ? this.channelDrafts.settle(edit.key)
            : edit.kind === 'seerr' ? this.seerrDrafts.settle('seerr') : this.qbitDrafts.settle('qbit');
        this.edit = null;
        this.notice = kept ? { ok: true, text: 'Your edits were not saved. Open the item again to carry on.' } : null;
    };

    private finish(text: string) {
        const edit = this.edit;
        this.edit = null;
        if (edit?.kind === 'channel') this.channelDrafts.discard(edit.key);
        else if (edit?.kind === 'seerr') this.seerrDrafts.discard('seerr');
        else if (edit?.kind === 'qbit') this.qbitDrafts.discard('qbit');
        this.notice = { ok: true, text };
        this.sheet.close();
    }

    discardDraft() {
        const edit = this.edit;
        if (!edit) return;
        if (edit.kind === 'channel') {
            this.channelDrafts.discard(edit.key);
            const saved = this.channels.find(c => String(c.id) === edit.key);
            this.channelDrafts.start(edit.key, () => saved ? channelSeed(saved) : newChannel());
        } else if (edit.kind === 'seerr') {
            this.seerrDrafts.discard('seerr');
            this.seerrDrafts.start('seerr', () => seerrSeed(this.seerr));
        } else {
            this.qbitDrafts.discard('qbit');
            this.qbitDrafts.start('qbit', () => qbitSeed(this.qbit));
        }
        this.restored = false;
        this.showErrors = false;
        this.outcome = null;
    }

    // Returns whether the form is valid; otherwise shows the errors and focuses the first.
    private check(errors: Errors) {
        this.showErrors = true;
        if (!hasErrors(errors)) return true;
        void this.updateComplete.then(() => (this.shadowRoot?.querySelector('[aria-invalid="true"]') as HTMLElement | null)?.focus());
        return false;
    }

    async save() {
        const edit = this.edit;
        if (!edit || this.busy) return;
        if (edit.kind === 'channel') return this.saveChannel();
        return edit.kind === 'seerr' ? this.saveSeerr() : this.saveQbit();
    }

    async test() {
        const edit = this.edit;
        if (!edit || this.busy) return;
        if (edit.kind === 'channel') return this.testChannel();
        return edit.kind === 'seerr' ? this.testSeerr() : this.testQbit();
    }

    private async run(busy: Busy, work: () => Promise<void>) {
        this.busy = busy;
        this.outcome = null;
        try { await work(); } catch (e) { this.outcome = { ok: false, text: errorText(e, 'Something went wrong. Try again.') }; } finally { this.busy = ''; }
    }

    async saveChannel() {
        const form = this.channelForm!;
        if (!this.check(validateChannel(form))) return;
        await this.run('save', async () => {
            if (form.id) await API.request(`/admin/notification/${form.id}`, { method: 'PUT', body: JSON.stringify(channelPayload(form)) });
            else await API.post('/admin/notification', channelPayload(form));
            await this.loadChannels();
            this.finish(`${form.name.trim()} saved.`);
        });
    }

    async testChannel() {
        const form = this.channelForm!;
        if (!this.check(validateChannel(form))) return;
        await this.run('test', async () => {
            // A saved channel's id lets the server fill in secrets left blank.
            await API.post('/admin/notification/test', channelPayload(form));
            this.outcome = { ok: true, text: `Test sent to ${channelLabel(form)}. Nothing was saved.` };
        });
    }

    async deleteChannel() {
        const form = this.channelForm!;
        this.confirmingDelete = false;
        await this.run('delete', async () => {
            await API.delete(`/admin/notification/${form.id}`);
            await this.loadChannels();
            this.finish(`${form.name} deleted.`);
        });
    }

    async saveSeerr() {
        const form = this.seerrForm!;
        if (!this.check(validateSeerr(form))) return;
        await this.run('save', async () => {
            try {
                // Saving against revision 0 would be rejected as stale, so make sure we have the current one.
                if (!this.seerr) await this.loadSeerr();
                await API.seerr.update({ ...seerrPayload(form), revision: this.seerr?.revision || 0 });
            } catch (e) {
                if (errorText(e, '').includes('stale')) {
                    await this.loadSeerr();
                    throw new Error('Seerr settings changed somewhere else. They have been reloaded, so press Save again.');
                }
                throw e;
            }
            await this.loadSeerr();
            this.finish('Seerr saved.');
        });
    }

    async testSeerr() {
        const form = this.seerrForm!;
        if (!this.check(validateSeerr(form))) return;
        await this.run('test', async () => {
            const health = await API.seerr.test(seerrPayload(form));
            const ok = health.state === 'healthy';
            this.outcome = { ok, text: ok ? `Connected${health.version ? `, Seerr ${health.version}` : ''}. Nothing was saved.` : health.message || 'Seerr did not answer as expected.' };
        });
    }

    async reconcile() {
        await this.run('reconcile', async () => {
            await API.seerr.reconcile();
            await this.loadSeerr();
            this.outcome = { ok: true, text: 'Requests re-synced with Seerr.' };
        });
    }

    async saveQbit() {
        const form = this.qbitForm!;
        if (!this.check(validateQbit(form, this.qbit))) return;
        await this.run('save', async () => {
            try {
                if (!this.qbit) await this.loadQbit();
                await API.qbittorrent.update({ ...qbitPayload(form), revision: this.qbit?.revision || 0 });
            } catch (e) {
                if (errorText(e, '').includes('stale')) {
                    await this.loadQbit();
                    throw new Error('Download client settings changed somewhere else. They have been reloaded, so press Save again.');
                }
                throw e;
            }
            await this.loadQbit();
            void this.shadowRoot?.querySelector<SettingsPathMappings>('settings-path-mappings')?.recheck();
            this.finish(`${CLIENTS[form.clientType].name} saved.`);
        });
    }

    async testQbit() {
        const form = this.qbitForm!;
        if (!this.check(validateQbit(form, this.qbit))) return;
        await this.run('test', async () => {
            const health = await API.qbittorrent.test(qbitPayload(form));
            const ok = health.state === 'healthy';
            this.outcome = { ok, text: ok ? 'Connected. Nothing was saved.' : health.message || `${CLIENTS[form.clientType].name} did not answer as expected.` };
        });
    }

    render() {
        return html`
            ${this.view === 'notifications' ? html`
            <section aria-label="Notifications">
                ${this.notice ? html`<p class="notice" role="status">${this.notice.text}</p>` : nothing}
                <settings-phone-alerts></settings-phone-alerts>
                <div class="group">
                    <div class="head">
                        <h3 class="eyebrow">Notification channels</h3>
                        ${this.channelsLoad === 'ready' && this.channels.length ? this.addButton() : nothing}
                    </div>
                    ${this.renderChannels()}
                </div>
            </section>` : html`
            <section aria-label="Connections">
                ${this.notice ? html`<p class="notice" role="status">${this.notice.text}</p>` : nothing}
                <div class="group">
                    <div class="head"><h3 class="eyebrow">Services</h3></div>
                    ${this.renderServices()}
                </div>
                <div class="group">
                    <div class="head"><h3 class="eyebrow">Remote path mappings</h3></div>
                    <settings-path-mappings .host=${hostOf(this.qbit?.host)}></settings-path-mappings>
                </div>
            </section>`}
            <ds-sheet heading=${this.sheetHeading()} @close=${this.onClose}>${this.edit ? this.renderEditor() : nothing}
                ${this.edit ? html`<div slot="actions" class="foot">${this.renderFoot()}</div>` : nothing}
            </ds-sheet>
        `;
    }

    private addButton() {
        return html`<button type="button" class="btn sm primary" @click=${() => this.openChannel()}><ds-icon name="plus"></ds-icon>Add channel</button>`;
    }

    private serviceRow(name: string, kind: string, load: Load, row: Row, target: string, detail: string | undefined, open: () => void, retry: () => void): TemplateResult {
        if (load === 'loading') return html`<li><ds-state kind="loading" heading="Checking ${name}"></ds-state></li>`;
        if (load !== 'ready') {
            return html`<li class="item"><div class="open" style="cursor:default"><span class="dot signal"></span>
                <span class="main"><span class="t">${name}</span><span class="s signal">${load === 'offline' ? 'Reconnecting. Could not reach ArrGo.' : 'Could not load its settings.'}</span></span></div>
                <button type="button" class="btn sm" @click=${retry}>Retry</button></li>`;
        }
        return html`<li class="item"><button type="button" class="open" @click=${open}>
            <span class="dot ${row.tone === 'ink' ? '' : row.tone}"></span>
            <span class="main"><span class="t">${name}</span>
                <span class="s">${kind} · ${target || 'Not set up'}</span>
                ${detail ? html`<span class="s ${row.labelSignal ? 'signal' : ''}">${detail}</span>` : nothing}</span>
            <span class="meta ${row.labelSignal ? 'signal' : ''}">${row.label}${this.draftMark(name === 'Seerr' ? this.seerrDrafts.dirty('seerr') : this.qbitDrafts.dirty('qbit'))}</span></button></li>`;
    }

    get dirty() { return !!this.shadowRoot?.querySelector<SettingsPathMappings>('settings-path-mappings')?.dirty; }

    private draftMark(dirty: boolean) { return dirty ? html` · <span class="ink">Edited</span>` : nothing; }

    private renderServices() {
        const sRow = seerrRow(this.seerr, this.seerrHealth);
        const qRow = qbitRow(this.qbit);
        const sDetail = this.seerr?.enabled !== false && this.seerrHealth && this.seerrHealth.state !== 'healthy' ? this.seerrHealth.message : undefined;
        const qDetail = this.qbit?.lastSyncStatus && this.qbit.lastSyncStatus !== 'healthy' ? this.qbit.lastSyncMessage : undefined;
        return html`<ul class="list">
            ${this.serviceRow('Seerr', 'Request manager', this.seerrLoad, sRow, this.seerr?.baseUrl ?? '', sDetail, () => this.openSeerr(), () => { this.seerrLoad = 'loading'; void this.loadSeerr(); })}
            ${this.serviceRow(this.qbit ? clientOf(this.qbit).name : 'Download client', 'Download client', this.qbitLoad, qRow, this.qbit?.host ?? '', qDetail, () => this.openQbit(), () => { this.qbitLoad = 'loading'; void this.loadQbit(); })}
        </ul>`;
    }

    private renderChannels() {
        if (this.channelsLoad === 'loading') return html`<ds-state kind="loading" heading="Loading channels"></ds-state>`;
        if (this.channelsLoad !== 'ready') {
            const offline = this.channelsLoad === 'offline';
            return html`<ds-state kind=${offline ? 'offline' : 'error'} heading=${offline ? 'Waiting for ArrGo' : 'Could not load channels'} message=${offline ? 'Your edits are safe. This retries when you press the button.' : this.channelsError}>
                <button type="button" class="btn sm" @click=${() => { this.channelsLoad = 'loading'; void this.loadChannels(); }}>Retry</button></ds-state>`;
        }
        const pending = this.channelDrafts.dirty('new');
        if (!this.channels.length && !pending) {
            return html`<ds-state kind="empty" heading="No channels yet" message="Add Discord, Telegram, ntfy or another app to hear about grabs, imports and problems, Jellyfin, Emby or Plex to refresh libraries, or a Radarr/Sonarr webhook for Bazarr.">${this.addButton()}</ds-state>`;
        }
        return html`<ul class="list">
            ${pending ? html`<li class="item"><button type="button" class="open" @click=${() => this.openChannel()}><span class="dot mute"></span>
                <span class="main"><span class="t">New channel</span><span class="s">Not saved yet</span></span><span class="meta ink">Edited</span></button></li>` : nothing}
            ${this.channels.map(n => {
                const target = channelTarget(n);
                const complete = channelComplete(n);
                const cue = channelCue(n);
                return html`<li class="item"><button type="button" class="open" @click=${() => this.openChannel(n)}>
                    <span class="dot ${complete ? '' : 'signal'}"></span>
                    <span class="main"><span class="t">${n.name}</span><span class="s">${channelLabel(n)}${target ? ` · ${target}` : ''}</span></span>
                    <span class="meta ${complete ? '' : 'signal'}">${complete ? `${eventCount(n)} events` : 'Incomplete'}${cue ? ` · ${cue}` : ''}${this.draftMark(this.channelDrafts.dirty(String(n.id)))}</span></button></li>`;
            })}
        </ul>`;
    }

    private sheetHeading() {
        const e = this.edit;
        if (!e) return '';
        if (e.kind === 'seerr') return 'Seerr';
        if (e.kind === 'qbit') return 'Download client';
        return e.key === 'new' ? 'Add channel' : 'Edit channel';
    }

    private renderEditor() {
        const e = this.edit!;
        const errors = this.errors();
        return html`<form class="form" novalidate @submit=${(ev: Event) => { ev.preventDefault(); void this.save(); }}>
            ${this.restored ? html`<p class="notice" style="margin:0" role="status">Your earlier unsaved edits are back.
                <button type="button" class="btn sm" @click=${() => this.discardDraft()}>Discard edits</button></p>` : nothing}
            ${this.confirmingDelete ? this.renderDeleteConfirm()
                : e.kind === 'channel' ? this.renderChannelForm(errors)
                : e.kind === 'seerr' ? this.renderSeerrForm(errors) : this.renderQbitForm(errors)}
            ${this.confirmingDelete ? nothing : html`<div class="sec">${this.testBlock(e.kind)}${result(this.outcome)}</div>`}
        </form>`;
    }

    private testBlock(kind: Edit['kind']) {
        const channel = kind === 'channel';
        return html`<div>
            <button type="button" class="btn" ?disabled=${!!this.busy} @click=${() => this.test()}>
                ${this.busy === 'test' ? 'Testing...' : channel ? 'Send a test' : 'Test connection'}</button>
            ${kind === 'seerr' ? html`<button type="button" class="btn ghost" ?disabled=${!!this.busy || !this.seerr} @click=${() => this.reconcile()}>${this.busy === 'reconcile' ? 'Re-syncing...' : 'Re-sync requests'}</button>` : nothing}
            <p class="help" style="margin-top:6px">${channel ? 'Sends a test with the values above.' : 'Checks the values above.'} Nothing is saved until you press Save.</p>
        </div>`;
    }

    private renderFoot() {
        const e = this.edit!;
        if (this.confirmingDelete) {
            return html`<button type="button" class="btn danger" @click=${() => this.deleteChannel()}>Delete channel</button>
                <button type="button" class="btn" @click=${() => { this.confirmingDelete = false; }}>Keep it</button>`;
        }
        return html`<button type="button" class="btn primary" ?disabled=${!!this.busy} @click=${() => this.save()}>${this.busy === 'save' ? 'Saving...' : 'Save'}</button>
            <button type="button" class="btn ghost" @click=${() => this.sheet.close()}>Cancel</button>
            ${e.kind === 'channel' && this.channelForm?.id ? html`<button type="button" class="btn danger left" ?disabled=${!!this.busy} @click=${() => { this.confirmingDelete = true; this.outcome = null; }}>Delete</button>` : nothing}`;
    }

    private renderDeleteConfirm() {
        const f = this.channelForm!;
        return html`<div class="confirm" role="alertdialog" aria-label="Delete channel">
            <p>Delete <strong>${f.name}</strong>? ${channelLabel(f)} will stop hearing from ArrGo. This cannot be undone.</p></div>`;
    }

    private eventCheck(f: Notification, ev: EventDef) {
        return checkField({ name: ev.key, label: ev.label, checked: !!f[ev.key], help: ev.help, onChange: v => this.patchChannel({ [ev.key]: v }) });
    }

    private configField(f: Notification, d: FieldDef, errors: Errors) {
        const value = f.config[d.key];
        const set = (v: string | number | boolean) => this.patchConfig({ [d.key]: v });
        if (d.kind === 'check') return checkField({ name: d.key, label: d.label, checked: !!value, help: d.help, onChange: set });
        if (d.kind === 'select') return selectField({ name: d.key, label: d.label, value: String(value ?? fieldDefault(d)), options: d.options ?? [], help: d.help, onChange: set });
        const secret = d.kind === 'password';
        return textField({
            name: d.key, label: d.label, type: d.kind, value: String(value ?? ''), error: errors[d.key], min: d.min,
            placeholder: isSavedSecret(f, d) ? 'Saved. Leave blank to keep it.' : d.placeholder,
            help: secret ? `${d.help ? `${d.help} ` : ''}Stored securely and never shown again.` : d.help,
            inputmode: d.kind === 'number' && (d.min ?? 0) >= 0 ? 'numeric' : undefined,
            revealed: this.revealed.has(d.key), onReveal: secret ? this.reveal(d.key) : undefined,
            onInput: v => set(d.kind === 'number' ? numberInput(v) : v),
        });
    }

    private renderPicker(f: Notification) {
        const chip = (t: ChannelType) => html`<button type="button" class="chip" aria-pressed=${f.implementation === t ? 'true' : 'false'}
            @click=${() => { if (f.implementation !== t) { this.channelDrafts.set(this.key, newChannel(t, f)); this.outcome = null; this.showErrors = false; this.revealed = new Set(); this.requestUpdate(); } }}>${CHANNELS[t].label}</button>`;
        return html`<div class="fld" role="group" aria-labelledby="type-l"><span class="label" id="type-l">Where should it go?</span>
            ${CHANNEL_GROUPS.map(g => html`<span class="help" id="g-${g.split(' ')[0]}">${g}</span>
                <div class="chips" role="group" aria-labelledby="g-${g.split(' ')[0]}">${typesIn(g).map(chip)}</div>`)}
            <span class="help ink">${CHANNELS[f.implementation].help}</span></div>`;
    }

    private renderChannelForm(errors: Errors) {
        const f = this.channelForm!;
        const def = CHANNELS[f.implementation];
        const extra = def.fields.filter(d => d.extra);
        const more = visibleEvents(f.implementation, MORE_EVENTS);
        return html`
            ${f.id ? html`<p class="help">${def.label}. ${def.help}</p>` : this.renderPicker(f)}
            ${textField({ name: 'name', label: 'Name', value: f.name, error: errors.name, placeholder: def.label, onInput: v => this.patchChannel({ name: v }) })}
            ${checkField({ name: 'enabled', label: 'Channel is on', checked: f.enabled, help: 'Turn off to pause messages without losing the events below.', onChange: v => this.patchChannel({ enabled: v }) })}
            ${def.fields.filter(d => !d.extra).map(d => this.configField(f, d, errors))}
            ${extra.length ? html`<details ?open=${extra.some(d => errors[d.key] || isSavedSecret(f, d) || f.config[d.key] !== fieldDefault(d))}><summary>More options</summary><div class="inner">
                ${extra.map(d => this.configField(f, d, errors))}</div></details>` : nothing}
            <fieldset><legend class="eyebrow">Tell me when</legend>${visibleEvents(f.implementation, CORE_EVENTS).map(ev => this.eventCheck(f, ev))}</fieldset>
            ${more.length ? html`<details><summary>More events</summary><div class="inner">${more.map(ev => this.eventCheck(f, ev))}</div></details>` : nothing}
            <details ?open=${!!f.tags}><summary>Advanced</summary><div class="inner">
                ${textField({ name: 'channelTags', label: 'Tags', value: f.tags ?? '', help: 'Optional. Comma-separated.', onInput: v => this.patchChannel({ tags: v }) })}
            </div></details>`;
    }

    private renderSeerrForm(errors: Errors) {
        const f = this.seerrForm!;
        const diag = this.seerrDiagnostics.filter(d => d.category || d.message).slice(0, 3);
        const health = this.seerrHealth;
        return html`
            ${health?.message ? html`<p class="help" role="status">Last check: ${health.message}${health.version ? ` (Seerr ${health.version})` : ''}</p>` : nothing}
            ${textField({ name: 'baseUrl', label: 'Seerr address', type: 'url', value: f.baseUrl, placeholder: 'https://seerr.example', error: errors.baseUrl, onInput: v => this.patchSeerr({ baseUrl: v }) })}
            ${textField({ name: 'apiKey', label: 'API token', type: 'password', value: f.apiKey, placeholder: this.seerr?.hasApiKey ? 'Saved. Leave blank to keep it.' : undefined,
                help: 'Stored securely and never shown again.', revealed: this.revealed.has('apiKey'), onReveal: this.reveal('apiKey'), onInput: v => this.patchSeerr({ apiKey: v }) })}
            ${checkField({ name: 'enabled', label: 'Coordinate requests with Seerr', checked: f.enabled, onChange: v => this.patchSeerr({ enabled: v }) })}
            <details ?open=${!!errors.publicUrl || !!errors.timeoutSeconds || !!errors.minimumVersionMajor || !!errors.rateLimitSeconds}><summary>Advanced</summary><div class="inner">
                ${textField({ name: 'publicUrl', label: 'Public address', type: 'url', value: f.publicUrl, placeholder: 'https://seerr.your-domain.example', error: errors.publicUrl,
                    help: 'Used in links people open. Leave empty to use the address above.', onInput: v => this.patchSeerr({ publicUrl: v }) })}
                ${textField({ name: 'timeoutSeconds', label: 'Give up after (seconds)', type: 'number', min: 1, inputmode: 'numeric', value: f.timeoutSeconds, error: errors.timeoutSeconds, onInput: v => this.patchSeerr({ timeoutSeconds: v }) })}
                ${textField({ name: 'minimumVersionMajor', label: 'Oldest Seerr version', type: 'number', min: 3, inputmode: 'numeric', value: f.minimumVersionMajor, error: errors.minimumVersionMajor, help: 'Major version number.', onInput: v => this.patchSeerr({ minimumVersionMajor: v }) })}
                ${textField({ name: 'rateLimitSeconds', label: 'Pause between requests (seconds)', type: 'number', min: 1, inputmode: 'numeric', value: f.rateLimitSeconds, error: errors.rateLimitSeconds, onInput: v => this.patchSeerr({ rateLimitSeconds: v }) })}
            </div></details>
            ${diag.length ? html`<details class="diag"><summary>Recent problems</summary><div class="inner" aria-label="Seerr diagnostics">
                ${diag.map(d => html`<p>${d.category && d.message ? `${d.category}: ${d.message}` : d.category || d.message}</p>`)}</div></details>` : nothing}`;
    }

    private renderQbitForm(errors: Errors) {
        const f = this.qbitForm!;
        const c = CLIENTS[f.clientType];
        const keptSecret = keepsSecret(this.qbit, f.clientType);
        return html`
            ${selectField({ name: 'clientType', label: 'Download client', value: f.clientType, options: CLIENT_OPTIONS, help: c.help,
                onChange: v => { this.qbitDrafts.set('qbit', switchClient(f, v as ClientType)); this.outcome = null; this.requestUpdate(); } })}
            ${textField({ name: 'host', label: `${c.name} address`, type: 'url', value: f.host, placeholder: c.host, error: errors.host, onInput: v => this.patchQbit({ host: v }) })}
            ${f.clientType === 'transmission' ? textField({ name: 'username', label: 'Username', value: f.username, onInput: v => this.patchQbit({ username: v }) }) : nothing}
            ${textField({ name: 'apiKey', label: c.secret, type: 'password', value: f.apiKey, placeholder: keptSecret ? 'Saved. Leave blank to keep it.' : undefined, error: errors.apiKey,
                help: 'Stored securely and never shown again.', revealed: this.revealed.has('apiKey'), onReveal: this.reveal('apiKey'), onInput: v => this.patchQbit({ apiKey: v }) })}
            ${checkField({ name: 'enabled', label: `Use this ${c.name} connection`, checked: f.enabled, help: 'Changes apply as soon as you save.', onChange: v => this.patchQbit({ enabled: v }) })}
            ${f.clientType !== 'qbittorrent' ? nothing : html`<details ?open=${!!f.trackerListUrl}><summary>Tracker list</summary><div class="inner">
                ${textField({ name: 'trackerListUrl', label: 'Tracker list address', type: 'url', value: f.trackerListUrl, error: errors.trackerListUrl,
                    placeholder: 'https://raw.githubusercontent.com/ngosang/trackerslist/master/trackers_all.txt',
                    help: 'Optional. A list of trackers, one per line, added to new downloads and refreshed daily.', onInput: v => this.patchQbit({ trackerListUrl: v }) })}
                ${this.qbit?.lastSyncAt ? html`<p class="help">Last sync ${new Date(this.qbit.lastSyncAt).toLocaleString()}${this.qbit.lastSyncMessage ? `: ${this.qbit.lastSyncMessage}` : ''}</p>` : nothing}
            </div></details>`}`;
    }

    static styles = [base, formStyles, css`
        .eyebrow { margin: 0; }
        .ink { color: var(--ink); }
        .notice .btn { flex: none; }
    `];
}
