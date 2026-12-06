import { LitElement, html, css, nothing } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { base } from '../../ds/base';
import '../../ds/sheet';
import '../../ds/state';
import type { DsSheet } from '../../ds/sheet';
import { API } from '../../services/api';
import type { SubtitleCandidate, SubtitleDiagnostics, SubtitleEvaluation, SubtitleImportedFile, SubtitleOwnerMedia, SubtitleProfile, SubtitleProvider } from '../../types';
import { bestCandidate, blockingProblems, candidateLabel, candidateMeta, coverageSentence, fileLabel, hasMissing, searchOutcome, variantLabel } from './subtitles-logic';
import { touch } from './touch';

// Owns its loading, empty, error and reconnecting states so a failed provider never takes the page with it.

type Confirm = { kind: 'remove'; file: SubtitleImportedFile } | { kind: 'override'; mediaId: number; candidate: SubtitleCandidate };

@customElement('title-subtitles')
export class TitleSubtitles extends LitElement {
    @property() ownerKind = '';
    @property({ type: Number }) ownerId = 0;
    @state() private media: SubtitleOwnerMedia[] = [];
    @state() private candidates = new Map<number, SubtitleCandidate[]>();
    @state() private evaluations = new Map<number, SubtitleEvaluation>();
    @state() private monitored = true;
    @state() private monitorKnown = false;
    @state() private profiles: SubtitleProfile[] = [];
    @state() private providers: SubtitleProvider[] = [];
    @state() private diagnostics: SubtitleDiagnostics | null = null;
    @state() private loading = true;
    @state() private refreshing = false;
    @state() private partial = '';
    @state() private error = '';
    @state() private message = '';
    @state() private bad = false;
    @state() private running = '';
    @state() private profileId = 0;
    @state() private providerId = 0;
    @state() private confirm: Confirm | null = null;
    private loadedFor = '';

    protected willUpdate(changed: Map<string, unknown>) {
        const key = `${this.ownerKind}/${this.ownerId}`;
        if ((changed.has('ownerKind') || changed.has('ownerId')) && this.ownerKind && this.ownerId && key !== this.loadedFor) {
            this.loadedFor = key;
            this.media = [];
            this.candidates = new Map();
            this.evaluations = new Map();
            this.loading = true;
            void this.load();
        }
    }

    // Reload without blanking the panel. Safe to call from the page's live refresh.
    async load(quiet = false) {
        if (!this.ownerKind || !this.ownerId) return;
        const key = this.loadedFor;
        if (quiet) this.refreshing = true;
        this.error = '';
        this.partial = '';
        try {
            const [media, profiles, providers, assignment, status] = await Promise.allSettled([
                API.subtitles.media.list(this.ownerKind, this.ownerId),
                API.subtitles.profiles.list(),
                API.subtitles.providers.list(),
                API.subtitles.assignments.get(this.ownerKind, this.ownerId),
                API.subtitles.status(),
            ]);
            if (key !== this.loadedFor) return;
            this.diagnostics = status.status === 'fulfilled' ? status.value : null;
            if (media.status === 'rejected') throw media.reason;
            this.media = media.value;
            this.profiles = profiles.status === 'fulfilled' ? profiles.value : [];
            this.providers = providers.status === 'fulfilled' ? providers.value : [];
            this.monitorKnown = assignment.status === 'fulfilled';
            if (assignment.status === 'fulfilled') this.monitored = assignment.value.monitored;
            if (profiles.status === 'rejected' || providers.status === 'rejected') this.partial = 'Profile or provider settings are unavailable. What was found is still shown.';
            const found = await Promise.allSettled(this.media.map(m => API.subtitles.media.candidates(m.media.verifiedMediaFileId)));
            if (key !== this.loadedFor) return;
            this.candidates = new Map(this.media.map((m, i) => [m.media.verifiedMediaFileId, found[i].status === 'fulfilled' ? (found[i] as PromiseFulfilledResult<SubtitleCandidate[]>).value : []]));
            if (found.some(r => r.status === 'rejected')) this.partial ||= 'Some subtitle candidates could not be loaded.';
        } catch {
            if (key === this.loadedFor) this.error = 'Subtitles are unavailable right now. Nothing was started.';
        } finally {
            if (key === this.loadedFor) { this.loading = false; this.refreshing = false; }
        }
    }

    private fail(err: unknown, fallback: string) {
        this.bad = true;
        this.message = err instanceof Error && err.message && err.message !== 'Unauthorized' && err.message.length < 160 ? err.message : fallback;
    }
    private ok(text: string) { this.bad = false; this.message = text; }

    private async task(key: string, work: () => Promise<void>) {
        if (this.running) return;
        this.running = key;
        this.message = '';
        try { await work(); } finally { this.running = ''; }
    }

    private setCandidates(mediaId: number, list: SubtitleCandidate[]) { this.candidates = new Map(this.candidates).set(mediaId, list); }

    private evaluate(mediaId: number) {
        return this.task(`evaluate-${mediaId}`, async () => {
            try {
                const evaluation = await API.subtitles.media.evaluate(mediaId, this.profileId || undefined);
                this.evaluations = new Map(this.evaluations).set(mediaId, evaluation);
                this.setCandidates(mediaId, await API.subtitles.media.candidates(mediaId).catch(() => this.candidates.get(mediaId) ?? []));
                this.ok('Checked again.');
            } catch (e) { this.fail(e, 'Could not check this file. Nothing was downloaded.'); }
        });
    }

    private search(mediaId: number) {
        return this.task(`search-${mediaId}`, async () => {
            try {
                const list = await API.subtitles.media.search(mediaId, this.providerId || undefined, this.profileId || undefined);
                this.setCandidates(mediaId, list);
                this.ok(searchOutcome(list, this.monitored));
            } catch (e) { this.fail(e, 'The search failed. Nothing was downloaded.'); }
        });
    }

    private download(mediaId: number, c: SubtitleCandidate) {
        return this.task(`download-${c.id}`, async () => {
            try { await API.subtitles.media.download(mediaId, c.id); this.ok('Subtitle downloaded.'); await this.load(true); }
            catch (e) { this.fail(e, 'The download failed. Your video file was not changed.'); }
        });
    }

    private override(mediaId: number, c: SubtitleCandidate) {
        return this.task(`override-${c.id}`, async () => {
            try { await API.subtitles.media.override(mediaId, c.id); this.ok('Subtitle downloaded.'); await this.load(true); }
            catch (e) { this.fail(e, 'This subtitle is not safe to force for this file.'); }
        });
    }

    private removeFile(file: SubtitleImportedFile) {
        return this.task(`remove-${file.id}`, async () => {
            try { await API.subtitles.media.remove(file.id); this.ok('Subtitle file removed.'); await this.load(true); }
            catch (e) { this.fail(e, 'Could not remove the file. It was not changed.'); }
        });
    }

    private toggleMonitored(event: Event) {
        const next = (event.target as HTMLInputElement).checked;
        return this.task('monitor', async () => {
            try { await API.subtitles.assignments.monitor(this.ownerKind, this.ownerId, next); this.monitored = next; this.ok(next ? 'ArrGo will keep fetching subtitles for this title.' : 'ArrGo stopped fetching subtitles for this title.'); }
            catch (e) { (event.target as HTMLInputElement).checked = this.monitored; this.fail(e, 'Could not change automatic subtitles.'); }
        });
    }

    private assign() {
        if (!this.profileId) return;
        return this.task('assign', async () => {
            try { await API.subtitles.assignments.set(this.ownerKind, this.ownerId, this.profileId); this.ok('That profile now applies to this title.'); }
            catch (e) { this.fail(e, 'Could not assign the profile.'); }
        });
    }

    private ask(confirm: Confirm) { this.confirm = confirm; this.sheet.show(); }
    private get sheet() { return this.shadowRoot!.querySelector('#confirm') as DsSheet; }
    private async accept() {
        const c = this.confirm;
        this.sheet.close();
        this.confirm = null;
        if (!c) return;
        if (c.kind === 'remove') await this.removeFile(c.file); else await this.override(c.mediaId, c.candidate);
    }

    private renderMedia(item: SubtitleOwnerMedia) {
        const id = item.media.verifiedMediaFileId;
        const list = this.candidates.get(id) ?? [];
        const wanted = this.evaluations.get(id)?.wanted ?? item.wanted ?? [];
        const files = item.files ?? [];
        const best = bestCandidate(list);
        const busy = !!this.running;
        return html`
            <article>
                <p class="mono path">${item.media.path}</p>
                <p class="sentence ${hasMissing(wanted) ? '' : 'mute'}">${coverageSentence(wanted, this.monitored)}</p>
                <div class="pills">
                    <button class="btn sm" ?disabled=${busy} @click=${() => this.search(id)}>${this.running === `search-${id}` ? 'Searching…' : 'Search now'}</button>
                    <button class="btn sm ghost" ?disabled=${busy} @click=${() => this.evaluate(id)}>${this.running === `evaluate-${id}` ? 'Checking…' : 'Check again'}</button>
                </div>
                ${wanted.length > 1 || wanted.some(w => w.explanation) ? html`<details><summary>What is wanted</summary><ul>${wanted.map(w => html`<li><span>${variantLabel(w.variant)}</span><span class="small mute">${w.state}${w.explanation ? ` · ${w.explanation}` : ''}</span></li>`)}</ul></details>` : nothing}
                ${files.length ? html`<h3 class="eyebrow">On disk</h3><ul>${files.map(f => html`<li>
                    <span class="grow"><span class="mono path">${f.path}</span><span class="small mute">${fileLabel(f)}</span></span>
                    <button class="btn sm danger" ?disabled=${busy} @click=${() => this.ask({ kind: 'remove', file: f })} aria-label="Remove subtitle ${f.path}">Remove</button></li>`)}</ul>` : nothing}
                ${list.length ? html`<details><summary>${list.length} ${list.length === 1 ? 'candidate' : 'candidates'}</summary><ul>${list.map(c => html`<li>
                    <span class="grow"><span>${candidateLabel(c)}</span>
                        <span class="small mute">${candidateMeta(c)}</span>
                        ${c === best ? html`<span class="small ok">Best match</span>` : nothing}
                        ${c.rejected ? html`<span class="small mute">${c.rejectionReason?.join('; ') || 'Not safe for automatic download.'}</span>` : nothing}</span>
                    ${c.rejected
                        ? html`<button class="btn sm" ?disabled=${busy} @click=${() => this.ask({ kind: 'override', mediaId: id, candidate: c })}>Override…</button>`
                        : html`<button class="btn sm" ?disabled=${busy} @click=${() => this.download(id, c)}>${this.running === `download-${c.id}` ? 'Downloading…' : 'Download'}</button>`}
                    </li>`)}</ul></details>` : nothing}
            </article>`;
    }

    render() {
        if (this.loading) return html`<ds-state kind="loading" heading="Loading subtitles…"></ds-state>`;
        if (this.error && !this.media.length) return html`<ds-state kind="error" heading="Subtitles unavailable" message=${this.error}><button class="btn sm" @click=${() => { this.loading = true; void this.load(); }}>Try again</button></ds-state>`;
        const blockers = blockingProblems(this.diagnostics);
        const c = this.confirm;
        return html`
            ${blockers.length ? html`<div class="notice signal" role="alert"><strong>Subtitles cannot download yet.</strong>${blockers.map(b => html`<p>${b.summary} ${b.action}</p>`)}</div>` : nothing}
            ${this.partial ? html`<p class="small mute">${this.partial}</p>` : nothing}
            ${this.refreshing ? html`<p class="small mute" role="status">Refreshing…</p>` : nothing}
            ${this.media.length === 0
                ? html`<p class="mute">Nothing imported to check yet. Subtitles are looked for once a file is in your library.</p>`
                : html`
                    ${this.monitorKnown ? html`<label class="check"><input type="checkbox" .checked=${this.monitored} ?disabled=${this.running === 'monitor'} @change=${this.toggleMonitored}> Fetch subtitles automatically</label>` : nothing}
                    ${this.media.map(m => this.renderMedia(m))}
                    <details>
                        <summary>Use a different profile or provider</summary>
                        <p class="small mute">Only needed to force one for this title. Leave both on automatic otherwise.</p>
                        <div class="selects">
                            <label class="label">Profile<select class="field" @change=${(e: Event) => { this.profileId = Number((e.target as HTMLSelectElement).value); }}><option value="">Default profile</option>${this.profiles.filter(p => p.enabled).map(p => html`<option value=${p.id}>${p.name}</option>`)}</select></label>
                            <label class="label">Provider<select class="field" @change=${(e: Event) => { this.providerId = Number((e.target as HTMLSelectElement).value); }}><option value="">Automatic provider</option>${this.providers.filter(p => p.enabled).map(p => html`<option value=${p.id}>${p.name}</option>`)}</select></label>
                        </div>
                        <div class="pills"><button class="btn sm" ?disabled=${!this.profileId || !!this.running} @click=${this.assign}>Use this profile for the title</button></div>
                    </details>`}
            ${this.message ? html`<p class="notice ${this.bad ? 'signal' : ''}" role="status">${this.message}</p>` : nothing}

            <ds-sheet id="confirm" heading=${c?.kind === 'override' ? 'Force this subtitle?' : 'Remove subtitle file?'} @close=${() => { this.confirm = null; }}>
                ${c?.kind === 'override' ? 'ArrGo rejected this one as unsafe for this file. Forcing it may give you out-of-sync or wrong-language subtitles.' : c ? `This removes ${c.file.path}. Your video file is not changed.` : ''}
                <button slot="actions" class="btn ghost" @click=${() => this.sheet.close()}>Keep as is</button>
                <button slot="actions" class="btn primary" @click=${this.accept}>${c?.kind === 'override' ? 'Force it' : 'Remove file'}</button>
            </ds-sheet>
        `;
    }

    static styles = [base, touch, css`
        :host { display: flex; flex-direction: column; gap: 14px; }
        article { display: flex; flex-direction: column; gap: 10px; padding-bottom: 14px; border-bottom: 1px solid var(--line); }
        article:last-of-type { border-bottom: 0; }
        .path { overflow-wrap: anywhere; word-break: break-all; }
        .sentence { font-size: 0.9375rem; line-height: 1.5; }
        .pills { display: flex; flex-wrap: wrap; gap: 8px; }
        .ok { color: var(--ok); }
        ul { display: flex; flex-direction: column; }
        li { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 10px 0; border-top: 1px solid var(--line); font-size: 0.9375rem; }
        li:first-child { border-top: 0; }
        li .grow { display: flex; flex-direction: column; gap: 2px; min-width: 0; flex: 1; overflow-wrap: anywhere; }
        details > summary { display: flex; align-items: center; min-height: 44px; font-size: 0.875rem; color: var(--mute); cursor: pointer; }
        details > summary:hover { color: var(--ink); }
        .selects { display: grid; gap: 12px; margin: 10px 0 14px; }
        .notice p { margin-top: 4px; }
        ds-state { margin: 0 -16px; }
        @media (min-width: 560px) { .selects { grid-template-columns: 1fr 1fr; } }
    `];
}
