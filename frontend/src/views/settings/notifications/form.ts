import { css, html } from 'lit';
import type { TemplateResult } from 'lit';
import { ifDefined } from 'lit/directives/if-defined.js';

export type Errors = Record<string, string>;
export const hasErrors = (errors: Errors) => Object.keys(errors).length > 0;
export const isHttpUrl = (value: string) => /^https?:\/\/[^\s/]+/i.test(value.trim());
export const errorText = (error: unknown, fallback: string) => error instanceof Error && error.message ? error.message : fallback;
// A failed fetch (no response at all) reads as "reconnecting", not as a server error.
export const isOffline = (error: unknown) => error instanceof TypeError;

export interface TextOpts {
    name: string;
    label: string;
    value: string;
    onInput: (value: string) => void;
    type?: 'text' | 'url' | 'number' | 'password';
    help?: string;
    error?: string;
    placeholder?: string;
    min?: number;
    inputmode?: string;
    revealed?: boolean;
    onReveal?: () => void;
}

export function textField(o: TextOpts): TemplateResult {
    const id = `f-${o.name}`;
    const secret = o.type === 'password';
    const shown = secret && !!o.revealed;
    const described = [o.help ? `${id}-h` : '', o.error ? `${id}-e` : ''].filter(Boolean).join(' ');
    const input = html`<input class="field" id=${id} name=${o.name} type=${shown ? 'text' : (o.type ?? 'text')} .value=${o.value}
        placeholder=${ifDefined(o.placeholder)} min=${ifDefined(o.min)} inputmode=${ifDefined(o.inputmode)}
        autocomplete=${secret ? 'new-password' : 'off'} autocapitalize="off" spellcheck="false"
        aria-invalid=${o.error ? 'true' : 'false'} aria-describedby=${ifDefined(described || undefined)}
        @input=${(event: Event) => o.onInput((event.target as HTMLInputElement).value)} />`;
    return html`
        <div class="fld">
            <label class="label" for=${id}>${o.label}</label>
            ${secret && o.onReveal ? html`
                <div class="with-btn">${input}
                    <button type="button" class="btn sm ghost" aria-pressed=${shown ? 'true' : 'false'} aria-label="${shown ? 'Hide' : 'Show'} ${o.label}" @click=${o.onReveal}>${shown ? 'Hide' : 'Show'}</button>
                </div>` : input}
            ${o.help ? html`<span class="help" id="${id}-h">${o.help}</span>` : ''}
            ${o.error ? html`<span class="err" id="${id}-e" role="alert">${o.error}</span>` : ''}
        </div>`;
}

export function selectField(o: { name: string; label: string; value: string; options: { value: string; label: string }[]; onChange: (value: string) => void; help?: string }): TemplateResult {
    const id = `f-${o.name}`;
    return html`
        <div class="fld">
            <label class="label" for=${id}>${o.label}</label>
            <select class="field" id=${id} name=${o.name} aria-describedby=${ifDefined(o.help ? `${id}-h` : undefined)}
                @change=${(event: Event) => o.onChange((event.target as HTMLSelectElement).value)}>
                ${o.options.map(opt => html`<option value=${opt.value} ?selected=${opt.value === o.value}>${opt.label}</option>`)}
            </select>
            ${o.help ? html`<span class="help" id="${id}-h">${o.help}</span>` : ''}
        </div>`;
}

export function checkField(o: { name: string; label: string; checked: boolean; onChange: (checked: boolean) => void; help?: string; disabled?: boolean }): TemplateResult {
    const id = `c-${o.name}`;
    return html`
        <div class="fld tight">
            <label class="check"><input type="checkbox" id=${id} name=${o.name} .checked=${o.checked} ?disabled=${o.disabled}
                aria-describedby=${ifDefined(o.help ? `${id}-h` : undefined)}
                @change=${(event: Event) => o.onChange((event.target as HTMLInputElement).checked)} />${o.label}</label>
            ${o.help ? html`<span class="help hang" id="${id}-h">${o.help}</span>` : ''}
        </div>`;
}

export function result(r: { ok: boolean; text: string } | null): TemplateResult | string {
    if (!r) return '';
    return html`<p class="result ${r.ok ? 'ok' : 'bad'}" role=${r.ok ? 'status' : 'alert'}><ds-icon name=${r.ok ? 'check' : 'alert'}></ds-icon><span>${r.text}</span></p>`;
}

// One draft per edit target. A draft is kept only while it differs from what
// it was seeded with, so closing a sheet never drops typed work silently.
export class Drafts<T> {
    private map = new Map<string, { form: T; base: string }>();
    start(key: string, seed: () => T): { form: T; restored: boolean } {
        const existing = this.map.get(key);
        if (existing && this.dirty(key)) return { form: existing.form, restored: true };
        const form = seed();
        this.map.set(key, { form, base: JSON.stringify(form) });
        return { form, restored: false };
    }
    get(key: string): T | undefined { return this.map.get(key)?.form; }
    set(key: string, form: T) { const d = this.map.get(key); if (d) d.form = form; }
    dirty(key: string) { const d = this.map.get(key); return !!d && JSON.stringify(d.form) !== d.base; }
    discard(key: string) { this.map.delete(key); }
    // Drop the draft if nothing was changed; returns whether edits are being kept.
    settle(key: string) { if (!this.dirty(key)) { this.map.delete(key); return false; } return true; }
}

export const formStyles = css`
    .head { display: flex; align-items: center; justify-content: space-between; gap: 12px; min-height: 44px; padding: 0 16px; }
    .head h3 { font-weight: 500; }
    .group + .group { margin-top: 32px; }
    .list > li + li { border-top: 1px solid var(--line); }
    .item { display: flex; align-items: center; gap: 8px; padding-right: 8px; }
    .open { flex: 1; min-width: 0; display: flex; align-items: center; gap: 14px; min-height: 64px; padding: 10px 8px 10px 16px; border: 1px solid transparent; border-radius: var(--card); background: none; text-align: left; cursor: pointer; }
    .open:hover { background: var(--wash); }
    .main { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 2px; }
    .t { font-size: 1.0625rem; font-weight: 500; overflow-wrap: anywhere; }
    .s { font-size: 0.875rem; color: var(--mute); overflow-wrap: anywhere; }
    .s.signal { color: var(--signal); }
    .meta { font-family: var(--mono); font-size: 0.75rem; letter-spacing: 0.06em; text-transform: uppercase; color: var(--mute); text-align: right; }
    .meta.signal { color: var(--signal); }
    .meta.ink { color: var(--ink); }
    .notice { margin: 0 16px 16px; display: flex; align-items: center; justify-content: space-between; gap: 12px; flex-wrap: wrap; }
    .note { margin: 4px 16px 0; font-size: 0.875rem; color: var(--mute); }
    .note.signal { color: var(--signal); }

    .form { display: flex; flex-direction: column; gap: 20px; padding-top: 4px; }
    .fld { display: flex; flex-direction: column; gap: 6px; min-width: 0; }
    .fld.tight { gap: 0; }
    .help { font-size: 0.8125rem; line-height: 1.4; color: var(--mute); }
    .help.hang { padding-left: 30px; margin-top: -6px; margin-bottom: 6px; }
    .err { font-size: 0.8125rem; color: var(--signal); }
    .field[aria-invalid="true"] { border-color: var(--signal); }
    .with-btn { display: flex; gap: 8px; align-items: center; }
    .with-btn .field { flex: 1; min-width: 0; }
    fieldset { margin: 0; padding: 0; border: 0; min-width: 0; display: flex; flex-direction: column; }
    legend { padding: 0; margin-bottom: 4px; }
    details { border-top: 1px solid var(--line); }
    summary { display: flex; align-items: center; justify-content: space-between; min-height: 48px; cursor: pointer; list-style: none; font-family: var(--mono); font-size: 0.75rem; letter-spacing: 0.06em; text-transform: uppercase; color: var(--mute); }
    summary::-webkit-details-marker { display: none; }
    summary::after { content: "+"; font-size: 1rem; }
    details[open] > summary::after { content: "\\2212"; }
    details > .inner { display: flex; flex-direction: column; gap: 16px; padding: 0 0 16px; }
    .chips { display: flex; flex-wrap: wrap; gap: 8px; }
    .chips .chip { min-height: 44px; }
    .sec { display: flex; flex-direction: column; gap: 10px; }
    .sec .btn + .btn { margin-left: 8px; }
    .result { display: flex; gap: 8px; align-items: flex-start; font-size: 0.9375rem; overflow-wrap: anywhere; margin: 0; }
    .result ds-icon { margin-top: 1px; font-size: 1.125rem; }
    .result.ok ds-icon { color: var(--ok); }
    .result.bad { color: var(--signal); }
    .diag p { font-size: 0.875rem; color: var(--ink-2); overflow-wrap: anywhere; padding: 6px 0; border-top: 1px solid var(--line); }
    .confirm { display: flex; flex-direction: column; gap: 12px; }
    .confirm p { color: var(--ink); line-height: 1.45; overflow-wrap: anywhere; }
    .foot { display: flex; flex-direction: column; gap: 8px; }
    @media (min-width: 720px) {
        .foot { flex-direction: row-reverse; justify-content: flex-start; }
        .foot .left { margin-right: auto; }
    }
`;
