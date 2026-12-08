import type { Notification, QbittorrentConnection, SeerrIntegration } from '../../../types';
import { isHttpUrl } from './form';
import { ALL_EVENTS, CHANNELS, fieldDefault, isSavedSecret } from './channels';
import type { ChannelType, EventKey } from './channels';
import type { Errors } from './form';

export type { ChannelType } from './channels';

export interface EventDef { key: EventKey; label: string; help?: string }

// The common events come first; the rest sit behind "More events". They cover
// movies and episodes alike, so labels say "title".
export const CORE_EVENTS: EventDef[] = [
    { key: 'onGrab', label: 'A release is chosen', help: 'Sent when a download is picked and started.' },
    { key: 'onImport', label: 'A title is imported' },
    { key: 'onUpgrade', label: 'A title is upgraded' },
    { key: 'onDownloadFailure', label: 'A download failed' },
    { key: 'onManualInteractionRequired', label: 'A download needs your attention', help: 'Sent when ArrGo cannot finish an import on its own.' },
];
export const MORE_EVENTS: EventDef[] = [
    { key: 'onRename', label: 'Files are renamed' },
    { key: 'onMovieAdded', label: 'A title is added' },
    { key: 'onMovieDelete', label: 'A title is removed' },
    { key: 'onMovieFileDelete', label: 'A file is deleted' },
    { key: 'onMovieFileDeleteForUpgrade', label: 'A file is replaced by an upgrade' },
    { key: 'onHealthIssue', label: 'A health problem appears' },
    { key: 'includeHealthWarnings', label: 'Include health warnings, not only errors' },
    { key: 'onApplicationUpdate', label: 'ArrGo is updated' },
];

export const visibleEvents = (type: ChannelType, events: EventDef[]) => events.filter(ev => !CHANNELS[type].hidden?.includes(ev.key));
export const channelLabel = (n: Notification) => CHANNELS[n.implementation]?.label ?? n.implementation;

// A paused channel that never had its secrets saved is waiting for re-entry
// (for example one imported by Migration), so the row says so.
export const channelNeedsSecret = (n: Notification) =>
    (CHANNELS[n.implementation]?.fields ?? []).some(f => f.kind === 'password' && f.required && !isSavedSecret(n, f));

export function channelCue(n: Notification): string {
    if (n.enabled) return '';
    return channelNeedsSecret(n) ? 'Off · Needs secret' : 'Off';
}

// Number inputs arrive as text; whole numbers are stored as numbers, anything
// else stays text so validation can point at it.
export const numberInput = (v: string) => /^-?\d+$/.test(v.trim()) ? Number(v) : v;

export function newChannel(type: ChannelType = 'Discord', keep?: Partial<Notification>): Notification {
    const def = CHANNELS[type];
    const events = Object.fromEntries(ALL_EVENTS.map(k => [k, def.events.includes(k)])) as Record<EventKey, boolean>;
    return {
        name: keep?.name ?? '',
        implementation: type,
        config: Object.fromEntries(def.fields.map(f => [f.key, fieldDefault(f)])),
        enabled: keep?.enabled ?? true,
        tags: keep?.tags ?? '',
        ...events,
    };
}

// A saved channel as an editable copy. Secrets are blanked (a blank secret
// means "keep what is stored"), missing keys get their defaults, and a select
// value the form cannot show falls back to its default so what is shown is
// what is saved.
export function channelSeed(n: Notification): Notification {
    const copy: Notification = JSON.parse(JSON.stringify(n));
    copy.config = copy.config ?? {};
    if (typeof copy.enabled !== 'boolean') copy.enabled = true;
    for (const f of CHANNELS[n.implementation]?.fields ?? []) {
        const v = copy.config[f.key];
        if (f.kind === 'password') copy.config[f.key] = '';
        else if (v === undefined || v === null) copy.config[f.key] = fieldDefault(f);
        else if (f.options && !f.options.some(o => o.value === v)) copy.config[f.key] = fieldDefault(f);
    }
    return copy;
}

// What the API takes: savedSecrets is view-only, and the backend decodes
// numbers only as JSON numbers, so an emptied number field sends its default.
export function channelPayload(n: Notification): Notification {
    const { savedSecrets: _, ...body } = n;
    const config = { ...body.config };
    for (const f of CHANNELS[n.implementation]?.fields ?? []) {
        if (f.kind !== 'number') continue;
        const v = String(config[f.key] ?? '').trim();
        config[f.key] = v === '' ? fieldDefault(f) : numberInput(v);
    }
    return { ...body, config };
}

export function validateChannel(n: Notification): Errors {
    const e: Errors = {};
    const def = CHANNELS[n.implementation];
    const cfg = n.config ?? {};
    if (!n.name.trim()) e.name = 'Give this channel a name.';
    if (!def) return e;
    for (const f of def.fields) {
        const v = typeof cfg[f.key] === 'string' ? String(cfg[f.key]).trim() : cfg[f.key];
        if (v === undefined || v === null || v === '') {
            if (f.required && !isSavedSecret(n, f)) e[f.key] = `Enter the ${f.label.toLowerCase()}.`;
        } else if (f.kind === 'url' && !isHttpUrl(String(v))) {
            e[f.key] = 'Enter a full address starting with http:// or https://.';
        } else if (f.kind === 'number' && !(Number.isInteger(Number(v)) && Number(v) >= (f.min ?? -Infinity) && Number(v) <= (f.max ?? Infinity))) {
            e[f.key] = `Use a whole number from ${f.min} to ${f.max}.`;
        } else if (f.validate) {
            const msg = f.validate(String(v));
            if (msg) e[f.key] = msg;
        }
    }
    return { ...def.check?.(cfg, n.savedSecrets ?? []), ...e };
}

// Saved channels come back with blank secrets, so judge them as an edit would.
export const channelComplete = (n: Notification) => !!CHANNELS[n.implementation] && !Object.keys(validateChannel(channelSeed(n))).length;

export function channelTarget(n: Notification): string {
    return CHANNELS[n.implementation]?.target?.(n.config ?? {}) ?? '';
}

export function eventCount(n: Notification): number {
    return visibleEvents(n.implementation, CORE_EVENTS.concat(MORE_EVENTS)).filter(ev => ev.key !== 'includeHealthWarnings' && n[ev.key]).length;
}

// Services: numbers are strings while typing and become numbers on send.
export interface SeerrForm {
    baseUrl: string; publicUrl: string; apiKey: string; enabled: boolean;
    timeoutSeconds: string; minimumVersionMajor: string; rateLimitSeconds: string;
}

export function seerrSeed(s?: SeerrIntegration): SeerrForm {
    return {
        baseUrl: s?.baseUrl || '', publicUrl: s?.publicUrl || '', apiKey: '', enabled: s?.enabled ?? true,
        timeoutSeconds: String(s?.timeoutSeconds || 15), minimumVersionMajor: String(s?.minimumVersionMajor || 3),
        rateLimitSeconds: String(s?.rateLimitSeconds || 1),
    };
}

const wholeAtLeast = (value: string, min: number) => /^\d+$/.test(value.trim()) && Number(value) >= min;

export function validateSeerr(f: SeerrForm): Errors {
    const e: Errors = {};
    if (!isHttpUrl(f.baseUrl)) e.baseUrl = 'Enter the Seerr address, starting with http:// or https://.';
    if (f.publicUrl.trim() && !isHttpUrl(f.publicUrl)) e.publicUrl = 'Use a full address starting with http:// or https://, or leave it empty.';
    if (!wholeAtLeast(f.timeoutSeconds, 1)) e.timeoutSeconds = 'Use a whole number of seconds, 1 or more.';
    if (!wholeAtLeast(f.minimumVersionMajor, 3)) e.minimumVersionMajor = 'Seerr 3 is the oldest supported version.';
    if (!wholeAtLeast(f.rateLimitSeconds, 1)) e.rateLimitSeconds = 'Use a whole number of seconds, 1 or more.';
    return e;
}

export const seerrPayload = (f: SeerrForm) => ({
    baseUrl: f.baseUrl.trim(), publicUrl: f.publicUrl.trim(), apiKey: f.apiKey, enabled: f.enabled,
    timeoutSeconds: Number(f.timeoutSeconds), minimumVersionMajor: Number(f.minimumVersionMajor), rateLimitSeconds: Number(f.rateLimitSeconds),
});

export type ClientType = QbittorrentConnection['clientType'];

export const CLIENTS: Record<ClientType, { name: string; host: string; secret: string; secretRequired: boolean; help: string }> = {
    qbittorrent: { name: 'qBittorrent', host: 'http://qbittorrent:8080', secret: 'API key', secretRequired: true,
        help: 'In qBittorrent, generate an API key under Tools › Options › Web UI.' },
    transmission: { name: 'Transmission', host: 'http://transmission:9091', secret: 'Password', secretRequired: false,
        help: 'Use the RPC username and password from Transmission\'s settings. Leave both blank if authentication is off.' },
    deluge: { name: 'Deluge', host: 'http://deluge:8112', secret: 'Password', secretRequired: true,
        help: 'Use the Deluge Web UI password. The Web UI must be connected to a Deluge daemon.' },
};
export const CLIENT_OPTIONS = (Object.keys(CLIENTS) as ClientType[]).map(value => ({ value, label: CLIENTS[value].name }));
const typeOf = (q?: { clientType?: string }): ClientType => q?.clientType && Object.hasOwn(CLIENTS, q.clientType) ? q.clientType as ClientType : 'qbittorrent';
export const clientOf = (q?: { clientType?: string }) => CLIENTS[typeOf(q)];
export const hostOf = (url = '') => { try { return new URL(url.trim()).hostname; } catch { return ''; } };

export interface QbitForm { clientType: ClientType; host: string; username: string; apiKey: string; trackerListUrl: string; enabled: boolean }

export function qbitSeed(q?: QbittorrentConnection): QbitForm {
    return { clientType: typeOf(q), host: q?.host || '', username: q?.username || '', apiKey: '', trackerListUrl: q?.trackerListUrl || '', enabled: q?.enabled ?? true };
}

// A new client type replaces the address only while it is empty or another client's default.
export function switchClient(f: QbitForm, clientType: ClientType): QbitForm {
    const isDefault = !f.host.trim() || Object.values(CLIENTS).some(c => c.host === f.host.trim());
    return { ...f, clientType, apiKey: '', host: isDefault ? CLIENTS[clientType].host : f.host };
}

// A stored secret only counts for the client type it was saved with.
export const keepsSecret = (saved: QbittorrentConnection | undefined, type: ClientType) => !!saved?.hasApiKey && typeOf(saved) === type;

export function validateQbit(f: QbitForm, saved?: QbittorrentConnection): Errors {
    const e: Errors = {};
    const c = CLIENTS[f.clientType];
    if (!isHttpUrl(f.host)) e.host = `Enter the ${c.name} address, starting with http:// or https://.`;
    if (c.secretRequired && !f.apiKey.trim() && !keepsSecret(saved, f.clientType)) e.apiKey = `Enter the ${c.name} ${c.secret === 'API key' ? 'API key' : 'password'}.`;
    if (f.clientType === 'qbittorrent' && f.trackerListUrl.trim() && !isHttpUrl(f.trackerListUrl)) e.trackerListUrl = 'Use a full address starting with http:// or https://, or leave it empty.';
    return e;
}

export const qbitPayload = (f: QbitForm) => ({
    ...f, host: f.host.trim(), username: f.clientType === 'transmission' ? f.username.trim() : '', trackerListUrl: f.clientType === 'qbittorrent' ? f.trackerListUrl.trim() : '',
});

export interface Row { tone: 'ok' | 'signal' | 'mute' | 'ink'; label: string; labelSignal?: boolean }

export function seerrRow(s?: SeerrIntegration, health?: { state: string }): Row {
    if (!s) return { tone: 'mute', label: 'Not set up' };
    if (!s.enabled) return { tone: 'mute', label: 'Disabled' };
    if (!health) return { tone: 'ink', label: 'Not checked' };
    return health.state === 'healthy' ? { tone: 'ok', label: 'Healthy' } : { tone: 'signal', label: 'Needs attention', labelSignal: true };
}

export function qbitRow(q?: QbittorrentConnection): Row {
    if (!q) return { tone: 'mute', label: 'Not set up' };
    if (!q.enabled) return { tone: 'mute', label: 'Disabled' };
    if (typeOf(q) !== 'qbittorrent') return { tone: 'ink', label: 'Enabled' };
    if (!q.trackerListUrl) return { tone: 'ink', label: 'Tracker sync off' };
    if (!q.lastSyncStatus) return { tone: 'ink', label: 'Awaiting sync' };
    return q.lastSyncStatus === 'healthy' ? { tone: 'ok', label: 'Synced' } : { tone: 'signal', label: 'Sync failed', labelSignal: true };
}
