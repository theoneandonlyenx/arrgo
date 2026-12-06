import { LitElement, html, css, nothing } from 'lit';
import { customElement, state, query } from 'lit/decorators.js';
import { API } from '../../services/api';
import type { LayoutMediaType, RenameItem, RenameJob } from '../../types';
import { base } from '../../ds/base';
import '../../ds/sheet';
import type { DsSheet } from '../../ds/sheet';
import { errorText, settingsStyles, type Feedback } from './shared';

const POLL_MS = 1500;
const finished = (job: RenameJob) => job.state === 'done' || job.state === 'failed' || job.state === 'completed'
    || (!!job.items?.length && job.items.every(i => i.state === 'done' || i.state === 'failed'));

// Previews and applies a rename of every imported file for one media type.
@customElement('settings-rename')
export class SettingsRename extends LitElement {
    @state() private mediaType: LayoutMediaType = 'movie';
    @state() private items: RenameItem[] | null = null;
    @state() private busy = false;
    @state() private result: Feedback | null = null;
    @state() private job: RenameJob | null = null;
    @query('ds-sheet.apply') private sheet!: DsSheet;
    private timer?: ReturnType<typeof setTimeout>;

    disconnectedCallback() {
        super.disconnectedCallback();
        clearTimeout(this.timer);
    }

    private get changes() { return (this.items ?? []).filter(i => i.oldPath !== i.newPath); }
    private get conflicts() { return this.changes.filter(i => i.conflict); }

    async preview() {
        this.busy = true;
        this.result = null;
        this.job = null;
        try {
            this.items = (await API.layout.renamePreview(this.mediaType, 0)).items ?? [];
        } catch (error) {
            this.items = null;
            this.result = { tone: 'fail', text: errorText(error, 'Could not preview the rename.') };
        } finally {
            this.busy = false;
        }
    }

    async apply() {
        this.busy = true;
        try {
            this.job = await API.layout.rename(this.mediaType, 0);
            this.sheet.close();
            this.items = null;
            this.poll();
        } catch (error) {
            this.sheet.close();
            this.result = { tone: 'fail', text: errorText(error, 'Could not start the rename. No files were changed.') };
        } finally {
            this.busy = false;
        }
    }

    private poll() {
        const id = this.job?.id;
        if (id === undefined || (this.job && finished(this.job))) return this.settle();
        this.timer = setTimeout(async () => {
            try { this.job = await API.layout.renameJob(id); } catch (error) { this.result = { tone: 'fail', text: errorText(error, 'Lost track of the rename job. Check the library before retrying.') }; return; }
            this.poll();
        }, POLL_MS);
    }

    private settle() {
        const failed = (this.job?.items ?? []).filter(i => i.state === 'failed').length;
        this.result = failed || this.job?.state === 'failed'
            ? { tone: 'fail', text: `Rename finished with ${failed || 'some'} failed file${failed === 1 ? '' : 's'}. Failed files stay where they were.` }
            : { tone: 'ok', text: 'Rename finished.' };
    }

    private renderJob(job: RenameJob) {
        const items = job.items ?? [];
        const done = items.filter(i => i.state === 'done' || i.state === 'failed').length;
        return html`<p class="notice" role="status">${finished(job) ? 'Finished' : 'Renaming'}${items.length ? `: ${done} of ${items.length} files` : ''}</p>
            ${items.filter(i => i.state === 'failed').map(i => html`<p class="notice signal" role="alert">${i.title}: ${i.error || 'failed'}</p>`)}`;
    }

    render() {
        const changes = this.changes;
        const running = !!this.job && !finished(this.job);
        return html`
            <p class="hint">Applies the current naming to files already imported. Check the preview first; files with a conflict are skipped.</p>
            <div class="pills" role="radiogroup" aria-label="Media type">
                ${(['movie', 'show'] as const).map(t => html`<button class="chip" role="radio" aria-checked=${this.mediaType === t ? 'true' : 'false'} aria-pressed=${this.mediaType === t ? 'true' : 'false'}
                    @click=${() => { this.mediaType = t; this.items = null; this.result = null; }}>${t === 'movie' ? 'All movies' : 'All shows'}</button>`)}
                <button class="btn sm" ?disabled=${this.busy || running} @click=${() => this.preview()}>${this.busy && !this.job ? 'Checking…' : 'Preview'}</button>
            </div>
            ${this.items && !changes.length ? html`<p class="notice" role="status">Everything already matches the naming. Nothing to rename.</p>` : nothing}
            ${changes.length ? html`
                <ul class="list diff">${changes.map(i => html`<li class="item"><div class="main stack">
                    <span class="name">${i.title}</span>
                    <span class="meta mono">${i.oldPath}</span>
                    <span class="meta mono">→ ${i.newPath}</span>
                    ${(i.subtitles ?? []).map(s => html`<span class="meta mono">subtitle: ${s.old} → ${s.new}</span>`)}
                    ${i.conflict ? html`<span class="meta signal">Conflict: ${typeof i.conflict === 'string' ? i.conflict : 'a file already exists there'}. Skipped.</span>` : nothing}
                </div></li>`)}</ul>
                <div><button class="btn primary" ?disabled=${this.busy || changes.length === this.conflicts.length} @click=${() => this.sheet.show()}>Apply to ${changes.length - this.conflicts.length} files…</button></div>` : nothing}
            ${this.job ? this.renderJob(this.job) : nothing}
            ${this.result ? html`<p class="notice ${this.result.tone === 'fail' ? 'signal' : ''}" role=${this.result.tone === 'fail' ? 'alert' : 'status'}>${this.result.text}</p>` : nothing}
            <ds-sheet class="apply" heading="Rename ${changes.length - this.conflicts.length} files?">
                <p>Files are moved to the paths in the preview, with their subtitles. Conflicts are skipped and nothing is deleted. Downloads still seeding keep working.</p>
                <div slot="actions" class="actions">
                    <button class="btn primary" ?disabled=${this.busy} @click=${() => this.apply()}>${this.busy ? 'Starting…' : 'Rename files'}</button>
                    <button class="btn" @click=${() => this.sheet.close()}>Cancel</button>
                </div>
            </ds-sheet>`;
    }

    static styles = [base, settingsStyles, css`
        :host { display: flex; flex-direction: column; gap: 12px; }
        .pills { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; }
        .diff .item { padding: 8px 0; }
        .item .main.stack { flex-direction: column; align-items: flex-start; justify-content: center; gap: 2px; }
        .notice { margin: 0; }
    `];
}
