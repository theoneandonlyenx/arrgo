import {
    SETTINGS_PATHS,
    type Batch,
    type BatchState,
    type DownloadClientRecord,
    type LiveSourceRequest,
    type NotificationRecord,
    type Preview,
    type RootPathMapping,
    type SecretHint,
    type Selection,
    type Snapshot,
    type SourceApp,
    type UndoReport,
} from '../../../types/migration';

export interface SourceAppMeta {
    id: SourceApp;
    label: string;
    placeholderUrl: string;
    authKind: 'apiKey' | 'credentials';
    archiveHint: string;
}

export const SOURCE_APPS: readonly SourceAppMeta[] = [
    {
        id: 'radarr',
        label: 'Radarr',
        placeholderUrl: 'http://localhost:7878',
        authKind: 'apiKey',
        archiveHint: 'Upload a Radarr v5 backup .zip containing radarr.db. config.xml is ignored.',
    },
    {
        id: 'sonarr',
        label: 'Sonarr',
        placeholderUrl: 'http://localhost:8989',
        authKind: 'apiKey',
        archiveHint: 'Upload a Sonarr v4 backup .zip containing sonarr.db. config.xml is ignored.',
    },
    {
        id: 'prowlarr',
        label: 'Prowlarr',
        placeholderUrl: 'http://localhost:9696',
        authKind: 'apiKey',
        archiveHint: 'Upload a Prowlarr backup .zip containing prowlarr.db. config.xml is ignored.',
    },
    {
        id: 'bazarr',
        label: 'Bazarr',
        placeholderUrl: 'http://localhost:6767',
        authKind: 'apiKey',
        archiveHint: 'Upload a Bazarr backup .zip containing bazarr.db (and optional config.yaml).',
    },
    {
        id: 'qbittorrent',
        label: 'qBittorrent',
        placeholderUrl: 'http://localhost:8080',
        authKind: 'credentials',
        archiveHint: 'Upload a .zip containing qBittorrent.conf. Saved password hashes are ignored.',
    },
];

export const OMITTED_BY_DESIGN: readonly { category: string; label: string; reason: string }[] = [
    {
        category: 'tags',
        label: 'Tags',
        reason: 'ArrGo does not use *arr tag groups; titles and policies are managed directly.',
    },
    {
        category: 'delay_profiles',
        label: 'Delay profiles',
        reason: 'Release delay windows are not migrated; configure availability delay in Quality settings.',
    },
    {
        category: 'release_profiles',
        label: 'Release word rules',
        reason: 'Legacy must-contain / must-not-contain release profiles are replaced by custom formats.',
    },
    {
        category: 'history',
        label: 'History',
        reason: 'Historical grab/download events from other apps are not imported into ArrGo activity logs.',
    },
];

const APP_LABELS: Record<string, string> = {
    radarr: 'Radarr',
    sonarr: 'Sonarr',
    prowlarr: 'Prowlarr',
    bazarr: 'Bazarr',
    qbittorrent: 'qBittorrent',
};

const CATEGORY_LABELS: Record<string, string> = {
    custom_format: 'Custom formats',
    customFormats: 'Custom formats',
    quality_profile: 'Quality profiles',
    qualityProfiles: 'Quality profiles',
    root_folder: 'Root folders',
    rootFolders: 'Root folders',
    naming: 'Naming formats',
    exclusion: 'Exclusions',
    exclusions: 'Exclusions',
    import_list: 'Import lists',
    importLists: 'Import lists',
    indexer: 'Indexers',
    indexers: 'Indexers',
    download_client: 'Download client',
    downloadClients: 'Download client',
    remote_path_mapping: 'Remote path mappings',
    remotePathMappings: 'Remote path mappings',
    notification: 'Notifications',
    notifications: 'Notifications',
    subtitle_profile: 'Subtitle profiles',
    subtitleProfiles: 'Subtitle profiles',
    subtitle_assignment: 'Subtitle assignments',
    subtitleAssignments: 'Subtitle assignments',
    movie: 'Movies',
    movies: 'Movies',
    show: 'Shows',
    shows: 'Shows',
    blocklist: 'Blocklist',
};

export function sourceAppMeta(app: SourceApp): SourceAppMeta {
    return SOURCE_APPS.find(a => a.id === app) ?? SOURCE_APPS[0];
}

export function sourceAppLabel(app: string): string {
    return APP_LABELS[app.toLowerCase()] ?? app;
}

export function formatMergedSources(mergedFrom: string[]): string {
    const labels: string[] = [];
    const seen = new Set<string>();
    for (const raw of mergedFrom) {
        const colon = raw.indexOf(':');
        const candidate = colon > 0 && APP_LABELS[raw.slice(0, colon).toLowerCase()]
            ? APP_LABELS[raw.slice(0, colon).toLowerCase()]
            : sourceAppLabel(raw);
        if (!seen.has(candidate)) {
            seen.add(candidate);
            labels.push(candidate);
        }
    }
    return labels.length > 0 ? labels.join(', ') : mergedFrom.join(', ');
}

export function categoryLabel(key: string): string {
    return CATEGORY_LABELS[key] ?? key.replace(/_/g, ' ');
}

export function normalizeSnapshot(s: Snapshot): Snapshot {
    const summary = s.summary ?? ({} as Snapshot['summary']);
    return {
        ...s,
        summary: {
            movies: summary.movies ?? 0,
            movieFiles: summary.movieFiles ?? 0,
            shows: summary.shows ?? 0,
            episodes: summary.episodes ?? 0,
            episodeFiles: summary.episodeFiles ?? 0,
            customFormats: summary.customFormats ?? 0,
            qualityProfiles: summary.qualityProfiles ?? 0,
            rootFolders: summary.rootFolders ?? 0,
            hasNaming: Boolean(summary.hasNaming),
            exclusions: summary.exclusions ?? 0,
            blocklist: summary.blocklist ?? 0,
            importLists: summary.importLists ?? 0,
            indexers: summary.indexers ?? 0,
            downloadClients: summary.downloadClients ?? 0,
            remotePathMappings: summary.remotePathMappings ?? 0,
            notifications: summary.notifications ?? 0,
            subtitleProfiles: summary.subtitleProfiles ?? 0,
            subtitleAssignments: summary.subtitleAssignments ?? 0,
            subtitleProviderHints: summary.subtitleProviderHints ?? 0,
            warningCount: summary.warningCount ?? 0,
            omittedCount: summary.omittedCount ?? 0,
            needsSecretsCount: summary.needsSecretsCount ?? 0,
            warnings: summary.warnings ?? [],
            omittedItems: summary.omittedItems ?? [],
            needsSecrets: summary.needsSecrets ?? [],
        },
    };
}

export function normalizePreview(p: Preview): Preview {
    return {
        snapshotIds: p.snapshotIds ?? [],
        rootMappings: p.rootMappings ?? [],
        customFormats: p.customFormats ?? [],
        qualityProfiles: p.qualityProfiles ?? [],
        rootFolders: p.rootFolders ?? [],
        naming: {
            available: Boolean(p.naming?.available),
            config: p.naming?.config,
            warnings: p.naming?.warnings ?? [],
            status: p.naming?.status ?? 'skipped',
        },
        exclusions: p.exclusions ?? [],
        blocklist: p.blocklist ?? [],
        importLists: p.importLists ?? [],
        indexers: p.indexers ?? [],
        skippedIndexers: p.skippedIndexers ?? [],
        downloadClients: {
            hasExistingClient: Boolean(p.downloadClients?.hasExistingClient),
            existingClientType: p.downloadClients?.existingClientType,
            existingClientHost: p.downloadClients?.existingClientHost,
            candidates: p.downloadClients?.candidates ?? [],
            skipped: p.downloadClients?.skipped ?? [],
        },
        remotePathMappings: p.remotePathMappings ?? [],
        notifications: p.notifications ?? [],
        skippedNotifications: p.skippedNotifications ?? [],
        subtitleProfiles: p.subtitleProfiles ?? [],
        subtitleProviders: p.subtitleProviders ?? [],
        movies: p.movies ?? [],
        shows: p.shows ?? [],
        warnings: p.warnings ?? [],
        omittedItems: p.omittedItems ?? [],
        needsSecrets: p.needsSecrets ?? [],
    };
}

export function normalizeBatch(b: Batch): Batch {
    const summary = b.summary ?? ({} as Batch['summary']);
    return {
        ...b,
        snapshotIds: b.snapshotIds ?? [],
        items: b.items ?? [],
        summary: {
            totalCreated: summary.totalCreated ?? 0,
            totalUpdated: summary.totalUpdated ?? 0,
            totalExisting: summary.totalExisting ?? 0,
            totalSkipped: summary.totalSkipped ?? 0,
            totalFailed: summary.totalFailed ?? 0,
            pendingTitles: summary.pendingTitles ?? 0,
            completedTitles: summary.completedTitles ?? 0,
            byCategory: summary.byCategory ?? {},
            secretsChecklist: summary.secretsChecklist ?? [],
            warnings: summary.warnings ?? [],
        },
    };
}

export function normalizeUndoReport(r: UndoReport): UndoReport {
    return {
        ...r,
        totalRemoved: r.totalRemoved ?? 0,
        totalRestored: r.totalRestored ?? 0,
        totalKeptModified: r.totalKeptModified ?? 0,
        totalKeptProtected: r.totalKeptProtected ?? 0,
        totalKeptInUse: r.totalKeptInUse ?? 0,
        totalAlreadyGone: r.totalAlreadyGone ?? 0,
        byEntity: r.byEntity ?? {},
    };
}

export function clientKey(client: DownloadClientRecord, index: number): string {
    return client.key || `${client.clientType}:${client.host || client.name}:${index}`;
}

export function buildInitialSelection(
    preview: Preview,
    rootMappings: RootPathMapping[],
    previous?: Selection | null,
): Selection {
    const candidates = preview.downloadClients.candidates;
    const hasExisting = preview.downloadClients.hasExistingClient;

    let selectedDownloadClientKey = '';
    let overwriteExistingClient = false;

    if (previous) {
        overwriteExistingClient = hasExisting ? Boolean(previous.overwriteExistingClient) : false;
        const stillExists = candidates.some((c, i) => clientKey(c, i) === previous.selectedDownloadClientKey);
        if (stillExists && (!hasExisting || overwriteExistingClient)) {
            selectedDownloadClientKey = previous.selectedDownloadClientKey ?? '';
        }
    } else if (!hasExisting && candidates.length > 0) {
        selectedDownloadClientKey = clientKey(candidates[0], 0);
    }

    const cleaned = cleanRootMappings(rootMappings);
    return {
        snapshotIds: [...preview.snapshotIds],
        ...(cleaned.length > 0 ? { rootMappings: cleaned } : {}),
        includeCustomFormats: previous ? previous.includeCustomFormats : preview.customFormats.length > 0,
        includeQualityProfiles: previous ? previous.includeQualityProfiles : preview.qualityProfiles.length > 0,
        includeRootFolders: previous ? previous.includeRootFolders : preview.rootFolders.length > 0,
        includeNaming: previous ? previous.includeNaming && preview.naming.available : preview.naming.available,
        includeExclusions: previous ? previous.includeExclusions : preview.exclusions.length > 0,
        includeBlocklist: previous ? previous.includeBlocklist : preview.blocklist.length > 0,
        includeImportLists: previous ? previous.includeImportLists : preview.importLists.length > 0,
        includeIndexers: previous ? previous.includeIndexers : preview.indexers.length > 0,
        includeRemotePathMappings: previous ? previous.includeRemotePathMappings : preview.remotePathMappings.length > 0,
        includeNotifications: previous ? previous.includeNotifications : preview.notifications.length > 0,
        includeSubtitleProfiles: previous ? previous.includeSubtitleProfiles : preview.subtitleProfiles.length > 0,
        includeMovies: previous ? previous.includeMovies : preview.movies.length > 0,
        includeShows: previous ? previous.includeShows : preview.shows.length > 0,
        ...(selectedDownloadClientKey ? { selectedDownloadClientKey } : {}),
        ...(overwriteExistingClient ? { overwriteExistingClient } : {}),
    };
}

export function cleanRootMappings(mappings: RootPathMapping[]): RootPathMapping[] {
    return mappings
        .map(m => ({ oldRoot: m.oldRoot.trim(), newRoot: m.newRoot.trim() }))
        .filter(m => m.oldRoot.length > 0 && m.newRoot.length > 0);
}

export function hasAnySelection(sel: Selection): boolean {
    return Boolean(
        sel.includeCustomFormats
        || sel.includeQualityProfiles
        || sel.includeRootFolders
        || sel.includeNaming
        || sel.includeExclusions
        || sel.includeBlocklist
        || sel.includeImportLists
        || sel.includeIndexers
        || sel.includeRemotePathMappings
        || sel.includeNotifications
        || sel.includeSubtitleProfiles
        || sel.includeMovies
        || sel.includeShows
        || sel.selectedDownloadClientKey,
    );
}

export function validateLiveForm(form: {
    sourceApp: SourceApp;
    url: string;
    apiKey: string;
    username: string;
    password: string;
}): { request: LiveSourceRequest } | { error: string } {
    const url = form.url.trim();
    if (!url) return { error: 'Enter the application URL.' };
    try {
        const parsed = new URL(url);
        if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
            return { error: 'URL must start with http:// or https://.' };
        }
    } catch {
        return { error: 'URL must start with http:// or https://.' };
    }

    if (form.sourceApp === 'qbittorrent') {
        const req: LiveSourceRequest = { sourceApp: form.sourceApp, url };
        const username = form.username.trim();
        if (username) req.username = username;
        if (form.password) req.password = form.password;
        return { request: req };
    }

    const apiKey = form.apiKey.trim();
    if (!apiKey) return { error: `Enter the ${sourceAppLabel(form.sourceApp)} API key.` };
    return { request: { sourceApp: form.sourceApp, url, apiKey } };
}

export function formatWhen(iso?: string): string {
    if (!iso) return '';
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return iso;
    return d.toLocaleString();
}

export function snapshotCountParts(s: Snapshot): string[] {
    const m = s.summary;
    const parts: string[] = [];
    if (m.movies) parts.push(`${m.movies} ${m.movies === 1 ? 'movie' : 'movies'}`);
    if (m.shows) parts.push(`${m.shows} ${m.shows === 1 ? 'show' : 'shows'}`);
    if (m.qualityProfiles) parts.push(`${m.qualityProfiles} ${m.qualityProfiles === 1 ? 'profile' : 'profiles'}`);
    if (m.customFormats) parts.push(`${m.customFormats} ${m.customFormats === 1 ? 'format' : 'formats'}`);
    if (m.rootFolders) parts.push(`${m.rootFolders} ${m.rootFolders === 1 ? 'root' : 'roots'}`);
    if (m.indexers) parts.push(`${m.indexers} ${m.indexers === 1 ? 'indexer' : 'indexers'}`);
    if (m.downloadClients) parts.push(`${m.downloadClients} ${m.downloadClients === 1 ? 'client' : 'clients'}`);
    if (m.notifications) parts.push(`${m.notifications} ${m.notifications === 1 ? 'notification' : 'notifications'}`);
    if (m.importLists) parts.push(`${m.importLists} ${m.importLists === 1 ? 'list' : 'lists'}`);
    if (m.subtitleProfiles) parts.push(`${m.subtitleProfiles} subtitle ${m.subtitleProfiles === 1 ? 'profile' : 'profiles'}`);
    if (m.exclusions) parts.push(`${m.exclusions} ${m.exclusions === 1 ? 'exclusion' : 'exclusions'}`);
    if (m.blocklist) parts.push(`${m.blocklist} blocklisted`);
    if (m.hasNaming) parts.push('naming');
    return parts;
}

const NOTIFICATION_EVENT_LABELS: ReadonlyArray<[keyof NotificationRecord, string]> = [
    ['onGrab', 'Grab'],
    ['onImport', 'Import'],
    ['onUpgrade', 'Upgrade'],
    ['onRename', 'Rename'],
    ['onMovieAdded', 'Added'],
    ['onMovieDelete', 'Delete'],
    ['onMovieFileDelete', 'File delete'],
    ['onMovieFileDeleteForUpgrade', 'Upgrade delete'],
    ['onDownloadFailure', 'Failure'],
    ['onManualInteractionRequired', 'Manual'],
    ['onHealthIssue', 'Health'],
    ['onApplicationUpdate', 'Update'],
];

export function notificationEvents(n: NotificationRecord): string[] {
    return NOTIFICATION_EVENT_LABELS.filter(([key]) => Boolean(n[key])).map(([, label]) => label);
}

export function settingsPathForSecret(hint: SecretHint): string {
    if (hint.settingsPath) return hint.settingsPath;
    const cat = hint.category.toLowerCase();
    if (cat.includes('indexer')) return SETTINGS_PATHS.indexers;
    if (cat.includes('download') || cat.includes('client') || cat.includes('connection')) return SETTINGS_PATHS.connections;
    if (cat.includes('notification')) return SETTINGS_PATHS.notifications;
    if (cat.includes('list')) return SETTINGS_PATHS.lists;
    if (cat.includes('subtitle')) return SETTINGS_PATHS.subtitles;
    return '#settings';
}

export function settingsLinkLabel(path: string): string {
    switch (path) {
        case SETTINGS_PATHS.indexers: return 'Open Indexers';
        case SETTINGS_PATHS.connections: return 'Open Connections';
        case SETTINGS_PATHS.notifications: return 'Open Notifications';
        case SETTINGS_PATHS.lists: return 'Open Lists';
        case SETTINGS_PATHS.subtitles: return 'Open Subtitles';
        default: return 'Open Settings';
    }
}

export function collectSecretsChecklist(batches: Batch[], activeBatch: Batch | null): SecretHint[] {
    const source: Batch[] = [];
    if (activeBatch && activeBatch.state !== 'undone') source.push(activeBatch);
    for (const b of batches) {
        if (b.state === 'undone') continue;
        if (activeBatch && b.id === activeBatch.id) continue;
        source.push(b);
    }
    const seen = new Set<string>();
    const out: SecretHint[] = [];
    for (const b of source) {
        for (const hint of b.summary.secretsChecklist ?? []) {
            const path = settingsPathForSecret(hint);
            const dedupKey = `${hint.category}|${hint.name}|${path}`;
            if (seen.has(dedupKey)) continue;
            seen.add(dedupKey);
            out.push({ ...hint, settingsPath: path, fields: hint.fields ?? [] });
        }
    }
    return out;
}

export function isBatchActive(state: BatchState): boolean {
    return state === 'pending' || state === 'applying';
}

export function canUndoBatch(batch: Batch): boolean {
    return batch.canUndo && !isBatchActive(batch.state) && batch.state !== 'undone';
}

export function batchStateLabel(state: BatchState): string {
    switch (state) {
        case 'pending': return 'Queued';
        case 'applying': return 'Importing';
        case 'completed': return 'Completed';
        case 'completed_with_errors': return 'Completed with errors';
        case 'failed': return 'Failed';
        case 'undone': return 'Undone';
        default: return state;
    }
}

export function statusPillTone(status: string): 'ok' | 'signal' | 'mute' | '' {
    switch (status) {
        case 'new':
        case 'completed':
        case 'imported':
            return 'ok';
        case 'conflict':
        case 'failed':
        case 'completed_with_errors':
            return 'signal';
        case 'skipped':
        case 'existing':
        case 'undone':
            return 'mute';
        default:
            return '';
    }
}
