import type { Notification, NotificationConfig, NotificationImplementation } from '../../../types';

export type ChannelType = NotificationImplementation;
export type EventKey =
    | 'onGrab' | 'onImport' | 'onUpgrade' | 'onRename' | 'onMovieAdded' | 'onMovieDelete' | 'onMovieFileDelete'
    | 'onMovieFileDeleteForUpgrade' | 'onDownloadFailure' | 'onManualInteractionRequired' | 'onHealthIssue'
    | 'includeHealthWarnings' | 'onApplicationUpdate';
export type ChannelGroup = 'Apps and chat' | 'Media servers' | 'Automation';

// 'password' fields are the backend's write-only secrets.
export interface FieldDef {
    key: string;
    label: string;
    kind: 'text' | 'url' | 'password' | 'number' | 'select' | 'check';
    placeholder?: string;
    help?: string;
    required?: boolean;
    default?: string | number | boolean;
    options?: { value: string; label: string }[];
    min?: number;
    max?: number;
    // Shown under "More options" so the form stays short.
    extra?: boolean;
    validate?: (value: string) => string | undefined;
}

export interface ChannelDef {
    label: string;
    group: ChannelGroup;
    help: string;
    fields: FieldDef[];
    // Events switched on for a new channel.
    events: EventKey[];
    // Events this type ignores, so they are not offered.
    hidden?: EventKey[];
    // A non-secret hint of where messages go, for the channel list.
    target?: (cfg: NotificationConfig) => string;
    check?: (cfg: NotificationConfig, saved: string[]) => Record<string, string> | undefined;
}

export const ALL_EVENTS: EventKey[] = [
    'onGrab', 'onImport', 'onUpgrade', 'onDownloadFailure', 'onManualInteractionRequired', 'onRename', 'onMovieAdded',
    'onMovieDelete', 'onMovieFileDelete', 'onMovieFileDeleteForUpgrade', 'onHealthIssue', 'includeHealthWarnings', 'onApplicationUpdate',
];
const CHAT_EVENTS: EventKey[] = ['onGrab', 'onImport', 'onUpgrade', 'onDownloadFailure', 'onManualInteractionRequired', 'onHealthIssue'];
const MEDIA_EVENTS: EventKey[] = ['onImport', 'onUpgrade', 'onRename', 'onMovieDelete', 'onMovieFileDelete'];
const MEDIA_HIDDEN: EventKey[] = ['onGrab', 'onMovieAdded', 'onDownloadFailure', 'onManualInteractionRequired', 'onHealthIssue', 'includeHealthWarnings', 'onApplicationUpdate'];

export function hostOf(value: unknown): string {
    const v = String(value ?? '').trim();
    if (!v) return '';
    // "jellyfin:8096" parses as a URL with scheme "jellyfin:" and no host, so also try it as http.
    for (const candidate of [v, `http://${v}`]) {
        try { const host = new URL(candidate).host; if (host) return host; } catch { /* try the next form */ }
    }
    return '';
}

const methods = ['POST', 'PUT'].map(m => ({ value: m, label: m }));
const whole = (value: string) => /^\d+$/.test(value) ? undefined : 'Use a number.';
const httpUrl = (value: string) => /^https?:\/\/[^\s/]+/i.test(value) ? undefined : 'Enter a full address starting with http:// or https://.';

const webhookFields = (placeholder: string): FieldDef[] => [
    { key: 'url', label: 'Webhook address', kind: 'url', required: true, placeholder },
    { key: 'method', label: 'Request method', kind: 'select', options: methods, default: 'POST' },
    { key: 'username', label: 'Username', kind: 'text', extra: true, help: 'Only if the receiver asks for a sign-in.' },
    { key: 'password', label: 'Password', kind: 'password', extra: true },
];

export const CHANNELS: Record<ChannelType, ChannelDef> = {
    Discord: {
        label: 'Discord', group: 'Apps and chat', help: 'Posts to a Discord channel through a webhook, with the poster.',
        events: CHAT_EVENTS,
        fields: [
            { key: 'webhookUrl', label: 'Webhook address', kind: 'password', required: true, validate: httpUrl,
                placeholder: 'https://discord.com/api/webhooks/...', help: 'In Discord: channel settings, Integrations, Webhooks.' },
            { key: 'username', label: 'Bot name', kind: 'text', extra: true, placeholder: 'ArrGo' },
            { key: 'avatarUrl', label: 'Avatar address', kind: 'url', extra: true },
        ],
    },
    Telegram: {
        label: 'Telegram', group: 'Apps and chat', help: 'Messages a chat, group or channel through your Telegram bot.',
        events: CHAT_EVENTS, target: cfg => String(cfg.chatId ?? '').trim(),
        fields: [
            { key: 'botToken', label: 'Bot token', kind: 'password', required: true, help: 'From @BotFather.' },
            { key: 'chatId', label: 'Chat ID', kind: 'text', required: true, placeholder: '-1001234567890 or @channel',
                validate: v => /^-?\d+$/.test(v) || /^@\w{4,}$/.test(v) ? undefined : 'Use a number like -1001234567890, or @channelname.' },
            { key: 'sendSilently', label: 'Send without sound', kind: 'check', default: false },
            { key: 'topicId', label: 'Topic ID', kind: 'text', extra: true, validate: whole, help: 'Optional. Posts into one topic of a forum group.' },
        ],
    },
    Ntfy: {
        label: 'ntfy', group: 'Apps and chat', help: 'Pushes to an ntfy topic, on ntfy.sh or your own server.',
        events: CHAT_EVENTS, target: cfg => String(cfg.topic ?? '').trim(),
        fields: [
            { key: 'serverUrl', label: 'Server address', kind: 'url', required: true, default: 'https://ntfy.sh' },
            { key: 'topic', label: 'Topic', kind: 'text', required: true, placeholder: 'arrgo-alerts' },
            { key: 'token', label: 'Access token', kind: 'password', extra: true, help: 'Optional. Needed for protected topics.' },
            { key: 'priority', label: 'Priority', kind: 'number', extra: true, default: 3, min: 1, max: 5, help: '1 is the quietest, 5 the most urgent.' },
        ],
    },
    Pushover: {
        label: 'Pushover', group: 'Apps and chat', help: 'Pushes to your phones through Pushover.',
        events: CHAT_EVENTS,
        fields: [
            { key: 'apiToken', label: 'Application token', kind: 'password', required: true, help: 'From the application you created in Pushover.' },
            { key: 'userKey', label: 'User or group key', kind: 'password', required: true },
            { key: 'devices', label: 'Devices', kind: 'text', extra: true, help: 'Optional. Comma-separated. Empty sends to all your devices.' },
            { key: 'priority', label: 'Priority', kind: 'number', extra: true, default: 0, min: -2, max: 1, help: '-2 is silent, 1 skips quiet hours.' },
            { key: 'sound', label: 'Sound', kind: 'text', extra: true, placeholder: 'pushover' },
        ],
    },
    Gotify: {
        label: 'Gotify', group: 'Apps and chat', help: 'Pushes to your own Gotify server.',
        events: CHAT_EVENTS, target: cfg => hostOf(cfg.serverUrl),
        fields: [
            { key: 'serverUrl', label: 'Server address', kind: 'url', required: true, placeholder: 'http://gotify:80' },
            { key: 'appToken', label: 'App token', kind: 'password', required: true },
            { key: 'priority', label: 'Priority', kind: 'number', extra: true, default: 5, min: 0, max: 10 },
        ],
    },
    Apprise: {
        label: 'Apprise', group: 'Apps and chat', help: 'Sends through an Apprise API server to any service it supports.',
        events: CHAT_EVENTS, target: cfg => hostOf(cfg.serverUrl),
        fields: [
            { key: 'serverUrl', label: 'Apprise API address', kind: 'url', required: true, placeholder: 'http://apprise:8000' },
            { key: 'configKey', label: 'Config key', kind: 'text', help: 'Uses a configuration saved in Apprise. Leave empty to use the URLs below.' },
            { key: 'urls', label: 'Apprise URLs', kind: 'password', help: 'Separated by spaces or commas. Not needed with a config key.' },
            { key: 'tags', label: 'Apprise tags', kind: 'text', extra: true, help: 'Optional. Only notify services with these tags.' },
        ],
        check: (cfg, saved) => String(cfg.configKey ?? '').trim() || String(cfg.urls ?? '').trim() || saved.includes('urls')
            ? undefined : { urls: 'Enter Apprise URLs, or a config key above.' },
    },
    Jellyfin: {
        label: 'Jellyfin / Emby', group: 'Media servers', help: 'Refreshes the Jellyfin or Emby library when files change.',
        events: MEDIA_EVENTS, hidden: MEDIA_HIDDEN, target: cfg => hostOf(cfg.host),
        fields: [
            { key: 'serverType', label: 'Server', kind: 'select', default: 'jellyfin',
                options: [{ value: 'jellyfin', label: 'Jellyfin' }, { value: 'emby', label: 'Emby' }] },
            { key: 'host', label: 'Server address', kind: 'text', required: true, placeholder: 'localhost:8096' },
            { key: 'apiKey', label: 'API key', kind: 'password', required: true, help: 'Create one under Dashboard, API keys.' },
            { key: 'updateLibrary', label: 'Refresh the library after changes', kind: 'check', default: true },
        ],
    },
    Plex: {
        label: 'Plex', group: 'Media servers', help: 'Refreshes the Plex library section when files change.',
        events: MEDIA_EVENTS, hidden: MEDIA_HIDDEN, target: cfg => hostOf(cfg.serverUrl),
        fields: [
            { key: 'serverUrl', label: 'Server address', kind: 'url', required: true, placeholder: 'http://plex:32400' },
            { key: 'token', label: 'Plex token', kind: 'password', required: true },
            { key: 'updateLibrary', label: 'Refresh the library after changes', kind: 'check', default: true },
        ],
    },
    Webhook: {
        label: 'Webhook', group: 'Automation', help: 'Sends each event as JSON to an address you choose.',
        events: CHAT_EVENTS, target: cfg => hostOf(cfg.url), fields: webhookFields('https://example.com/hook'),
    },
    ArrWebhook: {
        label: 'Radarr/Sonarr webhook', group: 'Automation', help: 'Sends the same webhooks Radarr and Sonarr send, so Bazarr and other tools work.',
        events: ALL_EVENTS, target: cfg => hostOf(cfg.url), fields: webhookFields('http://bazarr:6767/api/webhooks/radarr'),
    },
};

export const CHANNEL_GROUPS: ChannelGroup[] = ['Apps and chat', 'Media servers', 'Automation'];
export const typesIn = (group: ChannelGroup) => (Object.keys(CHANNELS) as ChannelType[]).filter(t => CHANNELS[t].group === group);
export const fieldDefault = (f: FieldDef) => f.default ?? (f.kind === 'check' ? false : '');
export const isSavedSecret = (n: Notification, f: FieldDef) => f.kind === 'password' && !!n.savedSecrets?.includes(f.key);
