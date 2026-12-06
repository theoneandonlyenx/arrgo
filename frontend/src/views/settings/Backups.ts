import { LitElement, html, css, nothing } from 'lit';
import { customElement, state, query } from 'lit/decorators.js';
import { API } from '../../services/api';
import { formatBytes } from '../../services/format';
import type { BackupEntry, BackupList, BackupSettings } from '../../types';
import { base } from '../../ds/base';
import '../../ds/sheet';
import '../../ds/state';
import type { DsSheet } from '../../ds/sheet';
import { errorText, isDirty, snapshot, settingsStyles, type Feedback } from './shared';

const RESTART_POLL_MS = 2000;
const when = (iso: string) => { const d = new Date(iso); return Number.isNaN(d.getTime()) ? iso : d.toLocaleString(); };

@customElement('settings-backups')
export class SettingsBackups extends LitElement {
    @state() private data: BackupList | null = null;
    @state() private loadError = '';
    @state() private draft: BackupSettings | null = null;
    @state() private baseline = '';
    @state() private result: Feedback | null = null;
    @state() private busy = '';
    @state() private deleting: BackupEntry | null = null;
    @state() private file: File | null = null;
    @state() private restoreError = '';
    @state() private restarting = false;
    @query('ds-sheet.delete') private deleteSheet!: DsSheet;
    @query('ds-sheet.restore') private restoreSheet!: DsSheet;
    private timer?: ReturnType<typeof setTimeout>;

    get dirty() { return isDirty(this.draft, this.baseline); }

    connectedCallback() {
        super.connectedCallback();
        void this.load();
    }

    disconnectedCallback() {
        super.disconnectedCallback();
        clearTimeout(this.timer);
    }

    async load() {
        this.loadError = '';
        try {
            const data = await API.layout.backups();
            if (!Array.isArray(data?.backups)) throw new Error('Unexpected backups response.');
            this.data = data;
            if (!this.dirty) { this.draft = { ...this.data.settings }; this.baseline = snapshot(this.draft); }
        } catch (error) {
            this.loadError = errorText(error, 'Unable to load backups.');
        }
    }

    private async run(label: string, work: () => Promise<string>) {
        if (this.busy) return;
        this.busy = label;
        this.result = null;
        try {
            this.result = { tone: 'ok', text: await work() };
        } catch (error) {
            this.result = { tone: 'fail', text: errorText(error, `Could not ${label}.`) };
        } finally {
            this.busy = '';
        }
    }

    createNow() {
        return this.run('create a backup', async () => { await API.layout.createBackup(); await this.load(); return 'Backup created.'; });
    }

    saveSettings() {
        return this.run('save the backup settings', async () => {
            await API.layout.saveBackupSettings(this.draft!);
            this.baseline = snapshot(this.draft);
            return 'Backup settings saved.';
        });
    }

    async deleteSelected() {
        const entry = this.deleting;
        if (!entry) return;
        this.deleteSheet.close();
        await this.run('delete the backup', async () => { await API.layout.deleteBackup(entry.name); await this.load(); return `Deleted ${entry.name}.`; });
    }

    private pick(event: Event) {
        this.file = (event.target as HTMLInputElement).files?.[0] ?? null;
        this.restoreError = '';
        if (this.file) this.restoreSheet.show();
    }

    async restore() {
        if (!this.file || this.busy) return;
        this.busy = 'restore';
        this.restoreError = '';
        try {
            await API.layout.restoreBackup(this.file);
            this.restarting = true;
            this.restoreSheet.close();
            this.waitForServer();
        } catch (error) {
            this.restoreError = errorText(error, 'Could not restore this backup. Nothing was changed.');
        } finally {
            this.busy = '';
        }
    }

    // The server restarts after a restore; reload once it answers again.
    private waitForServer() {
        this.timer = setTimeout(async () => {
            try {
                const response = await fetch('/api/auth/check', { credentials: 'include' });
                if (response.ok) { window.location.reload(); return; }
            } catch { /* still down */ }
            this.waitForServer();
        }, RESTART_POLL_MS);
    }

    private renderList(data: BackupList) {
        if (!data.backups.length) return html`<ds-state kind="empty" heading="No backups yet" message="Create one now, or let ArrGo make them on a schedule."></ds-state>`;
        return html`<div class="list">${data.backups.map(b => html`
            <div class="item"><div class="main stack">
                <span class="name">${b.name}</span>
                <span class="meta">${b.kind} · ${formatBytes(b.size)} · ${when(b.createdAt)}</span>
            </div>
            <div class="end">
                <a class="btn sm" href=${API.layout.backupUrl(b.name)} download=${b.name} aria-label=${`Download ${b.name}`}>Download</a>
                <button class="btn sm danger" aria-label=${`Delete ${b.name}`} @click=${() => { this.deleting = b; this.deleteSheet.show(); }}>Delete</button>
            </div></div>`)}</div>`;
    }

    render() {
        if (this.restarting) return html`<ds-state kind="loading" heading="ArrGo is restarting" message="This page reloads when it is back."></ds-state>`;
        if (this.loadError) return html`<ds-state kind="error" heading="Backups unavailable" message=${this.loadError}><button class="btn" @click=${() => this.load()}>Try again</button></ds-state>`;
        const data = this.data;
        if (!data || !this.draft) return html`<ds-state kind="loading" heading="Loading backups"></ds-state>`;
        const draft = this.draft;
        const num = (key: keyof BackupSettings) => (e: Event) => { this.draft = { ...draft, [key]: Number((e.target as HTMLInputElement).value) }; };
        return html`
            <div class="bar"><span class="summary">Saved in <span class="mono">${data.directory}</span></span>
                <button class="btn primary" ?disabled=${!!this.busy} @click=${() => this.createNow()}>${this.busy === 'create a backup' ? 'Creating…' : 'Back up now'}</button></div>
            ${this.result ? html`<p class="notice ${this.result.tone === 'fail' ? 'signal' : ''}" role=${this.result.tone === 'fail' ? 'alert' : 'status'}>${this.result.text}</p>` : nothing}
            ${this.renderList(data)}
            <section class="part"><h3>Schedule</h3>
                <div class="pair">
                    <label class="label">Every (hours, 0 = off)
                        <input class="field" name="intervalHours" type="number" min="0" .value=${String(draft.intervalHours)} @input=${num('intervalHours')}></label>
                    <label class="label">Keep for (days)
                        <input class="field" name="retentionDays" type="number" min="0" .value=${String(draft.retentionDays)} @input=${num('retentionDays')}></label>
                </div>
                <div><button class="btn" ?disabled=${!this.dirty || !!this.busy} @click=${() => this.saveSettings()}>Save schedule</button></div>
            </section>
            <section class="part"><h3>Restore</h3>
                <p class="hint">Replace ArrGo's data with a backup file. ArrGo restarts, and a backup of the current state is kept first.</p>
                <input class="field" type="file" name="file" accept=".zip,.db,.sqlite,.bak,.gz,application/octet-stream" aria-label="Backup file" @change=${this.pick}>
            </section>
            <ds-sheet class="delete" heading="Delete this backup?" @close=${() => { this.deleting = null; }}>
                <p>${this.deleting?.name ?? ''} is removed from disk and cannot be recovered.</p>
                <div slot="actions" class="actions">
                    <button class="btn danger" @click=${() => this.deleteSelected()}>Delete backup</button>
                    <button class="btn primary" @click=${() => this.deleteSheet.close()}>Keep it</button>
                </div>
            </ds-sheet>
            <ds-sheet class="restore" heading="Restore ${this.file?.name ?? 'backup'}?" @close=${() => { this.restoreError = ''; }}>
                <p>This replaces your current library data, settings and history with the contents of the backup. ArrGo restarts, so downloads and the app are unavailable for a moment. A backup of the current state is kept before anything is replaced.</p>
                ${this.restoreError ? html`<p class="notice signal" role="alert">${this.restoreError}</p>` : nothing}
                <div slot="actions" class="actions">
                    <button class="btn danger" ?disabled=${this.busy === 'restore'} @click=${() => this.restore()}>${this.busy === 'restore' ? 'Restoring…' : 'Restore and restart'}</button>
                    <button class="btn primary" @click=${() => this.restoreSheet.close()}>Cancel</button>
                </div>
            </ds-sheet>`;
    }

    static styles = [base, settingsStyles, css`
        .part { display: flex; flex-direction: column; gap: 12px; padding: 20px 0; border-top: 1px solid var(--line); margin-top: 20px; }
        h3 { margin: 0; font-size: 1.25rem; font-weight: 600; }
        .label { display: flex; flex-direction: column; gap: 6px; }
        .item .main.stack { flex-direction: column; align-items: flex-start; justify-content: center; gap: 2px; }
        .item .end a { text-decoration: none; }
        .notice { margin: 8px 0; }
    `];
}
