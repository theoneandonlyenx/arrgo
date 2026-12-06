import { LitElement, html, css, nothing } from 'lit';
import { customElement, state, query } from 'lit/decorators.js';
import { base } from '../../ds/base';
import '../../ds/icon';
import '../../ds/sheet';
import '../../ds/state';
import type { DsSheet } from '../../ds/sheet';
import { API } from '../../services/api';
import type { SubtitleDiagnostics, SubtitleProfile, SubtitleProvider, SubtitleProviderHealth, SubtitleType } from '../../types';
import { Drafts, checkField, errorText, formStyles, hasErrors, isOffline, result, selectField, textField } from './notifications/form';
import type { Errors } from './notifications/form';
import {
    EMBEDDED, KINDS, QUICK_LANGUAGES, blockersOf, kindLabels, newProfileForm, parseLanguages, profilePayload, profileSeed,
    providerSeed, providerState, validateProfile, validateProvider, when,
} from './subtitles/model';
import type { ProfileForm, ProviderForm } from './subtitles/model';

type Load = 'loading' | 'ready' | 'error' | 'offline';
type Edit = { kind: 'profile'; key: string } | { kind: 'provider'; key: string };
type Mode = 'form' | 'delete' | 'reassign';
type Busy = '' | 'save' | 'test' | 'delete' | 'default';

@customElement('settings-subtitles')
export class SettingsSubtitles extends LitElement {
    @state() profiles: SubtitleProfile[] = [];
    @state() providers: SubtitleProvider[] = [];
    @state() diagnostics: SubtitleDiagnostics | null = null;
    @state() load: Load = 'loading';
    @state() loadError = '';
    @state() edit: Edit | null = null;
    @state() mode: Mode = 'form';
    @state() restored = false;
    @state() showErrors = false;
    @state() busy: Busy = '';
    @state() outcome: { ok: boolean; text: string } | null = null;
    @state() notice: { ok: boolean; text: string } | null = null;
    @state() reassignTo = 0;
    @state() testingId: number | null = null;
    @state() listTests: Record<number, { ok: boolean; text: string }> = {};
    @state() defaulting: number | null = null;
    @state() revealed = new Set<string>();
    @query('ds-sheet') sheet!: DsSheet;

    private profileDrafts = new Drafts<ProfileForm>();
    private providerDrafts = new Drafts<ProviderForm>();

    connectedCallback() {
        super.connectedCallback();
        void this.reload();
    }

    async reload() {
        this.load = 'loading';
        try {
            const [profiles, providers, diagnostics] = await Promise.all([
                API.subtitles.profiles.list(),
                API.subtitles.providers.list(),
                API.subtitles.status().catch(() => null),
            ]);
            this.profiles = profiles;
            this.providers = providers;
            this.diagnostics = diagnostics;
            this.load = 'ready';
        } catch (e) {
            this.loadError = errorText(e, 'Could not load subtitle settings.');
            this.load = isOffline(e) ? 'offline' : 'error';
        }
    }

    private get key() { return this.edit?.key ?? ''; }
    get profileForm() { return this.edit?.kind === 'profile' ? this.profileDrafts.get(this.key) : undefined; }
    get providerForm() { return this.edit?.kind === 'provider' ? this.providerDrafts.get(this.key) : undefined; }
    private get editingProfile() { return this.profiles.find(p => String(p.id) === this.key); }

    private errors(): Errors {
        if (!this.showErrors) return {};
        if (this.profileForm) return validateProfile(this.profileForm);
        if (this.providerForm) return validateProvider(this.providerForm);
        return {};
    }

    private patchProfile(patch: Partial<ProfileForm>) { this.profileDrafts.set(this.key, { ...this.profileForm!, ...patch }); this.requestUpdate(); }
    private patchProvider(patch: Partial<ProviderForm>) { this.providerDrafts.set(this.key, { ...this.providerForm!, ...patch }); this.requestUpdate(); }
    private reveal = (name: string) => () => {
        const next = new Set(this.revealed);
        next.has(name) ? next.delete(name) : next.add(name);
        this.revealed = next;
    };

    private async present(edit: Edit, restored: boolean) {
        this.edit = edit;
        this.restored = restored;
        this.mode = 'form';
        this.showErrors = false;
        this.busy = '';
        this.outcome = null;
        this.notice = null;
        this.revealed = new Set();
        await this.updateComplete;
        this.sheet.show();
    }

    openProfile(p?: SubtitleProfile) {
        const key = p ? String(p.id) : 'new';
        const { restored } = this.profileDrafts.start(key, () => p ? profileSeed(p) : newProfileForm());
        return this.present({ kind: 'profile', key }, restored);
    }

    openProvider(p: SubtitleProvider) {
        const key = String(p.id);
        const { restored } = this.providerDrafts.start(key, () => providerSeed(p));
        return this.present({ kind: 'provider', key }, restored);
    }

    onClose = () => {
        const edit = this.edit;
        if (!edit) return;
        const kept = edit.kind === 'profile' ? this.profileDrafts.settle(edit.key) : this.providerDrafts.settle(edit.key);
        this.edit = null;
        this.notice = kept ? { ok: true, text: 'Your edits were not saved. Open the item again to carry on.' } : null;
    };

    private finish(text: string) {
        this.edit = null;
        this.notice = { ok: true, text };
        this.sheet.close();
    }

    discardDraft() {
        const edit = this.edit;
        if (!edit) return;
        if (edit.kind === 'profile') {
            this.profileDrafts.discard(edit.key);
            const saved = this.editingProfile;
            this.profileDrafts.start(edit.key, () => saved ? profileSeed(saved) : newProfileForm());
        } else {
            this.providerDrafts.discard(edit.key);
            const saved = this.providers.find(p => String(p.id) === edit.key)!;
            this.providerDrafts.start(edit.key, () => providerSeed(saved));
        }
        this.restored = false;
        this.showErrors = false;
        this.outcome = null;
    }

    private check(errors: Errors) {
        this.showErrors = true;
        if (!hasErrors(errors)) return true;
        void this.updateComplete.then(() => (this.shadowRoot?.querySelector('[aria-invalid="true"]') as HTMLElement | null)?.focus());
        return false;
    }

    private async run(busy: Busy, work: () => Promise<void>) {
        this.busy = busy;
        this.outcome = null;
        try { await work(); } catch (e) { this.outcome = { ok: false, text: errorText(e, 'Something went wrong. Try again.') }; } finally { this.busy = ''; }
    }

    async save() {
        if (!this.edit || this.busy) return;
        return this.edit.kind === 'profile' ? this.saveProfile() : this.saveProvider();
    }

    async saveProfile() {
        const form = this.profileForm!;
        if (!this.check(validateProfile(form))) return;
        await this.run('save', async () => {
            const id = this.editingProfile?.id;
            const saved = id === undefined
                ? await API.subtitles.profiles.create(profilePayload(form))
                : await API.subtitles.profiles.update(id, profilePayload(form));
            this.profiles = id === undefined ? [...this.profiles, saved] : this.profiles.map(p => p.id === saved.id ? saved : p);
            this.profileDrafts.discard(this.key);
            this.finish(`${saved.name} ${id === undefined ? 'created' : 'saved'}.`);
        });
    }

    private async storeProvider(form: ProviderForm) {
        const saved = await API.subtitles.providers.update(form);
        this.providers = this.providers.map(p => p.id === saved.id ? saved : p);
        return saved;
    }

    async saveProvider() {
        const form = this.providerForm!;
        if (!this.check(validateProvider(form))) return;
        await this.run('save', async () => {
            const saved = await this.storeProvider(form);
            this.providerDrafts.discard(this.key);
            this.finish(`${saved.name} saved.`);
        });
    }

    // Saves the typed values first (a fresh API key is needed before a test can pass), then tests.
    async saveAndTest() {
        const form = this.providerForm;
        if (!form || this.busy) return;
        if (!this.check(validateProvider(form))) return;
        await this.run('test', async () => {
            const saved = await this.storeProvider(form);
            this.providerDrafts.discard(this.key);
            this.providerDrafts.start(this.key, () => providerSeed(saved));
            this.restored = false;
            const health = await API.subtitles.providers.test(saved.id);
            this.recordHealth(saved.id, health);
            this.outcome = this.healthOutcome(health);
        });
    }

    private healthOutcome(h: SubtitleProviderHealth) {
        return { ok: h.healthy, text: `${h.healthy ? 'Healthy' : 'Unhealthy'}${h.message ? `: ${h.message}` : ''}` };
    }

    private recordHealth(id: number, h: SubtitleProviderHealth) {
        this.providers = this.providers.map(p => p.id === id
            ? { ...p, health: h.healthy ? 'healthy' : 'unhealthy', healthMessage: h.message, quotaRemaining: h.quotaRemaining, retryAfter: h.retryAfter }
            : p);
    }

    // Test from the list: checks the stored provider, nothing to save.
    async testStored(p: SubtitleProvider) {
        if (this.testingId !== null) return;
        this.testingId = p.id;
        const { [p.id]: _gone, ...rest } = this.listTests;
        this.listTests = rest;
        try {
            const health = await API.subtitles.providers.test(p.id);
            this.recordHealth(p.id, health);
            this.listTests = { ...this.listTests, [p.id]: this.healthOutcome(health) };
        } catch (e) {
            this.listTests = { ...this.listTests, [p.id]: { ok: false, text: errorText(e, 'Could not test this provider.') } };
        } finally {
            this.testingId = null;
        }
    }

    async makeDefault(p: SubtitleProfile) {
        if (this.defaulting !== null) return;
        this.defaulting = p.id;
        this.notice = null;
        try {
            this.profiles = await API.subtitles.profiles.setDefault(p.id);
            this.notice = { ok: true, text: `${p.name} is now the default profile.` };
        } catch (e) {
            this.notice = { ok: false, text: errorText(e, 'Could not change the default profile.') };
        } finally {
            this.defaulting = null;
        }
    }

    async deleteProfile(reassignTo?: number) {
        const profile = this.editingProfile;
        if (!profile) return;
        await this.run('delete', async () => {
            try {
                await API.subtitles.profiles.remove(profile.id, reassignTo);
            } catch (e) {
                // The server refuses while media still uses this profile; ask where that media should go.
                if (!reassignTo && errorText(e, '').includes('assigned')) {
                    this.mode = 'reassign';
                    this.reassignTo = this.profiles.find(p => p.id !== profile.id)?.id ?? 0;
                }
                throw e;
            }
            this.profileDrafts.discard(this.key);
            this.profiles = this.profiles.filter(p => p.id !== profile.id);
            this.finish(`${profile.name} deleted.`);
        });
    }

    render() {
        return html`
            <section aria-label="Subtitles">
                ${this.notice ? html`<p class="notice ${this.notice.ok ? '' : 'signal'}" role=${this.notice.ok ? 'status' : 'alert'}>${this.notice.text}</p>` : nothing}
                ${this.load === 'loading' ? html`<ds-state kind="loading" heading="Loading subtitle settings"></ds-state>`
                    : this.load !== 'ready' ? this.renderLoadFailure()
                    : html`${this.renderReadiness()}${this.renderProfiles()}${this.renderProviders()}`}
            </section>
            <ds-sheet heading=${this.sheetHeading()} @close=${this.onClose}>${this.edit ? this.renderEditor() : nothing}
                ${this.edit ? html`<div slot="actions" class="foot">${this.renderFoot()}</div>` : nothing}
            </ds-sheet>
        `;
    }

    private renderLoadFailure() {
        const offline = this.load === 'offline';
        return html`<ds-state kind=${offline ? 'offline' : 'error'} heading=${offline ? 'Waiting for ArrGo' : 'Could not load subtitle settings'} message=${offline ? 'Nothing is lost. Try again when the connection is back.' : this.loadError}>
            <button type="button" class="btn sm" @click=${() => this.reload()}>Retry</button></ds-state>`;
    }

    private renderReadiness() {
        const blockers = blockersOf(this.diagnostics);
        if (!blockers) return nothing;
        return html`<div class="group">
            <div class="head"><h3 class="eyebrow">Readiness</h3></div>
            <ul class="list">${blockers.length === 0
                ? html`<li class="item"><div class="open" style="cursor:default"><span class="dot ok"></span><span class="main"><span class="t">Ready</span><span class="s">Everything automatic subtitles need is in place.</span></span></div></li>`
                : blockers.map(b => html`<li class="item"><div class="open" style="cursor:default"><span class="dot ${b.severity === 'blocking' ? 'signal' : ''}"></span>
                    <span class="main"><span class="t">${b.summary}</span><span class="s">${b.action}</span></span>
                    <span class="meta ${b.severity === 'blocking' ? 'signal' : ''}">${b.severity === 'blocking' ? 'Blocking' : 'Warning'}</span></div></li>`)}
            </ul></div>`;
    }

    private renderProfiles() {
        return html`<div class="group">
            <div class="head"><h3 class="eyebrow">Language profiles</h3>
                ${this.profiles.length ? html`<button type="button" class="btn sm primary" @click=${() => this.openProfile()}><ds-icon name="plus"></ds-icon>Add profile</button>` : nothing}</div>
            ${this.profiles.length ? html`<p class="note">The default profile applies to every title. A profile chosen for a single title overrides it.</p>` : nothing}
            ${this.profiles.length === 0 && !this.profileDrafts.dirty('new')
                ? html`<ds-state kind="empty" heading="No subtitle profiles" message="A profile says which languages and kinds of subtitle you want."><button type="button" class="btn sm primary" @click=${() => this.openProfile()}><ds-icon name="plus"></ds-icon>Add profile</button></ds-state>`
                : html`<ul class="list">
                    ${this.profileDrafts.dirty('new') ? html`<li class="item"><button type="button" class="open" @click=${() => this.openProfile()}><span class="dot mute"></span>
                        <span class="main"><span class="t">New profile</span><span class="s">Not saved yet</span></span><span class="meta ink">Edited</span></button></li>` : nothing}
                    ${this.profiles.map(p => html`<li class="item"><button type="button" class="open" @click=${() => this.openProfile(p)}>
                        <span class="dot ${p.enabled ? 'ok' : 'mute'}"></span>
                        <span class="main"><span class="t">${p.name}</span>
                            <span class="s">${p.languages.map(l => l.code).join(', ')} · ${kindLabels(p.kinds)} · ${p.monitored ? 'Monitored' : 'Not monitored'}</span></span>
                        <span class="meta ${p.isDefault || this.profileDrafts.dirty(String(p.id)) ? 'ink' : ''}">${p.isDefault ? 'Default' : !p.enabled ? 'Disabled' : ''}${this.profileDrafts.dirty(String(p.id)) ? (p.isDefault || !p.enabled ? ' · Edited' : 'Edited') : ''}</span></button>
                        ${p.isDefault ? nothing : html`<button type="button" class="btn sm" ?disabled=${this.defaulting !== null} aria-label="Make ${p.name} the default profile" @click=${() => this.makeDefault(p)}>${this.defaulting === p.id ? 'Saving...' : 'Make default'}</button>`}
                    </li>`)}
                </ul>`}
        </div>`;
    }

    private renderProviders() {
        return html`<div class="group">
            <div class="head"><h3 class="eyebrow">Providers</h3></div>
            ${this.providers.length === 0
                ? html`<ds-state kind="empty" heading="No subtitle providers" message="Providers show up here once ArrGo has one available."></ds-state>`
                : html`<ul class="list">${this.providers.map(p => {
                    const st = providerState(p);
                    const note = this.listTests[p.id];
                    const facts = [p.kind, p.hasCredentials ? 'Credentials saved' : 'No credentials',
                        p.quotaRemaining === undefined ? '' : `Quota left ${p.quotaRemaining}`, p.retryAfter ? `Retry after ${when(p.retryAfter)}` : ''].filter(Boolean).join(' · ');
                    return html`<li><div class="item"><button type="button" class="open" @click=${() => this.openProvider(p)}>
                        <span class="dot ${st.tone === 'ink' ? '' : st.tone}"></span>
                        <span class="main"><span class="t">${p.name}</span><span class="s">${facts}</span>
                            ${p.healthMessage ? html`<span class="s ${st.bad ? 'signal' : ''}">${p.healthMessage}</span>` : nothing}</span>
                        <span class="meta ${st.bad ? 'signal' : ''}">${st.label}${this.providerDrafts.dirty(String(p.id)) ? html` · <span class="ink">Edited</span>` : nothing}</span></button>
                        <button type="button" class="btn sm" ?disabled=${this.testingId !== null} aria-label="Test ${p.name}" @click=${() => this.testStored(p)}>${this.testingId === p.id ? 'Testing...' : 'Test'}</button></div>
                        ${note ? html`<p class="note ${note.ok ? '' : 'signal'}" role=${note.ok ? 'status' : 'alert'}>${note.text}</p>` : nothing}</li>`;
                })}</ul>`}
        </div>`;
    }

    private sheetHeading() {
        const e = this.edit;
        if (!e) return '';
        if (e.kind === 'provider') return 'Edit provider';
        return e.key === 'new' ? 'Add profile' : 'Edit profile';
    }

    private renderEditor() {
        const e = this.edit!;
        const errors = this.errors();
        return html`<div class="form">
            ${this.restored && this.mode === 'form' ? html`<p class="notice" style="margin:0" role="status">Your earlier unsaved edits are back.
                <button type="button" class="btn sm" @click=${() => this.discardDraft()}>Discard edits</button></p>` : nothing}
            ${this.mode === 'delete' ? html`<div class="confirm" role="alertdialog" aria-label="Delete profile">
                    <p>Delete <strong>${this.editingProfile?.name}</strong>? If titles use it you will choose a replacement next. This cannot be undone.</p></div>`
                : this.mode === 'reassign' ? this.renderReassign()
                : e.kind === 'profile' ? this.renderProfileForm(errors) : this.renderProviderForm(errors)}
            ${e.kind === 'provider' && this.mode === 'form' ? html`<div class="sec"><div>
                <button type="button" class="btn" ?disabled=${!!this.busy} @click=${() => this.saveAndTest()}>${this.busy === 'test' ? 'Testing...' : 'Save and test'}</button>
                <p class="help" style="margin-top:6px">Saves your changes first, then checks the connection.</p></div></div>` : nothing}
            ${result(this.outcome)}
        </div>`;
    }

    private renderFoot() {
        const e = this.edit!;
        if (this.mode === 'delete') {
            return html`<button type="button" class="btn danger" ?disabled=${!!this.busy} @click=${() => this.deleteProfile()}>${this.busy === 'delete' ? 'Deleting...' : 'Delete profile'}</button>
                <button type="button" class="btn" @click=${() => { this.mode = 'form'; this.outcome = null; }}>Keep it</button>`;
        }
        if (this.mode === 'reassign') {
            const none = !this.profiles.some(p => p.id !== this.editingProfile?.id);
            return html`<button type="button" class="btn danger" ?disabled=${!!this.busy || none} @click=${() => this.deleteProfile(this.reassignTo)}>${this.busy === 'delete' ? 'Deleting...' : 'Move and delete'}</button>
                <button type="button" class="btn" @click=${() => { this.mode = 'form'; this.outcome = null; }}>Keep it</button>`;
        }
        return html`<button type="button" class="btn primary" ?disabled=${!!this.busy} @click=${() => this.save()}>${this.busy === 'save' ? 'Saving...' : 'Save'}</button>
            <button type="button" class="btn ghost" @click=${() => this.sheet.close()}>Cancel</button>
            ${e.kind === 'profile' && this.editingProfile ? html`<button type="button" class="btn danger left" ?disabled=${!!this.busy} @click=${() => { this.mode = 'delete'; this.outcome = null; }}>Delete</button>` : nothing}`;
    }

    private renderReassign() {
        const profile = this.editingProfile!;
        const targets = this.profiles.filter(p => p.id !== profile.id);
        return html`<div class="sec">
            <p>${profile.name} is used by titles. Pick the profile they should move to before it is deleted.</p>
            ${targets.length === 0 ? html`<p class="help">There is no other profile to move them to. Add one first.</p>`
                : selectField({ name: 'replacement', label: 'Replacement profile', value: String(this.reassignTo),
                    options: targets.map(t => ({ value: String(t.id), label: t.name })), onChange: v => { this.reassignTo = Number(v); } })}
        </div>`;
    }

    private renderProfileForm(errors: Errors) {
        const f = this.profileForm!;
        const codes = parseLanguages(f.languages);
        const toggleCode = (code: string) => this.patchProfile({ languages: (codes.includes(code) ? codes.filter(c => c !== code) : [...codes, code]).join(', ') });
        const toggleKind = (kind: SubtitleType, on: boolean) => this.patchProfile({ kinds: on ? [...new Set([...f.kinds, kind])] : f.kinds.filter(k => k !== kind) });
        return html`
            ${textField({ name: 'name', label: 'Profile name', value: f.name, error: errors.name, placeholder: 'English', onInput: v => this.patchProfile({ name: v }) })}
            <div class="fld"><span class="label" id="lang-l">Languages</span>
                <div class="chips" role="group" aria-labelledby="lang-l">${QUICK_LANGUAGES.map(code => html`<button type="button" class="chip" aria-pressed=${codes.includes(code) ? 'true' : 'false'} @click=${() => toggleCode(code)}>${code}</button>`)}</div>
                ${textField({ name: 'languages', label: 'Language codes', value: f.languages, error: errors.languages, placeholder: 'en, es, pt-BR',
                    help: 'Separate codes with commas. Pick from the buttons or type your own.', onInput: v => this.patchProfile({ languages: v }) })}</div>
            <fieldset><legend class="eyebrow">Subtitle types</legend>
                ${KINDS.map(k => checkField({ name: `kind-${k.value}`, label: k.label, help: k.help, checked: f.kinds.includes(k.value), onChange: on => toggleKind(k.value, on) }))}
                ${errors.kinds ? html`<span class="err" role="alert">${errors.kinds}</span>` : nothing}</fieldset>
            <div>
                ${checkField({ name: 'enabled', label: 'Use this profile', checked: f.enabled, onChange: v => this.patchProfile({ enabled: v }) })}
                ${checkField({ name: 'monitored', label: 'Watch matching titles for missing subtitles', checked: f.monitored, onChange: v => this.patchProfile({ monitored: v }) })}</div>
            <details ?open=${!!errors.cutoffLanguage}><summary>Matching rules</summary><div class="inner">
                ${checkField({ name: 'hearingImpaired', label: 'Prefer hearing-impaired subtitles', checked: f.hearingImpaired, onChange: v => this.patchProfile({ hearingImpaired: v }) })}
                ${checkField({ name: 'originalAudioAware', label: 'Skip languages that match the original audio', checked: f.originalAudioAware, onChange: v => this.patchProfile({ originalAudioAware: v }) })}
                ${checkField({ name: 'allowFallback', label: 'Fall back to the cutoff language', checked: f.allowFallback, onChange: v => this.patchProfile({ allowFallback: v }) })}
                ${textField({ name: 'cutoffLanguage', label: 'Cutoff language', value: f.cutoffLanguage, error: errors.cutoffLanguage, placeholder: 'en',
                    help: 'Counts as good enough when none of the wanted languages can be found.', onInput: v => this.patchProfile({ cutoffLanguage: v }) })}
                ${selectField({ name: 'embeddedPolicy', label: 'Subtitles already inside the video', value: f.embeddedPolicy, options: EMBEDDED, onChange: v => this.patchProfile({ embeddedPolicy: v as ProfileForm['embeddedPolicy'] }) })}
            </div></details>`;
    }

    private renderProviderForm(errors: Errors) {
        const f = this.providerForm!;
        const saved = this.providers.find(p => String(p.id) === this.key);
        const secret = (name: 'apiKey' | 'username' | 'password', label: string, help: string) => textField({
            name, label, type: 'password', value: f[name], placeholder: saved?.hasCredentials ? 'Saved. Leave blank to keep it.' : undefined,
            help, revealed: this.revealed.has(name), onReveal: this.reveal(name), onInput: v => this.patchProvider({ [name]: v }),
        });
        return html`
            ${textField({ name: 'name', label: 'Provider name', value: f.name, error: errors.name, onInput: v => this.patchProvider({ name: v }) })}
            ${checkField({ name: 'enabled', label: 'Use this provider', checked: f.enabled, onChange: v => this.patchProvider({ enabled: v }) })}
            ${secret('apiKey', 'API key', 'Your opensubtitles.com developer key. It alone is enough to search and test. Stored securely and never shown again.')}
            <details ?open=${!!errors.baseUrl}><summary>Account and address</summary><div class="inner">
                ${secret('username', 'Username', 'Optional. An OpenSubtitles account raises the daily download limit.')}
                ${secret('password', 'Password', 'Optional. Only needed together with a username.')}
                ${textField({ name: 'baseUrl', label: 'Provider address', type: 'url', value: f.baseUrl, error: errors.baseUrl, onInput: v => this.patchProvider({ baseUrl: v }) })}
            </div></details>`;
    }

    static styles = [base, formStyles, css`
        .eyebrow { margin: 0; }
        .ink { color: var(--ink); }
        .notice .btn { flex: none; }
        .confirm p + .help, .sec p { overflow-wrap: anywhere; }
    `];
}
