import { LitElement, html, css, nothing } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { base } from '../../ds/base';
import '../../ds/sheet';
import type { DsSheet } from '../../ds/sheet';
import { API } from '../../services/api';
import type { MovieRemovalOperation, MovieRemovalOptions } from '../../types';

// Two steps on purpose: read the server's preview, then confirm with the token it issued.

export const EFFECT_TEXT: Record<string, string> = {
    unmonitor: 'Stop monitoring the movie.',
    stop_attempt: 'Stop the current download.',
    delete_partial_data: 'Delete partly downloaded files.',
    delete_library_file: 'Delete the movie file and its download, freeing the disk space.',
    cancel_fulfillment: 'Stop ArrGo looking for it.',
    cancel_seerr_request: 'Remove it from Seerr.',
    tombstone_movie: 'Remove the movie from ArrGo. History is kept.',
};
export const effectText = (effect: string) => EFFECT_TEXT[effect] ?? effect.replaceAll('_', ' ');
export const effectState = (state: string) => ({ complete: 'Done', pending: 'Waiting', failed: 'Failed' }[state] ?? state);

export interface Choice { seerr: boolean; forget: boolean; files: boolean }
export const DEFAULT_CHOICE: Choice = { seerr: true, forget: true, files: true };

export function optionsOf(c: Choice): MovieRemovalOptions {
    return {
        cancelSeerrRequest: c.seerr,
        cancelFulfillment: c.forget, unmonitor: c.forget, stopAttempt: c.forget, tombstoneMovie: c.forget,
        deletePartialData: c.files, deleteLibraryFile: c.files,
    };
}

type Step = 'choose' | 'review' | 'done';

@customElement('movie-removal')
export class MovieRemoval extends LitElement {
    @property({ type: Number }) movieId = 0;
    @property() heading = 'Remove this movie?';
    @state() private choice: Choice = { ...DEFAULT_CHOICE };
    @state() private step: Step = 'choose';
    @state() private preview: MovieRemovalOperation | null = null;
    @state() private result: MovieRemovalOperation | null = null;
    @state() private busy = false;
    @state() private error = '';

    private get sheet() { return this.shadowRoot!.querySelector('ds-sheet') as DsSheet; }

    show() {
        this.choice = { ...DEFAULT_CHOICE };
        this.step = 'choose';
        this.preview = null;
        this.result = null;
        this.error = '';
        this.busy = false;
        this.sheet.show();
    }

    private set(key: keyof Choice, event: Event) {
        this.choice = { ...this.choice, [key]: (event.target as HTMLInputElement).checked };
    }

    private async review() {
        if (this.busy) return;
        this.busy = true;
        this.error = '';
        try { this.preview = await API.movies.removalPreview(this.movieId, optionsOf(this.choice)); this.step = 'review'; }
        catch { this.error = 'Could not prepare the removal. Nothing was changed.'; }
        finally { this.busy = false; }
    }

    private async confirm() {
        const op = this.preview;
        if (this.busy || !op) return;
        this.busy = true;
        this.error = '';
        try {
            const result = await API.movies.executeRemoval(op.id, op.confirmationToken);
            this.result = result;
            const gone = result.effects?.some(e => e.effect === 'tombstone_movie' && e.state === 'complete');
            if (gone) { this.sheet.close(); this.dispatchEvent(new CustomEvent('removed', { bubbles: true, composed: true })); return; }
            this.step = 'done';
            this.dispatchEvent(new CustomEvent('changed', { bubbles: true, composed: true }));
        } catch {
            this.error = 'The removal did not finish. Nothing is assumed to be done; check the movie before trying again.';
        } finally { this.busy = false; }
    }

    private row(label: string, hint: string, key: keyof Choice) {
        return html`<label class="opt"><input type="checkbox" .checked=${this.choice[key]} @change=${(e: Event) => this.set(key, e)}><span><span class="t">${label}</span><span class="small mute">${hint}</span></span></label>`;
    }

    private effects(op: MovieRemovalOperation, withState: boolean) {
        return html`<ul class="effects">${op.effects.map(e => html`<li><span>${effectText(e.effect)}</span>${withState ? html`<span class="mono mute">${effectState(e.state)}</span>` : nothing}</li>`)}</ul>`;
    }

    render() {
        const none = !this.choice.seerr && !this.choice.forget && !this.choice.files;
        const close = html`<button slot="actions" class="btn ghost" @click=${() => this.sheet.close()}>${this.step === 'done' ? 'Close' : 'Keep it'}</button>`;
        return html`
            <ds-sheet heading=${this.step === 'review' ? 'Last check' : this.step === 'done' ? 'Removal started' : this.heading}>
                ${this.step === 'choose' ? html`
                    <p>Each part is separate. Pick what should go.</p>
                    ${this.row('Remove from ArrGo', 'Stops downloads and monitoring. History is kept.', 'forget')}
                    ${this.row('Delete files', 'The movie in your library and its download, so the space is freed. This cannot be undone.', 'files')}
                    ${this.row('Remove from Seerr', 'Clears its requests so it can be requested again.', 'seerr')}` : nothing}
                ${this.step === 'review' && this.preview ? html`
                    <p>This will:</p>${this.effects(this.preview, false)}
                    <p class="small mute">It cannot be undone. Nothing happens until you confirm.</p>` : nothing}
                ${this.step === 'done' && this.result ? html`
                    ${this.effects(this.result, true)}
                    ${this.result.state === 'completed' ? html`<p class="small mute">All done.</p>` : html`<p class="notice" role="status">Some steps, such as Seerr or the downloader, are still waiting and will be retried.</p>`}` : nothing}
                ${this.error ? html`<p class="notice signal" role="alert">${this.error}</p>` : nothing}
                ${this.step === 'choose' ? html`${close}<button slot="actions" class="btn primary" ?disabled=${none || this.busy} @click=${this.review}>${this.busy ? 'Preparing…' : 'Review'}</button>` : nothing}
                ${this.step === 'review' ? html`<button slot="actions" class="btn ghost" ?disabled=${this.busy} @click=${() => { this.step = 'choose'; this.error = ''; }}>Back</button><button slot="actions" class="btn primary danger-solid" ?disabled=${this.busy} @click=${this.confirm}>${this.busy ? 'Removing…' : 'Remove'}</button>` : nothing}
                ${this.step === 'done' ? close : nothing}
            </ds-sheet>
        `;
    }

    static styles = [base, css`
        .opt { display: flex; gap: 12px; align-items: flex-start; padding: 12px 0; border-top: 1px solid var(--line); cursor: pointer; }
        .opt input { flex: none; width: 22px; height: 22px; margin: 1px 0 0; accent-color: var(--ink); }
        .opt > span { display: flex; flex-direction: column; gap: 2px; }
        .t { color: var(--ink); font-weight: 500; }
        .effects { margin: 8px 0 12px; }
        .effects li { display: flex; justify-content: space-between; gap: 12px; padding: 10px 0; border-top: 1px solid var(--line); }
        .notice { margin-top: 12px; }
        p { margin: 0 0 6px; }
        .btn.danger-solid { background: var(--signal); border-color: var(--signal); color: var(--on-signal); }
        .btn.danger-solid:hover:not(:disabled) { background: color-mix(in srgb, var(--signal) 85%, #000); }
    `];
}
