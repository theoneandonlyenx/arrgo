import { css } from 'lit';

// The API layer throws the response body as the message; some bodies are JSON with a `reason`.
export function errorText(error: unknown, fallback: string): string {
    if (!(error instanceof Error) || !error.message) return fallback;
    try {
        const body = JSON.parse(error.message) as { reason?: string; message?: string };
        return body.reason || body.message || fallback;
    } catch {
        return error.message.trim() || fallback;
    }
}

export type Feedback = { tone: 'ok' | 'fail'; text: string };

export const snapshot = (draft: unknown) => JSON.stringify(draft);
export const isDirty = (draft: unknown, baseline: string) => draft !== null && snapshot(draft) !== baseline;

export const settingsStyles = css`
    .bar { display: flex; align-items: center; justify-content: space-between; gap: 12px; flex-wrap: wrap; margin-bottom: 8px; }
    .summary { font-size: 0.9375rem; color: var(--mute); }
    .list { border-top: 1px solid var(--line); }
    .item { display: flex; align-items: center; gap: 12px; border-bottom: 1px solid var(--line); }
    .item .main { flex: 1; min-width: 0; display: flex; align-items: center; gap: 14px; min-height: 64px; padding: 10px 0; border: 0; background: none; text-align: left; cursor: pointer; }
    .item .main:hover .name { text-decoration: underline; text-underline-offset: 3px; }
    .item .end { flex: none; display: flex; align-items: center; gap: 8px; }
    .stack { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
    .name { font-size: 1.0625rem; font-weight: 500; overflow-wrap: anywhere; }
    .meta { font-size: 0.875rem; color: var(--mute); overflow-wrap: anywhere; }
    .meta.signal { color: var(--signal); }
    .form { display: flex; flex-direction: column; gap: 16px; margin-top: 8px; }
    .pair { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 12px; }
    .hint { font-size: 0.8125rem; line-height: 1.4; color: var(--mute); }
    fieldset { min-width: 0; margin: 0; padding: 0; border: 0; display: flex; flex-direction: column; gap: 4px; }
    legend { padding: 0; margin-bottom: 6px; }
    .group { display: flex; flex-direction: column; gap: 12px; padding-top: 16px; border-top: 1px solid var(--line); }
    .checks { max-height: 240px; overflow-y: auto; border-top: 1px solid var(--line); }
    .checks .check { display: flex; border-bottom: 1px solid var(--line); }
    .notice { margin: 12px 0; display: flex; flex-wrap: wrap; align-items: center; gap: 8px 12px; overflow-wrap: anywhere; }
    .notice .grow { flex: 1 1 12rem; }
    .actions { display: flex; flex-direction: column; gap: 8px; width: 100%; }
    .mono-line { font-family: var(--mono); font-size: 0.8125rem; color: var(--mute); overflow-wrap: anywhere; }
    .btn.sm { min-height: 44px; }
    @media (min-width: 900px) { .btn.sm { min-height: 36px; } }
    @media (min-width: 720px) {
        .actions { flex-direction: row-reverse; }
        .actions .start { margin-right: auto; }
    }
`;
