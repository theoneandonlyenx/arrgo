import { LitElement, html, nothing, type PropertyValues } from 'lit';
import { customElement, property, query, state } from 'lit/decorators.js';
import type {
    Batch,
    MigrationAPI,
    Preview,
    RootPathMapping,
    Selection,
    Snapshot,
    SourceApp,
    SourceMode,
    UndoReport,
} from '../../types/migration';
import { base } from '../../ds/base';
import '../../ds/icon';
import '../../ds/sheet';
import '../../ds/state';
import type { DsSheet } from '../../ds/sheet';
import { errorText, settingsStyles, type Feedback } from './shared';
import {
    SOURCE_APPS,
    buildInitialSelection,
    cleanRootMappings,
    clientKey,
    collectSecretsChecklist,
    formatWhen,
    hasAnySelection,
    isBatchActive,
    normalizeBatch,
    normalizePreview,
    normalizeSnapshot,
    normalizeUndoReport,
    snapshotCountParts,
    sourceAppLabel,
    sourceAppMeta,
    validateLiveForm,
} from './migration/model';
import { renderReviewContent, type ReviewCallbacks } from './migration/review';
import {
    renderActiveBatch,
    renderBatchHistory,
    renderSecretsChecklist,
    renderUndoReport,
    type ProgressCallbacks,
} from './migration/progress';
import { migrationStyles } from './migration/styles';

export type MigrationStep = 'sources' | 'review' | 'progress';

@customElement('settings-migration')
export class SettingsMigration extends LitElement {
    @property({ attribute: false }) api?: MigrationAPI;
    @property({ type: Number }) pollIntervalMs = 2000;

    @state() private step: MigrationStep = 'sources';

    // Step 1: sources & snapshots
    @state() private sourceApp: SourceApp = 'radarr';
    @state() private sourceMode: SourceMode = 'api';
    @state() private liveUrl = '';
    @state() private liveApiKey = '';
    @state() private liveUsername = '';
    @state() private livePassword = '';
    @state() private archiveFile: File | null = null;
    @state() private captureBusy = false;
    @state() private captureError = '';

    @state() private snapshots: Snapshot[] = [];
    @state() private loadingSnapshots = false;
    @state() private snapshotsError = '';
    @state() private selectedSnapshotIds = new Set<number>();
    @state() private deleteTarget: Snapshot | null = null;
    @state() private deleteBusy = false;
    @state() private deleteError = '';

    // Step 2: review & choose
    @state() private preview: Preview | null = null;
    @state() private loadingPreview = false;
    @state() private recheckingPaths = false;
    @state() private previewError = '';
    @state() private rootMappings: RootPathMapping[] = [];
    @state() private selection: Selection | null = null;
    @state() private expandedLists = new Set<string>();
    @state() private applyBusy = false;
    @state() private applyError = '';

    // Step 3: progress, checklist, history & undo
    @state() private batches: Batch[] = [];
    @state() private loadingBatches = false;
    @state() private batchesError = '';
    @state() private activeBatch: Batch | null = null;
    @state() private undoTarget: Batch | null = null;
    @state() private undoBusy = false;
    @state() private undoError = '';
    @state() private undoReport: UndoReport | null = null;

    @state() private notice: Feedback | null = null;

    @query('ds-sheet.delete-snapshot') private deleteSheet!: DsSheet;
    @query('ds-sheet.undo-confirm') private undoSheet!: DsSheet;

    private loadedForApi?: MigrationAPI;
    private pollTimer?: ReturnType<typeof setTimeout>;
    private previewSeq = 0;
    private pollSeq = 0;

    connectedCallback() {
        super.connectedCallback();
        if (this.api && this.loadedForApi !== this.api) {
            this.loadedForApi = this.api;
            void this.loadInitial();
        }
    }

    protected updated(changed: PropertyValues) {
        if (changed.has('api') && this.api && this.isConnected && this.loadedForApi !== this.api) {
            this.loadedForApi = this.api;
            void this.loadInitial();
        }
    }

    disconnectedCallback() {
        super.disconnectedCallback();
        clearTimeout(this.pollTimer);
        this.previewSeq++;
        this.pollSeq++;
    }

    async loadInitial() {
        await Promise.all([this.loadSnapshots(), this.loadBatches()]);
    }

    async loadSnapshots() {
        const api = this.api;
        if (!api) return;
        this.loadingSnapshots = true;
        this.snapshotsError = '';
        try {
            const list = (await api.listSnapshots()) ?? [];
            this.snapshots = list.map(normalizeSnapshot);
            const validIds = new Set(this.snapshots.map(s => s.id));
            const kept = new Set([...this.selectedSnapshotIds].filter(id => validIds.has(id)));
            if (kept.size === 0 && this.snapshots.length > 0) {
                this.snapshots.forEach(s => kept.add(s.id));
            }
            this.selectedSnapshotIds = kept;
        } catch (err) {
            this.snapshotsError = errorText(err, 'Could not load stored snapshots.');
        } finally {
            this.loadingSnapshots = false;
        }
    }

    async loadBatches() {
        const api = this.api;
        if (!api) return;
        this.loadingBatches = true;
        this.batchesError = '';
        try {
            const list = (await api.listBatches()) ?? [];
            this.batches = list.map(normalizeBatch);
            if (!this.activeBatch && this.batches.length > 0) {
                const running = this.batches.find(b => isBatchActive(b.state));
                if (running) {
                    this.activeBatch = running;
                    this.schedulePoll(running.id);
                }
            } else if (this.activeBatch) {
                const updated = this.batches.find(b => b.id === this.activeBatch?.id);
                if (updated) {
                    this.activeBatch = { ...updated, items: this.activeBatch.items?.length ? this.activeBatch.items : updated.items };
                }
            }
        } catch (err) {
            this.batchesError = errorText(err, 'Could not load import history.');
        } finally {
            this.loadingBatches = false;
        }
    }

    private selectApp(app: SourceApp) {
        if (this.sourceApp === app) return;
        this.sourceApp = app;
        this.captureError = '';
    }

    private selectMode(mode: SourceMode) {
        if (this.sourceMode === mode) return;
        this.sourceMode = mode;
        this.captureError = '';
    }

    async captureLive(e?: Event) {
        e?.preventDefault();
        const api = this.api;
        if (!api || this.captureBusy) return;
        const checked = validateLiveForm({
            sourceApp: this.sourceApp,
            url: this.liveUrl,
            apiKey: this.liveApiKey,
            username: this.liveUsername,
            password: this.livePassword,
        });
        if ('error' in checked) {
            this.captureError = checked.error;
            return;
        }
        this.captureBusy = true;
        this.captureError = '';
        this.notice = null;
        try {
            const snap = normalizeSnapshot(await api.captureLiveSnapshot(checked.request));
            // Discard ephemeral credentials immediately after capture.
            this.liveApiKey = '';
            this.liveUsername = '';
            this.livePassword = '';
            this.snapshots = [snap, ...this.snapshots.filter(s => s.id !== snap.id)];
            const next = new Set(this.selectedSnapshotIds);
            next.add(snap.id);
            this.selectedSnapshotIds = next;
            this.notice = { tone: 'ok', text: `Captured read-only snapshot from ${sourceAppLabel(snap.sourceApp)} (${snap.sourceLabel}).` };
        } catch (err) {
            this.captureError = errorText(err, `Could not read from ${sourceAppLabel(this.sourceApp)}.`);
        } finally {
            this.captureBusy = false;
        }
    }

    async uploadArchive(e?: Event) {
        e?.preventDefault();
        const api = this.api;
        if (!api || this.captureBusy) return;
        if (!this.archiveFile) {
            this.captureError = 'Choose a backup .zip file to upload.';
            return;
        }
        this.captureBusy = true;
        this.captureError = '';
        this.notice = null;
        try {
            const snap = normalizeSnapshot(await api.uploadArchiveSnapshot(this.sourceApp, this.archiveFile));
            this.archiveFile = null;
            const fileInput = this.shadowRoot?.querySelector<HTMLInputElement>('input[name="archiveFile"]');
            if (fileInput) fileInput.value = '';
            this.snapshots = [snap, ...this.snapshots.filter(s => s.id !== snap.id)];
            const next = new Set(this.selectedSnapshotIds);
            next.add(snap.id);
            this.selectedSnapshotIds = next;
            this.notice = { tone: 'ok', text: `Uploaded ${sourceAppLabel(snap.sourceApp)} backup snapshot (${snap.sourceLabel}).` };
        } catch (err) {
            this.captureError = errorText(err, 'Could not read that backup archive.');
        } finally {
            this.captureBusy = false;
        }
    }

    private toggleSnapshot(id: number, checked: boolean) {
        const next = new Set(this.selectedSnapshotIds);
        if (checked) next.add(id); else next.delete(id);
        this.selectedSnapshotIds = next;
    }

    private toggleAllSnapshots() {
        if (this.selectedSnapshotIds.size === this.snapshots.length) {
            this.selectedSnapshotIds = new Set();
        } else {
            this.selectedSnapshotIds = new Set(this.snapshots.map(s => s.id));
        }
    }

    private async askDeleteSnapshot(snap: Snapshot) {
        this.deleteTarget = snap;
        this.deleteError = '';
        await this.updateComplete;
        this.deleteSheet.show();
    }

    async confirmDeleteSnapshot() {
        const api = this.api;
        const target = this.deleteTarget;
        if (!api || !target || this.deleteBusy) return;
        this.deleteBusy = true;
        this.deleteError = '';
        try {
            await api.deleteSnapshot(target.id);
            this.snapshots = this.snapshots.filter(s => s.id !== target.id);
            const next = new Set(this.selectedSnapshotIds);
            next.delete(target.id);
            this.selectedSnapshotIds = next;
            this.notice = { tone: 'ok', text: `Deleted ${sourceAppLabel(target.sourceApp)} snapshot.` };
            this.deleteSheet.close();
            this.deleteTarget = null;
        } catch (err) {
            this.deleteError = errorText(err, 'Could not delete snapshot.');
        } finally {
            this.deleteBusy = false;
        }
    }

    async openReview() {
        const ids = [...this.selectedSnapshotIds];
        if (ids.length === 0) return;
        this.step = 'review';
        this.applyError = '';
        this.notice = null;
        this.expandedLists = new Set();
        await this.fetchPreview(ids, false);
    }

    private async fetchPreview(ids: number[], preserveSelection: boolean) {
        const api = this.api;
        if (!api) return;
        const seq = ++this.previewSeq;
        if (preserveSelection) this.recheckingPaths = true;
        else this.loadingPreview = true;
        this.previewError = '';
        const cleaned = cleanRootMappings(this.rootMappings);
        try {
            const raw = await api.preview(ids, cleaned.length > 0 ? cleaned : undefined);
            if (seq !== this.previewSeq) return;
            const normalized = normalizePreview(raw);
            this.preview = normalized;
            if (!preserveSelection && normalized.rootMappings && normalized.rootMappings.length > 0 && this.rootMappings.length === 0) {
                this.rootMappings = normalized.rootMappings.map(m => ({ ...m }));
            }
            this.selection = buildInitialSelection(normalized, this.rootMappings, preserveSelection ? this.selection : null);
        } catch (err) {
            if (seq !== this.previewSeq) return;
            this.previewError = errorText(err, 'Could not build migration preview.');
        } finally {
            if (seq === this.previewSeq) {
                this.loadingPreview = false;
                this.recheckingPaths = false;
            }
        }
    }

    private readonly reviewCallbacks: ReviewCallbacks = {
        onToggle: (field, checked) => {
            if (!this.selection) return;
            this.selection = { ...this.selection, [field]: checked };
        },
        onSelectDownloadClient: (key) => {
            if (!this.selection) return;
            this.selection = { ...this.selection, selectedDownloadClientKey: key || undefined };
        },
        onToggleOverwriteClient: (checked) => {
            if (!this.selection || !this.preview) return;
            const candidates = this.preview.downloadClients.candidates;
            let nextKey = this.selection.selectedDownloadClientKey;
            if (checked && !nextKey && candidates.length > 0) {
                nextKey = clientKey(candidates[0], 0);
            } else if (!checked && this.preview.downloadClients.hasExistingClient) {
                nextKey = undefined;
            }
            this.selection = {
                ...this.selection,
                overwriteExistingClient: checked,
                selectedDownloadClientKey: nextKey,
            };
        },
        onUpdateMapping: (index, patch) => {
            this.rootMappings = this.rootMappings.map((m, i) => (i === index ? { ...m, ...patch } : m));
        },
        onAddMapping: (oldRoot?: string) => {
            if (oldRoot && this.rootMappings.some(m => m.oldRoot.trim() === oldRoot.trim())) return;
            this.rootMappings = [...this.rootMappings, { oldRoot: oldRoot ?? '', newRoot: '' }];
        },
        onRemoveMapping: (index) => {
            this.rootMappings = this.rootMappings.filter((_, i) => i !== index);
        },
        onRecheckPaths: () => {
            const ids = this.preview?.snapshotIds.length ? this.preview.snapshotIds : [...this.selectedSnapshotIds];
            if (ids.length > 0) void this.fetchPreview(ids, true);
        },
        onExpandList: (listKey) => {
            const next = new Set(this.expandedLists);
            next.add(listKey);
            this.expandedLists = next;
        },
    };

    async applyImport() {
        const api = this.api;
        if (!api || !this.selection || this.applyBusy) return;
        const cleaned = cleanRootMappings(this.rootMappings);
        const payload: Selection = {
            ...this.selection,
            ...(cleaned.length > 0 ? { rootMappings: cleaned } : { rootMappings: undefined }),
        };
        if (!hasAnySelection(payload)) {
            this.applyError = 'Choose at least one category or download client to import.';
            return;
        }
        this.applyBusy = true;
        this.applyError = '';
        this.notice = null;
        try {
            const batch = normalizeBatch(await api.apply(payload));
            this.activeBatch = batch;
            this.undoReport = null;
            this.batches = [batch, ...this.batches.filter(b => b.id !== batch.id)];
            this.step = 'progress';
            if (isBatchActive(batch.state)) {
                this.schedulePoll(batch.id);
            } else {
                this.notice = { tone: 'ok', text: `Import #${batch.id} finished.` };
            }
        } catch (err) {
            this.applyError = errorText(err, 'Could not start the import.');
        } finally {
            this.applyBusy = false;
        }
    }

    private schedulePoll(batchId: number) {
        clearTimeout(this.pollTimer);
        if (!this.isConnected || !this.api) return;
        const seq = ++this.pollSeq;
        this.pollTimer = setTimeout(() => {
            void this.pollBatch(batchId, seq);
        }, this.pollIntervalMs);
    }

    private async pollBatch(batchId: number, seq: number) {
        const api = this.api;
        if (!api || !this.isConnected || seq !== this.pollSeq) return;
        try {
            const latest = normalizeBatch(await api.getBatch(batchId));
            if (seq !== this.pollSeq || !this.isConnected) return;
            this.activeBatch = latest;
            this.batches = [latest, ...this.batches.filter(b => b.id !== latest.id)]
                .sort((a, b) => b.id - a.id);
            if (isBatchActive(latest.state)) {
                this.schedulePoll(batchId);
            }
        } catch {
            if (seq === this.pollSeq && this.isConnected && this.activeBatch && isBatchActive(this.activeBatch.state)) {
                this.schedulePoll(batchId);
            }
        }
    }

    private readonly progressCallbacks: ProgressCallbacks = {
        onSelectBatch: (batchId) => {
            void this.viewBatch(batchId);
        },
        onRequestUndo: (batch) => {
            void this.askUndo(batch);
        },
        onRefreshBatches: () => {
            void this.loadBatches();
        },
    };

    async viewBatch(batchId: number) {
        const api = this.api;
        if (!api) return;
        try {
            const detail = normalizeBatch(await api.getBatch(batchId));
            this.activeBatch = detail;
            this.batches = this.batches.map(b => (b.id === detail.id ? detail : b));
            if (isBatchActive(detail.state)) this.schedulePoll(detail.id);
        } catch (err) {
            this.notice = { tone: 'fail', text: errorText(err, `Could not load import #${batchId}.`) };
        }
    }

    private async askUndo(batch: Batch) {
        this.undoTarget = batch;
        this.undoError = '';
        await this.updateComplete;
        this.undoSheet.show();
    }

    async confirmUndo() {
        const api = this.api;
        const target = this.undoTarget;
        if (!api || !target || this.undoBusy) return;
        this.undoBusy = true;
        this.undoError = '';
        try {
            const report = normalizeUndoReport(await api.undoBatch(target.id));
            this.undoReport = report;
            const markUndone = (b: Batch): Batch => (
                b.id === target.id
                    ? { ...b, state: 'undone', canUndo: false, undoneAt: report.undoneAt }
                    : b
            );
            this.batches = this.batches.map(markUndone);
            if (this.activeBatch?.id === target.id) {
                this.activeBatch = markUndone(this.activeBatch);
            }
            this.undoSheet.close();
            this.undoTarget = null;
            this.notice = { tone: 'ok', text: `Undo finished for import #${report.batchId}.` };
        } catch (err) {
            this.undoError = errorText(err, 'Could not undo this import.');
        } finally {
            this.undoBusy = false;
        }
    }

    private switchStep(next: MigrationStep) {
        if (next === this.step) return;
        if (next === 'review') {
            const currentIds = [...this.selectedSnapshotIds].sort((a, b) => a - b);
            const previewIds = [...(this.preview?.snapshotIds ?? [])].sort((a, b) => a - b);
            const sameSelection = this.preview !== null
                && currentIds.length === previewIds.length
                && currentIds.every((id, i) => id === previewIds[i]);
            if (sameSelection) {
                this.step = 'review';
            } else if (currentIds.length > 0) {
                void this.openReview();
            } else {
                this.preview = null;
                this.selection = null;
                this.step = 'review';
            }
            return;
        }
        this.step = next;
    }

    private renderAddSourceCard() {
        const meta = sourceAppMeta(this.sourceApp);
        return html`
            <section class="card" aria-label="Add migration source">
                <div class="stack">
                    <h3 class="card-title">1. Choose an app to read from</h3>
                    <div class="chips" role="group" aria-label="Source application">
                        ${SOURCE_APPS.map(app => html`
                            <button type="button" class="chip" aria-pressed=${this.sourceApp === app.id ? 'true' : 'false'}
                                @click=${() => this.selectApp(app.id)}>${app.label}</button>
                        `)}
                    </div>
                </div>

                <div class="mode-row" role="group" aria-label="Capture mode">
                    <button type="button" class="chip" aria-pressed=${this.sourceMode === 'api' ? 'true' : 'false'}
                        @click=${() => this.selectMode('api')}>Live API</button>
                    <button type="button" class="chip" aria-pressed=${this.sourceMode === 'archive' ? 'true' : 'false'}
                        @click=${() => this.selectMode('archive')}>Backup Zip</button>
                </div>

                ${this.sourceMode === 'api' ? html`
                    <p class="notice" role="note">Read-only — credentials are never saved. ArrGo reads configuration and library metadata via GET requests and discards your credentials immediately.</p>
                    <form class="form" novalidate @submit=${(e: Event) => void this.captureLive(e)}>
                        <label class="label">${meta.label} URL
                            <input class="field" name="url" type="url" inputmode="url" autocomplete="off" autocapitalize="off" spellcheck="false"
                                placeholder=${meta.placeholderUrl}
                                .value=${this.liveUrl}
                                @input=${(e: Event) => { this.liveUrl = (e.target as HTMLInputElement).value; }}>
                        </label>
                        ${meta.authKind === 'credentials' ? html`
                            <div class="pair">
                                <label class="label">Username
                                    <input class="field" name="username" type="text" autocomplete="off" autocapitalize="off"
                                        .value=${this.liveUsername}
                                        @input=${(e: Event) => { this.liveUsername = (e.target as HTMLInputElement).value; }}>
                                </label>
                                <label class="label">Password
                                    <input class="field" name="password" type="password" autocomplete="new-password"
                                        .value=${this.livePassword}
                                        @input=${(e: Event) => { this.livePassword = (e.target as HTMLInputElement).value; }}>
                                </label>
                            </div>
                        ` : html`
                            <label class="label">API key
                                <input class="field" name="apiKey" type="password" autocomplete="new-password"
                                    .value=${this.liveApiKey}
                                    @input=${(e: Event) => { this.liveApiKey = (e.target as HTMLInputElement).value; }}>
                            </label>
                        `}
                        ${this.captureError ? html`<p class="notice signal" role="alert">${this.captureError}</p>` : nothing}
                        <div>
                            <button type="submit" class="btn primary" ?disabled=${this.captureBusy}>
                                ${this.captureBusy ? `Reading ${meta.label}…` : `Read from ${meta.label}`}
                            </button>
                        </div>
                    </form>
                ` : html`
                    <p class="hint">${meta.archiveHint}</p>
                    <form class="form" novalidate @submit=${(e: Event) => void this.uploadArchive(e)}>
                        <label class="label">Backup archive (.zip)
                            <input class="field file-input" name="archiveFile" type="file" accept=".zip,application/zip"
                                @change=${(e: Event) => {
                                    this.archiveFile = (e.target as HTMLInputElement).files?.[0] ?? null;
                                    this.captureError = '';
                                }}>
                        </label>
                        ${this.captureError ? html`<p class="notice signal" role="alert">${this.captureError}</p>` : nothing}
                        <div>
                            <button type="submit" class="btn primary" ?disabled=${this.captureBusy || !this.archiveFile}>
                                ${this.captureBusy ? 'Uploading…' : 'Upload backup zip'}
                            </button>
                        </div>
                    </form>
                `}
            </section>
        `;
    }

    private renderSnapshotsSection() {
        if (this.loadingSnapshots) {
            return html`<ds-state kind="loading" heading="Loading snapshots"></ds-state>`;
        }
        if (this.snapshotsError) {
            return html`<ds-state kind="error" heading="Snapshots unavailable" message=${this.snapshotsError}>
                <button type="button" class="btn" @click=${() => void this.loadSnapshots()}>Try again</button>
            </ds-state>`;
        }
        if (this.snapshots.length === 0) {
            return html`<ds-state kind="empty" heading="No snapshots yet" message="Connect to a live *arr app or upload a backup zip above. You can capture multiple apps (Radarr, Sonarr, Prowlarr, Bazarr, qBittorrent) and combine them into one preview."></ds-state>`;
        }

        const selectedCount = this.selectedSnapshotIds.size;
        const allSelected = selectedCount === this.snapshots.length;

        return html`
            <section class="card" aria-label="Captured snapshots">
                <div class="card-head">
                    <div>
                        <h3 class="card-title">Captured snapshots</h3>
                        <p class="hint">Select one or more snapshots to combine and deduplicate into a single review.</p>
                    </div>
                    ${this.snapshots.length > 1 ? html`
                        <button type="button" class="btn sm ghost" @click=${() => this.toggleAllSnapshots()}>
                            ${allSelected ? 'Clear selection' : 'Select all'}
                        </button>
                    ` : nothing}
                </div>
                <ul class="list" aria-label="Snapshots">
                    ${this.snapshots.map(s => {
                        const counts = snapshotCountParts(s);
                        const appName = sourceAppLabel(s.sourceApp);
                        return html`
                            <li class="snap-row">
                                <span class="snap-pick">
                                    <input type="checkbox"
                                        aria-label=${`Select ${appName} snapshot ${s.sourceLabel}`}
                                        .checked=${this.selectedSnapshotIds.has(s.id)}
                                        @change=${(e: Event) => this.toggleSnapshot(s.id, (e.target as HTMLInputElement).checked)}>
                                </span>
                                <div class="snap-body">
                                    <div class="item-top">
                                        <span class="item-name">${appName}${s.sourceVersion ? ` ${s.sourceVersion}` : ''}</span>
                                        <span class="pills">
                                            <span class="pill mute">${s.sourceMode === 'api' ? 'Live API' : 'Backup Zip'}</span>
                                            ${s.summary.needsSecretsCount > 0 ? html`<span class="pill signal">${s.summary.needsSecretsCount} need secrets</span>` : nothing}
                                            ${s.summary.warningCount > 0 ? html`<span class="pill signal">${s.summary.warningCount} warning${s.summary.warningCount === 1 ? '' : 's'}</span>` : nothing}
                                        </span>
                                    </div>
                                    <span class="meta">${s.sourceLabel}${s.createdAt ? ` · ${formatWhen(s.createdAt)}` : ''}</span>
                                    <span class="hint">${counts.length > 0 ? counts.join(' · ') : 'No importable items detected'}</span>
                                </div>
                                <div class="snap-end">
                                    <button type="button" class="btn sm danger" aria-label=${`Delete ${appName} snapshot ${s.sourceLabel}`}
                                        @click=${() => void this.askDeleteSnapshot(s)}>Delete</button>
                                </div>
                            </li>
                        `;
                    })}
                </ul>
            </section>

            <div class="sticky-bar">
                <span class="small mute">${selectedCount} snapshot${selectedCount === 1 ? '' : 's'} selected</span>
                <button type="button" class="btn primary" ?disabled=${selectedCount === 0} @click=${() => void this.openReview()}>
                    Review &amp; choose
                </button>
            </div>
        `;
    }

    private renderReviewStep() {
        if (this.loadingPreview) {
            return html`<ds-state kind="loading" heading="Building preview" message="Merging snapshots, checking disk paths, and deduplicating indexers and download clients."></ds-state>`;
        }
        if (this.previewError) {
            return html`<ds-state kind="error" heading="Preview unavailable" message=${this.previewError}>
                <button type="button" class="btn primary" @click=${() => void this.openReview()}>Try again</button>
                <button type="button" class="btn" @click=${() => { this.step = 'sources'; }}>Back to sources</button>
            </ds-state>`;
        }
        if (!this.preview || !this.selection) {
            return html`<ds-state kind="empty" heading="Select snapshots to review" message="Choose one or more snapshots in Step 1 to preview what will be imported.">
                <button type="button" class="btn primary" @click=${() => { this.step = 'sources'; }}>Go to Add sources</button>
            </ds-state>`;
        }

        const canApply = hasAnySelection(this.selection) && !this.applyBusy && !this.recheckingPaths;

        return html`
            ${renderReviewContent(
                this.preview,
                this.selection,
                this.rootMappings,
                this.recheckingPaths,
                this.expandedLists,
                this.reviewCallbacks,
            )}
            ${this.applyError ? html`<p class="notice signal" role="alert">${this.applyError}</p>` : nothing}
            <div class="sticky-bar">
                <button type="button" class="btn" @click=${() => { this.step = 'sources'; }}>Back to sources</button>
                <button type="button" class="btn primary" ?disabled=${!canApply} @click=${() => void this.applyImport()}>
                    ${this.applyBusy ? 'Starting import…' : 'Import selected'}
                </button>
            </div>
        `;
    }

    private renderProgressStep() {
        if (this.loadingBatches && this.batches.length === 0 && !this.activeBatch) {
            return html`<ds-state kind="loading" heading="Loading import history"></ds-state>`;
        }
        if (this.batchesError && this.batches.length === 0 && !this.activeBatch) {
            return html`<ds-state kind="error" heading="Import history unavailable" message=${this.batchesError}>
                <button type="button" class="btn" @click=${() => void this.loadBatches()}>Try again</button>
            </ds-state>`;
        }

        const secrets = collectSecretsChecklist(this.batches, this.activeBatch);
        const standaloneReport = this.undoReport && (!this.activeBatch || this.undoReport.batchId !== this.activeBatch.id)
            ? this.undoReport
            : null;

        return html`
            ${renderSecretsChecklist(secrets)}
            ${this.activeBatch ? renderActiveBatch(this.activeBatch, this.undoReport, this.progressCallbacks) : nothing}
            ${standaloneReport ? renderUndoReport(standaloneReport) : nothing}
            ${renderBatchHistory(this.batches, this.activeBatch?.id ?? null, this.loadingBatches, this.progressCallbacks)}
        `;
    }

    private renderSheets() {
        const snap = this.deleteTarget;
        const undo = this.undoTarget;
        return html`
            <ds-sheet class="delete-snapshot" heading="Delete snapshot?" @close=${() => { this.deleteTarget = null; this.deleteError = ''; }}>
                ${snap ? html`<p>Remove the stored ${sourceAppLabel(snap.sourceApp)} snapshot (${snap.sourceLabel})? Already-imported data in ArrGo is not affected.</p>` : nothing}
                ${this.deleteError ? html`<p class="notice signal" role="alert">${this.deleteError}</p>` : nothing}
                <div slot="actions" class="actions">
                    <button type="button" class="btn danger" ?disabled=${this.deleteBusy} @click=${() => void this.confirmDeleteSnapshot()}>
                        ${this.deleteBusy ? 'Deleting…' : 'Delete snapshot'}
                    </button>
                    <button type="button" class="btn primary" @click=${() => this.deleteSheet.close()}>Cancel</button>
                </div>
            </ds-sheet>

            <ds-sheet class="undo-confirm" heading=${undo ? `Undo import #${undo.id}?` : 'Undo import?'} @close=${() => { this.undoTarget = null; this.undoError = ''; }}>
                <p>Untouched settings and records created by this import will be removed, and untouched previous settings will be restored.</p>
                <p><strong>Your data stays safe:</strong> user-modified rows, files on disk, and verified media records are never removed. Profiles, custom formats, or root folders still referenced by surviving media are also kept.</p>
                ${this.undoError ? html`<p class="notice signal" role="alert">${this.undoError}</p>` : nothing}
                <div slot="actions" class="actions">
                    <button type="button" class="btn danger" ?disabled=${this.undoBusy} @click=${() => void this.confirmUndo()}>
                        ${this.undoBusy ? 'Undoing…' : 'Confirm undo'}
                    </button>
                    <button type="button" class="btn primary" @click=${() => this.undoSheet.close()}>Cancel</button>
                </div>
            </ds-sheet>
        `;
    }

    render() {
        if (!this.api) {
            return html`<ds-state kind="error" heading="Migration service not connected" message="Pass a MigrationAPI instance to <settings-migration> to migrate from an existing *arr setup."></ds-state>`;
        }
        const runningCount = this.batches.filter(b => isBatchActive(b.state)).length;
        return html`
            <div class="tabs steps" role="tablist" aria-label="Migration steps">
                <button type="button" class="tab" role="tab" aria-selected=${this.step === 'sources' ? 'true' : 'false'}
                    @click=${() => this.switchStep('sources')}>
                    1. Add sources <span class="count">${this.snapshots.length}</span>
                </button>
                <button type="button" class="tab" role="tab" aria-selected=${this.step === 'review' ? 'true' : 'false'}
                    @click=${() => this.switchStep('review')}>
                    2. Review &amp; choose
                </button>
                <button type="button" class="tab" role="tab" aria-selected=${this.step === 'progress' ? 'true' : 'false'}
                    @click=${() => this.switchStep('progress')}>
                    3. Progress &amp; history <span class="count">${runningCount > 0 ? `${runningCount} active` : this.batches.length}</span>
                </button>
            </div>

            ${this.notice ? html`<p class="notice ${this.notice.tone === 'fail' ? 'signal' : ''}" role=${this.notice.tone === 'fail' ? 'alert' : 'status'}>${this.notice.text}</p>` : nothing}

            <div class="panel">
                ${this.step === 'sources' ? html`${this.renderAddSourceCard()}${this.renderSnapshotsSection()}` : nothing}
                ${this.step === 'review' ? this.renderReviewStep() : nothing}
                ${this.step === 'progress' ? this.renderProgressStep() : nothing}
            </div>

            ${this.renderSheets()}
        `;
    }

    static styles = [base, settingsStyles, migrationStyles];
}

declare global {
    interface HTMLElementTagNameMap {
        'settings-migration': SettingsMigration;
    }
}
