import { html, nothing, type TemplateResult } from 'lit';
import type { Batch, SecretHint, UndoReport } from '../../../types/migration';
import {
    batchStateLabel,
    canUndoBatch,
    categoryLabel,
    formatWhen,
    isBatchActive,
    settingsLinkLabel,
    settingsPathForSecret,
    statusPillTone,
} from './model';

export interface ProgressCallbacks {
    onSelectBatch(batchId: number): void;
    onRequestUndo(batch: Batch): void;
    onRefreshBatches(): void;
}

export function renderSecretsChecklist(hints: SecretHint[]): TemplateResult | typeof nothing {
    if (hints.length === 0) return nothing;
    return html`
        <section class="checklist" aria-label="Finish setup — secrets needing re-entry">
            <div>
                <h3 class="card-title">Finish setup — secrets needing re-entry</h3>
                <p class="hint">Migrated indexers, download clients, notifications, lists, and subtitle providers never copy credentials. Re-enter each secret and turn them on when ready.</p>
            </div>
            <ul class="item-list">
                ${hints.map(h => {
                    const href = settingsPathForSecret(h);
                    return html`
                        <li class="secret-row">
                            <div class="stack">
                                <span class="item-name">${h.name}${h.implementation ? ` (${h.implementation})` : ''}</span>
                                <span class="hint">${categoryLabel(h.category)}${h.fields.length ? ` · Needs: ${h.fields.join(', ')}` : ''}</span>
                            </div>
                            <a class="btn sm" href=${href}>${settingsLinkLabel(href)}</a>
                        </li>
                    `;
                })}
            </ul>
        </section>
    `;
}

export function renderUndoReport(report: UndoReport): TemplateResult {
    const entries = Object.entries(report.byEntity);
    return html`
        <section class="undo-report" aria-label="Undo report" role="status">
            <div class="card-head">
                <div>
                    <h3 class="card-title">Undo complete for import #${report.batchId}</h3>
                    <span class="hint">${formatWhen(report.undoneAt)}</span>
                </div>
                <span class="pill mute">Undone</span>
            </div>
            <div class="counts-grid">
                <div class="stat-box"><span class="stat-num">${report.totalRemoved}</span> <span class="stat-lbl">Removed</span></div>
                <div class="stat-box"><span class="stat-num">${report.totalRestored}</span> <span class="stat-lbl">Restored</span></div>
                <div class="stat-box"><span class="stat-num">${report.totalKeptModified}</span> <span class="stat-lbl">Kept (modified)</span></div>
                <div class="stat-box"><span class="stat-num">${report.totalKeptProtected}</span> <span class="stat-lbl">Kept (protected media)</span></div>
                <div class="stat-box"><span class="stat-num">${report.totalKeptInUse}</span> <span class="stat-lbl">Kept (in use)</span></div>
                <div class="stat-box"><span class="stat-num">${report.totalAlreadyGone}</span> <span class="stat-lbl">Already deleted</span></div>
            </div>
            ${(report.warnings ?? []).length > 0 ? html`
                <ul class="item-list" role="alert">
                    ${(report.warnings ?? []).map(w => html`
                        <li class="item-row"><span class="hint">${w}</span></li>
                    `)}
                </ul>
            ` : nothing}
            ${entries.length > 0 ? html`
                <div class="cat-counts">
                    <span class="eyebrow">Per entity breakdown</span>
                    ${entries.map(([entity, c]) => html`
                        <div class="cat-count-row">
                            <span class="item-name">${categoryLabel(entity)}</span>
                            <span class="mono mute">
                                ${c.removed} removed · ${c.restored} restored · ${c.keptModified} kept (modified) · ${c.keptProtectedMedia} kept (protected media) · ${c.keptInUse} kept (in use) · ${c.alreadyDeleted} already deleted
                            </span>
                        </div>
                    `)}
                </div>
            ` : nothing}
        </section>
    `;
}

export function renderActiveBatch(
    batch: Batch,
    undoReport: UndoReport | null,
    cb: ProgressCallbacks,
): TemplateResult {
    const active = isBatchActive(batch.state);
    const s = batch.summary;
    const totalTitles = s.completedTitles + s.pendingTitles;
    const pct = totalTitles > 0 ? Math.round((100 * s.completedTitles) / totalTitles) : (active ? 15 : 100);
    const categories = Object.entries(s.byCategory ?? {});
    const items = batch.items ?? [];
    const warnings = s.warnings ?? [];

    return html`
        <section class="card" aria-label=${`Import batch #${batch.id}`}>
            <div class="card-head">
                <div class="stack">
                    <h3 class="card-title">Import #${batch.id}</h3>
                    <span class="hint">Started ${formatWhen(batch.createdAt)}${batch.completedAt ? ` · Finished ${formatWhen(batch.completedAt)}` : ''}</span>
                </div>
                <div class="pills">
                    <span class="pill ${statusPillTone(batch.state)}">${batchStateLabel(batch.state)}</span>
                    ${canUndoBatch(batch) ? html`<button type="button" class="btn sm danger" @click=${() => cb.onRequestUndo(batch)}>Undo import</button>` : nothing}
                </div>
            </div>

            ${active ? html`
                <div class="progress-wrap" role="status" aria-live="polite">
                    <span class="small">
                        ${totalTitles > 0
                            ? `Importing titles: ${s.completedTitles} of ${totalTitles} (${s.pendingTitles} remaining)`
                            : 'Applying configuration and preparing titles…'}
                    </span>
                    <span class="meter" aria-hidden="true"><i style=${`width:${pct}%`}></i></span>
                </div>
            ` : nothing}

            ${batch.error ? html`<p class="notice signal" role="alert">${batch.error}</p>` : nothing}

            <div class="counts-grid">
                <div class="stat-box"><span class="stat-num">${s.totalCreated}</span> <span class="stat-lbl">Created</span></div>
                <div class="stat-box"><span class="stat-num">${s.totalUpdated}</span> <span class="stat-lbl">Updated</span></div>
                <div class="stat-box"><span class="stat-num">${s.totalExisting}</span> <span class="stat-lbl">Existing</span></div>
                <div class="stat-box"><span class="stat-num">${s.totalSkipped}</span> <span class="stat-lbl">Skipped</span></div>
                <div class="stat-box"><span class="stat-num">${s.totalFailed}</span> <span class="stat-lbl">Failed</span></div>
                <div class="stat-box"><span class="stat-num">${s.completedTitles}/${totalTitles}</span> <span class="stat-lbl">Titles</span></div>
            </div>

            ${categories.length > 0 ? html`
                <div class="cat-counts">
                    <span class="eyebrow">Per-category results</span>
                    ${categories.map(([cat, c]) => html`
                        <div class="cat-count-row">
                            <span class="item-name">${categoryLabel(cat)}</span>
                            <span class="mono mute">
                                ${c.created} created · ${c.updated} updated · ${c.existing} existing · ${c.skipped} skipped · ${c.failed} failed
                            </span>
                        </div>
                    `)}
                </div>
            ` : nothing}

            ${warnings.length > 0 ? html`
                <details class="cat">
                    <summary>
                        <span class="cat-name">Warnings</span>
                        <span class="pill signal">${warnings.length}</span>
                    </summary>
                    <div class="cat-body">
                        <ul class="item-list">
                            ${warnings.map(w => html`
                                <li class="item-row">
                                    <span class="item-name">${w.category}${w.item ? ` · ${w.item}` : ''}</span>
                                    <span class="hint">${w.message}</span>
                                </li>
                            `)}
                        </ul>
                    </div>
                </details>
            ` : nothing}

            ${items.length > 0 ? html`
                <details class="cat">
                    <summary>
                        <span class="cat-name">Title outcomes</span>
                        <span class="pill">${items.length}</span>
                    </summary>
                    <div class="cat-body">
                        <ul class="item-list">
                            ${items.map(it => html`
                                <li class="item-row">
                                    <div class="item-top">
                                        <span class="item-name mono">${it.itemKind} · ${it.itemKey}</span>
                                        <span class="pill ${statusPillTone(it.state)}">${it.state}</span>
                                    </div>
                                    ${it.reason ? html`<span class="hint">${it.reason}</span>` : nothing}
                                </li>
                            `)}
                        </ul>
                    </div>
                </details>
            ` : nothing}
        </section>
        ${undoReport && undoReport.batchId === batch.id ? renderUndoReport(undoReport) : nothing}
    `;
}

export function renderBatchHistory(
    batches: Batch[],
    activeBatchId: number | null,
    loading: boolean,
    cb: ProgressCallbacks,
): TemplateResult {
    return html`
        <section class="card" aria-label="Import history">
            <div class="card-head">
                <h3 class="card-title">Import history</h3>
                <button type="button" class="btn sm ghost" ?disabled=${loading} @click=${() => cb.onRefreshBatches()}>Refresh</button>
            </div>
            ${batches.length === 0
                ? html`<ds-state kind="empty" heading="No imports yet" message="Add a snapshot and review what you want to bring in to start an import."></ds-state>`
                : html`
                    <div>
                        ${batches.map(b => html`
                            <div class="batch-row">
                                <div class="batch-main">
                                    <div class="item-top">
                                        <span class="item-name">Import #${b.id}${b.id === activeBatchId ? ' (viewing)' : ''}</span>
                                        <span class="pill ${statusPillTone(b.state)}">${batchStateLabel(b.state)}</span>
                                    </div>
                                    <span class="hint">${formatWhen(b.createdAt)} · ${b.summary.totalCreated} created · ${b.summary.totalUpdated} updated · ${b.summary.totalExisting} existing · ${b.summary.totalSkipped} skipped${b.summary.totalFailed ? ` · ${b.summary.totalFailed} failed` : ''}</span>
                                </div>
                                <div class="batch-actions">
                                    <button type="button" class="btn sm" @click=${() => cb.onSelectBatch(b.id)}>View</button>
                                    ${canUndoBatch(b)
                                        ? html`<button type="button" class="btn sm danger" aria-label=${`Undo import #${b.id}`} @click=${() => cb.onRequestUndo(b)}>Undo import</button>`
                                        : nothing}
                                </div>
                            </div>
                        `)}
                    </div>
                `}
        </section>
    `;
}
