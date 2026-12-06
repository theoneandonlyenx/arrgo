import { LitElement, html, css, nothing } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { API } from '../../services/api';
import { candidateReason, scoreLabel } from '../../services/format';
import type { NormalizedCandidate, QualityProfile } from '../../types';
import { base } from '../../ds/base';
import '../../ds/state';
import { errorText, settingsStyles } from './shared';

// Read-only: never starts a download.
@customElement('settings-policy-preview')
export class SettingsPolicyPreview extends LitElement {
    @property({ attribute: false }) profiles: QualityProfile[] = [];
    @state() private query = '';
    @state() private profileId = '';
    @state() private candidates: NormalizedCandidate[] = [];
    @state() private loading = false;
    @state() private error = '';
    @state() private searched = false;

    private get selected() { return this.profileId || String(this.profiles[0]?.id ?? ''); }

    async compare(event?: Event) {
        event?.preventDefault();
        const q = this.query.trim();
        if (!q || !this.selected) return;
        this.loading = true;
        this.error = '';
        try {
            const params = new URLSearchParams({ q, profileId: this.selected });
            this.candidates = await API.get<NormalizedCandidate[]>(`/admin/indexer/search/normalized?${params}`);
            this.searched = true;
        } catch (error) {
            this.error = errorText(error, 'The comparison failed.');
        } finally {
            this.loading = false;
        }
    }

    render() {
        if (!this.profiles.length) return html`<p class="hint">Create a profile to try it against a search.</p>`;
        return html`
            <form class="form" @submit=${this.compare}>
                <label class="label">Search<input class="field" type="search" name="q" autocomplete="off" .value=${this.query} @input=${(e: Event) => { this.query = (e.target as HTMLInputElement).value; }}></label>
                <label class="label">Profile
                    <select class="field" name="profile" @change=${(e: Event) => { this.profileId = (e.target as HTMLSelectElement).value; }}>
                        ${this.profiles.map(p => html`<option value=${p.id} ?selected=${String(p.id) === this.selected}>${p.name} v${p.policyVersion}</option>`)}
                    </select>
                </label>
                <div><button class="btn" type="submit" ?disabled=${this.loading || !this.query.trim()}>${this.loading ? 'Comparing…' : 'Compare'}</button></div>
            </form>
            ${this.renderResult()}
        `;
    }

    private renderResult() {
        if (this.loading) return html`<ds-state kind="loading" heading="Evaluating releases"></ds-state>`;
        if (this.error) return html`<ds-state kind="error" heading="Comparison unavailable" message=${this.error}><button class="btn" @click=${() => this.compare()}>Try again</button></ds-state>`;
        if (!this.searched) return nothing;
        if (!this.candidates.length) return html`<ds-state kind="empty" heading="No releases found" message="The indexers returned nothing for that search."></ds-state>`;
        return html`<ol class="list results" aria-label="Compared releases">${this.candidates.map((c, i) => this.renderCandidate(c, i + 1))}</ol>`;
    }

    private renderCandidate(candidate: NormalizedCandidate, rank: number) {
        const evaluation = candidate.evaluation;
        const parsed = candidate.parsed;
        const accepted = evaluation?.accepted === true;
        const title = String(parsed.RawTitle || parsed.Title || candidate.provenance[0]?.name || 'Unnamed release');
        return html`
            <li class="result">
                <div class="head">
                    <span class="mono mute">${rank}</span>
                    <span class="stack"><span class="name mono-name">${title}</span>
                        <span class="meta">${String(parsed.Resolution || 'unknown resolution')} · ${String(parsed.Codec || 'unknown codec')}${evaluation ? ` · score ${evaluation.total}` : ''}</span></span>
                    <span class="verdict ${accepted ? '' : 'signal'}"><span class="dot ${accepted ? 'ok' : 'signal'}" aria-hidden="true"></span>${accepted ? 'Accepted' : 'Rejected'}</span>
                </div>
                ${evaluation
                    ? html`
                        ${evaluation.rejections.length
                            ? html`<ul class="reasons">${evaluation.rejections.map(r => html`<li class="signal">${candidateReason(r)}</li>`)}</ul>`
                            : html`<p class="hint">No hard rejection. Preferences may still rank it below another release.</p>`}
                        <ul class="parts">${evaluation.components.map(c => html`<li><span>${scoreLabel(c.name)}</span><span class="mono">${c.score > 0 ? '+' : ''}${c.score}</span><span class="hint">${c.detail}</span></li>`)}</ul>`
                    : html`<p class="hint">No policy evaluation was returned for this release.</p>`}
            </li>`;
    }

    static styles = [base, settingsStyles, css`
        select.field { width: 100%; }
        .results { margin-top: 16px; }
        .result { display: flex; flex-direction: column; gap: 8px; padding: 14px 0; border-bottom: 1px solid var(--line); }
        .head { display: flex; align-items: flex-start; gap: 12px; }
        .mono-name { font-family: var(--mono); font-size: 0.8125rem; font-weight: 400; word-break: break-all; }
        .head .stack { flex: 1; }
        .verdict { display: inline-flex; align-items: center; gap: 6px; font-size: 0.875rem; white-space: nowrap; }
        .reasons, .parts { display: flex; flex-direction: column; gap: 4px; font-size: 0.875rem; }
        .parts li { display: grid; grid-template-columns: 1fr auto; gap: 0 12px; }
        .parts .hint { grid-column: 1 / -1; }
    `];
}
