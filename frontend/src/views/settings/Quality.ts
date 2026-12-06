import { LitElement, html, css, nothing } from 'lit';
import { customElement, state, query } from 'lit/decorators.js';
import { API } from '../../services/api';
import type { CustomFormat, FormatItem, QualityDefinition, QualityPolicy, QualityProfile, QualityProfileItem } from '../../types';
import { base } from '../../ds/base';
import '../../ds/icon';
import '../../ds/sheet';
import '../../ds/state';
import type { DsSheet } from '../../ds/sheet';
import './Preview';
import './quality/CustomFormats';
import type { SettingsCustomFormats } from './quality/CustomFormats';
import { errorText, isDirty, snapshot, settingsStyles, type Feedback } from './shared';

// Ranking weights live server side; drop them from saved policies.
const REMOVED_POLICY_FIELDS = ['codecCompatibilityWeight', 'qualityWeight', 'sizeWeight', 'reportedSwarmWeight', 'ageWeight', 'verifiedSourceWeight'];
const GB = 2 ** 30;

export function cleanPolicy(policy: unknown): QualityPolicy {
    if (!policy || typeof policy !== 'object' || Array.isArray(policy)) throw new TypeError('policy is not an object');
    const cleaned = { ...(policy as Record<string, unknown>) };
    REMOVED_POLICY_FIELDS.forEach(field => delete cleaned[field]);
    return cleaned as QualityPolicy;
}

export function parseCodecs(value: string): string[] {
    return value.split(',').map(codec => codec.trim().toLowerCase()).filter(Boolean);
}

export interface ProfileDraft {
    id?: number;
    name: string;
    upgradeAllowed: boolean;
    cutoff: number;
    items: QualityProfileItem[];
    formatItems: FormatItem[];
    minFormatScore: number;
    cutoffFormatScore: number;
    policy: QualityPolicy;
    policyJSON: string;
}

type CodecField = 'preferredCodecs' | 'allowedCodecs' | 'blockedCodecs';
type FlagField = 'block10Bit' | 'blockHdr' | 'blockDv' | 'blockForeignOnly';

const byRankDesc = (a: QualityProfileItem, b: QualityProfileItem) => (b.quality?.rank || 0) - (a.quality?.rank || 0);

// A draft always lists every known quality and custom format, so unticked ones can be ticked and unscored ones scored.
export function profileDraft(profile: QualityProfile | null, definitions: QualityDefinition[], formats: CustomFormat[] = []): ProfileDraft {
    const formatItems = formats.map(f => ({ format: f.id, name: f.name, score: profile?.formatItems?.find(i => i.format === f.id)?.score ?? 0 }));
    if (!profile) {
        const policy: QualityPolicy = { allowMultiLanguage: true };
        return {
            name: '', upgradeAllowed: true, cutoff: definitions[0]?.id ?? 1, policy, policyJSON: JSON.stringify(policy, null, 2),
            items: definitions.map(d => ({ qualityId: d.id, allowed: false, quality: d })),
            formatItems, minFormatScore: 0, cutoffFormatScore: 0,
        };
    }
    const copy = JSON.parse(JSON.stringify(profile)) as QualityProfile;
    const policy = cleanPolicy(copy.policy || { allowMultiLanguage: true });
    const items = copy.items ?? [];
    const have = new Set(items.map(i => i.qualityId));
    definitions.filter(d => !have.has(d.id)).forEach(d => items.push({ qualityId: d.id, allowed: false, quality: d }));
    items.forEach(i => { i.quality ??= definitions.find(d => d.id === i.qualityId); });
    items.sort(byRankDesc);
    return {
        id: copy.id, name: copy.name, upgradeAllowed: copy.upgradeAllowed, cutoff: copy.cutoff, items, formatItems,
        minFormatScore: copy.minFormatScore ?? 0, cutoffFormatScore: copy.cutoffFormatScore ?? 0, policy, policyJSON: JSON.stringify(policy, null, 2),
    };
}

// Field edits and the JSON box describe the same policy; keep them in step.
export function withPolicy(draft: ProfileDraft, policy: QualityPolicy): ProfileDraft {
    return { ...draft, policy, policyJSON: JSON.stringify(policy, null, 2) };
}

export function withCodecs(draft: ProfileDraft, field: CodecField, value: string): ProfileDraft {
    const codecs = parseCodecs(value);
    return withPolicy(draft, { ...draft.policy, [field]: field === 'preferredCodecs' || codecs.length ? codecs : undefined });
}

// Reloaded formats update an open draft: removed formats drop out, new ones start unscored, scores stay.
export function withFormats(draft: ProfileDraft, formats: CustomFormat[]): ProfileDraft {
    const formatItems = formats.map(f => ({ format: f.id, name: f.name, score: draft.formatItems.find(i => i.format === f.id)?.score ?? 0 }));
    return { ...draft, formatItems };
}

export function withFormatScore(draft: ProfileDraft, format: number, value: string): ProfileDraft {
    return { ...draft, formatItems: draft.formatItems.map(i => i.format === format ? { ...i, score: toInt(value) } : i) };
}

// An empty box means "use the default of 1".
export function withMinSeeders(draft: ProfileDraft, value: string): ProfileDraft {
    return withPolicy(draft, { ...draft.policy, minSeeders: value.trim() === '' ? undefined : toInt(value) });
}

const toInt = (value: string) => Math.trunc(Number(value)) || 0;

export function withSizeGB(draft: ProfileDraft, value: string): ProfileDraft {
    const gb = parseFloat(value);
    return withPolicy(draft, { ...draft.policy, preferredSizeBytes: Number.isFinite(gb) && gb > 0 ? Math.round(gb * GB) : undefined });
}

// The JSON box is authoritative once it parses; mid-edit garbage keeps the last good policy.
export function withPolicyJSON(draft: ProfileDraft, text: string): ProfileDraft {
    try { return { ...draft, policyJSON: text, policy: cleanPolicy(JSON.parse(text)) }; } catch { return { ...draft, policyJSON: text }; }
}

export function profileBody(draft: ProfileDraft): { body: Omit<ProfileDraft, 'policyJSON'> } | { error: string } {
    if (!draft.name.trim()) return { error: 'Give the profile a name.' };
    let policy: QualityPolicy;
    try { policy = cleanPolicy(JSON.parse(draft.policyJSON || '{}')); } catch { return { error: 'Policy JSON must be a valid object.' }; }
    if (policy.minSeeders !== undefined && !(Number.isInteger(policy.minSeeders) && policy.minSeeders >= 0)) return { error: 'Minimum seeders must be a whole number, 0 or more.' };
    const { policyJSON: _json, ...rest } = draft;
    return { body: { ...rest, name: draft.name.trim(), cutoff: Number(draft.cutoff), policy } };
}

const FLAGS: { name: FlagField; label: string; help: string }[] = [
    { name: 'block10Bit', label: 'Block 10-bit', help: 'For players that cannot decode it.' },
    { name: 'blockHdr', label: 'Block HDR', help: 'Reject HDR releases.' },
    { name: 'blockDv', label: 'Block Dolby Vision', help: 'Reject Dolby Vision releases.' },
    { name: 'blockForeignOnly', label: 'Block foreign-only audio', help: 'Reject releases with no audio in a language you asked for.' },
];

@customElement('settings-quality')
export class SettingsQuality extends LitElement {
    @state() private profiles: QualityProfile[] = [];
    @state() private definitions: QualityDefinition[] = [];
    @state() private formats: CustomFormat[] = [];
    @state() private loading = true;
    @state() private loadError = '';
    @state() private draft: ProfileDraft | null = null;
    @state() private baseline = '';
    @state() private editorOpen = false;
    @state() private saving = false;
    @state() private formError = '';
    @state() private notice: Feedback | null = null;
    @state() private deleteError = '';
    @query('ds-sheet.editor') private editor!: DsSheet;
    @query('ds-sheet.confirm') private confirm!: DsSheet;
    @query('settings-custom-formats') private formatsEl?: SettingsCustomFormats;

    get dirty() { return isDirty(this.draft, this.baseline) || !!this.formatsEl?.dirty; }
    private get profileDirty() { return isDirty(this.draft, this.baseline); }

    connectedCallback() {
        super.connectedCallback();
        void this.load();
    }

    // A quiet reload keeps the page (and the custom formats panel's notice) on screen.
    async load(quiet = false) {
        if (!quiet) this.loading = true;
        this.loadError = '';
        try {
            const [profiles, definitions, formats] = await Promise.all([
                API.get<QualityProfile[]>('/admin/quality-profiles'),
                API.get<QualityDefinition[]>('/admin/quality-profiles/definitions'),
                API.get<CustomFormat[] | null>('/admin/custom-formats'),
            ]);
            this.profiles = profiles;
            this.definitions = [...definitions].sort((a, b) => b.rank - a.rank);
            this.formats = formats ?? [];
            if (this.draft) {
                // Merge into the baseline too, so a format list change alone does not mark the draft dirty.
                this.draft = withFormats(this.draft, this.formats);
                if (this.baseline) this.baseline = snapshot(withFormats(JSON.parse(this.baseline) as ProfileDraft, this.formats));
            }
        } catch (error) {
            this.loadError = errorText(error, 'Unable to load quality profiles.');
        } finally {
            this.loading = false;
        }
    }

    private async show() {
        this.formError = '';
        this.editorOpen = true;
        await this.updateComplete;
        this.editor.show();
    }

    openEditor(profile: QualityProfile | null) {
        const key = profile?.id;
        // Keep unsaved edits to one profile from being replaced by opening another.
        if (this.profileDirty && this.draft?.id !== key) { void this.show(); return; }
        if (!this.draft || this.draft.id !== key) {
            this.draft = profileDraft(profile, this.definitions, this.formats);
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
        if (!this.profileDirty) this.draft = null;
    }

    private set(change: Partial<ProfileDraft>) { if (this.draft) this.draft = { ...this.draft, ...change }; }
    private edit(fn: (draft: ProfileDraft) => ProfileDraft) { if (this.draft) this.draft = fn(this.draft); }

    private toggleQuality(qualityId: number, allowed: boolean) {
        this.edit(d => ({ ...d, items: d.items.map(i => i.qualityId === qualityId ? { ...i, allowed } : i) }));
    }

    async save() {
        if (!this.draft) return;
        const built = profileBody(this.draft);
        if ('error' in built) { this.formError = built.error; return; }
        this.saving = true;
        this.formError = '';
        try {
            const id = built.body.id;
            await API.request(id ? `/admin/quality-profiles/${id}` : '/admin/quality-profiles', { method: id ? 'PUT' : 'POST', body: JSON.stringify(built.body) });
            await this.load();
            this.notice = { tone: 'ok', text: `${built.body.name} ${id ? 'saved' : 'created'}.` };
            this.discard();
        } catch (error) {
            this.formError = errorText(error, 'Unable to save the profile.');
        } finally {
            this.saving = false;
        }
    }

    private async askDelete() {
        this.deleteError = '';
        await this.updateComplete;
        this.confirm.show();
    }

    async deleteProfile() {
        const id = this.draft?.id;
        if (id === undefined) return;
        const name = this.draft?.name;
        this.saving = true;
        this.deleteError = '';
        try {
            await API.delete(`/admin/quality-profiles/${id}`);
            await this.load();
            this.notice = { tone: 'ok', text: `${name} deleted.` };
            this.confirm.close();
            this.discard();
        } catch (error) {
            this.deleteError = errorText(error, 'Unable to delete the profile.');
        } finally {
            this.saving = false;
        }
    }

    render() {
        return html`${this.renderBody()}${this.renderEditor()}${this.renderConfirm()}`;
    }

    private renderBody() {
        if (this.loading) return html`<ds-state kind="loading" heading="Loading quality profiles"></ds-state>`;
        if (this.loadError) {
            return html`<ds-state kind="error" heading="Quality profiles unavailable" message=${this.loadError}><button class="btn" @click=${() => this.load()}>Try again</button></ds-state>`;
        }
        return html`
            <div class="bar">
                <span class="summary">${this.profiles.length ? `${this.profiles.length} ${this.profiles.length === 1 ? 'profile' : 'profiles'}` : 'Which releases ArrGo accepts.'}</span>
                <button class="btn primary" @click=${() => this.openEditor(null)}><ds-icon name="plus"></ds-icon>Add profile</button>
            </div>
            ${this.notice ? html`<p class="notice" role="status">${this.notice.text}</p>` : nothing}
            ${this.draft && !this.editorOpen && this.profileDirty ? html`
                <p class="notice" role="status"><span class="grow">Unsaved edits to ${this.draft.name || 'a new profile'}.</span>
                    <button class="btn sm" @click=${() => void this.show()}>Resume</button>
                    <button class="btn sm ghost" @click=${() => this.discard()}>Discard</button></p>` : nothing}
            ${this.profiles.length === 0
                ? html`<ds-state kind="empty" heading="No quality profiles" message="Create a profile to choose which qualities ArrGo accepts."></ds-state>`
                : html`<ul class="list" aria-label="Quality profiles">${this.profiles.map(p => this.renderRow(p))}</ul>`}
            <settings-custom-formats .formats=${this.formats} @formats-changed=${() => this.load(true)}></settings-custom-formats>
            <div class="group">
                <span class="eyebrow">Try a profile</span>
                <settings-policy-preview .profiles=${this.profiles}></settings-policy-preview>
            </div>
        `;
    }

    private renderRow(profile: QualityProfile) {
        const allowed = profile.items.filter(i => i.allowed).length;
        const cutoff = profile.items.find(i => i.qualityId === profile.cutoff)?.quality?.name;
        return html`
            <li class="item">
                <button class="main" aria-label=${`Edit ${profile.name}`} @click=${() => this.openEditor(profile)}>
                    <span class="stack">
                        <span class="name">${profile.name}</span>
                        <span class="meta">${allowed} ${allowed === 1 ? 'quality' : 'qualities'} · ${profile.upgradeAllowed ? `upgrades to ${cutoff ?? 'cutoff'}` : 'no upgrades'}</span>
                    </span>
                </button>
                <span class="end mono mute">v${profile.policyVersion}</span>
            </li>`;
    }

    private codecField(d: ProfileDraft, field: CodecField, label: string, hint: string) {
        return html`<label class="label">${label}
            <input class="field" name=${field} autocomplete="off" autocapitalize="off" spellcheck="false" .value=${(d.policy[field] || []).join(', ')} @input=${(e: Event) => this.edit(x => withCodecs(x, field, (e.target as HTMLInputElement).value))}>
            <span class="hint">${hint}</span></label>`;
    }

    private renderEditor() {
        const d = this.draft;
        const size = typeof d?.policy.preferredSizeBytes === 'number' ? String(Math.round(d.policy.preferredSizeBytes / GB * 100) / 100) : '';
        return html`
            <ds-sheet class="editor" heading=${d?.id ? 'Edit profile' : 'New profile'} @close=${this.onEditorClose}>
                ${d ? html`
                    <form class="form" novalidate @submit=${(e: Event) => { e.preventDefault(); void this.save(); }}>
                        <label class="label">Name<input class="field" name="name" placeholder="HD - 1080p" autocomplete="off" .value=${d.name} @input=${(e: Event) => this.set({ name: (e.target as HTMLInputElement).value })}></label>
                        <label class="check"><input type="checkbox" name="upgradeAllowed" .checked=${d.upgradeAllowed} @change=${(e: Event) => this.set({ upgradeAllowed: (e.target as HTMLInputElement).checked })}>Allow upgrades</label>
                        ${d.upgradeAllowed ? html`
                            <label class="label">Upgrade until
                                <select class="field" name="cutoff" @change=${(e: Event) => this.set({ cutoff: Number((e.target as HTMLSelectElement).value) })}>
                                    ${this.definitions.map(q => html`<option value=${q.id} ?selected=${q.id === d.cutoff}>${q.name}</option>`)}
                                </select>
                            </label>` : nothing}
                        <fieldset>
                            <legend class="eyebrow">Allowed qualities</legend>
                            <div class="checks">
                                ${d.items.map(i => html`<label class="check"><input type="checkbox" .checked=${i.allowed} @change=${(e: Event) => this.toggleQuality(i.qualityId, (e.target as HTMLInputElement).checked)}>${i.quality?.name || `Quality ${i.qualityId}`}</label>`)}
                            </div>
                        </fieldset>
                        <div class="group">
                            <span class="eyebrow">Ranking</span>
                            ${this.codecField(d, 'preferredCodecs', 'Preferred codecs', 'Comma separated, for example x264, x265. These score higher.')}
                            <label class="label">Preferred size (GB)
                                <input class="field" name="preferredSizeBytes" type="number" inputmode="decimal" min="0" step="0.1" .value=${size} @input=${(e: Event) => this.edit(x => withSizeGB(x, (e.target as HTMLInputElement).value))}>
                                <span class="hint">Releases near this size score higher.</span></label>
                        </div>
                        ${this.renderFormatScores(d)}
                        <div class="group">
                            <span class="eyebrow">Guards</span>
                            <label class="label">Minimum seeders
                                <input class="field" name="minSeeders" type="number" inputmode="numeric" min="0" step="1" placeholder="1" .value=${d.policy.minSeeders === undefined ? '' : String(d.policy.minSeeders)} @change=${(e: Event) => this.edit(x => withMinSeeders(x, (e.target as HTMLInputElement).value))}>
                                <span class="hint">Releases reporting fewer seeders are rejected. 0 also accepts releases with no seeders.</span></label>
                            ${this.codecField(d, 'allowedCodecs', 'Allowed codecs', 'Empty allows every codec.')}
                            ${this.codecField(d, 'blockedCodecs', 'Blocked codecs', 'Releases using these are rejected.')}
                            ${FLAGS.map(f => html`<label class="check"><input type="checkbox" name=${f.name} .checked=${!!d.policy[f.name]} @change=${(e: Event) => this.edit(x => withPolicy(x, { ...x.policy, [f.name]: (e.target as HTMLInputElement).checked || undefined }))}><span>${f.label}<span class="hint"> · ${f.help}</span></span></label>`)}
                        </div>
                        <details class="group">
                            <summary class="eyebrow">Policy JSON</summary>
                            <label class="label"><span class="sr-only">Policy JSON</span>
                                <textarea class="field mono" name="policyJSON" rows="12" spellcheck="false" .value=${d.policyJSON} @input=${(e: Event) => this.edit(x => withPolicyJSON(x, (e.target as HTMLTextAreaElement).value))}></textarea>
                                <span class="hint">Everything above edits this. Resolution, source, language, HDR, edition and size rules live here.</span></label>
                        </details>
                        ${this.formError ? html`<p class="notice signal" role="alert">${this.formError}</p>` : nothing}
                        <div class="actions">
                            <button class="btn primary" type="submit" ?disabled=${this.saving}>${this.saving ? 'Saving…' : 'Save profile'}</button>
                            <button class="btn" type="button" @click=${() => this.profileDirty ? this.discard() : this.editor.close()}>${this.profileDirty ? 'Discard changes' : 'Cancel'}</button>
                            ${d.id ? html`<button class="btn danger start" type="button" ?disabled=${this.saving} @click=${() => this.askDelete()}>Delete</button>` : nothing}
                        </div>
                    </form>` : nothing}
            </ds-sheet>`;
    }

    private renderFormatScores(d: ProfileDraft) {
        const score = (name: string, label: string, value: number, hint: string, key: 'minFormatScore' | 'cutoffFormatScore') => html`
            <label class="label">${label}
                <input class="field" name=${name} type="number" inputmode="numeric" step="1" .value=${String(value)} @change=${(e: Event) => this.set({ [key]: toInt((e.target as HTMLInputElement).value) })}>
                <span class="hint">${hint}</span></label>`;
        return html`
            <fieldset class="group">
                <legend class="eyebrow">Custom format scores</legend>
                ${d.formatItems.length ? html`
                    <div class="checks scores">
                        ${d.formatItems.map(i => html`<label class="score"><span class="grow">${i.name}</span>
                            <input class="field" type="number" inputmode="numeric" step="1" aria-label=${`Score for ${i.name}`} .value=${String(i.score)} @change=${(e: Event) => this.edit(x => withFormatScore(x, i.format, (e.target as HTMLInputElement).value))}></label>`)}
                    </div>` : html`<p class="hint">No custom formats yet. Add them under Custom formats.</p>`}
                ${score('minFormatScore', 'Minimum format score', d.minFormatScore, 'Releases whose formats add up to less are rejected.', 'minFormatScore')}
                ${d.upgradeAllowed ? score('cutoffFormatScore', 'Upgrade until format score', d.cutoffFormatScore, 'Same-quality releases with a higher score replace the file until it reaches this.', 'cutoffFormatScore') : nothing}
            </fieldset>`;
    }

    private renderConfirm() {
        return html`
            <ds-sheet class="confirm" heading="Delete profile?">
                <p>${this.draft?.name ?? 'This profile'} and its allowed qualities, cutoff and ranking rules will be removed.</p>
                ${this.deleteError ? html`<p class="notice signal" role="alert">${this.deleteError}</p>` : nothing}
                <div slot="actions" class="actions">
                    <button class="btn primary" ?disabled=${this.saving} @click=${() => this.deleteProfile()}>${this.saving ? 'Deleting…' : 'Delete profile'}</button>
                    <button class="btn" @click=${() => this.confirm.close()}>Keep it</button>
                </div>
            </ds-sheet>`;
    }

    static styles = [base, settingsStyles, css`
        select.field { width: 100%; }
        .check span .hint { display: inline; }
        summary { cursor: pointer; min-height: 32px; }
        textarea.field { font-size: 0.8125rem; width: 100%; }
        .score { display: flex; align-items: center; gap: 12px; min-height: 56px; border-bottom: 1px solid var(--line); overflow-wrap: anywhere; }
        .score .grow { flex: 1; min-width: 0; }
        .score .field { flex: none; width: 6.5rem; min-height: 44px; }
    `];
}
