import { afterEach, beforeEach, expect, test } from 'bun:test';
import { API } from './api';
import type { Selection } from '../types';

type Call = { url: string; method: string; headers: Record<string, string>; body: unknown };

const realFetch = globalThis.fetch;
let calls: Call[] = [];
const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { 'content-type': 'application/json' } });

beforeEach(() => {
    calls = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init: RequestInit = {}) => {
        calls.push({
            url: String(input),
            method: init.method ?? 'GET',
            headers: { ...(init.headers as Record<string, string> | undefined) },
            body: init.body ?? null,
        });
        return json({});
    }) as unknown as typeof fetch;
});

afterEach(() => { globalThis.fetch = realFetch; });

test('snapshot endpoints use the migration routes and JSON bodies', async () => {
    await API.migration.listSnapshots();
    expect(calls[0]).toMatchObject({ url: '/api/admin/migration/snapshots', method: 'GET' });

    const live = { sourceApp: 'radarr' as const, url: 'http://radarr:7878', apiKey: 'KEY' };
    await API.migration.captureLiveSnapshot(live);
    expect(calls[1]).toMatchObject({ url: '/api/admin/migration/snapshots/live', method: 'POST' });
    expect(calls[1].headers['Content-Type']).toBe('application/json');
    expect(JSON.parse(String(calls[1].body))).toEqual(live);

    await API.migration.getSnapshot(4);
    expect(calls[2]).toMatchObject({ url: '/api/admin/migration/snapshots/4', method: 'GET' });

    await API.migration.deleteSnapshot(4);
    expect(calls[3]).toMatchObject({ url: '/api/admin/migration/snapshots/4', method: 'DELETE' });
});

test('archive upload sends multipart FormData without overriding the boundary', async () => {
    const file = new File(['zip-bytes'], 'radarr.zip', { type: 'application/zip' });
    await API.migration.uploadArchiveSnapshot('radarr', file);
    const call = calls[0];
    expect(call).toMatchObject({ url: '/api/admin/migration/snapshots/archive', method: 'POST' });
    expect(call.headers['Content-Type']).toBeUndefined();
    const form = call.body as FormData;
    expect(form).toBeInstanceOf(FormData);
    expect(form.get('sourceApp')).toBe('radarr');
    expect((form.get('file') as File).name).toBe('radarr.zip');
});

test('preview and apply post their JSON contracts', async () => {
    await API.migration.preview([1, 2], [{ oldRoot: '/data/movies', newRoot: '/media/movies' }]);
    expect(calls[0]).toMatchObject({ url: '/api/admin/migration/preview', method: 'POST' });
    expect(JSON.parse(String(calls[0].body))).toEqual({
        snapshotIds: [1, 2],
        rootMappings: [{ oldRoot: '/data/movies', newRoot: '/media/movies' }],
    });

    const selection: Selection = {
        snapshotIds: [1], includeCustomFormats: true, includeQualityProfiles: true, includeRootFolders: false,
        includeNaming: false, includeExclusions: false, includeBlocklist: false, includeImportLists: false,
        includeIndexers: true, includeRemotePathMappings: false, includeNotifications: false,
        includeSubtitleProfiles: false, includeMovies: false, includeShows: false,
    };
    await API.migration.apply(selection);
    expect(calls[1]).toMatchObject({ url: '/api/admin/migration/apply', method: 'POST' });
    expect(JSON.parse(String(calls[1].body))).toEqual(selection);
});

test('batch endpoints list, load, and undo', async () => {
    await API.migration.listBatches();
    await API.migration.getBatch(9);
    await API.migration.undoBatch(9);
    expect(calls.map(c => `${c.method} ${c.url}`)).toEqual([
        'GET /api/admin/migration/batches',
        'GET /api/admin/migration/batches/9',
        'POST /api/admin/migration/batches/9/undo',
    ]);
    expect(JSON.parse(String(calls[2].body))).toEqual({});
});
