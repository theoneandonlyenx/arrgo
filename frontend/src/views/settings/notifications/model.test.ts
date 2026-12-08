import { expect, test } from 'bun:test';
import type { Notification } from '../../../types';
import { CHANNELS, hostOf } from './channels';
import type { ChannelType } from './channels';
import { channelComplete, channelCue, channelNeedsSecret, channelPayload, channelSeed, channelTarget, eventCount, newChannel, validateChannel } from './model';

const named = (type: ChannelType, config: Record<string, string | number | boolean> = {}, over: Partial<Notification> = {}): Notification => {
    const n = newChannel(type);
    return { ...n, name: 'x', config: { ...n.config, ...config }, ...over };
};

// One valid setup per type; every required field filled.
const valid: Record<ChannelType, Record<string, string | number | boolean>> = {
    Discord: { webhookUrl: 'https://discord.com/api/webhooks/1/abc' },
    Telegram: { botToken: '123:abc', chatId: '-1001234567890' },
    Ntfy: { topic: 'arrgo' },
    Apprise: { serverUrl: 'http://apprise:8000', configKey: 'arrgo' },
    Gotify: { serverUrl: 'http://gotify', appToken: 't' },
    Pushover: { apiToken: 'a', userKey: 'u' },
    Webhook: { url: 'https://hooks.example/x' },
    ArrWebhook: { url: 'http://bazarr:6767/api/webhooks/radarr' },
    Jellyfin: { host: 'jellyfin:8096', apiKey: 'k' },
    Plex: { serverUrl: 'http://plex:32400', token: 't' },
};

test('defaults per type', () => {
    expect(newChannel('Ntfy').config).toMatchObject({ serverUrl: 'https://ntfy.sh', priority: 3 });
    expect(newChannel('Gotify').config.priority).toBe(5);
    expect(newChannel('Pushover').config.priority).toBe(0);
    expect(newChannel('Jellyfin').config).toMatchObject({ serverType: 'jellyfin', updateLibrary: true });
    expect(newChannel('Plex').config.updateLibrary).toBe(true);
    expect(newChannel('Webhook').config.method).toBe('POST');
    expect(newChannel('ArrWebhook').config.method).toBe('POST');
    expect(newChannel('Telegram').config.sendSilently).toBe(false);
    expect(newChannel().implementation).toBe('Discord');
});

test('default events per kind of channel', () => {
    const chat = newChannel('Telegram');
    expect(chat).toMatchObject({ onGrab: true, onImport: true, onUpgrade: true, onDownloadFailure: true, onManualInteractionRequired: true, onHealthIssue: true });
    expect(chat).toMatchObject({ onRename: false, onMovieAdded: false, onApplicationUpdate: false });
    for (const type of ['Jellyfin', 'Plex'] as const) {
        const media = newChannel(type);
        expect(media).toMatchObject({ onImport: true, onUpgrade: true, onRename: true, onMovieDelete: true, onMovieFileDelete: true });
        expect(media).toMatchObject({ onGrab: false, onMovieAdded: false, onDownloadFailure: false, onManualInteractionRequired: false, onHealthIssue: false, onApplicationUpdate: false });
    }
    const arr = newChannel('ArrWebhook');
    for (const [key, value] of Object.entries(arr)) if (key.startsWith('on') || key === 'includeHealthWarnings') expect([key, value]).toEqual([key, true]);
});

test('every type validates its required fields and accepts a complete setup', () => {
    for (const type of Object.keys(CHANNELS) as ChannelType[]) {
        const required = CHANNELS[type].fields.filter(f => f.required && f.default === undefined).map(f => f.key);
        const blank = Object.fromEntries(required.map(k => [k, '']));
        const errors = validateChannel(named(type, blank));
        for (const key of required) expect([type, key, !!errors[key]]).toEqual([type, key, true]);
        expect([type, validateChannel(named(type, valid[type]))]).toEqual([type, {}]);
    }
});

test('type-specific rules', () => {
    const err = (type: ChannelType, config: Record<string, string | number | boolean>) => validateChannel(named(type, { ...valid[type], ...config }));
    expect(err('Telegram', { chatId: 'my chat' })).toHaveProperty('chatId');
    expect(err('Telegram', { chatId: '@arrgo_alerts' })).toEqual({});
    expect(err('Telegram', { topicId: 'x' })).toHaveProperty('topicId');
    expect(err('Ntfy', { priority: 6 })).toHaveProperty('priority');
    expect(err('Ntfy', { priority: 'high' })).toHaveProperty('priority');
    expect(err('Ntfy', { serverUrl: 'ntfy.sh' })).toHaveProperty('serverUrl');
    expect(err('Pushover', { priority: -3 })).toHaveProperty('priority');
    expect(err('Pushover', { priority: -2 })).toEqual({});
    expect(err('Gotify', { serverUrl: 'gotify:80' })).toHaveProperty('serverUrl');
    expect(err('Discord', { webhookUrl: 'discord.com/api/webhooks' })).toHaveProperty('webhookUrl');
    expect(err('Apprise', { configKey: '' })).toHaveProperty('urls');
    expect(err('Apprise', { configKey: '', urls: 'tgram://a/b' })).toEqual({});
    expect(err('Webhook', { url: 'hooks.example' })).toHaveProperty('url');
});

test('a secret already saved is not required, and seeds come back blank', () => {
    expect(validateChannel(named('Plex', { ...valid.Plex, token: '' }))).toHaveProperty('token');
    expect(validateChannel(named('Plex', { ...valid.Plex, token: '' }, { savedSecrets: ['token'] }))).toEqual({});
    expect(validateChannel(named('Apprise', { serverUrl: 'http://a', configKey: '', urls: '' }, { savedSecrets: ['urls'] }))).toEqual({});

    const seed = channelSeed(named('Webhook', { url: 'http://h', password: 'PW', method: 'GET' }, { savedSecrets: ['password'] }));
    expect(seed.config).toEqual({ url: 'http://h', method: 'POST', username: '', password: '' });
    expect(channelSeed({ ...named('Ntfy'), config: { topic: 't' } }).config).toEqual({ topic: 't', serverUrl: 'https://ntfy.sh', token: '', priority: 3 });
});

test('payload drops savedSecrets and sends numbers as numbers', () => {
    const body = channelPayload(named('Ntfy', { topic: 't', priority: '' }, { id: 4, savedSecrets: ['token'] }));
    expect(body).not.toHaveProperty('savedSecrets');
    expect(body.id).toBe(4);
    expect(body.config.priority).toBe(3);
    expect(channelPayload(named('Pushover', { priority: '-1' })).config.priority).toBe(-1);
    expect(channelPayload(named('Plex', { updateLibrary: false })).config.updateLibrary).toBe(false);
});

test('targets are non-secret and saved channels judge completeness with saved secrets', () => {
    expect(channelTarget(named('Webhook', { url: 'https://u:pw@hooks.example:8443/x?token=s' }))).toBe('hooks.example:8443');
    expect(channelTarget(named('Jellyfin', { host: 'localhost:8096' }))).toBe('localhost:8096');
    expect(channelTarget(named('Telegram', { chatId: '@arrgo' }))).toBe('@arrgo');
    expect(channelTarget(named('Ntfy', { topic: 'arrgo' }))).toBe('arrgo');
    expect(channelTarget(named('Discord', { webhookUrl: 'https://discord.com/api/webhooks/1/SECRET' }))).toBe('');
    expect(channelTarget(named('Pushover', { userKey: 'SECRET' }))).toBe('');
    expect(hostOf('')).toBe('');

    expect(channelComplete(named('Discord', { webhookUrl: '' }, { savedSecrets: ['webhookUrl'] }))).toBe(true);
    expect(channelComplete(named('Discord', { webhookUrl: '' }))).toBe(false);
});

test('event count ignores events a media server never gets', () => {
    expect(eventCount({ ...newChannel('Plex'), onGrab: true, onHealthIssue: true })).toBe(5);
    expect(eventCount(newChannel('Discord'))).toBe(6);
});

test('new and legacy channels are enabled, and paused ones say what they need', () => {
    expect(newChannel('Discord').enabled).toBe(true);
    const legacy = named('Discord');
    delete (legacy as { enabled?: boolean }).enabled;
    expect(channelSeed(legacy).enabled).toBe(true);
    expect(channelSeed(named('Discord')).enabled).toBe(true);
    const paused = { ...named('Discord', { webhookUrl: '' }, { enabled: false }) };
    expect(channelNeedsSecret(paused)).toBe(true);
    expect(channelCue(paused)).toBe('Off · Needs secret');
    expect(channelCue({ ...paused, savedSecrets: ['webhookUrl'] })).toBe('Off');
    expect(channelCue({ ...paused, enabled: true })).toBe('');
    expect(channelNeedsSecret({ ...paused, savedSecrets: ['webhookUrl'] })).toBe(false);
});

