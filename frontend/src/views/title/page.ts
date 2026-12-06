import { css } from 'lit';

// The shell reserves nothing for the phone tab bar, so pages own their bottom padding.
export const pageStyles = css`
    :host { display: block; padding: 8px 16px calc(88px + env(safe-area-inset-bottom)); }
    .back { display: inline-flex; align-items: center; gap: 4px; min-height: 44px; margin-left: -8px; padding: 0 8px; font-size: 0.875rem; color: var(--mute); }
    .back:hover { color: var(--ink); }
    .back ds-icon { font-size: 1.125rem; }
    .stage { margin-top: 4px; }
    .msg { max-width: 36rem; margin-top: 16px; }
    .reasons { margin-top: 12px; max-width: 36rem; }
    .live-off { margin: 8px 0 16px; }
    .cols { display: grid; grid-template-columns: minmax(0, 1fr); gap: 32px 48px; margin-top: 36px; }
    .cols > section { min-width: 0; padding-top: 20px; border-top: 1px solid var(--line); }
    .cols h2 { margin-bottom: 12px; }
    dl.facts { display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: 16px 32px; }
    dl.facts dt { font-family: var(--mono); font-size: 0.75rem; letter-spacing: 0.06em; text-transform: uppercase; color: var(--mute); }
    dl.facts dd { margin-top: 4px; font-size: 0.9375rem; overflow-wrap: anywhere; }
    .history { display: flex; flex-direction: column; gap: 14px; font-size: 0.9375rem; line-height: 1.4; }
    .history li { display: flex; gap: 14px; }
    .history .at { flex: none; width: 48px; padding-top: 2px; font-size: 0.75rem; }
    .overview { max-width: 46rem; margin-bottom: 20px; font-size: 0.9375rem; line-height: 1.55; color: var(--ink-2); }
    @media (min-width: 640px) {
        .cols { grid-template-columns: repeat(auto-fit, minmax(260px, 1fr)); }
        .cols > .wide { grid-column: 1 / -1; }
    }
    @media (min-width: 900px) {
        :host { padding: 20px 40px 48px; }
    }
`;
