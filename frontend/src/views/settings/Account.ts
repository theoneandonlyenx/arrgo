import { LitElement, html, css, nothing } from 'lit';
import { customElement, property, state, query } from 'lit/decorators.js';
import { API } from '../../services/api';
import { base } from '../../ds/base';
import '../../ds/icon';
import '../../ds/sheet';
import type { DsSheet } from '../../ds/sheet';
import { errorText, settingsStyles, type Feedback } from './shared';

@customElement('settings-account')
export class SettingsAccount extends LitElement {
    @property({ type: String }) username = '';
    @state() private apiKey = '';
    @state() private keyError = '';
    @state() private revealed = false;
    @state() private copied = false;
    @state() private copyError = '';
    @state() private regenerating = false;
    @state() private regenerateError = '';
    @state() private currentPassword = '';
    @state() private newPassword = '';
    @state() private confirmPassword = '';
    @state() private changingPassword = false;
    @state() private passwordResult: Feedback | null = null;
    @query('ds-sheet.confirm') private confirm!: DsSheet;
    private copyTimer?: ReturnType<typeof setTimeout>;

    connectedCallback() {
        super.connectedCallback();
        void this.loadKey();
    }

    disconnectedCallback() {
        super.disconnectedCallback();
        clearTimeout(this.copyTimer);
    }

    async loadKey() {
        this.keyError = '';
        try {
            this.apiKey = (await API.get<{ apiKey: string }>('/admin/settings/api-key')).apiKey;
        } catch (error) {
            this.keyError = errorText(error, 'Unable to load the ArrGo API key.');
        }
    }

    async copy() {
        this.copyError = '';
        try {
            await navigator.clipboard.writeText(this.apiKey);
            this.copied = true;
            this.copyTimer = setTimeout(() => { this.copied = false; }, 2000);
        } catch {
            this.copyError = 'Could not copy automatically. Show the key and copy it by hand.';
        }
    }

    async regenerate() {
        this.regenerating = true;
        this.regenerateError = '';
        try {
            this.apiKey = (await API.post<{ apiKey: string }>('/admin/settings/api-key/regenerate', {})).apiKey;
            this.copied = false;
            this.revealed = true;
            this.confirm.close();
        } catch (error) {
            this.regenerateError = errorText(error, 'Unable to regenerate the key.');
        } finally {
            this.regenerating = false;
        }
    }

    async changePassword(event: Event) {
        event.preventDefault();
        if (this.changingPassword) return;
        if (!this.currentPassword || this.newPassword.length < 8) {
            this.passwordResult = { tone: 'fail', text: 'Enter your current password and a new one of at least 8 characters.' };
            return;
        }
        if (this.newPassword !== this.confirmPassword) {
            this.passwordResult = { tone: 'fail', text: 'The new passwords do not match.' };
            return;
        }
        this.changingPassword = true;
        this.passwordResult = null;
        try {
            const response = await API.auth.changePassword(this.currentPassword, this.newPassword);
            if (!response.success) throw new Error(response.message || 'Could not change the password.');
            this.currentPassword = this.newPassword = this.confirmPassword = '';
            this.passwordResult = { tone: 'ok', text: 'Password changed. Other devices were signed out; this one stays signed in.' };
        } catch (error) {
            this.passwordResult = { tone: 'fail', text: errorText(error, 'Could not change the password.') };
        } finally {
            this.changingPassword = false;
        }
    }

    private signOut() {
        this.dispatchEvent(new CustomEvent('logout', { bubbles: true, composed: true }));
    }

    render() {
        return html`
            <div class="rows">
                <div class="line"><span class="eyebrow">Signed in as</span><span class="who">${this.username || 'Unknown'}</span></div>
                <div class="line">
                    <span class="eyebrow">ArrGo API key</span>
                    ${this.keyError
                        ? html`<p class="notice signal" role="alert"><span class="grow">${this.keyError}</span><button class="btn sm" @click=${() => this.loadKey()}>Try again</button></p>`
                        : html`
                            <input class="field mono" readonly aria-label="ArrGo API key" type=${this.revealed ? 'text' : 'password'} .value=${this.apiKey || ''} placeholder="Loading…" autocomplete="off">
                            <span class="hint">Give this to clients that talk to ArrGo. Anyone with it has full access.</span>
                            <div class="pills">
                                <button class="btn sm" ?disabled=${!this.apiKey} aria-pressed=${this.revealed ? 'true' : 'false'} @click=${() => { this.revealed = !this.revealed; }}>${this.revealed ? 'Hide' : 'Show'}</button>
                                <button class="btn sm" ?disabled=${!this.apiKey} @click=${() => this.copy()}>${this.copied ? 'Copied' : 'Copy'}</button>
                                <button class="btn sm danger" ?disabled=${!this.apiKey} @click=${() => { this.regenerateError = ''; this.confirm.show(); }}>Regenerate</button>
                            </div>
                            ${this.copyError ? html`<p class="notice signal" role="alert">${this.copyError}</p>` : nothing}`}
                </div>
                <form class="line" @submit=${this.changePassword} aria-label="Change password" novalidate>
                    <span class="eyebrow">Change password</span>
                    <input type="text" name="username" autocomplete="username" .value=${this.username} hidden>
                    <label class="label">Current password
                        <input class="field" type="password" name="current-password" autocomplete="current-password" .value=${this.currentPassword} @input=${(e: Event) => { this.currentPassword = (e.target as HTMLInputElement).value; }}>
                    </label>
                    <label class="label">New password
                        <input class="field" type="password" name="new-password" autocomplete="new-password" .value=${this.newPassword} @input=${(e: Event) => { this.newPassword = (e.target as HTMLInputElement).value; }}>
                    </label>
                    <label class="label">Repeat new password
                        <input class="field" type="password" name="confirm-password" autocomplete="new-password" .value=${this.confirmPassword} @input=${(e: Event) => { this.confirmPassword = (e.target as HTMLInputElement).value; }}>
                    </label>
                    <span class="hint">At least 8 characters. Changing it signs out your other devices.</span>
                    ${this.passwordResult ? html`<p class="notice ${this.passwordResult.tone === 'fail' ? 'signal' : ''}" role=${this.passwordResult.tone === 'fail' ? 'alert' : 'status'}>${this.passwordResult.text}</p>` : nothing}
                    <button class="btn" type="submit" ?disabled=${this.changingPassword}>${this.changingPassword ? 'Changing…' : 'Change password'}</button>
                </form>
                <div class="line"><div><button class="btn" @click=${this.signOut}>Sign out</button></div></div>
            </div>
            <ds-sheet class="confirm" heading="Regenerate the API key?">
                <p>The current key stops working straight away. Every client using it is disconnected until you give it the new one.</p>
                ${this.regenerateError ? html`<p class="notice signal" role="alert">${this.regenerateError}</p>` : nothing}
                <div slot="actions" class="actions">
                    <button class="btn primary" ?disabled=${this.regenerating} @click=${() => this.regenerate()}>${this.regenerating ? 'Regenerating…' : 'Regenerate key'}</button>
                    <button class="btn" @click=${() => this.confirm.close()}>Keep current key</button>
                </div>
            </ds-sheet>`;
    }

    static styles = [base, settingsStyles, css`
        .rows { border-top: 1px solid var(--line); }
        .line { display: flex; flex-direction: column; align-items: flex-start; gap: 8px; padding: 18px 0; border-bottom: 1px solid var(--line); }
        .who { font-size: 1.25rem; font-weight: 500; overflow-wrap: anywhere; }
        .field { max-width: 480px; }
        form.line .label { display: flex; flex-direction: column; gap: 6px; width: 100%; max-width: 480px; }
        .pills { display: flex; flex-wrap: wrap; gap: 8px; }
        .notice { margin: 0; }
    `];
}
