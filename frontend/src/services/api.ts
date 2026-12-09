import { APIKey, APIKeyScope, AuthResponse, CandidateReservoirEntry, ImportList, ImportListExclusion, ImportListInput, TraktStatus, MediaFolders, DownloadRow, EpisodeOperations, IndexerDefault, SeerrHealth, SeerrIntegration, SeerrIntegrationDiagnostic, ManagedIndexer, ManagedIndexerInput, MovieOperations, MovieRemovalOperation, MovieRemovalOptions, QbittorrentConnection, QbittorrentHealth, SearchQueryAttempt, Show, ShowDetail, ShowOperations, ShowTimeline, SubtitleAssignment, SubtitleCandidate, SubtitleEvaluation, SubtitleOwnerMedia, SubtitleProfile, SubtitleProfileInput, SubtitleProvider, SubtitleProviderHealth, SubtitleDiagnostics, PathCheck, PathMapping, LibraryImportItem, LibraryImportOverview, LibraryImportRequest, CutoffUnmetRecord, MinimumAvailability, Movie, BackupEntry, BackupList, BackupSettings, LayoutMediaType, NamingConfig, NamingPreview, NamingState, RenameJob, RenameItem, RootFolder } from "../types";
import type { Batch, LiveSourceRequest, MigrationAPI, Preview, RootPathMapping, Selection, Snapshot, SourceApp, UndoReport } from "../types";

const BASE_URL = '/api';

// Auth endpoints answer failures with a JSON message, never a redirect to sign in.
async function authPost(path: string, body: unknown): Promise<AuthResponse> {
    try {
        const response = await fetch(`/api/auth/${path}`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            credentials: 'include',
            body: JSON.stringify(body)
        });
        const data = await response.json().catch(() => ({})) as Partial<AuthResponse>;
        return { authenticated: false, ...data, message: data.message || (response.ok ? undefined : `Request failed (${response.status})`) };
    } catch {
        return { authenticated: false, message: 'Could not reach ArrGo. Try again in a moment.' };
    }
}

const providerErrors = { 503: 'Subtitle provider is unavailable. ArrGo will retry.' };

// Go encodes empty lists as null; the view always gets arrays.
function importOverview(o: LibraryImportOverview): LibraryImportOverview {
    return {
        ...o,
        roots: { movies: o.roots?.movies ?? [], shows: o.roots?.shows ?? [] },
        summary: o.summary ?? {},
        items: (o.items ?? []).map(importItem),
    };
}
const importItem = (i: LibraryImportItem): LibraryImportItem => ({ ...i, alternatives: i.alternatives ?? [] });

function indexerWriteBody(indexer: ManagedIndexerInput): Omit<ManagedIndexerInput, 'apiKey' | 'cookie'> & Partial<Pick<ManagedIndexerInput, 'apiKey' | 'cookie'>> {
    const { apiKey, cookie, ...configuration } = indexer;
    return {
        ...configuration,
        ...(apiKey ? { apiKey } : {}),
        ...(cookie ? { cookie } : {})
    };
}

export const API = {
    async request<T>(endpoint: string, options: RequestInit = {}, acceptedErrorStatuses: number[] = [], errorMessages: Record<number, string> = {}): Promise<T> {
        const url = `${BASE_URL}${endpoint}`;

        const combinedHeaders = {
            'Content-Type': 'application/json',
            ...(options.headers || {})
        };

        const requestOptions: RequestInit = {
            credentials: 'include',
            ...options,
            headers: combinedHeaders
        };

        try {
            const response = await fetch(url, requestOptions);

            if (response.status === 401) {
                window.location.hash = '#login';
                throw new Error('Unauthorized');
            }

            if (!response.ok && !acceptedErrorStatuses.includes(response.status)) {
                const text = await response.text();
                throw new Error(errorMessages[response.status] || text || `HTTP error! status: ${response.status}`);
            }

            const contentType = response.headers.get("content-type");
            if (contentType && contentType.indexOf("application/json") !== -1) {
                return await response.json();
            } else {
                return (await response.text()) as unknown as T;
            }
        } catch (error) {
            console.error('API request failed:', error);
            throw error;
        }
    },

    auth: {
        async login(username: string, password: string): Promise<AuthResponse> {
            try {
                const response = await fetch('/api/auth/login', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    credentials: 'include',
                    body: JSON.stringify({ username, password })
                });
                return await response.json();
            } catch (e) {
                console.error(e);
                return { authenticated: false, message: 'Network error' };
            }
        },

        async logout(): Promise<any> {
            return fetch('/api/auth/logout', {
                method: 'POST',
                credentials: 'include'
            }).then(r => r.json());
        },

        async check(): Promise<AuthResponse> {
            return fetch('/api/auth/check', {
                credentials: 'include'
            }).then(r => r.json());
        },

        // Works only while no account exists; signs the new admin in.
        setup(username: string, password: string): Promise<AuthResponse> {
            return authPost('setup', { username, password });
        },

        changePassword(currentPassword: string, newPassword: string): Promise<AuthResponse> {
            return authPost('password', { currentPassword, newPassword });
        }
    },

    settings: {
        tmdb(): Promise<{ configured: boolean }> { return API.get('/admin/settings/tmdb'); },
        // The server checks the key with TMDb and saves it only if TMDb accepts it.
        saveTmdb(apiKey: string): Promise<{ configured: boolean }> {
            return API.request('/admin/settings/tmdb', { method: 'PUT', body: JSON.stringify({ apiKey }) });
        },
        media(): Promise<MediaFolders> { return API.get('/admin/settings/media'); },
        saveMedia(folders: MediaFolders): Promise<MediaFolders> {
            return API.request('/admin/settings/media', { method: 'PUT', body: JSON.stringify(folders) });
        },
        apiKeys(): Promise<{ apiKeys: APIKey[] }> { return API.get('/admin/settings/api-keys'); },
        createAPIKey(name: string, scopes: APIKeyScope[]): Promise<{ apiKey: string; key: APIKey }> {
            return API.post('/admin/settings/api-keys', { name, scopes });
        },
        revokeAPIKey(id: number): Promise<unknown> { return API.post(`/admin/settings/api-keys/${id}/revoke`, {}); },
        bootstrapAPIKey(): Promise<{ created?: boolean; apiKey?: string; key?: APIKey }> { return API.post('/admin/settings/api-keys/bootstrap', {}); },
        regenerateApiKey(): Promise<{ apiKey: string; key: APIKey }> { return API.post('/admin/settings/api-key/regenerate', {}); },
        availability(): Promise<{ delayDays: number }> { return API.get('/admin/settings/availability'); },
        saveAvailability(delayDays: number): Promise<{ delayDays: number }> {
            return API.request('/admin/settings/availability', { method: 'PUT', body: JSON.stringify({ delayDays }) });
        },
        completeSetup(): Promise<unknown> { return API.post('/admin/settings/setup-complete', {}); }
    },

    layout: {
        rootFolders(mediaType?: LayoutMediaType): Promise<RootFolder[]> {
            return API.get(`/admin/rootfolders${mediaType ? `?mediaType=${mediaType}` : ''}`);
        },
        addRootFolder(mediaType: LayoutMediaType, path: string): Promise<RootFolder> { return API.post('/admin/rootfolders', { mediaType, path }); },
        removeRootFolder(id: number): Promise<unknown> { return API.delete(`/admin/rootfolders/${id}`); },
        naming(): Promise<NamingState> { return API.get('/admin/naming'); },
        saveNaming(config: NamingConfig): Promise<unknown> { return API.request('/admin/naming', { method: 'PUT', body: JSON.stringify(config) }); },
        previewNaming(config: NamingConfig): Promise<NamingPreview> { return API.post('/admin/naming/preview', config); },
        renamePreview(mediaType: LayoutMediaType, titleId = 0): Promise<{ items: RenameItem[] }> { return API.post('/admin/rename/preview', { mediaType, titleId }); },
        rename(mediaType: LayoutMediaType, titleId = 0): Promise<RenameJob> { return API.post('/admin/rename', { mediaType, titleId }); },
        renameJob(id: number | string): Promise<RenameJob> { return API.get(`/admin/rename/jobs/${id}`); },
        move(mediaType: LayoutMediaType, id: number, rootFolderPath: string): Promise<RenameJob> {
            return API.post(mediaType === 'movie' ? `/admin/movie/${id}/move` : `/admin/shows/${id}/move`, { rootFolderPath });
        },
        backups(): Promise<BackupList> { return API.get('/admin/backups'); },
        createBackup(): Promise<BackupEntry> { return API.post('/admin/backups', {}); },
        deleteBackup(name: string): Promise<unknown> { return API.delete(`/admin/backups/${encodeURIComponent(name)}`); },
        backupUrl: (name: string) => `${BASE_URL}/admin/backups/${encodeURIComponent(name)}/download`,
        saveBackupSettings(settings: BackupSettings): Promise<unknown> { return API.request('/admin/backups/settings', { method: 'PUT', body: JSON.stringify(settings) }); },
        // Multipart: the browser sets the boundary, so this bypasses the JSON content type request() forces.
        async restoreBackup(file: File): Promise<{ restarting: boolean }> {
            const body = new FormData();
            body.append('file', file);
            const response = await fetch(`${BASE_URL}/admin/backups/restore`, { method: 'POST', credentials: 'include', body });
            if (response.status === 401) { window.location.hash = '#login'; throw new Error('Unauthorized'); }
            if (!response.ok) throw new Error((await response.text()) || `Restore failed (${response.status})`);
            return response.json();
        },
    },

    migration: {
        listSnapshots(): Promise<Snapshot[]> {
            return API.get<Snapshot[]>('/admin/migration/snapshots');
        },

        captureLiveSnapshot(request: LiveSourceRequest): Promise<Snapshot> {
            return API.post('/admin/migration/snapshots/live', request);
        },

        // Multipart: the browser sets the boundary, so this bypasses the JSON content type request() forces.
        async uploadArchiveSnapshot(sourceApp: SourceApp, file: File): Promise<Snapshot> {
            const body = new FormData();
            body.append('sourceApp', sourceApp);
            body.append('file', file);
            const response = await fetch(`${BASE_URL}/admin/migration/snapshots/archive`, { method: 'POST', credentials: 'include', body });
            if (response.status === 401) { window.location.hash = '#login'; throw new Error('Unauthorized'); }
            if (!response.ok) throw new Error((await response.text()) || `Upload failed (${response.status})`);
            return response.json();
        },

        getSnapshot(id: number): Promise<Snapshot> {
            return API.get(`/admin/migration/snapshots/${id}`);
        },

        deleteSnapshot(id: number): Promise<void> {
            return API.delete<void>(`/admin/migration/snapshots/${id}`);
        },

        preview(snapshotIds: number[], rootMappings?: RootPathMapping[]): Promise<Preview> {
            return API.post('/admin/migration/preview', { snapshotIds, rootMappings });
        },

        apply(selection: Selection): Promise<Batch> {
            return API.post('/admin/migration/apply', selection);
        },

        listBatches(): Promise<Batch[]> {
            return API.get<Batch[]>('/admin/migration/batches');
        },

        getBatch(id: number): Promise<Batch> {
            return API.get(`/admin/migration/batches/${id}`);
        },

        undoBatch(id: number): Promise<UndoReport> {
            return API.post(`/admin/migration/batches/${id}/undo`, {});
        }
    } as MigrationAPI,

    async get<T>(path: string): Promise<T> {
        return this.request<T>(path, { method: 'GET' });
    },

    async post<T>(path: string, data: any): Promise<T> {
        return this.request<T>(path, {
            method: 'POST',
            body: JSON.stringify(data)
        });
    },

    async delete<T>(path: string): Promise<T> {
        return this.request<T>(path, { method: 'DELETE' });
    },

    indexers: {
        async list(): Promise<ManagedIndexer[]> {
            return API.get<ManagedIndexer[]>('/admin/indexers');
        },

        async defaults(): Promise<IndexerDefault[]> {
            return API.get<IndexerDefault[]>('/admin/indexers/defaults');
        },

        async create(indexer: ManagedIndexerInput): Promise<ManagedIndexer> {
            return API.request<ManagedIndexer>('/admin/indexers', {
                method: 'POST',
                body: JSON.stringify(indexerWriteBody(indexer))
            });
        },

        async update(id: number, indexer: ManagedIndexerInput): Promise<ManagedIndexer> {
            return API.request<ManagedIndexer>(`/admin/indexers/${id}`, {
                method: 'PUT',
                body: JSON.stringify(indexerWriteBody(indexer))
            });
        },

        async remove(id: number): Promise<void> {
            await API.delete<void>(`/admin/indexers/${id}`);
        },

        async test(id: number): Promise<ManagedIndexer> {
            return API.request<ManagedIndexer>(`/admin/indexers/${id}/test`, {
                method: 'POST'
            }, [503]);
        }
    },

    importLists: {
        async list(): Promise<ImportList[]> { return (await API.get<ImportList[] | null>('/admin/importlists/lists')) ?? []; },
        create(input: ImportListInput): Promise<ImportList> { return API.post('/admin/importlists/lists', input); },
        update(id: number, input: ImportListInput): Promise<ImportList> { return API.request(`/admin/importlists/lists/${id}`, { method: 'PUT', body: JSON.stringify(input) }); },
        remove(id: number): Promise<void> { return API.delete(`/admin/importlists/lists/${id}`); },
        sync(id: number): Promise<ImportList> { return API.post(`/admin/importlists/lists/${id}/sync`, {}); },
        exclusions: {
            async list(): Promise<ImportListExclusion[]> { return (await API.get<ImportListExclusion[] | null>('/admin/importlists/exclusions')) ?? []; },
            add(input: Pick<ImportListExclusion, 'mediaType' | 'tmdbId' | 'tvdbId' | 'title'>): Promise<ImportListExclusion> { return API.post('/admin/importlists/exclusions', input); },
            remove(id: number): Promise<void> { return API.delete(`/admin/importlists/exclusions/${id}`); }
        },
        trakt: {
            status(): Promise<TraktStatus> { return API.get('/admin/importlists/trakt'); },
            save(clientId: string, clientSecret: string): Promise<TraktStatus> { return API.request('/admin/importlists/trakt', { method: 'PUT', body: JSON.stringify({ clientId, clientSecret }) }); },
            startDevice(): Promise<TraktStatus> { return API.post('/admin/importlists/trakt/device', {}); },
            poll(): Promise<TraktStatus> { return API.post('/admin/importlists/trakt/device/poll', {}); },
            disconnect(): Promise<TraktStatus> { return API.delete('/admin/importlists/trakt'); }
        },
        plex: {
            status(): Promise<{ configured: boolean }> { return API.get('/admin/importlists/plex'); },
            save(token: string): Promise<{ configured: boolean }> { return API.request('/admin/importlists/plex', { method: 'PUT', body: JSON.stringify({ token }) }); },
            remove(): Promise<{ configured: boolean }> { return API.delete('/admin/importlists/plex'); }
        }
    },

    subtitles: {
        status(): Promise<SubtitleDiagnostics> { return API.get('/admin/subtitles/status'); },
        profiles: {
            async list(): Promise<SubtitleProfile[]> { return (await API.get<SubtitleProfile[] | null>('/admin/subtitles/profiles')) ?? []; },
            create(input: SubtitleProfileInput): Promise<SubtitleProfile> { return API.post('/admin/subtitles/profiles', input); },
            update(id: number, input: SubtitleProfileInput): Promise<SubtitleProfile> {
                return API.request(`/admin/subtitles/profiles/${id}`, { method: 'PUT', body: JSON.stringify(input) });
            },
            remove(id: number, reassignTo?: number): Promise<void> {
                return API.delete(`/admin/subtitles/profiles/${id}${reassignTo ? `?reassignTo=${reassignTo}` : ''}`);
            },
            async setDefault(id: number): Promise<SubtitleProfile[]> {
                return (await API.request<SubtitleProfile[] | null>(`/admin/subtitles/profiles/${id}/default`, { method: 'PUT' })) ?? [];
            }
        },
        providers: {
            async list(): Promise<SubtitleProvider[]> { return (await API.get<SubtitleProvider[] | null>('/admin/subtitles/providers')) ?? []; },
            update(input: SubtitleProvider): Promise<SubtitleProvider> { return API.request('/admin/subtitles/providers', { method: 'PUT', body: JSON.stringify(input) }); },
            test(id: number): Promise<SubtitleProviderHealth> { return API.post(`/admin/subtitles/providers/${id}/test`, {}); }
        },
		assignments: {
			get(ownerKind: string, ownerId: number): Promise<SubtitleAssignment> { return API.get(`/admin/subtitles/assignments/${encodeURIComponent(ownerKind)}/${ownerId}`); }
			, set(ownerKind: string, ownerId: number, profileId: number): Promise<void> { return API.request('/admin/subtitles/assignments', { method: 'PUT', body: JSON.stringify({ ownerKind, ownerId, profileId, monitored: true }) }); }
			, monitor(ownerKind: string, ownerId: number, monitored: boolean): Promise<void> { return API.request(`/admin/subtitles/assignments/${encodeURIComponent(ownerKind)}/${ownerId}`, { method: 'PATCH', body: JSON.stringify({ monitored }) }, [], providerErrors); }
		},
        media: {
            async list(ownerKind: string, ownerId: number): Promise<SubtitleOwnerMedia[]> { return (await API.get<SubtitleOwnerMedia[] | null>(`/admin/subtitles/owners/${encodeURIComponent(ownerKind)}/${ownerId}/media`)) ?? []; },
            async candidates(mediaId: number): Promise<SubtitleCandidate[]> { return (await API.get<SubtitleCandidate[] | null>(`/admin/subtitles/media/${mediaId}/candidates`)) ?? []; },
            evaluate(mediaId: number, profileId?: number): Promise<SubtitleEvaluation> { return API.request(`/admin/subtitles/media/${mediaId}/evaluate`, { method: 'POST', body: JSON.stringify(profileId ? { profileId } : {}) }, [], providerErrors); },
            async search(mediaId: number, providerId?: number, profileId?: number): Promise<SubtitleCandidate[]> { return (await API.request<SubtitleCandidate[] | null>(`/admin/subtitles/media/${mediaId}/search`, { method: 'POST', body: JSON.stringify({ ...(providerId ? { providerId } : {}), ...(profileId ? { profileId } : {}) }) }, [], providerErrors)) ?? []; },
            download(mediaId: number, candidateId: number): Promise<{ path: string }> { return API.request(`/admin/subtitles/media/${mediaId}/candidates/${candidateId}/download`, { method: 'POST', body: '{}' }, [], providerErrors); },
            override(mediaId: number, candidateId: number, actor?: string): Promise<{ path: string }> { return API.request(`/admin/subtitles/media/${mediaId}/candidates/${candidateId}/override`, { method: 'POST', body: JSON.stringify({ actor }) }, [], providerErrors); },
            remove(fileId: number): Promise<void> { return API.delete(`/admin/subtitles/files/${fileId}`); }
        }
    },

    fulfillment: {
        history(intentId: number): Promise<SearchQueryAttempt[]> {
            return API.get<SearchQueryAttempt[]>(`/admin/fulfillment/intents/${intentId}/search-history`);
        },

        reservoir(intentId: number): Promise<CandidateReservoirEntry[]> {
            return API.get<CandidateReservoirEntry[]>(`/admin/fulfillment/intents/${intentId}/reservoir`);
        },

        search(intentId: number): Promise<unknown> {
            return API.post(`/admin/fulfillment/intents/${intentId}/search`, { trigger: 'manual' });
        },

        refresh(intentId: number): Promise<unknown> {
            return API.post(`/admin/fulfillment/intents/${intentId}/refresh`, { trigger: 'manual' });
        }
    },

		downloads: {
			list(scope: 'active' | 'recent' | 'all'): Promise<DownloadRow[]> { return API.get(`/admin/downloads?scope=${scope}`); },
		},

		wanted: {
			cutoff(): Promise<{ records: CutoffUnmetRecord[] | null; total: number }> { return API.get('/admin/wanted/cutoff?kind=all'); },
			searchCutoff(intentId: number): Promise<{ grabbed: boolean }> { return API.post('/admin/wanted/cutoff/search', { intentId }); },
			searchAllCutoff(): Promise<{ queued: number }> { return API.post('/admin/wanted/cutoff/search', { all: true }); },
		},

		movies: {
		operations(id: number): Promise<MovieOperations> { return API.get(`/admin/movie/${id}/operations`); },
		setAvailability(id: number, minimumAvailability: MinimumAvailability): Promise<Movie> {
			return API.request(`/admin/movie/${id}/availability`, { method: 'PUT', body: JSON.stringify({ minimumAvailability }) });
		},
		operate(id: number, action: string, version: number, candidateRank?: number): Promise<MovieOperations> {
			return API.request(`/admin/movie/${id}/operations/${action}`, {
				method: 'POST',
				body: JSON.stringify({ version, idempotencyKey: crypto.randomUUID(), ...(candidateRank ? { candidateRank } : {}) })
			}, [], { 409: 'movie operation target is stale' });
		},
        removalPreview(id: number, options: MovieRemovalOptions): Promise<MovieRemovalOperation> {
            return API.post(`/admin/movie/${id}/removal-preview`, options);
        },
        executeRemoval(id: number, confirmationToken: string): Promise<MovieRemovalOperation> {
            return API.post(`/admin/movie/removal-operations/${id}/execute`, { confirmationToken });
        }
    },

		shows: {
		list(): Promise<Show[]> { return API.get(`/admin/shows`); },
		lookup(term: string): Promise<Show[]> { return API.get(`/admin/shows/lookup?term=${encodeURIComponent(term)}`); },
		get(id: number): Promise<ShowDetail> { return API.get(`/admin/shows/${id}`); },
		monitoring(id: number, body: { mode: string; startFromSeason?: number; startFromEpisode?: number; nextCount?: number }): Promise<ShowDetail> { return API.post(`/admin/shows/${id}/monitoring`, body); },
		monitorEpisodes(id: number, body: { episodeIds?: number[]; season?: number; from?: number; to?: number; monitored: boolean }): Promise<ShowDetail> { return API.post(`/admin/shows/${id}/episodes/monitor`, body); },
		readiness(id: number): Promise<unknown> { return API.get(`/admin/shows/${id}/readiness`); },
		remove(id: number, opts: { deleteFiles: boolean; cancelSeerr: boolean }): Promise<{ warnings: string[] }> { return API.request(`/admin/shows/${id}?deleteFiles=${opts.deleteFiles}&cancelSeerr=${opts.cancelSeerr}`, { method: 'DELETE' }); },
		showOperations(id: number): Promise<ShowOperations> { return API.get(`/admin/shows/${id}/operations`); },
		showTimeline(id: number): Promise<ShowTimeline> { return API.get(`/admin/shows/${id}/timeline`); },
		episodeOperations(id: number, season: number, episode: number): Promise<EpisodeOperations> { return API.get(`/admin/shows/${id}/seasons/${season}/episodes/${episode}/operations`); },
		applyEpisodeOperation(id: number, season: number, episode: number, action: string, version: number, candidateRank?: number): Promise<EpisodeOperations> {
			return API.request(`/admin/shows/${id}/seasons/${season}/episodes/${episode}/operations/${action}`, {
				method: 'POST',
				body: JSON.stringify({ version, idempotencyKey: crypto.randomUUID(), ...(candidateRank ? { candidateRank } : {}) })
			}, [], { 409: 'episode operation target is stale' });
		},
		cancelSeason(id: number, season: number): Promise<void> { return API.post(`/admin/shows/${id}/seasons/${season}/cancel`, {}); },
		cancelShow(id: number): Promise<void> { return API.post(`/admin/shows/${id}/cancel`, {}); },
	},

	libraryImport: {
        async overview(): Promise<LibraryImportOverview> { return importOverview(await API.get('/admin/library-import')); },
        async scan(): Promise<LibraryImportOverview> { return importOverview(await API.post('/admin/library-import/scan', {})); },
        // Matches a batch per call; the caller repeats until remaining is 0.
        match(): Promise<{ matched: number; remaining: number }> {
            return API.request('/admin/library-import/match', { method: 'POST', body: '{}' }, [], { 503: 'TMDb is not set up or not reachable, so ArrGo cannot match titles right now.' });
        },
        async update(id: number, change: { tmdbId?: number; skip?: boolean }): Promise<LibraryImportItem> {
            return importItem(await API.request(`/admin/library-import/items/${id}`, { method: 'PATCH', body: JSON.stringify(change) }, [],
                { 404: 'This folder is gone. Scan again.', 409: 'This title is importing right now, so it cannot change.' }));
        },
        import(request: LibraryImportRequest): Promise<{ queued: number }> { return API.post('/admin/library-import/import', request); },
    },

	seerr: {
        reconcile(): Promise<{ state: string }> { return API.post('/admin/seerr/reconcile', {}); },
        status(): Promise<{ configured: boolean; integration?: SeerrIntegration; health?: SeerrHealth }> { return API.get('/admin/seerr'); },
        update(input: Partial<SeerrIntegration> & { apiKey?: string; revision: number }): Promise<SeerrIntegration> { return API.request('/admin/seerr', { method: 'PUT', body: JSON.stringify(input) }); },
        test(input?: Partial<SeerrIntegration> & { apiKey?: string }): Promise<SeerrHealth> {
            // With no input the server tests the saved integration instead of a draft.
            return API.post('/admin/seerr/test', input ?? {});
        },
        diagnostics(): Promise<SeerrIntegrationDiagnostic[]> { return API.get('/admin/seerr/diagnostics'); }
    },

    qbittorrent: {
        status(): Promise<{ configured: boolean; connection?: QbittorrentConnection }> { return API.get('/admin/qbittorrent'); },
        update(input: Partial<QbittorrentConnection> & { apiKey?: string; revision: number }): Promise<QbittorrentConnection> { return API.request('/admin/qbittorrent', { method: 'PUT', body: JSON.stringify(input) }); },
        test(input?: Partial<QbittorrentConnection> & { apiKey?: string }): Promise<QbittorrentHealth> {
            // With no input the server tests the saved connection instead of a draft.
            return API.post('/admin/qbittorrent/test', input ?? {});
        }
    },

    downloader: {
        pathMappings(): Promise<{ mappings: PathMapping[] | null }> { return API.get('/admin/downloader/path-mappings'); },
        savePathMappings(mappings: PathMapping[]): Promise<{ mappings: PathMapping[] | null }> {
            return API.request('/admin/downloader/path-mappings', { method: 'PUT', body: JSON.stringify({ mappings }) });
        },
        pathCheck(): Promise<PathCheck> { return API.get('/admin/downloader/path-check'); }
    },

    async login(username: string, password: string) {
        return this.auth.login(username, password);
    },

    async logout() {
        return this.auth.logout();
    },

    async checkAuth() {
        return this.auth.check();
    }
};

export default API;
