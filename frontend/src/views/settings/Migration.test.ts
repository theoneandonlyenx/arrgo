import { afterEach, expect, mock, test } from 'bun:test';
import {
    SETTINGS_PATHS,
    type Batch,
    type MigrationAPI,
    type Preview,
    type Selection,
    type Snapshot,
    type UndoReport,
} from '../../types/migration';
import {
    buildInitialSelection,
    collectSecretsChecklist,
    formatMergedSources,
    validateLiveForm,
} from './migration/model';
import type { SettingsMigration } from './Migration';

await import('./Migration');

afterEach(() => {
    document.body.innerHTML = '';
});

const settle = async (el: SettingsMigration, cycles = 4) => {
    for (let i = 0; i < cycles; i++) {
        await el.updateComplete;
        await new Promise(r => setTimeout(r, 0));
    }
};

const root = (el: SettingsMigration) => el.shadowRoot!;
const text = (el: SettingsMigration) => root(el).textContent!.replace(/\s+/g, ' ').trim();
const btn = (el: SettingsMigration, label: string) =>
    [...root(el).querySelectorAll('button')].find(
        b => b.textContent?.replace(/\s+/g, ' ').trim() === label || b.getAttribute('aria-label') === label,
    ) as HTMLButtonElement | undefined;

const typeInput = (el: SettingsMigration, name: string, value: string) => {
    const input = root(el).querySelector(`input[name="${name}"]`) as HTMLInputElement;
    expect(input).not.toBeNull();
    input.value = value;
    input.dispatchEvent(new Event('input', { bubbles: true }));
};

function makeSnapshot(overrides: Partial<Snapshot> = {}): Snapshot {
    return {
        id: 1,
        sourceApp: 'radarr',
        sourceMode: 'api',
        sourceLabel: 'http://radarr:7878',
        sourceVersion: '5.8.0',
        summary: {
            movies: 42,
            movieFiles: 40,
            shows: 0,
            episodes: 0,
            episodeFiles: 0,
            customFormats: 3,
            qualityProfiles: 2,
            rootFolders: 1,
            hasNaming: true,
            exclusions: 4,
            blocklist: 5,
            importLists: 1,
            indexers: 2,
            downloadClients: 1,
            remotePathMappings: 1,
            notifications: 1,
            subtitleProfiles: 0,
            subtitleAssignments: 0,
            subtitleProviderHints: 0,
            warningCount: 1,
            omittedCount: 7,
            needsSecretsCount: 3,
        },
        createdAt: '2026-04-01T10:00:00Z',
        ...overrides,
    };
}

function makePreview(overrides: Partial<Preview> = {}): Preview {
    return {
        snapshotIds: [1, 2],
        customFormats: [
            { key: 'cf:hdr', name: 'HDR10', sourceApps: ['radarr'], status: 'new' },
        ],
        qualityProfiles: [
            { key: 'qp:hd', name: 'HD-1080p', sourceApps: ['radarr', 'sonarr'], status: 'new' },
        ],
        rootFolders: [
            {
                mediaType: 'movie',
                sourcePath: '/data/movies',
                targetPath: '/data/movies',
                exists: false,
                status: 'skipped',
                reason: 'path does not exist on disk',
            },
        ],
        naming: {
            available: true,
            config: {
                movieFolder: '{Movie Title} ({Release Year})',
                movieFile: '{Movie Title} ({Release Year}) {Quality Title}',
                seriesFolder: '{Series Title}',
                seasonFolder: 'Season {season:00}',
                standardEpisode: '{Series Title} - S{season:00}E{episode:00}',
                dailyEpisode: '{Series Title} - {Air-Date}',
                animeEpisode: '{Series Title} - S{season:00}E{episode:00}',
            },
            warnings: [
                {
                    field: 'movieFile',
                    token: '{Custom Formats}',
                    action: 'dropped',
                    message: 'Unsupported token {Custom Formats} was removed.',
                },
            ],
            status: 'update',
        },
        exclusions: [
            { key: 'ex:movie:99', name: 'Excluded Film (2020)', status: 'new' },
        ],
        blocklist: [
            { key: 'bl:abc', name: 'Bad.Release.1080p', status: 'new', detail: 'Torrent hash preserved' },
        ],
        importLists: [
            {
                key: 'il:trakt',
                name: 'Trakt Popular',
                status: 'new',
                needsSecrets: ['accessToken'],
                pausedByPolicy: true,
            },
        ],
        indexers: [
            {
                key: 'torznab|https://prowlarr.local/1/api',
                sourceApp: 'prowlarr',
                name: 'TorrentLeech',
                kind: 'torznab',
                baseUrl: 'https://prowlarr.local/1/api',
                categories: ['movies', 'tv'],
                enabled: true,
                mergedFrom: ['prowlarr:TorrentLeech', 'radarr:TorrentLeech (Prowlarr)', 'sonarr:TorrentLeech (Prowlarr)'],
                needsSecrets: ['apiKey'],
            },
        ],
        skippedIndexers: [
            {
                name: 'NZBgeek',
                kind: 'newznab',
                protocol: 'usenet',
                enabled: true,
                skipped: true,
                skipReason: 'usenet indexers are not supported',
            },
        ],
        downloadClients: {
            hasExistingClient: true,
            existingClientType: 'qbittorrent',
            existingClientHost: 'http://existing-qbit:8080',
            candidates: [
                {
                    key: 'qbittorrent|http://qbit:8080',
                    name: 'qBittorrent',
                    clientType: 'qbittorrent',
                    host: 'http://qbit:8080',
                    username: 'admin',
                    enabled: true,
                    mergedFrom: ['radarr:qBittorrent', 'qbittorrent:qBittorrent'],
                    needsSecrets: ['password'],
                },
                {
                    key: 'transmission|http://trans:9091',
                    name: 'Transmission',
                    clientType: 'transmission',
                    host: 'http://trans:9091',
                    enabled: true,
                    needsSecrets: ['password'],
                },
            ],
            skipped: [
                {
                    name: 'SABnzbd',
                    clientType: 'sabnzbd',
                    implementation: 'Sabnzbd',
                    protocol: 'usenet',
                    enabled: true,
                    skipped: true,
                    skipReason: 'usenet download clients are out of scope',
                },
            ],
        },
        remotePathMappings: [
            { key: 'rpm:qbit:/downloads', name: 'qbit: /downloads -> /mnt/downloads', status: 'new' },
        ],
        notifications: [
            {
                key: 'Discord|Home Discord',
                name: 'Home Discord',
                implementation: 'Discord',
                onGrab: true,
                onImport: true,
                onUpgrade: false,
                onRename: false,
                onMovieAdded: false,
                onMovieDelete: false,
                onMovieFileDelete: false,
                onMovieFileDeleteForUpgrade: false,
                onDownloadFailure: true,
                onManualInteractionRequired: false,
                onHealthIssue: false,
                includeHealthWarnings: false,
                onApplicationUpdate: false,
                needsSecrets: ['webhookUrl'],
            },
        ],
        skippedNotifications: [
            {
                name: 'Email Alerts',
                implementation: 'Email',
                onGrab: true,
                onImport: false,
                onUpgrade: false,
                onRename: false,
                onMovieAdded: false,
                onMovieDelete: false,
                onMovieFileDelete: false,
                onMovieFileDeleteForUpgrade: false,
                onDownloadFailure: false,
                onManualInteractionRequired: false,
                onHealthIssue: false,
                includeHealthWarnings: false,
                onApplicationUpdate: false,
                skipped: true,
                skipReason: 'Email notifications are not supported yet',
            },
        ],
        subtitleProfiles: [
            { key: 'sp:eng', name: 'English Default', status: 'new' },
        ],
        subtitleProviders: [
            {
                sourceApp: 'bazarr',
                name: 'OpenSubtitles.com',
                kind: 'opensubtitles',
                enabled: true,
                needsSecrets: ['apiKey', 'password'],
                note: 'Re-enter OpenSubtitles credentials in Subtitle settings.',
            },
        ],
        movies: [
            { key: 'tmdb:603', name: 'The Matrix (1999)', detail: 'File on disk (Bluray-1080p)', status: 'new' },
        ],
        shows: [
            { key: 'tvdb:81189', name: 'Breaking Bad (2008)', detail: '5 seasons · 62 episodes', status: 'new' },
        ],
        warnings: [
            { category: 'root_folder', code: 'missing_path', item: '/data/movies', message: 'Root folder does not exist on disk.' },
        ],
        omittedItems: [
            { sourceApp: 'radarr', category: 'tags', count: 5, reason: 'Tags are not migrated.' },
        ],
        needsSecrets: [
            { category: 'indexer', name: 'TorrentLeech', fields: ['apiKey'], settingsPath: SETTINGS_PATHS.indexers },
            { category: 'notification', name: 'Home Discord', fields: ['webhookUrl'], settingsPath: SETTINGS_PATHS.notifications },
        ],
        ...overrides,
    };
}

function makeBatch(overrides: Partial<Batch> = {}): Batch {
    return {
        id: 10,
        state: 'completed',
        snapshotIds: [1, 2],
        selection: {
            snapshotIds: [1, 2],
            includeCustomFormats: true,
            includeQualityProfiles: true,
            includeRootFolders: true,
            includeNaming: true,
            includeExclusions: true,
            includeBlocklist: true,
            includeImportLists: true,
            includeIndexers: true,
            includeRemotePathMappings: true,
            includeNotifications: true,
            includeSubtitleProfiles: true,
            includeMovies: true,
            includeShows: true,
        },
        summary: {
            totalCreated: 12,
            totalUpdated: 1,
            totalExisting: 2,
            totalSkipped: 1,
            totalFailed: 0,
            pendingTitles: 0,
            completedTitles: 2,
            byCategory: {
                quality_profile: { created: 1, updated: 0, existing: 0, skipped: 0, failed: 0 },
                indexer: { created: 1, updated: 0, existing: 0, skipped: 1, failed: 0 },
                movie: { created: 1, updated: 0, existing: 0, skipped: 0, failed: 0 },
            },
            secretsChecklist: [
                { category: 'indexer', name: 'TorrentLeech', fields: ['apiKey'], settingsPath: SETTINGS_PATHS.indexers },
                { category: 'download_client', name: 'qBittorrent', fields: ['password'], settingsPath: SETTINGS_PATHS.connections },
                { category: 'notification', name: 'Home Discord', implementation: 'Discord', fields: ['webhookUrl'], settingsPath: SETTINGS_PATHS.notifications },
                { category: 'import_list', name: 'Trakt Popular', fields: ['accessToken'], settingsPath: SETTINGS_PATHS.lists },
                { category: 'subtitle_provider', name: 'OpenSubtitles.com', fields: ['apiKey'], settingsPath: SETTINGS_PATHS.subtitles },
            ],
        },
        canUndo: true,
        createdAt: '2026-04-01T10:15:00Z',
        updatedAt: '2026-04-01T10:15:10Z',
        completedAt: '2026-04-01T10:15:10Z',
        items: [
            { id: 1, batchId: 10, itemKind: 'movie', itemKey: 'tmdb:603', state: 'imported', entityId: 50, updatedAt: '2026-04-01T10:15:08Z' },
        ],
        ...overrides,
    };
}

function makeApi(overrides: Partial<MigrationAPI> = {}): MigrationAPI {
    return {
        listSnapshots: mock(async () => []),
        captureLiveSnapshot: mock(async () => makeSnapshot()),
        uploadArchiveSnapshot: mock(async () => makeSnapshot({ id: 2, sourceMode: 'archive', sourceLabel: 'radarr_backup.zip' })),
        getSnapshot: mock(async () => makeSnapshot()),
        deleteSnapshot: mock(async () => undefined),
        preview: mock(async () => makePreview()),
        apply: mock(async () => makeBatch()),
        listBatches: mock(async () => []),
        getBatch: mock(async () => makeBatch()),
        undoBatch: mock(async () => ({
            batchId: 10,
            undoneAt: '2026-04-01T11:00:00Z',
            totalRemoved: 8,
            totalRestored: 1,
            totalKeptModified: 2,
            totalKeptProtected: 3,
            totalKeptInUse: 1,
            totalAlreadyGone: 1,
            byEntity: {
                quality_profile: { removed: 1, restored: 0, keptModified: 1, keptProtectedMedia: 0, keptInUse: 1, alreadyDeleted: 0 },
                movie: { removed: 0, restored: 0, keptModified: 0, keptProtectedMedia: 3, keptInUse: 0, alreadyDeleted: 0 },
                naming: { removed: 0, restored: 1, keptModified: 0, keptProtectedMedia: 0, keptInUse: 0, alreadyDeleted: 0 },
                indexer: { removed: 1, restored: 0, keptModified: 1, keptProtectedMedia: 0, keptInUse: 0, alreadyDeleted: 1 },
            },
        })),
        ...overrides,
    };
}

async function mount(api?: MigrationAPI, pollIntervalMs = 20): Promise<SettingsMigration> {
    const el = document.createElement('settings-migration') as SettingsMigration;
    el.pollIntervalMs = pollIntervalMs;
    if (api) el.api = api;
    document.body.appendChild(el);
    await settle(el);
    return el;
}

test('helper validation enforces URL scheme, API key for *arr apps, and credentials for qBittorrent', () => {
    expect(validateLiveForm({ sourceApp: 'radarr', url: '', apiKey: 'k', username: '', password: '' })).toHaveProperty('error');
    expect(validateLiveForm({ sourceApp: 'radarr', url: 'ftp://bad', apiKey: 'k', username: '', password: '' })).toHaveProperty('error');
    expect(validateLiveForm({ sourceApp: 'radarr', url: 'http://radarr:7878', apiKey: ' ', username: '', password: '' })).toHaveProperty('error');
    expect(validateLiveForm({ sourceApp: 'radarr', url: 'http://radarr:7878', apiKey: 'secret', username: '', password: '' })).toEqual({
        request: { sourceApp: 'radarr', url: 'http://radarr:7878', apiKey: 'secret' },
    });
    expect(validateLiveForm({ sourceApp: 'qbittorrent', url: 'http://qbit:8080', apiKey: '', username: 'admin', password: 'pw' })).toEqual({
        request: { sourceApp: 'qbittorrent', url: 'http://qbit:8080', username: 'admin', password: 'pw' },
    });
});

test('helper formatting deduplicates mergedFrom app labels and builds safe default download client selection', () => {
    expect(formatMergedSources(['prowlarr:TL', 'radarr:TL (Prowlarr)', 'sonarr:TL (Prowlarr)'])).toBe('Prowlarr, Radarr, Sonarr');

    const withExisting = buildInitialSelection(makePreview(), []);
    expect(withExisting.selectedDownloadClientKey).toBeUndefined();
    expect(withExisting.overwriteExistingClient).toBeUndefined();

    const withoutExisting = buildInitialSelection(
        makePreview({
            downloadClients: {
                hasExistingClient: false,
                candidates: makePreview().downloadClients.candidates,
            },
        }),
        [],
    );
    expect(withoutExisting.selectedDownloadClientKey).toBe('qbittorrent|http://qbit:8080');

    const checklist = collectSecretsChecklist([makeBatch({ id: 9, state: 'undone' }), makeBatch({ id: 10 })], null);
    expect(checklist.length).toBe(5);
});

test('renders unavailable error state when no MigrationAPI is provided', async () => {
    const el = await mount(undefined);
    expect(root(el).querySelector('ds-state')?.getAttribute('heading')).toBe('Migration service not connected');
});

test('Step 1: live API capture shows read-only notice, uses API key for *arr and username/password for qBittorrent, and clears secrets', async () => {
    const captureLiveSnapshot = mock(async (req) => makeSnapshot({
        id: req.sourceApp === 'qbittorrent' ? 2 : 1,
        sourceApp: req.sourceApp,
        sourceLabel: req.url,
    }));
    const api = makeApi({ captureLiveSnapshot });
    const el = await mount(api);

    expect(text(el)).toContain('Read-only — credentials are never saved.');
    expect(root(el).querySelector('input[name="apiKey"]')).not.toBeNull();
    expect(root(el).querySelector('input[name="username"]')).toBeNull();

    // Validation blocks submission without URL
    btn(el, 'Read from Radarr')!.click();
    await settle(el);
    expect(captureLiveSnapshot).not.toHaveBeenCalled();
    expect(root(el).querySelector('[role="alert"]')?.textContent).toContain('Enter the application URL.');

    // Valid Radarr live capture
    typeInput(el, 'url', 'http://radarr.local:7878');
    typeInput(el, 'apiKey', 'radarr-secret-key');
    btn(el, 'Read from Radarr')!.click();
    await settle(el);

    expect(captureLiveSnapshot).toHaveBeenCalledWith({
        sourceApp: 'radarr',
        url: 'http://radarr.local:7878',
        apiKey: 'radarr-secret-key',
    });
    // Ephemeral API key is cleared immediately after capture
    expect((root(el).querySelector('input[name="apiKey"]') as HTMLInputElement).value).toBe('');
    expect(text(el)).toContain('http://radarr.local:7878');
    expect(text(el)).toContain('42 movies');

    // Switch to qBittorrent: shows username/password instead of API key
    btn(el, 'qBittorrent')!.click();
    await settle(el);
    expect(root(el).querySelector('input[name="apiKey"]')).toBeNull();
    expect(root(el).querySelector('input[name="username"]')).not.toBeNull();
    expect(root(el).querySelector('input[name="password"]')).not.toBeNull();

    typeInput(el, 'url', 'http://qbit.local:8080');
    typeInput(el, 'username', 'admin');
    typeInput(el, 'password', 'qbit-pass');
    btn(el, 'Read from qBittorrent')!.click();
    await settle(el);

    expect(captureLiveSnapshot).toHaveBeenCalledWith({
        sourceApp: 'qbittorrent',
        url: 'http://qbit.local:8080',
        username: 'admin',
        password: 'qbit-pass',
    });
    expect((root(el).querySelector('input[name="password"]') as HTMLInputElement).value).toBe('');
});

test('Step 1: backup zip upload, multi-snapshot selection, and snapshot delete confirmation', async () => {
    const snap1 = makeSnapshot({ id: 1, sourceApp: 'radarr', sourceLabel: 'radarr.local' });
    const snap2 = makeSnapshot({ id: 2, sourceApp: 'prowlarr', sourceMode: 'archive', sourceLabel: 'prowlarr.zip' });
    const uploadArchiveSnapshot = mock(async () => snap2);
    const deleteSnapshot = mock(async () => undefined);
    const preview = mock(async () => makePreview());
    const api = makeApi({
        listSnapshots: mock(async () => [snap1]),
        uploadArchiveSnapshot,
        deleteSnapshot,
        preview,
    });
    const el = await mount(api);

    // Switch to Prowlarr + Backup Zip
    btn(el, 'Prowlarr')!.click();
    btn(el, 'Backup Zip')!.click();
    await settle(el);

    const file = new File(['zip-bytes'], 'prowlarr.zip', { type: 'application/zip' });
    const picker = root(el).querySelector('input[name="archiveFile"]') as HTMLInputElement;
    Object.defineProperty(picker, 'files', { value: [file] });
    picker.dispatchEvent(new Event('change', { bubbles: true }));
    await settle(el);

    btn(el, 'Upload backup zip')!.click();
    await settle(el);
    expect(uploadArchiveSnapshot).toHaveBeenCalledWith('prowlarr', file);
    expect(text(el)).toContain('2 snapshots selected');

    // Review combines both selected snapshots
    btn(el, 'Review & choose')!.click();
    await settle(el);
    expect(preview).toHaveBeenCalledTimes(1);
    const [calledIds] = preview.mock.calls[0] as unknown as [number[], unknown];
    expect([...calledIds].sort((a, b) => a - b)).toEqual([1, 2]);

    // Return to Step 1 and delete snap1 (requires confirmation sheet)
    btn(el, 'Back to sources')!.click();
    await settle(el);
    btn(el, 'Delete Radarr snapshot radarr.local')!.click();
    await settle(el);
    expect(deleteSnapshot).not.toHaveBeenCalled();
    btn(el, 'Delete snapshot')!.click();
    await settle(el);
    expect(deleteSnapshot).toHaveBeenCalledWith(1);
});

test('Step 2: renders deduped indexer badge, notifications off/secrets pills, single download client radio with existing-client overwrite, naming warnings, and omitted disclosure', async () => {
    const snap1 = makeSnapshot({ id: 1 });
    const apply = mock(async (sel: Selection) => makeBatch({ selection: sel }));
    const api = makeApi({
        listSnapshots: mock(async () => [snap1]),
        preview: mock(async () => makePreview()),
        apply,
    });
    const el = await mount(api);

    btn(el, 'Review & choose')!.click();
    await settle(el);

    const body = text(el);
    // Cross-app dedup badge + Paused + Needs secret re-entry on indexer
    expect(body).toContain('TorrentLeech');
    expect(body).toContain('Merged from Prowlarr, Radarr, Sonarr');
    expect(body).toContain('Paused');
    expect(body).toContain('Needs secret re-entry (apiKey)');
    expect(body).toContain('NZBgeek');
    expect(body).toContain('usenet indexers are not supported');

    // Notifications added Off + preserved events + Needs secret re-entry + skipped
    expect(body).toContain('Home Discord');
    expect(body).toContain('Off');
    expect(body).toContain('Needs secret re-entry (webhookUrl)');
    expect(body).toContain('Preserved events: Grab, Import, Failure');
    expect(body).toContain('Email Alerts');

    // Naming warnings
    expect(body).toContain('Unsupported token {Custom Formats} was removed.');

    // Omitted items disclosure
    expect(body).toContain('Not migrated (left out)');
    expect(body).toContain('Tags');
    expect(body).toContain('Delay profiles');
    expect(body).toContain('Release word rules');
    expect(body).toContain('History');

    // Existing download client: skips by default and disables candidate radios until overwrite is checked
    expect(body).toContain('ArrGo already has a download client configured');
    expect(body).toContain('SABnzbd');
    const qbitRadio = root(el).querySelector('input[type="radio"][value="qbittorrent|http://qbit:8080"]') as HTMLInputElement;
    const transRadio = root(el).querySelector('input[type="radio"][value="transmission|http://trans:9091"]') as HTMLInputElement;
    expect(qbitRadio.disabled).toBe(true);
    expect(transRadio.disabled).toBe(true);

    // Check overwriteExistingClient -> enables radios and selects first candidate
    const overwrite = root(el).querySelector('input[name="overwriteExistingClient"]') as HTMLInputElement;
    overwrite.checked = true;
    overwrite.dispatchEvent(new Event('change', { bubbles: true }));
    await settle(el);
    expect(qbitRadio.disabled).toBe(false);
    expect(qbitRadio.checked).toBe(true);

    // Switch single-select radio to Transmission
    transRadio.checked = true;
    transRadio.dispatchEvent(new Event('change', { bubbles: true }));
    await settle(el);

    // Uncheck blocklist category and verify apply payload reflects choices
    const blocklistCheck = root(el).querySelector('input[name="includeBlocklist"]') as HTMLInputElement;
    blocklistCheck.checked = false;
    blocklistCheck.dispatchEvent(new Event('change', { bubbles: true }));
    await settle(el);

    btn(el, 'Import selected')!.click();
    await settle(el);
    expect(apply).toHaveBeenCalledTimes(1);
    const sent = (apply.mock.calls[0] as unknown as [Selection])[0];
    expect(sent.selectedDownloadClientKey).toBe('transmission|http://trans:9091');
    expect(sent.overwriteExistingClient).toBe(true);
    expect(sent.includeBlocklist).toBe(false);
    expect(sent.includeIndexers).toBe(true);
});

test('Step 2: root folder path remapping re-previews with mappings and updates disk-existence badges', async () => {
    const snap1 = makeSnapshot({ id: 1 });
    const preview = mock(async (_ids: number[], mappings?: { oldRoot: string; newRoot: string }[]) => {
        if (mappings && mappings.length > 0 && mappings[0].newRoot === '/media/movies') {
            return makePreview({
                rootMappings: mappings,
                rootFolders: [
                    {
                        mediaType: 'movie',
                        sourcePath: '/data/movies',
                        targetPath: '/media/movies',
                        exists: true,
                        status: 'new',
                    },
                ],
                warnings: [],
            });
        }
        return makePreview();
    });
    const api = makeApi({
        listSnapshots: mock(async () => [snap1]),
        preview,
    });
    const el = await mount(api);

    btn(el, 'Review & choose')!.click();
    await settle(el);
    expect(text(el)).toContain('Missing on disk');

    // Click "Map path" on missing root folder to prefill oldRoot
    btn(el, 'Map path')!.click();
    await settle(el);
    const oldInput = root(el).querySelector('input[name="oldRoot-0"]') as HTMLInputElement;
    expect(oldInput.value).toBe('/data/movies');

    typeInput(el, 'newRoot-0', '/media/movies');
    btn(el, 'Re-check paths')!.click();
    await settle(el);

    expect(preview).toHaveBeenCalledTimes(2);
    expect(preview.mock.calls[1]).toEqual([[1, 2], [{ oldRoot: '/data/movies', newRoot: '/media/movies' }]]);
    expect(text(el)).toContain('Exists on disk');
    expect(text(el)).toContain('Remapped from /data/movies');
});

test('Step 3: polls active batch until completion, renders secrets checklist deep links, and handles undo sheet + UndoReport', async () => {
    const applyingBatch = makeBatch({
        id: 10,
        state: 'applying',
        canUndo: false,
        completedAt: undefined,
        summary: {
            ...makeBatch().summary,
            pendingTitles: 3,
            completedTitles: 2,
        },
    });
    const completedBatch = makeBatch({ id: 10, state: 'completed', canUndo: true });

    let polls = 0;
    const getBatch = mock(async () => {
        polls++;
        return polls >= 2 ? completedBatch : applyingBatch;
    });
    const undoReport: UndoReport = {
        batchId: 10,
        undoneAt: '2026-04-01T11:00:00Z',
        totalRemoved: 8,
        totalRestored: 1,
        totalKeptModified: 2,
        totalKeptProtected: 3,
        totalKeptInUse: 1,
        totalAlreadyGone: 1,
        byEntity: {
            movie: { removed: 0, restored: 0, keptModified: 0, keptProtectedMedia: 3, keptInUse: 0, alreadyDeleted: 0 },
            quality_profile: { removed: 1, restored: 0, keptModified: 1, keptProtectedMedia: 0, keptInUse: 1, alreadyDeleted: 0 },
        },
    };
    const undoBatch = mock(async () => undoReport);

    const api = makeApi({
        listSnapshots: mock(async () => [makeSnapshot({ id: 1 })]),
        preview: mock(async () => makePreview()),
        apply: mock(async () => applyingBatch),
        getBatch,
        undoBatch,
    });

    const el = await mount(api, 10);
    btn(el, 'Review & choose')!.click();
    await settle(el);
    btn(el, 'Import selected')!.click();
    await settle(el);

    // Immediately shows applying title progress
    expect(text(el)).toContain('Importing titles: 2 of 5 (3 remaining)');

    // Wait for polling to reach terminal 'completed' state
    await new Promise(r => setTimeout(r, 60));
    await settle(el);
    expect(polls).toBeGreaterThanOrEqual(2);
    expect(text(el)).toContain('Completed');
    expect(text(el)).toContain('Quality profiles');

    // Persistent secrets checklist with all 5 Settings deep links
    expect(text(el)).toContain('Finish setup — secrets needing re-entry');
    const hrefs = [...root(el).querySelectorAll('a')].map(a => a.getAttribute('href'));
    expect(hrefs).toContain(SETTINGS_PATHS.indexers);
    expect(hrefs).toContain(SETTINGS_PATHS.connections);
    expect(hrefs).toContain(SETTINGS_PATHS.notifications);
    expect(hrefs).toContain(SETTINGS_PATHS.lists);
    expect(hrefs).toContain(SETTINGS_PATHS.subtitles);

    // Click Undo import -> opens ds-sheet confirmation, does not call API yet
    btn(el, 'Undo import')!.click();
    await settle(el);
    expect(undoBatch).not.toHaveBeenCalled();
    const sheetText = root(el).querySelector('ds-sheet.undo-confirm')!.textContent!.replace(/\s+/g, ' ');
    expect(sheetText).toContain('user-modified rows, files on disk, and verified media records are never removed');

    // Confirm undo -> calls undoBatch and renders full UndoReport counts
    btn(el, 'Confirm undo')!.click();
    await settle(el);
    expect(undoBatch).toHaveBeenCalledWith(10);

    const reportText = text(el);
    expect(reportText).toContain('Undo complete for import #10');
    expect(reportText).toContain('8 Removed');
    expect(reportText).toContain('1 Restored');
    expect(reportText).toContain('2 Kept (modified)');
    expect(reportText).toContain('3 Kept (protected media)');
    expect(reportText).toContain('1 Kept (in use)');
    expect(reportText).toContain('1 Already deleted');
    expect(reportText).toContain('3 kept (protected media)');
    // Undone batch no longer shows secrets checklist
    expect(reportText).not.toContain('Finish setup — secrets needing re-entry');
});

test('Step 3: undo failure stays in confirmation sheet and shows error alert', async () => {
    const undoBatch = mock(async () => {
        throw new Error(JSON.stringify({ message: 'batch is still applying' }));
    });
    const api = makeApi({
        listBatches: mock(async () => [makeBatch({ id: 22 })]),
        undoBatch,
    });
    const el = await mount(api);

    // Switch directly to Step 3 (Progress & history)
    const tabs = [...root(el).querySelectorAll('button[role="tab"]')] as HTMLButtonElement[];
    tabs[2].click();
    await settle(el);

    btn(el, 'Undo import #22')!.click();
    await settle(el);
    btn(el, 'Confirm undo')!.click();
    await settle(el);

    expect(undoBatch).toHaveBeenCalledWith(22);
    expect(root(el).querySelector('ds-sheet.undo-confirm [role="alert"]')?.textContent?.trim()).toBe('batch is still applying');
});
