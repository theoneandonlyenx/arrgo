export interface AuthResponse {
    success?: boolean;
    authenticated: boolean;
    username?: string;
    message?: string;
    // 'admin': no account exists yet. 'settings': signed in, but the setup screen is unfinished.
    setup?: 'admin' | 'settings';
}

export interface MediaFolders {
    moviesPath: string;
    showsPath: string;
}

export interface SubtitleVariant {
    language: string;
    kind: SubtitleType;
    hearingImpaired: boolean;
}

export type SubtitleWantedState = 'wanted' | 'satisfied' | 'ignored';

export interface SubtitleWanted {
    variant: SubtitleVariant;
    state: SubtitleWantedState;
    source: string;
    reasonCode: string;
    explanation: string;
}

export interface SubtitleEmbeddedTrack {
    language: string;
    kind: SubtitleType;
    hearingImpaired: boolean;
    codec?: string;
    title?: string;
    streamIndex?: number;
}

export interface SubtitleEpisodeRef {
    season: number;
    episode: number;
}

export interface SubtitleMedia {
    verifiedMediaFileId: number;
    path: string;
    digest: string;
    title: string;
    year: number;
    season: number;
    episode: number;
    originalAudio: string;
    audioKnown: boolean;
    embeddedTracks: SubtitleEmbeddedTrack[] | null;
    importedTracks: SubtitleEmbeddedTrack[] | null;
    episodes: SubtitleEpisodeRef[] | null;
}

export interface SubtitleOwnerMedia {
    media: SubtitleMedia;
    wanted: SubtitleWanted[] | null;
    files: SubtitleImportedFile[] | null;
    operations: SubtitleOperation[] | null;
}

export interface SubtitleImportedFile {
    id: number;
    language: string;
    kind: SubtitleType;
    path: string;
    providerId: number;
    provenance: string;
    digest: string;
    format: string;
    state: string;
    candidateId: number;
    evidence?: string;
    createdAt?: string;
    removedAt?: string;
    removedBy?: string;
}

export interface SubtitleOperation {
    id: number;
    verifiedMediaFileId: number;
    subtitleFileId?: number;
    providerId?: number;
    candidateId?: number;
    action: string;
    state: 'pending' | 'running' | 'succeeded' | 'failed' | 'cancelled';
    attemptCount: number;
    nextActionAt?: string;
    errorClass?: string;
    errorMessage?: string;
    actor: string;
    leaseUntil?: string;
    maxAttempts: number;
    providerHistory?: number[];
    overrideEvidence?: string;
}

export interface SubtitleEvaluation {
    mediaId: number;
    profileId: number;
    profileRevision: number;
    wanted: SubtitleWanted[] | null;
}

export interface SubtitleAssignment {
    id: number;
    ownerKind: string;
    ownerId: number;
    profileId: number;
    monitored: boolean;
    profileRevision: number;
}

export interface SubtitleCandidate {
    id: number;
    verifiedMediaFileId: number;
    providerRecordId: number;
    provider: string;
    language: string;
    kind: SubtitleType;
    hearingImpaired: boolean;
    downloadCount: number;
    rating: number;
    release: string;
    releaseGroup: string;
    mediaHash: string;
    title: string;
    year: number;
    season: number;
    episode: number;
    runtimeSeconds: number;
    downloadUrl?: string;
    score: number;
    confidence: string;
    rejected: boolean;
    rejectionReason: string[] | null;
    evidence: string;
}

export interface Movie {
    id: number;
    title: string;
    year: number;
    monitored: boolean;
    tmdbId: number;
    posterPath?: string;
    overview?: string;
    hasFile: boolean;
    isAvailable: boolean;
    status: string;
    fulfillmentIntentId?: number;
    intentState?: string;
    intentReason?: string;
    metadataStatus?: string;
    searchEligible: boolean;
    nextActionAt?: string;
    currentQualityId?: number;
    qualityProfileName?: string;
    qualityExplanation?: string;
    minimumAvailability?: MinimumAvailability;
    inCinemasAt?: string;
    digitalReleaseAt?: string;
    physicalReleaseAt?: string;
    searchStartsAt?: string;
    awaitingReleaseDate?: boolean;
}

export type MinimumAvailability = 'announced' | 'inCinemas' | 'released';

// Zero values are omitted by the server.
export interface CutoffUnmetRecord {
    intentId: number;
    kind: 'movie' | 'episode';
    movieId?: number;
    showId?: number;
    season?: number;
    episode?: number;
    title?: string;
    year?: number;
    episodeTitle?: string;
    currentQuality?: string;
    cutoffQuality?: string;
    profileName?: string;
    lastSearchedAt?: string;
    nextSearchAt?: string;
}

export interface MovieRemovalOptions {
    cancelSeerrRequest: boolean;
    cancelFulfillment: boolean;
    unmonitor: boolean;
    stopAttempt: boolean;
    deletePartialData: boolean;
    deleteLibraryFile: boolean;
    tombstoneMovie: boolean;
}

export interface MovieRemovalOperation {
    id: number;
    confirmationToken: string;
    state: string;
    effects: { effect: string; state: string; detail?: string }[];
}

export interface MovieOperationAction {
    name: string;
    label: string;
    enabled: boolean;
    disabledReason?: string;
}

export interface MovieScoreComponent {
    name: string;
    score: number;
    detail: string;
}

export interface MovieCandidate {
    rank: number;
    title: string;
    score: number;
    accepted: boolean;
    reason?: string;
    selectable: boolean;
    components?: MovieScoreComponent[];
    // Advertised by the indexer, so untrusted.
    sizeBytes?: number;
    seeds?: number;
    searchScore?: number;
    downloadScore?: number;
    downloadDisposition?: string;
    cooldownUntil?: string;
    predictedRemainingSeconds?: number;
    downloadComponents?: MovieScoreComponent[];
}

export interface DownloadSwitchDecision {
    kind: string;
    fromRelease?: string;
    toRelease?: string;
    fromScore: number;
    toScore: number;
    margin?: number;
    reason?: string;
    activationState: string;
    occurredAt: string;
}

export interface MovieOperations {
    movie: { id: number; title: string; year: number; posterPath?: string; overview?: string; status?: string; releaseAt?: string; monitored: boolean; hasFile: boolean; available: boolean };
    state: string;
    reason: string;
    version: number;
    nextAction?: string;
    nextActionAt?: string;
    automationPaused: boolean;
    attempt?: { number: number; state: string; reason: string; progress: number; healthState?: string; healthReason?: string; release?: string; downloadState?: string; speed?: number; uploadSpeed?: number; eta?: number; sizeBytes?: number; amountLeft?: number; seeds?: number; peers?: number; swarmSeeds?: number; swarmPeers?: number; ratio?: number; observedAt?: string };
    candidates: MovieCandidate[];
    timeline: { state: string; reason: string; occurredAt: string }[];
    quality: { profile?: string; explanation?: string };
    degradation?: { system: string; reason: string };
    actions: MovieOperationAction[];
	 external?: { url?: string; requester?: string; status?: string; lastSyncAt?: string; divergence?: { code: string; detail?: string; detectedAt: string }[] }[];
}

export interface Show {
    id: number;
    tmdbId: number;
    title: string;
    year?: number;
    overview?: string;
    posterPath?: string;
    backdropPath?: string;
    status?: string;
    network?: string;
    firstAirDate?: string;
    lastAirDate?: string;
    imdbId?: string;
    tvdbId?: number;
    monitored: boolean;
    qualityProfileId: number;
    rootFolderPath?: string;
    watchOrder: 'standard' | 'air' | 'absolute';
    monitoringMode?: 'all' | 'future' | 'seasons' | 'missing' | 'start_from' | 'picked' | 'next';
    startFromSeason?: number;
    startFromEpisode?: number;
    nextCount?: number;
    fulfillmentIntentId?: number;
    metadataStatus?: string;
    addedAt: string;
}

export interface Season {
    id: number;
    showId: number;
    seasonNumber: number;
    airedEpisodeCount: number;
    overview?: string;
    posterPath?: string;
    monitored: boolean;
}

export interface EpisodeProjection {
    id: number;
    showId: number;
    seasonId: number;
    seasonNumber: number;
    episodeNumber: number;
    absoluteNumber?: number;
    title?: string;
    overview?: string;
    airDate?: string;
    isSpecial: boolean;
    monitored: boolean;
    wanted: boolean;
    downloading?: boolean;
    available?: boolean;
    status: 'missing' | 'downloading' | 'available' | 'failed' | 'gap-recovery' | 'unwanted';
}

export interface SeasonDetail {
    season: Season;
    episodes: EpisodeProjection[];
}

export interface ShowDetail {
    show: Show;
    seasons: SeasonDetail[];
    wanted?: {
        mode: string;
        wanted: number;
        total: number;
        frontier?: EpisodeProjection[];
    };
}

export interface EpisodeOperationAction {
    name: string;
    label: string;
    enabled: boolean;
    disabledReason?: string;
}

export interface EpisodeQualityVersion {
    ID: number;
    IntentID: number;
    AttemptID: number;
    ImportedMediaID: number;
    QualityID: number;
    ParsedEvidence: string;
    ProfileID: number;
    ProfileVersion: number;
    Current: boolean;
    CreatedAt: string;
}

export interface EpisodeTimeline {
    season: number;
    episode: number;
    intentId?: number;
    searches: SearchQueryAttempt[];
    attempts: { id: number; intentId: number; candidateId: number; attemptNumber: number; infoHash: string; state: string; reason: string; progress: number; policyVersion: number; selectedProfileId: number; selectedProfileVersion: number; selectedMagnet?: string; savePath: string; downloaderHash: string }[];
    imports: { id: number; intentId: number; attemptId: number; importPlanId: number; sourcePath: string; path: string; sizeBytes: number; mode: string; episodes?: { season: number; episode: number; absolute?: number; isSpecial?: boolean }[]; importedAt: string; removedAt?: string }[];
    transitions: { state: string; reason: string; occurredAt: string }[];
    versions: EpisodeQualityVersion[];
    retryNext?: string;
}

export interface ShowTimeline {
    showId: number;
    episodes: EpisodeTimeline[];
}

export interface EpisodeOperationShow {
    id: number;
    tmdbId: number;
    title: string;
    year: number;
    posterPath?: string;
    status?: string;
    monitored: boolean;
}

export interface EpisodeOperationRow {
    season: number;
    episode: number;
    title?: string;
    airDate?: string;
    monitored: boolean;
    status: string;
    currentQuality?: string;
    state: string;
    reason: string;
    hasAttempt: boolean;
    lastError?: string;
}

export interface ShowOperations {
    show: EpisodeOperationShow;
    episodes: EpisodeOperationRow[];
    timeline: { state: string; reason: string; occurredAt: string }[];
    degradation?: { system: string; reason: string };
    actions: EpisodeOperationAction[];
}

export interface EpisodeOperations {
    show: EpisodeOperationShow;
    episode: { season: number; episode: number; title?: string; airDate?: string; monitored: boolean; status: string; currentQuality?: string };
    state: string;
    reason: string;
    version?: number;
    nextAction?: string;
    nextActionAt?: string;
    automationPaused: boolean;
    attempt?: { number: number; state: string; reason: string; progress: number; healthState?: string; healthReason?: string; release?: string; downloadState?: string; speed?: number; uploadSpeed?: number; eta?: number; sizeBytes?: number; amountLeft?: number; seeds?: number; peers?: number; swarmSeeds?: number; swarmPeers?: number; ratio?: number; observedAt?: string };
    candidates: MovieCandidate[];
    timeline: { state: string; reason: string; occurredAt: string }[];
    quality: { profile?: string; explanation?: string };
    degradation?: { system: string; reason: string };
    actions: EpisodeOperationAction[];
}

export interface SeerrIntegration {
    baseUrl: string;
    publicUrl?: string;
    hasApiKey: boolean;
    enabled: boolean;
    timeoutSeconds: number;
    minimumVersionMajor: number;
    rateLimitSeconds: number;
    revision: number;
    updatedAt?: string;
}

export interface SeerrHealth {
    state: string;
    category?: string;
    message?: string;
    version?: string;
    lastContactAt?: string;
}

export interface SeerrIntegrationDiagnostic {
    id: number;
    category: string;
    message: string;
    createdAt: string;
}

export type DownloadClientType = 'qbittorrent' | 'transmission' | 'deluge';

// One download client connection; the name predates support for clients other than qBittorrent.
export interface QbittorrentConnection {
    id: number;
    clientType: DownloadClientType;
    host: string;
    username: string;
    hasApiKey: boolean;
    trackerListUrl: string;
    enabled: boolean;
    revision: number;
    lastSyncAt?: string;
    lastSyncStatus?: string;
    lastSyncMessage?: string;
    updatedAt?: string;
}

export interface PathMapping {
    host: string;
    remotePath: string;
    localPath: string;
}

export interface PathCheck {
    state: 'ok' | 'not_visible' | 'unreachable' | 'not_configured' | 'unsupported';
    remotePath: string;
    localPath: string;
    message: string;
    suggestion?: PathMapping;
}

export interface QbittorrentHealth {
    state: string;
    category?: string;
    message?: string;
}
export interface QualityProfile {
    id: number;
    name: string;
    upgradeAllowed: boolean;
    cutoff: number;
    items: QualityProfileItem[];
	policy: QualityPolicy;
	policyVersion: number;
	// The server lists every custom format, with score 0 when the profile does not score it.
	formatItems?: FormatItem[];
	minFormatScore?: number;
	cutoffFormatScore?: number;
}

export interface FormatItem {
	format: number;
	name: string;
	score: number;
}

export interface FormatSpecification {
	name: string;
	implementation: string;
	negate: boolean;
	required: boolean;
	value?: string;
	exceptLanguage?: boolean;
	min?: number;
	max?: number;
}

export interface CustomFormat {
	id: number;
	name: string;
	includeCustomFormatWhenRenaming: boolean;
	specifications: FormatSpecification[];
}

export interface QualityPolicy {
	allowedQualityIds?: number[];
	allowedResolutions?: string[];
	blockedResolutions?: string[];
	allowedSources?: string[];
	blockedSources?: string[];
	allowedCodecs?: string[];
	blockedCodecs?: string[];
	requiredLanguages?: string[];
	allowMultiLanguage?: boolean;
	blockForeignOnly?: boolean;
	block10Bit?: boolean;
	requireHdr?: boolean;
	blockHdr?: boolean;
	requireDv?: boolean;
	blockDv?: boolean;
	allowedEditions?: string[];
	blockedEditions?: string[];
	minSizeBytes?: number;
	maxSizeBytes?: number;
	preferredSizeBytes?: number;
	preferredCodecs?: string[];
	preferredQualityIds?: number[];
	sourceScores?: Record<string, number>;
	groupScores?: Record<string, number>;
	minSeeders?: number;
}

export interface PolicyScoreComponent {
	name: string;
	score: number;
	detail: string;
}

export interface PolicyEvaluation {
	policyVersion: number;
	accepted: boolean;
	rejections: string[];
	components: PolicyScoreComponent[];
	total: number;
}

export interface NormalizedCandidate {
	infoHash?: string;
	qualityId: number;
	confidence: number;
	warnings: string[];
	parsed: Record<string, unknown>;
	provenance: Array<{ name: string; size: string; source: string; sourceConfigurationId?: number; sourceName?: string }>;
	evaluation?: PolicyEvaluation;
}

export interface IndexerSourceReference {
    configurationId: number;
    name: string;
    kind: string;
}

export interface DownloadAttemptRow {
    number: number;
    state: string;
    reason: string;
    progress: number;
    healthState?: string;
    healthReason?: string;
    release?: string;
    downloadState?: string;
    speed?: number;
    uploadSpeed?: number;
    eta?: number;
    sizeBytes?: number;
    amountLeft?: number;
    seeds?: number;
    peers?: number;
    swarmSeeds?: number;
    swarmPeers?: number;
    ratio?: number;
    observedAt?: string;
}

export interface DownloadRow {
    mediaType?: 'movie' | 'episode';
    movie?: { id: number; title: string; year: number; posterPath?: string };
    show?: { id: number; title: string; year: number; posterPath?: string };
    episode?: { season: number; episode: number; title?: string };
    intentId: number;
    state: string;
    reason: string;
    active: boolean;
    attempt?: DownloadAttemptRow;
    nextAction?: string;
    nextActionAt?: string;
    automationPaused: boolean;
    finishedAt?: string;
    version?: number;
    actions?: MovieOperationAction[];
    predictedRemainingSeconds?: number;
    switchDecisions?: DownloadSwitchDecision[];
}

export interface SearchQueryAttempt {
    id: number;
    searchRunId: number;
    sequence: number;
    query: string;
    category: string;
    page: number;
    indexers: string[];
    sources: IndexerSourceReference[];
    durationMs: number;
    errors: Record<string, string>;
    candidateCount: number;
    nextAction: string;
    startedAt: string;
    finishedAt: string;
    observations?: SearchCandidateObservation[];
}

export interface SearchCandidateObservation {
    id: number;
    queryAttemptId: number;
    infoHash: string;
    indexers: string[];
    sources: IndexerSourceReference[];
    parsed: string | null;
    raw: string;
    policyEvidence: string;
    accepted: boolean;
    rejectReason: string;
    score: number;
    observedAt: string;
}

export interface CandidateReservoirEntry {
    id: number;
    intentId: number;
    infoHash: string;
    title: string;
    indexers: string[];
    sources: IndexerSourceReference[];
    accepted: boolean;
    rejectReason: string;
    score: number;
    rank: number;
    policyVersion: number;
    firstSeenAt: string;
    lastSeenAt: string;
}

export interface QualityProfileItem {
    qualityId: number;
    allowed: boolean;
    quality?: QualityDefinition;
}

export interface QualityDefinition {
    id: number;
    name: string;
    rank: number;
}

export type IndexerHealth = 'unknown' | 'healthy' | 'degraded';

export interface ManagedIndexer {
    id: number;
    kind: string;
    name: string;
    baseUrl: string;
    enabled: boolean;
    categories: string[];
    rateLimitMs: number;
    timeoutMs: number;
    hasApiKey: boolean;
    hasCookie: boolean;
    health: IndexerHealth;
    reason: string;
    // "prowlarr" for indexers synced by Prowlarr, which are read-only here; older servers omit it.
    source?: string;
}

// Secrets are write-only. The API never returns their values.
export interface ManagedIndexerInput {
    kind: string;
    name: string;
    baseUrl: string;
    enabled: boolean;
    categories: string[];
    rateLimitMs: number;
    timeoutMs: number;
    apiKey?: string;
    cookie?: string;
}

export interface IndexerDefault {
    kind: string;
    name: string;
    baseUrl: string;
}

export type SubtitleType = 'full' | 'forced' | 'sdh';

export interface SubtitleLanguage {
    code: string;
}

export interface SubtitleProfile {
    id: number;
    name: string;
    languages: SubtitleLanguage[];
    kinds: SubtitleType[];
    enabled: boolean;
    monitored: boolean;
    hearingImpaired: boolean;
    originalAudioAware: boolean;
    allowFallback: boolean;
    cutoffLanguage?: string;
    embeddedPolicy: 'allowed' | 'required' | 'external_required';
    isDefault: boolean;
    revision: number;
    createdAt: string;
    updatedAt: string;
}

export type SubtitleProfileInput = Omit<SubtitleProfile, 'id' | 'isDefault' | 'revision' | 'createdAt' | 'updatedAt'>;

// Redacted: the API never returns stored credentials.
export interface SubtitleProvider {
    id: number;
    name: string;
    kind: string;
    baseUrl: string;
    enabled: boolean;
    apiKey?: string;
    username?: string;
    password?: string;
    hasCredentials: boolean;
    health: string;
    healthMessage: string;
    quotaRemaining?: number;
    retryAfter?: string;
}

export interface SubtitleBlocker {
    code: string;
    severity: 'blocking' | 'warning';
    summary: string;
    action: string;
}

export interface SubtitleOperationFailure {
    id: number;
    verifiedMediaFileId: number;
    action: string;
    errorClass: string;
    errorMessage: string;
    updatedAt: string;
}

export interface SubtitleDiagnostics {
    profiles: SubtitleProfile[] | null;
    defaultProfile: string;
    providers: SubtitleProvider[] | null;
    verifiedMedia: number;
    unmonitoredOwners: number;
    monitoredOwners: number;
    wantedByState: Record<string, number> | null;
    operationsByState: Record<string, number> | null;
    operationsByErrorClass: Record<string, number> | null;
    recentFailures: SubtitleOperationFailure[] | null;
    providerHealthWork: { present: boolean; state: string; runAt: string; attempts: number; lastError: string };
    blockers: SubtitleBlocker[] | null;
    ready: boolean;
}

export interface SubtitleProviderHealth {
    provider: string;
    healthy: boolean;
    message: string;
    retryAfter?: string;
    quotaRemaining?: number;
}

export type NotificationImplementation =
    | 'Discord' | 'Telegram' | 'Ntfy' | 'Apprise' | 'Gotify' | 'Pushover'
    | 'Webhook' | 'ArrWebhook' | 'Jellyfin' | 'Plex';

// Channel config values keyed by the backend's config keys. Secret keys come
// back blank; savedSecrets lists the ones already stored.
export type NotificationConfig = Record<string, string | number | boolean>;

export interface Notification {
    id?: number;
    name: string;
    implementation: NotificationImplementation;
    config: NotificationConfig;
    savedSecrets?: string[];
    enabled: boolean;
    tags: string;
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
}

export interface JellyfinConfig {
    host: string;
    apiKey: string;
    updateLibrary: boolean;
}

export interface BazarrConfig {
    url: string;
    method: string;
    username?: string;
    password?: string;
}

export type ImportListMediaType = 'movie' | 'show';

// Times are ISO strings; Go's zero time ("0001-01-01T00:00:00Z") means never.
export interface ImportList {
    id: number;
    name: string;
    kind: string;
    source: string;
    mediaType: ImportListMediaType;
    enabled: boolean;
    qualityProfileId: number;
    rootFolderPath: string;
    monitor: string;
    searchOnAdd: boolean;
    syncIntervalMinutes: number;
    nextSyncAt: string;
    lastSyncAt: string;
    lastStatus: 'pending' | 'ok' | 'error';
    lastError: string;
    lastFound: number;
    lastAdded: number;
    lastExisting: number;
    lastExcluded: number;
    lastUnresolved: number;
    createdAt: string;
    updatedAt: string;
}

export type ImportListInput = Pick<ImportList, 'name' | 'kind' | 'source' | 'mediaType' | 'enabled' | 'qualityProfileId' | 'rootFolderPath' | 'monitor' | 'searchOnAdd' | 'syncIntervalMinutes'>;

export interface ImportListExclusion {
    id: number;
    mediaType: ImportListMediaType;
    tmdbId: number;
    tvdbId: number;
    title: string;
    year: number;
    createdAt: string;
}

// The client secret and tokens are write-only; the API never returns them.
export interface TraktStatus {
    clientId: string;
    secretConfigured: boolean;
    connected: boolean;
    expiresAt: string;
    pending: boolean;
    userCode?: string;
    verificationUrl?: string;
    deviceExpiresAt: string;
    pollInterval: number;
}


export type LibraryImportState = 'unmatched' | 'matched' | 'skipped' | 'queued' | 'imported' | 'failed';
export type LibraryImportConfidence = 'high' | 'medium' | 'low' | 'none';
export type LibraryImportMonitoring = 'all' | 'future' | 'missing' | 'none';

export interface LibraryImportCandidate {
    tmdbId: number;
    title: string;
    year: number;
    posterPath?: string;
}

export interface LibraryImportItem {
    id: number;
    mediaType: 'movie' | 'show';
    rootPath: string;
    path: string;
    name: string;
    fileCount: number;
    sizeBytes: number;
    state: LibraryImportState;
    match: LibraryImportCandidate | null;
    matchSource?: string;
    confidence?: LibraryImportConfidence;
    alternatives: LibraryImportCandidate[];
    qualityProfileId?: number;
    monitored: boolean;
    monitoringMode?: string;
    intentId?: number;
    reason?: string;
    importedFiles: number;
    createdAt: string;
    updatedAt: string;
}

export interface LibraryImportOverview {
    roots: { movies: string[]; shows: string[] };
    summary: Partial<Record<LibraryImportState, number>>;
    items: LibraryImportItem[];
    rootErrors?: Array<{ path: string; message: string }>;
}

export interface LibraryImportRequest {
    itemIds: number[];
    qualityProfileId: number;
    monitored: boolean;
    monitoringMode: LibraryImportMonitoring;
}

export type LayoutMediaType = 'movie' | 'show';

export interface RootFolder {
    id: number;
    mediaType: LayoutMediaType;
    path: string;
    accessible: boolean;
    freeSpace: number;
    totalSpace: number;
    isDefault: boolean;
    titleCount: number;
}

export interface NamingConfig {
    movieFolder: string;
    movieFile: string;
    seriesFolder: string;
    seasonFolder: string;
    standardEpisode: string;
    dailyEpisode: string;
    animeEpisode: string;
}

export interface NamingState {
    config: NamingConfig;
    presets: { name: string; config: NamingConfig }[];
    tokens: { movie: string[]; series: string[] };
}

// Example paths keyed movie, standardEpisode, multiEpisode, dailyEpisode, animeEpisode; errors are keyed by NamingConfig field.
export interface NamingPreview {
    preview?: Record<string, string>;
    errors?: Record<string, string>;
}

export interface RenameItem {
    importedFileId: number;
    title: string;
    oldPath: string;
    newPath: string;
    conflict?: string | boolean;
    subtitles?: { old: string; new: string }[];
    state?: 'pending' | 'running' | 'done' | 'failed';
    error?: string;
}

export interface RenameJob {
    id: number | string;
    state?: string;
    items?: RenameItem[];
    error?: string;
}

export interface BackupEntry { name: string; kind: string; size: number; createdAt: string }
export interface BackupSettings { intervalHours: number; retentionDays: number }
export interface BackupList { backups: BackupEntry[]; settings: BackupSettings; directory: string }

export type APIKeyScope = 'radarr' | 'sonarr' | 'read' | 'push' | 'admin';
export interface APIKey {
    id: number;
    name: string;
    scopes: APIKeyScope[];
    createdAt: string;
    lastUsedAt?: string;
    revokedAt?: string;
}

export * from './migration';
