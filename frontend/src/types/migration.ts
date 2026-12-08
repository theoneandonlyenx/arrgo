import type {
    FormatSpecification,
    NamingConfig,
    QualityProfileItem,
    SubtitleLanguage,
    SubtitleType,
} from './index';

export type SourceApp = 'radarr' | 'sonarr' | 'prowlarr' | 'bazarr' | 'qbittorrent';

export type SourceMode = 'api' | 'archive';

export type BatchState =
    | 'pending'
    | 'applying'
    | 'completed'
    | 'completed_with_errors'
    | 'failed'
    | 'undone';

export type BatchItemKind = 'movie' | 'show';

export type BatchItemState = 'pending' | 'imported' | 'existing' | 'skipped' | 'failed';

export type BatchRowAction = 'created' | 'updated';

export type EntityKind =
    | 'custom_format'
    | 'quality_profile'
    | 'root_folder'
    | 'naming'
    | 'exclusion'
    | 'import_list'
    | 'indexer'
    | 'download_client'
    | 'remote_path_mapping'
    | 'notification'
    | 'subtitle_profile'
    | 'subtitle_assignment'
    | 'movie'
    | 'show'
    | 'blocklist';

export type PreviewItemStatus = 'new' | 'existing' | 'update' | 'skipped' | 'conflict';

export const SETTINGS_PATHS = {
    indexers: '#settings/indexers',
    connections: '#settings/connections',
    notifications: '#settings/notifications',
    lists: '#settings/lists',
    subtitles: '#settings/subtitles',
} as const;

export interface LiveSourceRequest {
    sourceApp: SourceApp;
    url: string;
    apiKey?: string;
    username?: string;
    password?: string;
}

export interface Snapshot {
    id: number;
    sourceApp: SourceApp;
    sourceMode: SourceMode;
    sourceLabel: string;
    sourceVersion: string;
    payload?: SnapshotPayload;
    summary: SnapshotSummary;
    createdAt: string;
}

export interface SnapshotSummary {
    movies: number;
    movieFiles: number;
    shows: number;
    episodes: number;
    episodeFiles: number;
    customFormats: number;
    qualityProfiles: number;
    rootFolders: number;
    hasNaming: boolean;
    exclusions: number;
    blocklist: number;
    importLists: number;
    indexers: number;
    downloadClients: number;
    remotePathMappings: number;
    notifications: number;
    subtitleProfiles: number;
    subtitleAssignments: number;
    subtitleProviderHints: number;
    warningCount: number;
    omittedCount: number;
    needsSecretsCount: number;
    warnings?: Warning[];
    omittedItems?: OmittedItem[];
    needsSecrets?: SecretHint[];
}

export interface SnapshotPayload {
    sourceApp: SourceApp;
    sourceVersion?: string;
    movies?: MovieRecord[];
    shows?: ShowRecord[];
    customFormats?: CustomFormatRecord[];
    qualityProfiles?: QualityProfileRecord[];
    rootFolders?: RootFolderRecord[];
    naming?: NamingRecord;
    exclusions?: ExclusionRecord[];
    blocklist?: BlocklistRecord[];
    importLists?: ImportListRecord[];
    indexers?: IndexerRecord[];
    downloadClients?: DownloadClientRecord[];
    remotePathMappings?: RemotePathMappingRecord[];
    notifications?: NotificationRecord[];
    subtitleProfiles?: SubtitleProfileRecord[];
    subtitleAssignments?: SubtitleAssignmentRecord[];
    subtitleProviderHints?: SubtitleProviderHint[];
    warnings?: Warning[];
    omittedItems?: OmittedItem[];
    needsSecrets?: SecretHint[];
}

export interface MovieRecord {
    sourceId?: number;
    tmdbId: number;
    imdbId?: string;
    title: string;
    year?: number;
    monitored: boolean;
    minimumAvailability?: string;
    qualityProfileSourceId?: number;
    qualityProfileName?: string;
    rootFolderPath?: string;
    path?: string;
    movieFile?: MovieFileRecord;
    subtitleProfileSourceId?: number;
    subtitleProfileName?: string;
}

export interface MovieFileRecord {
    sourceId?: number;
    relativePath?: string;
    path?: string;
    sizeBytes?: number;
    qualityId?: number;
    qualityName?: string;
    sourceQualityId?: number;
    releaseGroup?: string;
    sceneName?: string;
    edition?: string;
}

export interface ShowRecord {
    sourceId?: number;
    tmdbId?: number;
    tvdbId?: number;
    imdbId?: string;
    title: string;
    year?: number;
    monitored: boolean;
    seriesType?: string;
    seasonFolder?: boolean;
    qualityProfileSourceId?: number;
    qualityProfileName?: string;
    rootFolderPath?: string;
    path?: string;
    seasons?: SeasonRecord[];
    episodes?: EpisodeRecord[];
    episodeFiles?: EpisodeFileRecord[];
    subtitleProfileSourceId?: number;
    subtitleProfileName?: string;
}

export interface SeasonRecord {
    seasonNumber: number;
    monitored: boolean;
}

export interface EpisodeRecord {
    sourceId?: number;
    seasonNumber: number;
    episodeNumber: number;
    absoluteEpisodeNumber?: number;
    title?: string;
    airDate?: string;
    monitored: boolean;
    hasFile: boolean;
    episodeFileSourceId?: number;
}

export interface EpisodeFileRecord {
    sourceId?: number;
    seasonNumber: number;
    episodeNumbers?: number[];
    relativePath?: string;
    path?: string;
    sizeBytes?: number;
    qualityId?: number;
    qualityName?: string;
    sourceQualityId?: number;
    releaseGroup?: string;
    sceneName?: string;
}

export interface CustomFormatRecord {
    sourceApp?: SourceApp;
    sourceId?: number;
    name: string;
    includeCustomFormatWhenRenaming: boolean;
    specifications: FormatSpecification[];
}

export interface QualityProfileFormatScore {
    sourceFormatId?: number;
    formatName?: string;
    score: number;
}

export interface QualityProfileRecord {
    sourceApp?: SourceApp;
    sourceId?: number;
    name: string;
    upgradeAllowed: boolean;
    cutoff: number;
    items: QualityProfileItem[];
    minFormatScore: number;
    cutoffFormatScore: number;
    formatScores?: QualityProfileFormatScore[];
    warnings?: string[];
}

export interface RootFolderRecord {
    sourceApp?: SourceApp;
    mediaType: string;
    path: string;
}

export interface NamingWarning {
    field: string;
    token?: string;
    action: 'dropped' | 'adapted' | 'fallback' | string;
    message: string;
}

export interface NamingRecord {
    sourceApp?: SourceApp;
    config: NamingConfig;
    hasMovie?: boolean;
    hasSeries?: boolean;
    renameMovies?: boolean;
    renameEpisodes?: boolean;
    originalMovieFolder?: string;
    originalMovieFile?: string;
    originalSeriesFolder?: string;
    originalSeasonFolder?: string;
    originalStandardEpisode?: string;
    originalDailyEpisode?: string;
    originalAnimeEpisode?: string;
    warnings?: NamingWarning[];
}

export interface ExclusionRecord {
    sourceApp?: SourceApp;
    mediaType: string;
    tmdbId?: number;
    tvdbId?: number;
    title: string;
    year?: number;
}

export interface BlocklistRecord {
    sourceApp?: SourceApp;
    mediaType: string;
    movieTmdbId?: number;
    showTmdbId?: number;
    showTvdbId?: number;
    seasonNumber?: number;
    episodeNumbers?: number[];
    sourceTitle: string;
    protocol?: string;
    canonicalHash?: string;
    message?: string;
    skipped?: boolean;
    skipReason?: string;
}

export interface ImportListRecord {
    sourceApp?: SourceApp;
    sourceId?: number;
    name: string;
    implementation?: string;
    kind?: string;
    source?: string;
    mediaType: string;
    enabled: boolean;
    qualityProfileSourceId?: number;
    qualityProfileName?: string;
    rootFolderPath?: string;
    monitor?: string;
    searchOnAdd: boolean;
    syncIntervalMinutes?: number;
    needsSecrets?: string[];
    skipped?: boolean;
    skipReason?: string;
}

export interface IndexerRecord {
    key?: string;
    sourceApp?: SourceApp;
    sourceId?: number;
    name: string;
    kind: string;
    implementation?: string;
    protocol?: string;
    baseUrl?: string;
    categories?: string[];
    enabled: boolean;
    mergedFrom?: string[];
    needsSecrets?: string[];
    skipped?: boolean;
    skipReason?: string;
}

export interface DownloadClientRecord {
    key?: string;
    sourceApp?: SourceApp;
    sourceId?: number;
    name: string;
    clientType: string;
    implementation?: string;
    protocol?: string;
    host?: string;
    username?: string;
    category?: string;
    savePath?: string;
    enabled: boolean;
    mergedFrom?: string[];
    needsSecrets?: string[];
    skipped?: boolean;
    skipReason?: string;
}

export interface RemotePathMappingRecord {
    sourceApp?: SourceApp;
    host: string;
    remotePath: string;
    localPath: string;
}

export interface NotificationRecord {
    key?: string;
    sourceApp?: SourceApp;
    sourceId?: number;
    name: string;
    implementation: string;
    sourceImplementation?: string;
    config?: Record<string, unknown>;
    onGrab: boolean;
    onImport: boolean;
    onUpgrade: boolean;
    onRename: boolean;
    onMovieAdded: boolean;
    onMovieDelete: boolean;
    onMovieFileDelete: boolean;
    onMovieFileDeleteForUpgrade: boolean;
    onDownloadFailure: boolean;
    onManualInteractionRequired: boolean;
    onHealthIssue: boolean;
    includeHealthWarnings: boolean;
    onApplicationUpdate: boolean;
    needsSecrets?: string[];
    skipped?: boolean;
    skipReason?: string;
}

export interface SubtitleProfileRecord {
    sourceApp?: SourceApp;
    sourceId?: number;
    name: string;
    languages: SubtitleLanguage[];
    kinds: SubtitleType[];
    hearingImpaired: boolean;
    originalAudioAware: boolean;
    allowFallback: boolean;
    cutoffLanguage?: string;
    embeddedPolicy: 'allowed' | 'required' | 'external_required' | string;
    isDefault: boolean;
}

export interface SubtitleAssignmentRecord {
    sourceApp?: SourceApp;
    mediaType: string;
    tmdbId?: number;
    tvdbId?: number;
    profileSourceId?: number;
    profileName?: string;
}

export interface SubtitleProviderHint {
    sourceApp?: SourceApp;
    name: string;
    kind: string;
    enabled: boolean;
    needsSecrets?: string[];
    note?: string;
}

export interface Warning {
    category: string;
    code: string;
    item?: string;
    message: string;
}

export interface OmittedItem {
    sourceApp?: SourceApp;
    category: string;
    count: number;
    reason: string;
}

export interface SecretHint {
    category: string;
    name: string;
    implementation?: string;
    fields: string[];
    settingsPath?: string;
}

export interface RootPathMapping {
    oldRoot: string;
    newRoot: string;
}

export interface Selection {
    snapshotIds: number[];
    rootMappings?: RootPathMapping[];
    includeCustomFormats: boolean;
    includeQualityProfiles: boolean;
    includeRootFolders: boolean;
    includeNaming: boolean;
    includeExclusions: boolean;
    includeBlocklist: boolean;
    includeImportLists: boolean;
    includeIndexers: boolean;
    includeRemotePathMappings: boolean;
    includeNotifications: boolean;
    includeSubtitleProfiles: boolean;
    includeMovies: boolean;
    includeShows: boolean;
    customFormatNames?: string[];
    qualityProfileNames?: string[];
    rootFolderPaths?: string[];
    indexerKeys?: string[];
    notificationKeys?: string[];
    importListNames?: string[];
    subtitleProfileNames?: string[];
    movieTmdbIds?: number[];
    showKeys?: string[];
    selectedDownloadClientKey?: string;
    overwriteExistingClient?: boolean;
}

export interface PreviewItem {
    key: string;
    name: string;
    detail?: string;
    sourceApps?: SourceApp[];
    mergedFrom?: string[];
    status: PreviewItemStatus;
    reason?: string;
    needsSecrets?: string[];
    pausedByPolicy?: boolean;
}

export interface PreviewRootFolder {
    mediaType: string;
    sourcePath: string;
    targetPath: string;
    exists: boolean;
    status: PreviewItemStatus;
    reason?: string;
}

export interface PreviewNaming {
    available: boolean;
    config?: NamingConfig;
    warnings?: NamingWarning[];
    status: PreviewItemStatus;
}

export interface PreviewDownloadClients {
    hasExistingClient: boolean;
    existingClientType?: string;
    existingClientHost?: string;
    candidates: DownloadClientRecord[];
    skipped?: DownloadClientRecord[];
}

export interface Preview {
    snapshotIds: number[];
    rootMappings?: RootPathMapping[];
    customFormats: PreviewItem[];
    qualityProfiles: PreviewItem[];
    rootFolders: PreviewRootFolder[];
    naming: PreviewNaming;
    exclusions: PreviewItem[];
    blocklist: PreviewItem[];
    importLists: PreviewItem[];
    indexers: IndexerRecord[];
    skippedIndexers?: IndexerRecord[];
    downloadClients: PreviewDownloadClients;
    remotePathMappings: PreviewItem[];
    notifications: NotificationRecord[];
    skippedNotifications?: NotificationRecord[];
    subtitleProfiles: PreviewItem[];
    subtitleProviders?: SubtitleProviderHint[];
    movies: PreviewItem[];
    shows: PreviewItem[];
    warnings: Warning[];
    omittedItems: OmittedItem[];
    needsSecrets: SecretHint[];
}

export interface CategoryCounts {
    created: number;
    updated: number;
    existing: number;
    skipped: number;
    failed: number;
}

export interface BatchSummary {
    totalCreated: number;
    totalUpdated: number;
    totalExisting: number;
    totalSkipped: number;
    totalFailed: number;
    pendingTitles: number;
    completedTitles: number;
    byCategory?: Record<string, CategoryCounts>;
    secretsChecklist?: SecretHint[];
    warnings?: Warning[];
}

export interface Batch {
    id: number;
    state: BatchState;
    snapshotIds: number[];
    selection: Selection;
    summary: BatchSummary;
    error?: string;
    canUndo: boolean;
    createdAt: string;
    updatedAt: string;
    completedAt?: string;
    undoneAt?: string;
    items?: BatchItem[];
}

export interface BatchItem {
    id: number;
    batchId: number;
    itemKind: BatchItemKind;
    itemKey: string;
    payload?: unknown;
    state: BatchItemState;
    reason?: string;
    entityId?: number;
    updatedAt: string;
}

export interface BatchRow {
    id: number;
    batchId: number;
    entityKind: EntityKind;
    entityId: string;
    action: BatchRowAction;
    createdFingerprint: string;
    previousState?: string;
    createdAt: string;
}

export interface UndoEntityCounts {
    removed: number;
    restored: number;
    keptModified: number;
    keptProtectedMedia: number;
    keptInUse: number;
    alreadyDeleted: number;
}

export interface UndoReport {
    batchId: number;
    undoneAt: string;
    totalRemoved: number;
    totalRestored: number;
    totalKeptModified: number;
    totalKeptProtected: number;
    totalKeptInUse: number;
    totalAlreadyGone: number;
    byEntity: Record<string, UndoEntityCounts>;
    warnings?: string[];
}

export interface MigrationAPI {
    listSnapshots(): Promise<Snapshot[]>;
    captureLiveSnapshot(req: LiveSourceRequest): Promise<Snapshot>;
    uploadArchiveSnapshot(sourceApp: SourceApp, file: File): Promise<Snapshot>;
    getSnapshot(id: number): Promise<Snapshot>;
    deleteSnapshot(id: number): Promise<void>;
    preview(snapshotIds: number[], rootMappings?: RootPathMapping[]): Promise<Preview>;
    apply(selection: Selection): Promise<Batch>;
    listBatches(): Promise<Batch[]>;
    getBatch(id: number): Promise<Batch>;
    undoBatch(id: number): Promise<UndoReport>;
}
