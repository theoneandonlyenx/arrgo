export function intentLabel(value?: string): string {
    const labels: Record<string, string> = {
        wanted: 'Looking for a release', searching: 'Searching for a release', attempting: 'Starting download',
        downloading: 'Downloading', awaiting_verification: 'Checking downloaded files', verified: 'Importing into movie library',
        fulfilled: 'Available', imported: 'Available', needs_attention: 'Needs your attention', cancelled: 'Cancelled',
        not_requested: 'Not requested', retry_scheduled: 'Recovery is scheduled', last_contact_failed: 'Last connection attempt failed',
        failed: 'Download failed', candidate_selected: 'A release has been selected',
        attempt_failed_missing: 'Download was no longer found in the download client',
        metadata_grace: 'Waiting briefly for download metadata',
        no_candidates: 'No suitable release found yet', downloader_unavailable: 'Download client is unavailable',
        no_progress: 'Download has stopped making progress', import_failed: 'Import did not finish',
        retry: 'Try again', replace: 'Choose a different release', pause_automation: 'Pause automation',
        resume_automation: 'Resume automation', verify_again: 'Check files again', import_again: 'Try import again',
        resolve_needs_attention: 'Review next steps', choose_candidate: 'Choose this release', cancel_intent: 'Cancel fulfillment',
        candidates_ready: 'Release options are ready', retry_from_needs_attention: 'Retrying after attention',
        search_triggered: 'Search started', search_empty: 'No releases found', search_failed: 'Search failed',
        search_cancelled: 'Search cancelled', search_completed: 'Search completed', search_interrupted: 'Search was interrupted',
        needs_attention_no_candidates: 'No suitable release found', needs_attention_all_rejected: 'Every release was rejected',
        needs_attention_unrecoverable: 'Automation could not recover', indexer_unavailable: 'Indexer contacts are unavailable',
        attempt_created: 'Download attempt created', attempt_add_succeeded: 'Download started in the client',
        attempt_add_failed: 'Could not start the download', attempt_observed_active: 'Download progress observed',
        attempt_observed_complete: 'Download finished', attempt_verification_started: 'Checking downloaded files',
        attempt_verification_passed: 'Download verified', attempt_verification_failed: 'Download verification failed',
        attempt_import_completed: 'Import completed', attempt_import_failed: 'Import failed',
        attempt_failed_downloader_error: 'Download client reported a failure', attempt_failed_health: 'Download health check failed',
        attempt_superseded: 'Replaced by a new attempt', attempt_cancelled_user: 'Cancelled', attempt_cancelled_external: 'Cancelled externally',
        cancelled_by_user: 'Cancelled', cancelled_external: 'Cancelled externally', candidate_rejected: 'A release was rejected',
        search: 'Search again', broader_search: 'Searching again', backoff_search: 'Retrying later automatically',
        wait_release: 'Waiting for the release to appear', await_reconciliation: 'Waiting for downloader reconciliation',
        resume_successor: 'Resuming the download', await_capacity: 'Waiting for earlier episodes to finish',
        pending: 'Waiting to start', queued: 'Queued in download client', active: 'Downloading', verifying: 'Verifying downloaded files',
        progress_window: 'Making steady progress', current_rate: 'Downloading at a good rate', low_rate_window: 'Download speed is low',
        peer_discovery_grace: 'Waiting for peers', stale_activity: 'Download activity has stalled',
        downloader_complete: 'Download complete', sustained_no_progress: 'Download has stopped making progress',
        sustained_stale_activity: 'Download activity has stalled for a long time', complete: 'Download complete',
        try_another_release: 'Try another release',
    };
    const code = (value || '').replace(/^(intent|attempt)\./, '').replaceAll(' ', '_');
    if (code.startsWith('no_durable_fulfillment')) return 'No fulfillment has been requested yet';
    return labels[code] ?? (code ? 'More details are unavailable' : 'Waiting for an automation decision');
}

export function downloadLabel(value?: string): string {
    const labels: Record<string, string> = {
        active: 'Downloading', stalled: 'Stalled', queued: 'Queued', checking: 'Checking files',
        metadata_waiting: 'Fetching metadata', paused: 'Paused', seeding: 'Seeding', moving: 'Moving files',
        allocating: 'Allocating space', error: 'Client reported an error', unknown: 'Unknown state',
    };
    return labels[value || ''] ?? 'Unknown state';
}

const DOWNLOADING_STATUSES = new Set([
    'Queued', 'Downloading', 'Stalled', 'Paused', 'Fetching metadata',
    'Checking files', 'Moving files', 'Allocating space', 'Client reported an error',
]);

export function isDownloadingStatus(status?: string): boolean {
    return !!status && DOWNLOADING_STATUSES.has(status);
}

export function formatBytes(value?: number): string {
    if (!value || value <= 0) return '—';
    const units = ['B', 'KB', 'MB', 'GB', 'TB'];
    let size = value; let unit = 0;
    while (size >= 1024 && unit < units.length - 1) { size /= 1024; unit++; }
    return `${size.toFixed(size >= 100 || unit === 0 ? 0 : 1)} ${units[unit]}`;
}

export function formatETA(seconds?: number): string {
    if (!seconds || seconds <= 0 || seconds > 86400 * 365) return '—';
    const hours = Math.floor(seconds / 3600);
    const minutes = Math.floor((seconds % 3600) / 60);
    if (hours > 0) return `${hours}h ${minutes}m`;
    if (minutes > 0) return `${minutes}m`;
    return `${Math.round(seconds)}s`;
}

const REASON_LABELS: Record<string, string> = {
    identity_mismatch: 'Title does not match',
    year_mismatch: 'Release year does not match',
    media_kind_mismatch: 'Not the same kind of release (movie or episode)',
    episode_mismatch: 'Not the wanted episode',
    multi_season_pack: 'Covers several seasons',
    pre_retail_source: 'Pre-retail source (cam, telesync or screener)',
    not_main_feature: 'Sample or trailer, not the main feature',
    raw_disc: 'Raw disc image',
    stereoscopic_3d: 'Stereoscopic 3D release',
    hardcoded_subtitles: 'Subtitles are burned into the video',
    upscaled: 'AI-upscaled or frame-interpolated video',
    codec_presumed_incompatible: 'Codec is not labelled and is presumed to be one your profile excludes',
    ten_bit_blocked: '10-bit video is blocked by your profile',
    foreign_only_audio: 'Audio is only in languages you did not ask for',
    multi_language_not_allowed: 'Multi-language releases are not allowed',
    missing_language: 'No audio language is labelled',
    size_below_minimum: 'File is too small for its quality',
    size_above_maximum: 'File is too large for its quality',
    missing_size: 'File size is unknown',
    missing_quality: 'Quality could not be determined',
    conflicting_quality: 'Quality labels conflict',
    hdr_required: 'HDR is required by your profile',
    hdr_blocked: 'HDR is blocked by your profile',
    dolby_vision_required: 'Dolby Vision is required by your profile',
    dolby_vision_blocked: 'Dolby Vision is blocked by your profile',
    blacklisted: 'Previously failed and will not be used again',
    duplicate: 'Already tried for this movie',
};

const PARAMETERISED_REASONS: Record<string, (value: string) => string> = {
    codec_not_allowed: value => `Codec ${value} is not in your allowed codecs`,
    codec_blocked: value => `Codec ${value} is blocked by your profile`,
    language_not_allowed: value => `Language ${value} is not allowed`,
    quality_not_allowed: value => `Quality ${value} is not allowed by your profile`,
    resolution_not_allowed: value => `Resolution ${value} is not allowed`,
    resolution_blocked: value => `Resolution ${value} is blocked by your profile`,
    source_not_allowed: value => `Source ${value} is not allowed`,
    source_blocked: value => `Source ${value} is blocked by your profile`,
    edition_not_allowed: value => `Edition ${value} is not allowed`,
    edition_blocked: value => `Edition ${value} is blocked by your profile`,
};

function singleReason(reason: string): string {
    const known = REASON_LABELS[reason];
    if (known) return known;
    const split = reason.indexOf(':');
    if (split > 0) {
        const describe = PARAMETERISED_REASONS[reason.slice(0, split)];
        const value = reason.slice(split + 1);
        if (describe && value) return describe(value);
    }
    return reason;
}

export function candidateReason(reason?: string): string {
    const parts = (reason || '').split(',').map(part => part.trim()).filter(Boolean);
    if (parts.length === 0) return 'Matches your quality profile';
    return parts.map(singleReason).join('; ');
}

export function downloadDispositionLabel(value?: string): string {
    const labels: Record<string, string> = {
        current: 'Currently downloading', cooling: 'Cooling down after a switch', eligible: 'Eligible to be used',
        hard_excluded: 'Never to be used again',
    };
    return labels[value || ''] ?? 'Not yet ranked';
}

export function switchKindLabel(value?: string): string {
    const labels: Record<string, string> = {
        trial: 'Tried another release', return: 'Returned to a better release', keep: 'Kept the current release',
        no_alternative: 'No better release found', hard_exclude: 'Permanently excluded a release',
    };
    return labels[value || ''] ?? (value ? 'Release decision' : 'No decisions yet');
}

export function downloadComponentLabel(name: string): string {
    const labels: Record<string, string> = {
        search_prior: 'Search ranking carried over', completion: 'Expected completion time',
        progress: 'Progress so far', connected_swarm: 'Connected seeders and peers',
        availability: 'Release availability', cooldown: 'Cooling-down penalty',
    };
    return labels[name] ?? name;
}

export function switchActivationLabel(value?: string): string {
    const labels: Record<string, string> = {
        pending: 'Switch in progress', activated: 'Switch applied', rollback: 'Switch rolled back',
        unconfirmed: 'Switch effect unconfirmed',
    };
    return labels[value || ''] ?? value ?? '';
}

export function scoreLabel(name: string): string {
    const labels: Record<string, string> = {
        swarm_viability: 'Seeders available', quality: 'Quality match', codec: 'Codec preference',
        user_score: 'Your source and group scores', audio: 'Audio', coverage: 'Episode coverage', custom_formats: 'Custom formats',
        swarm: 'Seeders and peers', size: 'File size fit', verified_source: 'Verified source',
        historical_reliability: 'Source track record',
    };
    return labels[name] ?? name;
}

export function fmtScore(value: number): string {
    if (Number.isInteger(value)) return String(value);
    return String(Math.round(value * 10) / 10);
}

export function nextActionLabel(value?: string): string {
    const labels: Record<string, string> = {
        next_query: 'Trying the next query',
        broaden: 'Broadening the search',
        stop_accepted_candidate: 'A matching release was found',
        none: 'Search variants exhausted',
        search: 'Search again',
        broader_search: 'Broaden the search',
        backoff_search: 'Retry again later automatically',
    };
    return labels[value || ''] ?? (value ? 'Continue searching' : '');
}

export function durationLabel(ms?: number): string {
    if (!ms || ms < 0) return '—';
    if (ms < 1000) return `${ms}ms`;
    return `${(ms / 1000).toFixed(1)}s`;
}

export function errorKindLabel(kind?: string): string {
    const labels: Record<string, string> = {
        timeout: 'timed out',
        unauthorized: 'credentials rejected',
        rate_limited: 'rate limited',
        malformed: 'returned an unexpected response',
        cancelled: 'was cancelled',
        invalid_configuration: 'has an invalid configuration',
        unavailable: 'was unreachable',
    };
    return labels[kind || ''] ?? (kind ? 'reported an error' : '');
}

// Health also reports waiting (metadata and peer-discovery grace) and complete; only these need the user.
export const isUnhealthy = (healthState?: string): boolean => healthState === 'suspect' || healthState === 'failed';
