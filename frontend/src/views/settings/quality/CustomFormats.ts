import { LitElement, html, css, nothing } from 'lit';
import { customElement, property, state, query } from 'lit/decorators.js';
import { API } from '../../../services/api';
import type { CustomFormat, FormatSpecification } from '../../../types';
import { base } from '../../../ds/base';
import '../../../ds/icon';
import '../../../ds/sheet';
import '../../../ds/state';
import type { DsSheet } from '../../../ds/sheet';
import { errorText, isDirty, snapshot, settingsStyles, type Feedback } from '../shared';
import { IMPLEMENTATIONS, blankSpec, fileName, formatBody, formatMeta, implementation, newFormat, optionsFor, withImplementation } from './formats';

type App = 'radarr' | 'sonarr';
const value = (e: Event) => (e.target as HTMLInputElement).value;
const checked = (e: Event) => (e.target as HTMLInputElement).checked;
const gb = (text: string) => text.trim() === '' ? undefined : Number(text);

// Owns the custom format list; the parent loads `formats` and reloads on `formats-changed`.
@customElement('settings-custom-formats')
export class SettingsCustomFormats extends LitElement {
    @property({ attribute: false }) formats: CustomFormat[] = [];
    @state() private draft: CustomFormat | null = null;
    @state() private baseline = '';
    @state() private editorOpen = false;
    @state() private saving = false;
    @state() private formError = '';
    @state() private deleteError = '';
    @state() private notice: Feedback | null = null;
    @state() private importApp: App = 'radarr';
    @state() private importText = '';
    @state() private importError = '';
    @state() private exporting: number | null = null;
    @query('ds-sheet.editor') private editor!: DsSheet;
    @query('ds-sheet.confirm') private confirm!: DsSheet;
    @query('ds-sheet.importer') private importer!: DsSheet;

    get dirty() { return isDirty(this.draft, this.baseline); }

    private changed() { this.dispatchEvent(new CustomEvent('formats-changed', { bubbles: true, composed: true })); }

    private async show() {
        this.formError = '';
        this.editorOpen = true;
        await this.updateComplete;
        this.editor.show();
    }

    openEditor(format: CustomFormat | null) {
        const key = format?.id ?? 0;
        if (this.dirty && this.draft?.id !== key) { void this.show(); return; }
        if (!this.draft || this.draft.id !== key) {
            this.draft = format ? JSON.parse(JSON.stringify(format)) as CustomFormat : newFormat();
            this.baseline = snapshot(this.draft);
        }
        this.notice = null;
        void this.show();
    }

    private discard() {
        this.draft = null; this.baseline = ''; this.formError = ''; this.editorOpen = false;
        this.editor?.close();
    }

    private onEditorClose() {
        this.editorOpen = false;
        if (!this.dirty) this.draft = null;
    }

    private setSpecs(fn: (specs: FormatSpecification[]) => FormatSpecification[]) {
        if (this.draft) this.draft = { ...this.draft, specifications: fn(this.draft.specifications) };
    }
    private patchSpec(index: number, patch: Partial<FormatSpecification>) {
        this.setSpecs(specs => specs.map((s, i) => i === index ? { ...s, ...patch } : s));
    }

    async save() {
        if (!this.draft) return;
        const built = formatBody(this.draft);
        if ('error' in built) { this.formError = built.error; return; }
        const { id, name } = built.body;
        this.saving = true;
        this.formError = '';
        try {
            await API.request(id ? `/admin/custom-formats/${id}` : '/admin/custom-formats', { method: id ? 'PUT' : 'POST', body: JSON.stringify(built.body) });
            this.notice = { tone: 'ok', text: `${name} ${id ? 'saved' : 'created'}.` };
            this.discard();
            this.changed();
        } catch (error) {
            this.formError = errorText(error, 'Unable to save the format.');
        } finally {
            this.saving = false;
        }
    }

    private async askDelete() {
        this.deleteError = '';
        await this.updateComplete;
        this.confirm.show();
    }

    async deleteFormat() {
        const id = this.draft?.id;
        if (!id) return;
        const name = this.draft?.name;
        this.saving = true;
        this.deleteError = '';
        try {
            await API.delete(`/admin/custom-formats/${id}`);
            this.notice = { tone: 'ok', text: `${name} deleted.` };
            this.confirm.close();
            this.discard();
            this.changed();
        } catch (error) {
            this.deleteError = errorText(error, 'Unable to delete the format.');
        } finally {
            this.saving = false;
        }
    }

    private async openImport() {
        this.importError = '';
        this.notice = null;
        await this.updateComplete;
        this.importer.show();
    }

    async importFormats() {
        const text = this.importText.trim();
        try { JSON.parse(text); } catch { this.importError = 'Paste the JSON of one format or an array of formats.'; return; }
        this.saving = true;
        this.importError = '';
        try {
            const imported = await API.request<CustomFormat[] | null>(`/admin/custom-formats/import?app=${this.importApp}`, { method: 'POST', body: text }) ?? [];
            const n = imported.length;
            this.notice = { tone: 'ok', text: `Imported ${n} ${n === 1 ? 'format' : 'formats'}${n ? `: ${imported.map(f => f.name).join(', ')}` : ''}.` };
            this.importText = '';
            this.importer.close();
            this.changed();
        } catch (error) {
            this.importError = errorText(error, 'Unable to import the formats.');
        } finally {
            this.saving = false;
        }
    }

    async exportFormat(format: CustomFormat) {
        this.exporting = format.id;
        this.notice = null;
        try {
            const data = await API.get<unknown>(`/admin/custom-formats/${format.id}/export?app=${format.specifications.some(spec => spec.implementation === 'ReleaseTypeSpecification') ? 'sonarr' : 'radarr'}`);
            const url = URL.createObjectURL(new Blob([typeof data === 'string' ? data : JSON.stringify(data, null, 2)], { type: 'application/json' }));
            const link = Object.assign(document.createElement('a'), { href: url, download: fileName(format.name) });
            document.body.append(link);
            link.click();
            link.remove();
            setTimeout(() => URL.revokeObjectURL(url), 0);
        } catch (error) {
            this.notice = { tone: 'fail', text: errorText(error, `Unable to export ${format.name}.`) };
        } finally {
            this.exporting = null;
        }
    }

    render() {
        const fail = this.notice?.tone === 'fail';
        return html`
            <div class="group">
                <span class="eyebrow">Custom formats</span>
                <p class="hint">Formats tag releases by title, source, group, flags and size. Each profile gives them a score.</p>
                <div class="bar">
                    <button class="btn sm primary" @click=${() => this.openEditor(null)}><ds-icon name="plus"></ds-icon>Add format</button>
                    <button class="btn sm" @click=${() => this.openImport()}>Import TRaSH JSON</button>
                </div>
                ${this.notice ? html`<p class="notice ${fail ? 'signal' : ''}" role=${fail ? 'alert' : 'status'}>${this.notice.text}</p>` : nothing}
                ${this.draft && !this.editorOpen && this.dirty ? html`
                    <p class="notice" role="status"><span class="grow">Unsaved edits to ${this.draft.name || 'a new format'}.</span>
                        <button class="btn sm" @click=${() => void this.show()}>Resume</button>
                        <button class="btn sm ghost" @click=${() => this.discard()}>Discard</button></p>` : nothing}
                ${this.formats.length === 0
                    ? html`<ds-state kind="empty" heading="No custom formats" message="Add a format, or import one from TRaSH Guides."></ds-state>`
                    : html`<ul class="list" aria-label="Custom formats">${this.formats.map(f => html`
                        <li class="item">
                            <button class="main" aria-label=${`Edit ${f.name}`} @click=${() => this.openEditor(f)}>
                                <span class="stack"><span class="name">${f.name}</span><span class="meta">${formatMeta(f)}</span></span>
                            </button>
                            <span class="end"><button class="btn sm ghost" aria-label=${`Export ${f.name}`} ?disabled=${this.exporting !== null} @click=${() => this.exportFormat(f)}>${this.exporting === f.id ? 'Exporting…' : 'Export'}</button></span>
                        </li>`)}</ul>`}
            </div>
            ${this.renderEditor()}${this.renderConfirm()}${this.renderImport()}`;
    }

    private renderValue(spec: FormatSpecification, i: number) {
        const impl = implementation(spec.implementation);
        if (impl?.kind === 'size') {
            return html`<div class="pair">
                <label class="label">Minimum (GB)<input class="field" name="min" type="number" inputmode="decimal" min="0" step="0.1" .value=${spec.min ? String(spec.min) : ''} @change=${(e: Event) => this.patchSpec(i, { min: gb(value(e)) })}></label>
                <label class="label">Maximum (GB)<input class="field" name="max" type="number" inputmode="decimal" min="0" step="0.1" placeholder="No limit" .value=${spec.max ? String(spec.max) : ''} @change=${(e: Event) => this.patchSpec(i, { max: gb(value(e)) })}></label>
            </div>`;
        }
        if (impl?.kind === 'select') {
            return html`<label class="label">${impl.label}
                <select class="field" name="value" @change=${(e: Event) => this.patchSpec(i, { value: value(e) })}>
                    ${optionsFor(spec).map(([v, label]) => html`<option value=${v} ?selected=${v === spec.value}>${label}</option>`)}
                </select></label>
                ${impl.id === 'LanguageSpecification' ? html`<label class="check"><input type="checkbox" name="exceptLanguage" .checked=${!!spec.exceptLanguage} @change=${(e: Event) => this.patchSpec(i, { exceptLanguage: checked(e) })}>Every language except this one</label>` : nothing}`;
        }
        return html`<label class="label">Pattern
            <input class="field mono" name="value" autocomplete="off" autocapitalize="off" spellcheck="false" placeholder="\\b(x265|HEVC)\\b" .value=${spec.value ?? ''} @input=${(e: Event) => this.patchSpec(i, { value: value(e) })}>
            <span class="hint">${impl?.hint ?? 'Value for this condition.'}</span></label>`;
    }

    private renderSpec(spec: FormatSpecification, i: number) {
        const known = implementation(spec.implementation);
        return html`
            <fieldset class="cond">
                <legend class="eyebrow">Condition ${i + 1}</legend>
                <label class="label">Type
                    <select class="field" name="implementation" @change=${(e: Event) => this.setSpecs(specs => specs.map((s, j) => j === i ? withImplementation(s, value(e)) : s))}>
                        ${known ? nothing : html`<option value=${spec.implementation} selected>${spec.implementation}</option>`}
                        ${IMPLEMENTATIONS.map(impl => html`<option value=${impl.id} ?selected=${impl.id === spec.implementation}>${impl.label}</option>`)}
                    </select></label>
                <label class="label">Name<input class="field" name="specName" autocomplete="off" .value=${spec.name} @input=${(e: Event) => this.patchSpec(i, { name: value(e) })}></label>
                ${this.renderValue(spec, i)}
                <label class="check"><input type="checkbox" name="negate" .checked=${spec.negate} @change=${(e: Event) => this.patchSpec(i, { negate: checked(e) })}><span>Negate<span class="hint"> · match when this is not true</span></span></label>
                <label class="check"><input type="checkbox" name="required" .checked=${spec.required} @change=${(e: Event) => this.patchSpec(i, { required: checked(e) })}><span>Required<span class="hint"> · must match, not just one of its type</span></span></label>
                <button class="btn sm danger self-start" type="button" aria-label=${`Remove condition ${i + 1}`} @click=${() => this.setSpecs(specs => specs.filter((_, j) => j !== i))}>Remove condition</button>
            </fieldset>`;
    }

    private renderEditor() {
        const d = this.draft;
        return html`
            <ds-sheet class="editor" heading=${d?.id ? 'Edit custom format' : 'New custom format'} @close=${this.onEditorClose}>
                ${d ? html`
                    <form class="form" novalidate @submit=${(e: Event) => { e.preventDefault(); void this.save(); }}>
                        <label class="label">Name<input class="field" name="name" placeholder="x265 (HD)" autocomplete="off" .value=${d.name} @input=${(e: Event) => { if (this.draft) this.draft = { ...this.draft, name: value(e) }; }}></label>
                        <p class="hint">A format matches when every condition type matches. Within a type, one condition is enough unless some are Required.</p>
                        ${d.specifications.map((s, i) => this.renderSpec(s, i))}
                        <button class="btn sm self-start" type="button" @click=${() => this.setSpecs(specs => [...specs, blankSpec()])}><ds-icon name="plus"></ds-icon>Add condition</button>
                        ${this.formError ? html`<p class="notice signal" role="alert">${this.formError}</p>` : nothing}
                        <div class="actions">
                            <button class="btn primary" type="submit" ?disabled=${this.saving}>${this.saving ? 'Saving…' : 'Save format'}</button>
                            <button class="btn" type="button" @click=${() => this.dirty ? this.discard() : this.editor.close()}>${this.dirty ? 'Discard changes' : 'Cancel'}</button>
                            ${d.id ? html`<button class="btn danger start" type="button" ?disabled=${this.saving} @click=${() => this.askDelete()}>Delete</button>` : nothing}
                        </div>
                    </form>` : nothing}
            </ds-sheet>`;
    }

    private renderConfirm() {
        return html`
            <ds-sheet class="confirm" heading="Delete custom format?">
                <p>${this.draft?.name ?? 'This format'} will be removed, and no profile will score it any more.</p>
                ${this.deleteError ? html`<p class="notice signal" role="alert">${this.deleteError}</p>` : nothing}
                <div slot="actions" class="actions">
                    <button class="btn primary" ?disabled=${this.saving} @click=${() => this.deleteFormat()}>${this.saving ? 'Deleting…' : 'Delete format'}</button>
                    <button class="btn" @click=${() => this.confirm.close()}>Keep it</button>
                </div>
            </ds-sheet>`;
    }

    private renderImport() {
        return html`
            <ds-sheet class="importer" heading="Import custom formats">
                <form class="form" novalidate @submit=${(e: Event) => { e.preventDefault(); void this.importFormats(); }}>
                    <label class="label">Written for
                        <select class="field" name="app" @change=${(e: Event) => { this.importApp = value(e) as App; }}>
                            <option value="radarr" ?selected=${this.importApp === 'radarr'}>Radarr</option>
                            <option value="sonarr" ?selected=${this.importApp === 'sonarr'}>Sonarr</option>
                        </select>
                        <span class="hint">Radarr and Sonarr number sources and flags differently.</span></label>
                    <label class="label">JSON
                        <textarea class="field mono" name="json" rows="10" spellcheck="false" .value=${this.importText} @input=${(e: Event) => { this.importText = value(e); }}></textarea>
                        <span class="hint">One TRaSH Guides format, a Radarr or Sonarr export, or an array of them. A format with the same name is replaced.</span></label>
                    ${this.importError ? html`<p class="notice signal" role="alert">${this.importError}</p>` : nothing}
                    <div class="actions">
                        <button class="btn primary" type="submit" ?disabled=${this.saving || !this.importText.trim()}>${this.saving ? 'Importing…' : 'Import'}</button>
                        <button class="btn" type="button" @click=${() => this.importer.close()}>Cancel</button>
                    </div>
                </form>
            </ds-sheet>`;
    }

    static styles = [base, settingsStyles, css`
        .bar { justify-content: flex-start; }
        .hint { margin: 0; }
        .check span .hint { display: inline; }
        .cond { gap: 12px; padding: 16px 0 4px; border-top: 1px solid var(--line); }
        .cond .check { display: flex; }
        .self-start { align-self: flex-start; }
        .end .btn { padding: 0 12px; }
        textarea.field { font-size: 0.8125rem; width: 100%; }
    `];
}
