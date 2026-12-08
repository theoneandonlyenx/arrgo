import { css } from 'lit';

export const migrationStyles = css`
    :host { display: block; min-width: 0; }
    .steps { margin-bottom: 16px; }
    .panel { display: flex; flex-direction: column; gap: 16px; min-width: 0; }
    .card { border: 1px solid var(--line-2); border-radius: var(--card); background: var(--raised); padding: 14px; display: flex; flex-direction: column; gap: 12px; min-width: 0; }
    .card-head { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 8px; }
    .card-title { font-size: 1.0625rem; font-weight: 600; }
    .chips { display: flex; flex-wrap: wrap; gap: 8px; }
    .mode-row { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
    .file-input { padding: 10px 14px; min-height: 48px; }

    .pills { display: inline-flex; flex-wrap: wrap; align-items: center; gap: 6px; }
    .pill { display: inline-flex; align-items: center; gap: 4px; padding: 2px 9px; border: 1px solid var(--line-2); border-radius: var(--pill); font-family: var(--mono); font-size: 0.6875rem; letter-spacing: 0.03em; color: var(--ink-2); background: var(--wash); white-space: nowrap; }
    .pill.ok { color: var(--ok); border-color: color-mix(in srgb, var(--ok) 45%, transparent); background: transparent; }
    .pill.signal { color: var(--signal); border-color: color-mix(in srgb, var(--signal) 50%, transparent); background: var(--signal-wash); }
    .pill.mute { color: var(--mute); }
    .pill.dedup { color: var(--ink); border-color: var(--ink); background: transparent; }

    .snap-row { display: flex; align-items: flex-start; gap: 12px; padding: 12px 0; border-bottom: 1px solid var(--line); min-width: 0; }
    .snap-pick { display: flex; align-items: center; justify-content: center; width: 44px; height: 44px; flex: none; }
    .snap-pick input { width: 20px; height: 20px; margin: 0; accent-color: var(--ink); cursor: pointer; }
    .snap-body { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 4px; }
    .snap-end { flex: none; display: flex; align-items: center; gap: 8px; }

    .sticky-bar { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px; padding: 12px 14px; border: 1px solid var(--line-2); border-radius: var(--card); background: var(--raised); }

    details.cat { border: 1px solid var(--line-2); border-radius: var(--card); background: var(--raised); overflow: hidden; }
    details.cat > summary { list-style: none; display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 8px; padding: 12px 14px; min-height: 52px; cursor: pointer; }
    details.cat > summary::-webkit-details-marker { display: none; }
    .cat-left { display: flex; align-items: center; gap: 10px; min-width: 0; flex: 1 1 180px; }
    .cat-left .check { min-height: 36px; }
    .cat-name { font-weight: 600; font-size: 1rem; }
    .cat-body { border-top: 1px solid var(--line); padding: 12px 14px; display: flex; flex-direction: column; gap: 10px; }
    .cat-subhead { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 8px; padding-top: 6px; border-top: 1px solid var(--line); }
    .cat-subhead:first-child { padding-top: 0; border-top: 0; }

    .item-list { display: flex; flex-direction: column; }
    .item-row { display: flex; flex-direction: column; gap: 4px; padding: 10px 0; border-bottom: 1px solid var(--line); min-width: 0; }
    .item-row:last-child { border-bottom: 0; padding-bottom: 0; }
    .item-top { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 6px 10px; min-width: 0; }
    .item-name { font-weight: 500; overflow-wrap: anywhere; }
    .item-detail { font-size: 0.875rem; color: var(--mute); overflow-wrap: anywhere; }

    .radio-row { display: flex; align-items: flex-start; gap: 10px; padding: 10px 0; border-bottom: 1px solid var(--line); cursor: pointer; min-width: 0; }
    .radio-row:last-child { border-bottom: 0; }
    .radio-row input[type="radio"] { width: 20px; height: 20px; margin: 2px 0 0; accent-color: var(--ink); flex: none; }
    .radio-row.disabled { opacity: 0.6; cursor: not-allowed; }
    .radio-body { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 4px; }

    .mapping-row { display: grid; grid-template-columns: minmax(0, 1fr); gap: 8px; padding: 10px; border: 1px solid var(--line); border-radius: var(--tile); background: var(--paper); }
    .mapping-actions { display: flex; justify-content: flex-end; }
    .root-list { display: flex; flex-direction: column; gap: 8px; }
    .root-item { display: flex; flex-direction: column; gap: 4px; padding: 10px; border: 1px solid var(--line); border-radius: var(--tile); background: var(--paper); min-width: 0; }

    .naming-grid { display: grid; grid-template-columns: minmax(0, 1fr); gap: 8px; }
    .naming-field { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
    .naming-val { font-family: var(--mono); font-size: 0.8125rem; color: var(--ink); overflow-wrap: anywhere; background: var(--paper); padding: 6px 10px; border-radius: var(--tile); border: 1px solid var(--line); }

    details.omitted { border: 1px dashed var(--line-2); border-radius: var(--card); background: var(--wash); padding: 12px 14px; }
    details.omitted > summary { font-weight: 600; cursor: pointer; min-height: 36px; display: flex; align-items: center; justify-content: space-between; gap: 8px; }
    details.omitted .omitted-body { margin-top: 10px; display: flex; flex-direction: column; gap: 8px; }

    .counts-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 8px; }
    .stat-box { padding: 10px; border-radius: var(--tile); background: var(--paper); border: 1px solid var(--line); display: flex; flex-direction: column; gap: 2px; min-width: 0; }
    .stat-num { font-family: var(--mono); font-size: 1.25rem; font-weight: 600; }
    .stat-lbl { font-size: 0.75rem; color: var(--mute); }

    .cat-counts { display: flex; flex-direction: column; gap: 6px; }
    .cat-count-row { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 6px 12px; padding: 8px 0; border-bottom: 1px solid var(--line); font-size: 0.875rem; }
    .cat-count-row:last-child { border-bottom: 0; }

    .checklist { border: 1px solid color-mix(in srgb, var(--signal) 45%, var(--line-2)); border-radius: var(--card); background: var(--raised); padding: 14px; display: flex; flex-direction: column; gap: 10px; }
    .secret-row { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 8px; padding: 8px 0; border-bottom: 1px solid var(--line); min-width: 0; }
    .secret-row:last-child { border-bottom: 0; padding-bottom: 0; }

    .batch-row { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px; padding: 12px 0; border-bottom: 1px solid var(--line); min-width: 0; }
    .batch-row:last-child { border-bottom: 0; }
    .batch-main { flex: 1 1 180px; min-width: 0; display: flex; flex-direction: column; gap: 4px; }
    .batch-actions { display: flex; flex-wrap: wrap; gap: 8px; }

    .undo-report { border: 1px solid var(--line-2); border-radius: var(--card); background: var(--raised); padding: 14px; display: flex; flex-direction: column; gap: 12px; }
    .progress-wrap { display: flex; flex-direction: column; gap: 6px; }

    @media (min-width: 640px) {
        .mapping-row { grid-template-columns: minmax(0, 1fr) minmax(0, 1fr) auto; align-items: end; }
        .counts-grid { grid-template-columns: repeat(3, minmax(0, 1fr)); }
        .naming-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
    }
`;
