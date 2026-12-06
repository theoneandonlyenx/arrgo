import { LitElement, html, css } from 'lit';
import { customElement, property, query } from 'lit/decorators.js';

@customElement('ds-sheet')
export class DsSheet extends LitElement {
    @property({ type: String }) heading = '';
    @query('dialog') private dialog!: HTMLDialogElement;

    show() {
        const d = this.dialog;
        if (d.open) return;
        if (typeof d.showModal === 'function') d.showModal();
        else d.setAttribute('open', '');
    }

    close() {
        const d = this.dialog;
        if (typeof d.close === 'function') d.close();
        else d.removeAttribute('open');
        this.dispatchEvent(new CustomEvent('close'));
    }

    get isOpen() { return this.dialog?.open ?? false; }

    private onScrim(event: MouseEvent) {
        if (event.target === this.dialog) this.close();
    }

    render() {
        return html`
            <dialog @click=${this.onScrim} @cancel=${(e: Event) => { e.preventDefault(); this.close(); }} aria-labelledby="h">
                <div class="grab" aria-hidden="true"></div>
                <header>
                    <h2 id="h">${this.heading}</h2>
                    <button class="x" type="button" aria-label="Close" @click=${() => this.close()}><ds-icon name="close"></ds-icon></button>
                </header>
                <div class="body"><slot></slot></div>
                <footer><slot name="actions"></slot></footer>
            </dialog>
        `;
    }

    static styles = css`
        :host { display: contents; }
        * { box-sizing: border-box; }
        dialog { position: fixed; inset: auto 0 0 0; width: 100%; max-width: none; max-height: 88vh; margin: 0; padding: 8px 20px 24px; border: 0; border-radius: 20px 20px 0 0; background: var(--raised); color: var(--ink); font-family: var(--font); overflow: auto; }
        dialog::backdrop { background: rgba(22, 21, 15, 0.45); }
        .grab { width: 36px; height: 4px; margin: 0 auto 12px; border-radius: 2px; background: var(--line-2); }
        header { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
        h2 { margin: 0; font-size: 1.375rem; font-weight: 600; letter-spacing: -0.02em; }
        .x { display: inline-flex; align-items: center; justify-content: center; width: 44px; height: 44px; margin-right: -10px; border: 0; border-radius: 50%; background: none; color: var(--mute); cursor: pointer; }
        .x:hover { background: var(--wash); color: var(--ink); }
        .body { margin-top: 8px; color: var(--ink-2); font-size: 1rem; line-height: 1.45; }
        footer { display: flex; flex-direction: column; gap: 8px; margin-top: 20px; }
        footer:not(:has(*)) { display: none; }
        @media (min-width: 720px) {
            dialog { inset: 0; margin: auto; width: 480px; max-height: 80vh; padding: 20px 28px 28px; border-radius: 20px; box-shadow: 0 24px 60px rgba(22, 21, 15, 0.2); }
            .grab { display: none; }
            footer { flex-direction: row; justify-content: flex-end; }
        }
    `;
}
