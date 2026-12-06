import { LitElement, html, css, nothing } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import { API } from '../services/api';
import { base } from '../ds/base';

// Fires `login-success` with the username when the server accepts the credentials.
@customElement('login-view')
export class LoginView extends LitElement {
    @state() private loading = false;
    @state() private error = '';
    @state() private reveal = false;

    private async submit(event: Event) {
        event.preventDefault();
        if (this.loading) return;
        // Read the fields themselves: password managers fill without input events.
        const form = event.currentTarget as HTMLFormElement;
        const username = (form.elements.namedItem('username') as HTMLInputElement).value.trim();
        const password = (form.elements.namedItem('password') as HTMLInputElement).value;
        if (!username || !password) {
            this.error = 'Enter your username and password.';
            return;
        }
        this.error = '';
        this.loading = true;
        try {
            const response = await API.login(username, password);
            if (response.success || response.authenticated) {
                this.dispatchEvent(new CustomEvent('login-success', { bubbles: true, composed: true, detail: { username: response.username ?? username } }));
            } else {
                this.error = response.message || 'That did not work. Check your details and try again.';
            }
        } catch {
            this.error = 'Could not reach the server. Try again in a moment.';
        } finally {
            this.loading = false;
        }
    }

    render() {
        return html`
            <main>
                <form @submit=${this.submit} aria-label="Sign in" novalidate>
                    <img class="logo" src="/static/logo.svg" alt="" width="56" height="56">
                    <h1 class="wordmark">arrgo</h1>
                    <label class="label">Username
                        <input class="field" name="username" type="text" autocomplete="username" autocapitalize="none" autocorrect="off" spellcheck="false" autofocus required ?readonly=${this.loading}>
                    </label>
                    <label class="label">Password
                        <span class="pw">
                            <input class="field" name="password" type=${this.reveal ? 'text' : 'password'} autocomplete="current-password" required ?readonly=${this.loading}>
                            <button class="btn ghost reveal" type="button" aria-pressed=${this.reveal ? 'true' : 'false'} @click=${() => { this.reveal = !this.reveal; }}>${this.reveal ? 'Hide' : 'Show'}</button>
                        </span>
                    </label>
                    ${this.error ? html`<p class="notice signal" role="alert">${this.error}</p>` : nothing}
                    <button class="btn primary block" type="submit" ?disabled=${this.loading} aria-busy=${this.loading ? 'true' : 'false'}>${this.loading ? 'Signing in…' : 'Sign in'}</button>
                </form>
            </main>`;
    }

    static styles = [base, css`
        :host { display: block; min-height: 100vh; min-height: 100dvh; background: var(--paper); }
        main { min-height: inherit; display: flex; align-items: center; justify-content: center; padding: 24px 16px; }
        form { display: flex; flex-direction: column; gap: 16px; width: 100%; max-width: 340px; }
        .logo { display: block; margin-bottom: 16px; border-radius: 14px; }
        .wordmark { margin-bottom: 16px; font-size: 2.75rem; line-height: 1; font-weight: 600; letter-spacing: -0.04em; }
        .pw { position: relative; display: block; }
        .pw .field { padding-right: 76px; }
        .reveal { position: absolute; top: 2px; right: 2px; min-height: 44px; padding: 0 16px; color: var(--mute); }
        .block { margin-top: 8px; }
    `];
}
