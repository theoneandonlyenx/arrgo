import { LitElement, html, css, nothing } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { base } from '../../ds/base';
import '../../ds/icon';
import '../../ds/state';
import { API } from '../../services/api';
import type { PathCheck, PathMapping } from '../../types';
import { errorText, formStyles, isOffline, result, textField } from './notifications/form';

// Remote path mappings, edited as one list and saved together.
@customElement('settings-path-mappings')
export class SettingsPathMappings extends LitElement {
    // Hostname of the saved download client, prefilled into new rows.
    @property({ type: String }) host = '';
    @state() load: 'loading' | 'ready' | 'error' | 'offline' = 'loading';
    @state() loadError = '';
    @state() rows: PathMapping[] = [];
    @state() check?: PathCheck;
    @state() checkFailed = false;
    @state() confirming = -1;
    @state() busy = false;
    @state() outcome: { ok: boolean; text: string } | null = null;
    private saved = '[]';

    connectedCallback() {
        super.connectedCallback();
        void this.loadMappings();
        void this.recheck();
    }

    async loadMappings() {
        this.load = 'loading';
        try {
            this.rows = (await API.downloader.pathMappings()).mappings ?? [];
            this.saved = JSON.stringify(this.rows);
            this.load = 'ready';
        } catch (e) {
            this.loadError = errorText(e, 'Could not load path mappings.');
            this.load = isOffline(e) ? 'offline' : 'error';
        }
    }

    async recheck() {
        try {
            this.check = await API.downloader.pathCheck();
            this.checkFailed = false;
        } catch {
            this.checkFailed = true;
        }
    }

    get dirty() { return JSON.stringify(this.rows) !== this.saved; }

    add(row: PathMapping = { host: this.host, remotePath: '', localPath: '' }) {
        this.rows = [...this.rows, row];
        this.outcome = null;
    }

    private patch(i: number, patch: Partial<PathMapping>) { this.rows = this.rows.map((r, j) => j === i ? { ...r, ...patch } : r); }

    private removeRow(i: number) {
        this.rows = this.rows.filter((_, j) => j !== i);
        this.confirming = -1;
    }

    async save() {
        if (this.busy) return;
        this.busy = true;
        this.outcome = null;
        try {
            const list = this.rows.map(r => ({ host: r.host.trim(), remotePath: r.remotePath.trim(), localPath: r.localPath.trim() }));
            this.rows = (await API.downloader.savePathMappings(list)).mappings ?? [];
            this.saved = JSON.stringify(this.rows);
            this.outcome = { ok: true, text: 'Path mappings saved.' };
            await this.recheck();
        } catch (e) {
            this.outcome = { ok: false, text: errorText(e, 'Could not save path mappings.') };
        } finally {
            this.busy = false;
        }
    }

    render() {
        return html`
            <p class="note">Needed only when the download client runs in another container or machine and sees its download folder under a different path.</p>
            ${this.renderCheck()}
            ${this.renderList()}`;
    }

    private renderCheck() {
        const c = this.check;
        if (this.checkFailed) return html`<div class="pad"><p class="note">Could not check whether ArrGo can see the download folder.</p>
            <button type="button" class="btn sm" @click=${() => this.recheck()}>Retry</button></div>`;
        if (!c?.state) return nothing;
        if (c.state === 'ok') return html`<div class="pad">${result({ ok: true, text: c.message || 'ArrGo can see the download folder.' })}</div>`;
        if (c.state !== 'not_visible') return c.message ? html`<p class="note">${c.message}</p>` : nothing;
        const s = c.suggestion;
        return html`<div class="pad">${result({ ok: false, text: c.message || 'ArrGo cannot see the download folder.' })}
            ${s && !this.rows.some(r => r.remotePath === s.remotePath) ? html`<button type="button" class="btn sm" @click=${() => this.add({ ...s })}>Add suggested mapping</button>` : nothing}</div>`;
    }

    private renderList() {
        if (this.load === 'loading') return html`<ds-state kind="loading" heading="Loading path mappings"></ds-state>`;
        if (this.load !== 'ready') {
            const offline = this.load === 'offline';
            return html`<ds-state kind=${offline ? 'offline' : 'error'} heading=${offline ? 'Waiting for ArrGo' : 'Could not load path mappings'} message=${offline ? '' : this.loadError}>
                <button type="button" class="btn sm" @click=${() => this.loadMappings()}>Retry</button></ds-state>`;
        }
        const addButton = html`<button type="button" class="btn sm" @click=${() => this.add()}><ds-icon name="plus"></ds-icon>Add mapping</button>`;
        return html`
            ${this.rows.length ? html`<ul class="list">${this.rows.map((r, i) => this.renderRow(r, i))}</ul>`
                : html`<ds-state kind="empty" heading="No path mappings" message="ArrGo uses the download client's paths as they are.">${addButton}</ds-state>`}
            <div class="pad sec">
                ${this.rows.length ? html`<div>${addButton}</div>` : nothing}
                ${this.dirty ? html`<div><button type="button" class="btn primary" ?disabled=${this.busy} @click=${() => this.save()}>${this.busy ? 'Saving...' : 'Save mappings'}</button></div>` : nothing}
                ${result(this.outcome)}
            </div>`;
    }

    private renderRow(r: PathMapping, i: number) {
        const n = i + 1;
        if (this.confirming === i) {
            return html`<li class="row"><div class="confirm" role="alertdialog" aria-label="Remove mapping ${n}">
                <p>Remove the mapping for <strong>${r.remotePath || 'this path'}</strong>? It is gone once you save.</p>
                <div><button type="button" class="btn danger" @click=${() => this.removeRow(i)}>Remove mapping</button>
                    <button type="button" class="btn" @click=${() => { this.confirming = -1; }}>Keep it</button></div></div></li>`;
        }
        return html`<li class="row form">
            ${textField({ name: `host-${n}`, label: 'Host', value: r.host, help: 'The download client\'s hostname, as in its address.', onInput: v => this.patch(i, { host: v }) })}
            ${textField({ name: `remotePath-${n}`, label: 'Path in the download client', value: r.remotePath, placeholder: '/downloads', onInput: v => this.patch(i, { remotePath: v }) })}
            ${textField({ name: `localPath-${n}`, label: 'Same folder as ArrGo sees it', value: r.localPath, placeholder: '/data/downloads', onInput: v => this.patch(i, { localPath: v }) })}
            <div><button type="button" class="btn sm ghost" aria-label="Remove mapping ${n}" @click=${() => { this.confirming = i; this.outcome = null; }}>Remove</button></div>
        </li>`;
    }

    static styles = [base, formStyles, css`
        :host { display: block; }
        .note { margin: 0 16px 12px; }
        .pad { padding: 0 16px 16px; display: flex; flex-direction: column; align-items: flex-start; gap: 10px; }
        .row { padding: 16px; }
    `];
}
