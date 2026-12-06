import { css } from 'lit';

export const base = css`
    :host { display: block; min-width: 0; font-family: var(--font); color: var(--ink); }
    * { box-sizing: border-box; }
    h1, h2, h3, p, ul, ol, dl, dd, figure { margin: 0; padding: 0; }
    ul, ol { list-style: none; }
    a { color: inherit; text-decoration: none; }
    button { font: inherit; color: inherit; }

    .display { font-size: clamp(2.5rem, 8vw, 2.75rem); line-height: 1; font-weight: 600; letter-spacing: -0.04em; overflow-wrap: anywhere; }
    .title { font-size: 1.0625rem; font-weight: 500; line-height: 1.3; overflow-wrap: anywhere; }
    .lead { font-size: 1.125rem; line-height: 1.45; color: var(--ink-2); }
    .eyebrow { font-family: var(--mono); font-size: 0.75rem; font-weight: 500; letter-spacing: 0.06em; text-transform: uppercase; color: var(--mute); }
    .eyebrow.signal, .signal { color: var(--signal); }
    .mute { color: var(--mute); }
    .small { font-size: 0.875rem; }
    .mono { font-family: var(--mono); font-size: 0.8125rem; font-variant-numeric: tabular-nums; }
    .truncate { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; min-width: 0; }
    .sr-only { position: absolute; width: 1px; height: 1px; overflow: hidden; clip: rect(0 0 0 0); white-space: nowrap; }

    .label-row { display: flex; justify-content: space-between; gap: 12px; padding: 0 16px 8px; }

    .btn { display: inline-flex; align-items: center; justify-content: center; gap: 8px; min-height: 44px; padding: 0 20px; border: 1px solid var(--line-2); border-radius: var(--pill); background: transparent; color: var(--ink); font-size: 0.9375rem; font-weight: 500; white-space: nowrap; cursor: pointer; }
    .btn:hover:not(:disabled) { background: var(--wash); }
    .btn:disabled { opacity: 0.45; cursor: not-allowed; }
    .btn.primary { background: var(--ink); border-color: var(--ink); color: var(--paper); }
    .btn.primary:hover:not(:disabled) { background: color-mix(in srgb, var(--ink) 85%, var(--paper)); }
    .btn.ghost { border-color: transparent; color: var(--mute); }
    .btn.ghost:hover:not(:disabled) { color: var(--ink); background: var(--wash); }
    .btn.danger { border-color: transparent; color: var(--signal); }
    .btn.danger:hover:not(:disabled) { background: var(--signal-wash); }
    .btn.sm { min-height: 36px; padding: 0 14px; font-size: 0.875rem; }
    .btn.block { width: 100%; }
    .btn.round { width: 44px; padding: 0; }

    .chip { display: inline-flex; align-items: center; gap: 8px; min-height: 36px; padding: 0 14px; border: 1px solid var(--line-2); border-radius: var(--pill); background: transparent; font-size: 0.875rem; color: var(--ink-2); white-space: nowrap; cursor: pointer; }
    .chip:hover { background: var(--wash); }
    .chip[aria-pressed="true"], .chip[aria-current="true"] { background: var(--ink); border-color: var(--ink); color: var(--paper); }
    .chip.signal { color: var(--signal); }
    .chip.signal[aria-pressed="true"] { background: var(--signal); border-color: var(--signal); color: var(--on-signal); }

    .tabs { display: flex; gap: 24px; border-bottom: 1px solid var(--line); overflow-x: auto; scrollbar-width: none; }
    .tab { display: inline-flex; align-items: center; gap: 6px; min-height: 44px; margin-bottom: -1px; border: 0; border-bottom: 2px solid transparent; background: none; color: var(--mute); font-size: 1rem; white-space: nowrap; cursor: pointer; }
    .tab:hover { color: var(--ink); }
    .tab[aria-current="page"], .tab[aria-selected="true"] { color: var(--ink); font-weight: 600; border-bottom-color: var(--ink); }
    .tab .count { font-family: var(--mono); font-size: 0.75rem; font-weight: 400; color: var(--mute); }

    .meter { display: block; height: 3px; border-radius: 2px; background: var(--wash-2); overflow: hidden; }
    .meter > i { display: block; height: 100%; background: var(--ink); }

    .row { display: flex; align-items: center; gap: 14px; min-height: 64px; padding: 10px 16px; border-radius: var(--card); border: 1px solid transparent; }
    a.row:hover, button.row:hover { background: var(--wash); }
    .row[aria-selected="true"], .row.selected { background: var(--raised); border-color: var(--line-2); }

    .dot { flex: none; width: 8px; height: 8px; border-radius: 50%; background: var(--ink); }
    .dot.signal { background: var(--signal); }
    .dot.ok { background: var(--ok); }
    .dot.mute { background: var(--line-2); }

    .field { width: 100%; min-height: 48px; padding: 0 16px; border: 1px solid var(--line-2); border-radius: var(--pill); background: var(--raised); color: var(--ink); font: inherit; font-size: 1rem; }
    textarea.field { min-height: 96px; padding: 12px 16px; border-radius: var(--card); resize: vertical; }
    select.field { appearance: none; background-image: linear-gradient(45deg, transparent 50%, var(--mute) 50%), linear-gradient(135deg, var(--mute) 50%, transparent 50%); background-position: calc(100% - 22px) 50%, calc(100% - 16px) 50%; background-size: 6px 6px; background-repeat: no-repeat; padding-right: 40px; }
    .field:focus { outline: 2px solid var(--ink); outline-offset: 1px; }
    .field::placeholder { color: var(--mute); }
    .label { display: flex; flex-direction: column; gap: 6px; font-size: 0.875rem; color: var(--mute); }
    .check { display: inline-flex; align-items: center; gap: 10px; min-height: 44px; cursor: pointer; }
    .check input { width: 20px; height: 20px; margin: 0; accent-color: var(--ink); }

    .notice { padding: 12px 16px; border-radius: var(--card); background: var(--wash); font-size: 0.9375rem; }
    .notice.signal { background: var(--signal-wash); color: var(--signal); }

    @media (min-width: 900px) {
        .btn { min-height: 40px; }
        .btn.round { width: 40px; }
    }
`;
