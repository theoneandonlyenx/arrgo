import { LitElement, html, css, nothing } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { API } from '../../services/api';
import { base } from '../../ds/base';
import '../../ds/icon';
import { errorText, settingsStyles, type Feedback } from './shared';

@customElement('settings-account')
export class SettingsAccount extends LitElement {
    @property({ type: String }) username = '';
    @state() private currentPassword = '';
    @state() private newPassword = '';
    @state() private confirmPassword = '';
    @state() private changingPassword = false;
    @state() private passwordResult: Feedback | null = null;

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
            </div>`;
    }

    static styles = [base, settingsStyles, css`
        .rows { border-top: 1px solid var(--line); }
        .line { display: flex; flex-direction: column; align-items: flex-start; gap: 8px; padding: 18px 0; border-bottom: 1px solid var(--line); }
        .who { font-size: 1.25rem; font-weight: 500; overflow-wrap: anywhere; }
        .field { max-width: 480px; }
        form.line .label { display: flex; flex-direction: column; gap: 6px; width: 100%; max-width: 480px; }
        .notice { margin: 0; }
    `];
}
