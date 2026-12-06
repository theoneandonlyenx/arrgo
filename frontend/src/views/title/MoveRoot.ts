import { LitElement, html, css, nothing } from 'lit';
import { customElement, property, state, query } from 'lit/decorators.js';
import { API } from '../../services/api';
import type { LayoutMediaType, RenameJob, RootFolder } from '../../types';
import { base } from '../../ds/base';
import '../../ds/sheet';
import type { DsSheet } from '../../ds/sheet';
import { errorText } from '../settings/shared';

// Renders nothing unless more than one root exists for the media type.
@customElement('move-root')
export class MoveRoot extends LitElement {
    @property({ type: String }) mediaType: LayoutMediaType = 'movie';
    @property({ type: Number }) titleId = 0;
    @property({ type: String }) heading = 'Move to another root folder?';
    @state() private roots: RootFolder[] = [];
    @state() private target = '';
    @state() private busy = false;
    @state() private error = '';
    @state() private job: RenameJob | null = null;
    @query('ds-sheet') private sheet!: DsSheet;

    connectedCallback() {
        super.connectedCallback();
        API.layout.rootFolders(this.mediaType)
            .then(list => { this.roots = list ?? []; this.target = (this.roots.find(r => r.isDefault) ?? this.roots[0])?.path ?? ''; })
            .catch(() => { this.roots = []; });
    }

    private open() { this.error = ''; this.job = null; this.sheet.show(); }

    async move() {
        if (!this.target || this.busy) return;
        this.busy = true;
        this.error = '';
        try {
            this.job = await API.layout.move(this.mediaType, this.titleId, this.target);
        } catch (error) {
            this.error = errorText(error, 'Could not move the files. Nothing was changed.');
        } finally {
            this.busy = false;
        }
    }

    render() {
        if (this.roots.length < 2) return nothing;
        const failed = this.job?.state === 'failed';
        return html`
            <button class="btn ghost sm" @click=${this.open}>Move to another root…</button>
            <ds-sheet heading=${this.heading}>
                ${this.job
                    ? html`<p class="notice ${failed ? 'signal' : ''}" role=${failed ? 'alert' : 'status'}>${failed ? (this.job.error || 'The move failed.') : 'Move started. Files are copied across before the old ones are removed; this can take a while for large files.'}</p>`
                    : html`<p>Files move to the chosen root and ArrGo updates the paths. Pick where it should live.</p>
                        <label class="label">Root folder
                            <select class="field" .value=${this.target} @change=${(e: Event) => { this.target = (e.target as HTMLSelectElement).value; }}>
                                ${this.roots.map(r => html`<option value=${r.path} ?selected=${r.path === this.target}>${r.path}</option>`)}
                            </select>
                        </label>
                        ${this.error ? html`<p class="notice signal" role="alert">${this.error}</p>` : nothing}`}
                <div slot="actions" class="actions">
                    ${this.job ? nothing : html`<button class="btn primary" ?disabled=${this.busy || !this.target} @click=${() => this.move()}>${this.busy ? 'Moving…' : 'Move'}</button>`}
                    <button class="btn" @click=${() => this.sheet.close()}>${this.job ? 'Close' : 'Cancel'}</button>
                </div>
            </ds-sheet>`;
    }

    static styles = [base, css`
        :host { display: inline-block; }
        .label { display: flex; flex-direction: column; gap: 6px; margin: 12px 0; }
        .actions { display: flex; flex-direction: column; gap: 8px; width: 100%; }
        .notice { margin: 12px 0; }
    `];
}
