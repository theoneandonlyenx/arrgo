import { html, nothing, type TemplateResult } from 'lit';
import type {
    DownloadClientRecord,
    IndexerRecord,
    NotificationRecord,
    Preview,
    PreviewItem,
    PreviewRootFolder,
    RootPathMapping,
    Selection,
    SubtitleProviderHint,
} from '../../../types/migration';
import {
    OMITTED_BY_DESIGN,
    clientKey,
    formatMergedSources,
    notificationEvents,
    sourceAppLabel,
    statusPillTone,
} from './model';

const LIST_PREVIEW_LIMIT = 50;

export interface ReviewCallbacks {
    onToggle(field: keyof Selection, checked: boolean): void;
    onSelectDownloadClient(key: string): void;
    onToggleOverwriteClient(checked: boolean): void;
    onUpdateMapping(index: number, patch: Partial<RootPathMapping>): void;
    onAddMapping(oldRoot?: string): void;
    onRemoveMapping(index: number): void;
    onRecheckPaths(): void;
    onExpandList(listKey: string): void;
}

function statusPill(status: string): TemplateResult {
    const tone = statusPillTone(status);
    return html`<span class="pill ${tone}">${status}</span>`;
}

function secretsPill(fields?: string[]): TemplateResult | typeof nothing {
    if (!fields || fields.length === 0) return nothing;
    return html`<span class="pill signal" title=${`Fields: ${fields.join(', ')}`}>Needs secret re-entry (${fields.join(', ')})</span>`;
}

function mergedFromPill(mergedFrom?: string[]): TemplateResult | typeof nothing {
    if (!mergedFrom || mergedFrom.length < 2) return nothing;
    return html`<span class="pill dedup" title=${mergedFrom.join(', ')}>Merged from ${formatMergedSources(mergedFrom)}</span>`;
}

function renderPreviewItemRow(item: PreviewItem): TemplateResult {
    return html`
        <li class="item-row">
            <div class="item-top">
                <span class="item-name">${item.name}</span>
                <span class="pills">
                    ${statusPill(item.status)}
                    ${item.pausedByPolicy ? html`<span class="pill mute">Paused</span>` : nothing}
                    ${mergedFromPill(item.mergedFrom)}
                    ${secretsPill(item.needsSecrets)}
                </span>
            </div>
            ${item.detail ? html`<span class="item-detail">${item.detail}</span>` : nothing}
            ${item.sourceApps?.length ? html`<span class="hint">From ${item.sourceApps.map(sourceAppLabel).join(', ')}</span>` : nothing}
            ${item.reason ? html`<span class="hint ${item.status === 'conflict' ? 'signal' : ''}">${item.reason}</span>` : nothing}
        </li>
    `;
}

function renderCappedItems(
    items: PreviewItem[],
    listKey: string,
    expanded: ReadonlySet<string>,
    onExpand: (key: string) => void,
): TemplateResult {
    if (items.length === 0) return html`<p class="hint">None found in selected snapshots.</p>`;
    const showAll = expanded.has(listKey) || items.length <= LIST_PREVIEW_LIMIT;
    const visible = showAll ? items : items.slice(0, LIST_PREVIEW_LIMIT);
    return html`
        <ul class="item-list">${visible.map(renderPreviewItemRow)}</ul>
        ${!showAll ? html`<div><button type="button" class="btn sm ghost" @click=${() => onExpand(listKey)}>Show all ${items.length}</button></div>` : nothing}
    `;
}

function renderRootFolderRow(rf: PreviewRootFolder, onAddMapping: (oldRoot?: string) => void): TemplateResult {
    const remapped = rf.targetPath && rf.targetPath !== rf.sourcePath;
    return html`
        <div class="root-item">
            <div class="item-top">
                <span class="mono">${rf.mediaType === 'show' ? 'TV' : 'Movies'}: ${rf.targetPath || rf.sourcePath}</span>
                <span class="pills">
                    ${rf.exists
                        ? html`<span class="pill ok">Exists on disk</span>`
                        : html`<span class="pill signal">Missing on disk</span>`}
                    ${statusPill(rf.status)}
                </span>
            </div>
            ${remapped ? html`<span class="hint mono">Remapped from ${rf.sourcePath}</span>` : nothing}
            ${!rf.exists ? html`
                <div class="item-top">
                    <span class="hint signal">${rf.reason || 'Path does not exist on disk. Map it below or it will be skipped on import.'}</span>
                    <button type="button" class="btn sm" @click=${() => onAddMapping(rf.sourcePath)}>Map path</button>
                </div>
            ` : (rf.reason ? html`<span class="hint">${rf.reason}</span>` : nothing)}
        </div>
    `;
}

function renderRootPathRemapping(
    preview: Preview,
    mappings: RootPathMapping[],
    rechecking: boolean,
    cb: ReviewCallbacks,
): TemplateResult {
    const missingCount = preview.rootFolders.filter(rf => !rf.exists).length;
    return html`
        <section class="card" aria-label="Root folder path remapping">
            <div class="card-head">
                <div>
                    <h3 class="card-title">Root folder path remapping</h3>
                    <p class="hint">Optional. Translate source mount prefixes (oldRoot → newRoot) for root folders, titles, and disk files.</p>
                </div>
                <div class="pills">
                    ${missingCount > 0
                        ? html`<span class="pill signal">${missingCount} missing on disk</span>`
                        : (preview.rootFolders.length > 0 ? html`<span class="pill ok">All paths verified</span>` : nothing)}
                </div>
            </div>
            ${preview.rootFolders.length > 0
                ? html`<div class="root-list">${preview.rootFolders.map(rf => renderRootFolderRow(rf, cb.onAddMapping))}</div>`
                : html`<p class="hint">No root folders detected in the selected snapshots.</p>`}
            ${mappings.length > 0 ? html`
                <div class="root-list">
                    ${mappings.map((m, idx) => html`
                        <div class="mapping-row">
                            <label class="label">Source root (oldRoot)
                                <input class="field" type="text" name=${`oldRoot-${idx}`} placeholder="/data/movies"
                                    .value=${m.oldRoot}
                                    @input=${(e: Event) => cb.onUpdateMapping(idx, { oldRoot: (e.target as HTMLInputElement).value })}>
                            </label>
                            <label class="label">Local ArrGo root (newRoot)
                                <input class="field" type="text" name=${`newRoot-${idx}`} placeholder="/media/movies"
                                    .value=${m.newRoot}
                                    @input=${(e: Event) => cb.onUpdateMapping(idx, { newRoot: (e.target as HTMLInputElement).value })}>
                            </label>
                            <div class="mapping-actions">
                                <button type="button" class="btn sm danger" aria-label=${`Remove path mapping ${idx + 1}`} @click=${() => cb.onRemoveMapping(idx)}>Remove</button>
                            </div>
                        </div>
                    `)}
                </div>
            ` : nothing}
            <div class="mode-row">
                <button type="button" class="btn sm" @click=${() => cb.onAddMapping()}>Add path mapping</button>
                <button type="button" class="btn sm primary" ?disabled=${rechecking} @click=${() => cb.onRecheckPaths()}>
                    ${rechecking ? 'Checking paths…' : 'Re-check paths'}
                </button>
            </div>
        </section>
    `;
}

function renderIndexerRow(idx: IndexerRecord, skipped = false): TemplateResult {
    return html`
        <li class="item-row">
            <div class="item-top">
                <span class="item-name">${idx.name}</span>
                <span class="pills">
                    ${skipped
                        ? html`<span class="pill mute">Skipped</span>`
                        : html`<span class="pill mute">Paused</span>`}
                    ${mergedFromPill(idx.mergedFrom)}
                    ${!skipped ? secretsPill(idx.needsSecrets) : nothing}
                </span>
            </div>
            <span class="item-detail">
                ${idx.kind}${idx.baseUrl ? ` · ${idx.baseUrl}` : ''}${idx.categories?.length ? ` · ${idx.categories.join(', ')}` : ''}
            </span>
            ${idx.skipReason ? html`<span class="hint">${idx.skipReason}</span>` : nothing}
        </li>
    `;
}

function renderNotificationRow(n: NotificationRecord, skipped = false): TemplateResult {
    const events = notificationEvents(n);
    return html`
        <li class="item-row">
            <div class="item-top">
                <span class="item-name">${n.name}</span>
                <span class="pills">
                    ${skipped
                        ? html`<span class="pill mute">Skipped</span>`
                        : html`<span class="pill mute">Off</span>`}
                    ${!skipped ? secretsPill(n.needsSecrets) : nothing}
                </span>
            </div>
            <span class="item-detail">
                ${n.implementation}${events.length ? ` · Preserved events: ${events.join(', ')}` : ' · No event flags enabled'}
            </span>
            ${n.skipReason ? html`<span class="hint">${n.skipReason}</span>` : nothing}
        </li>
    `;
}

function renderDownloadClientCard(preview: Preview, sel: Selection, cb: ReviewCallbacks): TemplateResult {
    const dc = preview.downloadClients;
    const candidates = dc.candidates;
    const skipped = dc.skipped ?? [];
    const total = candidates.length + skipped.length;
    const lockedByExisting = dc.hasExistingClient && !sel.overwriteExistingClient;
    const selectedKey = sel.selectedDownloadClientKey ?? '';

    return html`
        <details class="cat" ?open=${total > 0}>
            <summary>
                <span class="cat-left">
                    <span class="cat-name">Download client</span>
                </span>
                <span class="pills">
                    <span class="pill">${selectedKey ? '1 selected' : 'Skip'}</span>
                    ${candidates.length > 0 ? html`<span class="pill mute">${candidates.length} candidate${candidates.length === 1 ? '' : 's'}</span>` : nothing}
                    ${skipped.length > 0 ? html`<span class="pill mute">${skipped.length} skipped</span>` : nothing}
                </span>
            </summary>
            <div class="cat-body">
                <p class="hint">ArrGo supports one active torrent download client. Selected clients are imported paused with secrets blank.</p>
                ${dc.hasExistingClient ? html`
                    <div class="notice">
                        <p class="grow">ArrGo already has a download client configured${dc.existingClientType ? ` (${dc.existingClientType}${dc.existingClientHost ? ` at ${dc.existingClientHost}` : ''})` : ''}. Skipping by default.</p>
                    </div>
                    <label class="check">
                        <input type="checkbox" name="overwriteExistingClient" .checked=${Boolean(sel.overwriteExistingClient)}
                            @change=${(e: Event) => cb.onToggleOverwriteClient((e.target as HTMLInputElement).checked)}>
                        Overwrite existing download client (added paused)
                    </label>
                ` : nothing}
                ${candidates.length > 0 ? html`
                    <div role="radiogroup" aria-label="Download client selection">
                        <label class="radio-row">
                            <input type="radio" name="downloadClient" value="" .checked=${selectedKey === ''}
                                @change=${() => cb.onSelectDownloadClient('')}>
                            <span class="radio-body">
                                <span class="item-name">Skip download client</span>
                                <span class="hint">Keep ArrGo's current download client configuration unchanged.</span>
                            </span>
                        </label>
                        ${candidates.map((c: DownloadClientRecord, i: number) => {
                            const key = clientKey(c, i);
                            return html`
                                <label class="radio-row ${lockedByExisting ? 'disabled' : ''}">
                                    <input type="radio" name="downloadClient" value=${key}
                                        .checked=${selectedKey === key}
                                        ?disabled=${lockedByExisting}
                                        @change=${() => cb.onSelectDownloadClient(key)}>
                                    <span class="radio-body">
                                        <span class="item-top">
                                            <span class="item-name">${c.name}</span>
                                            <span class="pills">
                                                <span class="pill mute">Paused</span>
                                                ${mergedFromPill(c.mergedFrom)}
                                                ${secretsPill(c.needsSecrets)}
                                            </span>
                                        </span>
                                        <span class="item-detail">${c.clientType}${c.host ? ` · ${c.host}` : ''}${c.username ? ` · ${c.username}` : ''}</span>
                                    </span>
                                </label>
                            `;
                        })}
                    </div>
                ` : html`<p class="hint">No supported torrent download client candidates found.</p>`}
                ${skipped.length > 0 ? html`
                    <div class="cat-subhead"><span class="eyebrow">Skipped clients (Usenet / unsupported / extra)</span></div>
                    <ul class="item-list">
                        ${skipped.map(c => html`
                            <li class="item-row">
                                <div class="item-top">
                                    <span class="item-name">${c.name}</span>
                                    <span class="pills"><span class="pill mute">Skipped</span></span>
                                </div>
                                <span class="item-detail">${c.implementation || c.clientType}${c.protocol ? ` · ${c.protocol}` : ''}</span>
                                ${c.skipReason ? html`<span class="hint">${c.skipReason}</span>` : nothing}
                            </li>
                        `)}
                    </ul>
                ` : nothing}
            </div>
        </details>
    `;
}

function renderNamingCard(preview: Preview, sel: Selection, cb: ReviewCallbacks): TemplateResult {
    const naming = preview.naming;
    const warnings = naming.warnings ?? [];
    const cfg = naming.config;
    const fields: Array<[string, string | undefined]> = cfg ? [
        ['Movie folder', cfg.movieFolder],
        ['Movie file', cfg.movieFile],
        ['Series folder', cfg.seriesFolder],
        ['Season folder', cfg.seasonFolder],
        ['Standard episode', cfg.standardEpisode],
        ['Daily episode', cfg.dailyEpisode],
        ['Anime episode', cfg.animeEpisode],
    ] : [];

    return html`
        <details class="cat" ?open=${naming.available && warnings.length > 0}>
            <summary>
                <span class="cat-left" @click=${(e: Event) => e.stopPropagation()}>
                    <label class="check">
                        <input type="checkbox" name="includeNaming" .checked=${sel.includeNaming} ?disabled=${!naming.available}
                            @change=${(e: Event) => cb.onToggle('includeNaming', (e.target as HTMLInputElement).checked)}>
                        <span class="cat-name">Naming formats</span>
                    </label>
                </span>
                <span class="pills">
                    ${naming.available ? statusPill(naming.status) : html`<span class="pill mute">Not in snapshots</span>`}
                    ${warnings.length > 0 ? html`<span class="pill signal">${warnings.length} token warning${warnings.length === 1 ? '' : 's'}</span>` : nothing}
                </span>
            </summary>
            <div class="cat-body">
                ${!naming.available ? html`<p class="hint">No naming templates found in the selected snapshots.</p>` : html`
                    ${warnings.length > 0 ? html`
                        <div class="notice signal" role="status">
                            <strong>Unsupported or adapted naming tokens</strong>
                            <ul class="item-list" style="width:100%">
                                ${warnings.map(w => html`
                                    <li class="item-row">
                                        <span class="item-name">${w.field}${w.token ? ` (${w.token})` : ''} — ${w.action}</span>
                                        <span class="hint">${w.message}</span>
                                    </li>
                                `)}
                            </ul>
                        </div>
                    ` : nothing}
                    ${fields.length > 0 ? html`
                        <div class="naming-grid">
                            ${fields.map(([label, val]) => val ? html`
                                <div class="naming-field">
                                    <span class="eyebrow">${label}</span>
                                    <span class="naming-val">${val}</span>
                                </div>
                            ` : nothing)}
                        </div>
                    ` : nothing}
                `}
            </div>
        </details>
    `;
}

function renderSubtitleProviderRow(p: SubtitleProviderHint): TemplateResult {
    return html`
        <li class="item-row">
            <div class="item-top">
                <span class="item-name">${p.name}</span>
                <span class="pills">
                    <span class="pill mute">${p.kind}</span>
                    ${secretsPill(p.needsSecrets)}
                </span>
            </div>
            ${p.note ? html`<span class="hint">${p.note}</span>` : nothing}
        </li>
    `;
}

function renderCategoryToggle(
    name: keyof Selection,
    label: string,
    checked: boolean,
    disabled: boolean,
    cb: ReviewCallbacks,
): TemplateResult {
    return html`
        <span class="cat-left" @click=${(e: Event) => e.stopPropagation()}>
            <label class="check">
                <input type="checkbox" name=${String(name)} .checked=${checked} ?disabled=${disabled}
                    @change=${(e: Event) => cb.onToggle(name, (e.target as HTMLInputElement).checked)}>
                <span class="cat-name">${label}</span>
            </label>
        </span>
    `;
}

export function renderReviewContent(
    preview: Preview,
    sel: Selection,
    mappings: RootPathMapping[],
    rechecking: boolean,
    expandedLists: ReadonlySet<string>,
    cb: ReviewCallbacks,
): TemplateResult {
    const skippedIndexers = preview.skippedIndexers ?? [];
    const skippedNotifications = preview.skippedNotifications ?? [];
    const subtitleProviders = preview.subtitleProviders ?? [];
    const existingRoots = preview.rootFolders.filter(r => r.exists).length;
    const missingRoots = preview.rootFolders.length - existingRoots;

    return html`
        ${preview.warnings.length > 0 ? html`
            <div class="notice signal" role="status">
                <strong>${preview.warnings.length} preview warning${preview.warnings.length === 1 ? '' : 's'}</strong>
                <ul class="item-list" style="width:100%">
                    ${preview.warnings.map(w => html`
                        <li class="item-row">
                            <span class="item-name">${w.category}${w.item ? ` · ${w.item}` : ''}</span>
                            <span class="hint">${w.message}</span>
                        </li>
                    `)}
                </ul>
            </div>
        ` : nothing}

        ${preview.needsSecrets.length > 0 ? html`
            <div class="notice" role="status">
                <span><strong>${preview.needsSecrets.length} item${preview.needsSecrets.length === 1 ? '' : 's'}</strong> will be imported paused or off because secrets are never copied. You will get a finish-setup checklist with Settings links after importing.</span>
            </div>
        ` : nothing}

        ${renderRootPathRemapping(preview, mappings, rechecking, cb)}

        <details class="cat" ?open=${preview.qualityProfiles.length > 0 || preview.customFormats.length > 0}>
            <summary>
                <span class="cat-left"><span class="cat-name">Quality Profiles &amp; Custom Formats</span></span>
                <span class="pills">
                    <span class="pill">${preview.qualityProfiles.length} profile${preview.qualityProfiles.length === 1 ? '' : 's'}</span>
                    <span class="pill">${preview.customFormats.length} custom format${preview.customFormats.length === 1 ? '' : 's'}</span>
                </span>
            </summary>
            <div class="cat-body">
                <div class="cat-subhead">
                    <label class="check">
                        <input type="checkbox" name="includeQualityProfiles" .checked=${sel.includeQualityProfiles}
                            ?disabled=${preview.qualityProfiles.length === 0}
                            @change=${(e: Event) => cb.onToggle('includeQualityProfiles', (e.target as HTMLInputElement).checked)}>
                        <span>Quality profiles (${preview.qualityProfiles.length})</span>
                    </label>
                </div>
                ${renderCappedItems(preview.qualityProfiles, 'qualityProfiles', expandedLists, cb.onExpandList)}

                <div class="cat-subhead">
                    <label class="check">
                        <input type="checkbox" name="includeCustomFormats" .checked=${sel.includeCustomFormats}
                            ?disabled=${preview.customFormats.length === 0}
                            @change=${(e: Event) => cb.onToggle('includeCustomFormats', (e.target as HTMLInputElement).checked)}>
                        <span>Custom formats (${preview.customFormats.length})</span>
                    </label>
                </div>
                ${renderCappedItems(preview.customFormats, 'customFormats', expandedLists, cb.onExpandList)}
            </div>
        </details>

        <details class="cat">
            <summary>
                ${renderCategoryToggle('includeRootFolders', 'Root Folders', sel.includeRootFolders, preview.rootFolders.length === 0, cb)}
                <span class="pills">
                    <span class="pill">${preview.rootFolders.length} total</span>
                    ${existingRoots > 0 ? html`<span class="pill ok">${existingRoots} ok</span>` : nothing}
                    ${missingRoots > 0 ? html`<span class="pill signal">${missingRoots} missing</span>` : nothing}
                </span>
            </summary>
            <div class="cat-body">
                ${preview.rootFolders.length === 0
                    ? html`<p class="hint">No root folders found in selected snapshots.</p>`
                    : html`<div class="root-list">${preview.rootFolders.map(rf => renderRootFolderRow(rf, cb.onAddMapping))}</div>`}
            </div>
        </details>

        ${renderNamingCard(preview, sel, cb)}

        <details class="cat" ?open=${preview.indexers.length > 0 || skippedIndexers.length > 0}>
            <summary>
                ${renderCategoryToggle('includeIndexers', 'Indexers', sel.includeIndexers, preview.indexers.length === 0, cb)}
                <span class="pills">
                    <span class="pill">${preview.indexers.length} importable</span>
                    ${skippedIndexers.length > 0 ? html`<span class="pill mute">${skippedIndexers.length} skipped</span>` : nothing}
                </span>
            </summary>
            <div class="cat-body">
                <p class="hint">Duplicate indexers across Prowlarr, Radarr, and Sonarr are merged into one paused entry. API keys and cookies are never copied.</p>
                ${preview.indexers.length > 0
                    ? html`<ul class="item-list">${preview.indexers.map(i => renderIndexerRow(i, false))}</ul>`
                    : html`<p class="hint">No torrent indexers found in selected snapshots.</p>`}
                ${skippedIndexers.length > 0 ? html`
                    <div class="cat-subhead"><span class="eyebrow">Skipped indexers</span></div>
                    <ul class="item-list">${skippedIndexers.map(i => renderIndexerRow(i, true))}</ul>
                ` : nothing}
            </div>
        </details>

        ${renderDownloadClientCard(preview, sel, cb)}

        <details class="cat">
            <summary>
                ${renderCategoryToggle('includeRemotePathMappings', 'Remote Path Mappings', sel.includeRemotePathMappings, preview.remotePathMappings.length === 0, cb)}
                <span class="pills"><span class="pill">${preview.remotePathMappings.length}</span></span>
            </summary>
            <div class="cat-body">
                ${renderCappedItems(preview.remotePathMappings, 'remotePathMappings', expandedLists, cb.onExpandList)}
            </div>
        </details>

        <details class="cat" ?open=${preview.notifications.length > 0 || skippedNotifications.length > 0}>
            <summary>
                ${renderCategoryToggle('includeNotifications', 'Notifications', sel.includeNotifications, preview.notifications.length === 0, cb)}
                <span class="pills">
                    <span class="pill">${preview.notifications.length} added off</span>
                    ${skippedNotifications.length > 0 ? html`<span class="pill mute">${skippedNotifications.length} skipped</span>` : nothing}
                </span>
            </summary>
            <div class="cat-body">
                <p class="hint">Notifications are imported disabled (Off) while preserving your event subscriptions. Re-enter webhook URLs or tokens in Settings before turning them on.</p>
                ${preview.notifications.length > 0
                    ? html`<ul class="item-list">${preview.notifications.map(n => renderNotificationRow(n, false))}</ul>`
                    : html`<p class="hint">No supported notifications found in selected snapshots.</p>`}
                ${skippedNotifications.length > 0 ? html`
                    <div class="cat-subhead"><span class="eyebrow">Skipped notifications</span></div>
                    <ul class="item-list">${skippedNotifications.map(n => renderNotificationRow(n, true))}</ul>
                ` : nothing}
            </div>
        </details>

        <details class="cat">
            <summary>
                <span class="cat-left"><span class="cat-name">Import Lists &amp; Exclusions</span></span>
                <span class="pills">
                    <span class="pill">${preview.importLists.length} list${preview.importLists.length === 1 ? '' : 's'}</span>
                    <span class="pill">${preview.exclusions.length} exclusion${preview.exclusions.length === 1 ? '' : 's'}</span>
                </span>
            </summary>
            <div class="cat-body">
                <div class="cat-subhead">
                    <label class="check">
                        <input type="checkbox" name="includeImportLists" .checked=${sel.includeImportLists}
                            ?disabled=${preview.importLists.length === 0}
                            @change=${(e: Event) => cb.onToggle('includeImportLists', (e.target as HTMLInputElement).checked)}>
                        <span>Import lists (${preview.importLists.length})</span>
                    </label>
                </div>
                ${renderCappedItems(preview.importLists, 'importLists', expandedLists, cb.onExpandList)}

                <div class="cat-subhead">
                    <label class="check">
                        <input type="checkbox" name="includeExclusions" .checked=${sel.includeExclusions}
                            ?disabled=${preview.exclusions.length === 0}
                            @change=${(e: Event) => cb.onToggle('includeExclusions', (e.target as HTMLInputElement).checked)}>
                        <span>Exclusions (${preview.exclusions.length})</span>
                    </label>
                </div>
                ${renderCappedItems(preview.exclusions, 'exclusions', expandedLists, cb.onExpandList)}
            </div>
        </details>

        <details class="cat">
            <summary>
                ${renderCategoryToggle('includeSubtitleProfiles', 'Subtitle Profiles & Provider Hints', sel.includeSubtitleProfiles, preview.subtitleProfiles.length === 0, cb)}
                <span class="pills">
                    <span class="pill">${preview.subtitleProfiles.length} profile${preview.subtitleProfiles.length === 1 ? '' : 's'}</span>
                    ${subtitleProviders.length > 0 ? html`<span class="pill mute">${subtitleProviders.length} provider hint${subtitleProviders.length === 1 ? '' : 's'}</span>` : nothing}
                </span>
            </summary>
            <div class="cat-body">
                ${renderCappedItems(preview.subtitleProfiles, 'subtitleProfiles', expandedLists, cb.onExpandList)}
                ${subtitleProviders.length > 0 ? html`
                    <div class="cat-subhead"><span class="eyebrow">Provider hints (credentials not copied)</span></div>
                    <ul class="item-list">${subtitleProviders.map(renderSubtitleProviderRow)}</ul>
                ` : nothing}
            </div>
        </details>

        <details class="cat">
            <summary>
                ${renderCategoryToggle('includeMovies', 'Movies', sel.includeMovies, preview.movies.length === 0, cb)}
                <span class="pills"><span class="pill">${preview.movies.length}</span></span>
            </summary>
            <div class="cat-body">
                <p class="hint">Existing disk files are verified and registered in place without moving or deleting files. Missing files stay unfulfilled.</p>
                ${renderCappedItems(preview.movies, 'movies', expandedLists, cb.onExpandList)}
            </div>
        </details>

        <details class="cat">
            <summary>
                ${renderCategoryToggle('includeShows', 'Shows', sel.includeShows, preview.shows.length === 0, cb)}
                <span class="pills"><span class="pill">${preview.shows.length}</span></span>
            </summary>
            <div class="cat-body">
                <p class="hint">Per-season and per-episode monitoring is preserved, and on-disk episode files are verified in place before searches run.</p>
                ${renderCappedItems(preview.shows, 'shows', expandedLists, cb.onExpandList)}
            </div>
        </details>

        <details class="cat">
            <summary>
                ${renderCategoryToggle('includeBlocklist', 'Blocklist', sel.includeBlocklist, preview.blocklist.length === 0, cb)}
                <span class="pills"><span class="pill">${preview.blocklist.length}</span></span>
            </summary>
            <div class="cat-body">
                ${renderCappedItems(preview.blocklist, 'blocklist', expandedLists, cb.onExpandList)}
            </div>
        </details>

        <details class="omitted" open>
            <summary>
                <span>Not migrated (left out)</span>
                ${preview.omittedItems.length > 0 ? html`<span class="pill mute">${preview.omittedItems.length} in snapshots</span>` : nothing}
            </summary>
            <div class="omitted-body">
                <p class="hint">These *arr features are intentionally not migrated so ArrGo stays clean and predictable:</p>
                <ul class="item-list">
                    ${OMITTED_BY_DESIGN.map(item => html`
                        <li class="item-row">
                            <span class="item-name">${item.label}</span>
                            <span class="hint">${item.reason}</span>
                        </li>
                    `)}
                </ul>
                ${preview.omittedItems.length > 0 ? html`
                    <div class="cat-subhead"><span class="eyebrow">Omitted from selected snapshots</span></div>
                    <ul class="item-list">
                        ${preview.omittedItems.map(o => html`
                            <li class="item-row">
                                <div class="item-top">
                                    <span class="item-name">${o.category}${o.sourceApp ? ` (${sourceAppLabel(o.sourceApp)})` : ''}</span>
                                    <span class="pill mute">${o.count}</span>
                                </div>
                                <span class="hint">${o.reason}</span>
                            </li>
                        `)}
                    </ul>
                ` : nothing}
            </div>
        </details>
    `;
}
