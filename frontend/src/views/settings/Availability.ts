import { LitElement, html, css, nothing } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import { API } from '../../services/api';
import { base } from '../../ds/base';
import '../../ds/state';
import { errorText, settingsStyles, type Feedback } from './shared';

export const MAX_DELAY_DAYS = 365;

// Returns the whole number of days, or an error the form shows as is.
export function parseDelay(value: string): { days: number } | { error: string } {
    const text = value.trim();
    if (!/^\d+$/.test(text)) return { error: 'Enter a whole number of days.' };
    const days = Number(text);
    if (days > MAX_DELAY_DAYS) return { error: `Use ${MAX_DELAY_DAYS} days or fewer.` };
    return { days };
}

@customElement('settings-availability')
export class SettingsAvailability extends LitElement {
    @state() loading = true;
    @state() loadError = '';
    @state() value = '';
    @state() saved = 0;
    @state() saving = false;
    @state() feedback: Feedback | null = null;

    get dirty() { return !this.loading && !this.loadError && this.value.trim() !== String(this.saved); }

    connectedCallback() {
        super.connectedCallback();
        void this.load();
    }

    async load() {
        this.loading = true;
        this.loadError = '';
        try {
            const { delayDays } = await API.settings.availability();
            this.saved = delayDays;
            this.value = String(delayDays);
        } catch (error) {
            this.loadError = errorText(error, 'Unable to load the availability delay.');
        } finally {
            this.loading = false;
        }
    }

    async save(event?: Event) {
        event?.preventDefault();
        const parsed = parseDelay(this.value);
        if ('error' in parsed) { this.feedback = { tone: 'fail', text: parsed.error }; return; }
        this.saving = true;
        this.feedback = null;
        try {
            const { delayDays } = await API.settings.saveAvailability(parsed.days);
            this.saved = delayDays;
            this.value = String(delayDays);
            this.feedback = { tone: 'ok', text: 'Saved.' };
        } catch (error) {
            this.feedback = { tone: 'fail', text: errorText(error, 'Unable to save the availability delay.') };
        } finally {
            this.saving = false;
        }
    }

    render() {
        return html`<div class="group">
            <span class="eyebrow">Release availability</span>
            ${this.loading ? html`<ds-state kind="loading" heading="Loading availability delay"></ds-state>`
            : this.loadError ? html`<ds-state kind="error" heading="Availability delay unavailable" message=${this.loadError}><button class="btn" @click=${() => this.load()}>Try again</button></ds-state>`
            : html`<form class="form" novalidate @submit=${this.save}>
                <label class="label">Delay after release (days)
                    <input class="field" name="delayDays" type="number" inputmode="numeric" min="0" max=${MAX_DELAY_DAYS} step="1" .value=${this.value}
                        aria-invalid=${this.feedback?.tone === 'fail' ? 'true' : 'false'} @input=${(e: Event) => { this.value = (e.target as HTMLInputElement).value; this.feedback = null; }}>
                    <span class="hint">Movies are searched this many days after the date their minimum availability waits for. 0 searches on the day.</span></label>
                <div class="actions"><button class="btn primary" type="submit" ?disabled=${this.saving || !this.dirty}>${this.saving ? 'Saving…' : 'Save'}</button></div>
            </form>`}
            ${this.feedback ? html`<p class="notice ${this.feedback.tone === 'fail' ? 'signal' : ''}" role=${this.feedback.tone === 'fail' ? 'alert' : 'status'}>${this.feedback.text}</p>` : nothing}
        </div>`;
    }

    static styles = [base, settingsStyles, css`
        .group { margin-top: 32px; }
        .field { max-width: 12rem; }
    `];
}
