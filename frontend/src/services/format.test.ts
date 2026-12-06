import { expect, test } from 'bun:test';
import { candidateReason, nextActionLabel, scoreLabel } from './format';

const plainReasons: Record<string, string> = {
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

const parameterisedReasons: Record<string, string> = {
    'codec_not_allowed:x265': 'Codec x265 is not in your allowed codecs',
    'codec_blocked:av1': 'Codec av1 is blocked by your profile',
    'language_not_allowed:German': 'Language German is not allowed',
    'quality_not_allowed:13': 'Quality 13 is not allowed by your profile',
    'resolution_not_allowed:2160p': 'Resolution 2160p is not allowed',
    'resolution_blocked:480p': 'Resolution 480p is blocked by your profile',
    'source_not_allowed:CAM': 'Source CAM is not allowed',
    'source_blocked:HDTV': 'Source HDTV is blocked by your profile',
    'edition_not_allowed:Extended': 'Edition Extended is not allowed',
    'edition_blocked:Theatrical': 'Edition Theatrical is blocked by your profile',
};

test('candidateReason describes every plain rejection reason', () => {
    for (const [reason, sentence] of Object.entries(plainReasons)) {
        expect(candidateReason(reason)).toBe(sentence);
    }
});

test('candidateReason shows the parameter of parameterised reasons', () => {
    for (const [reason, sentence] of Object.entries(parameterisedReasons)) {
        expect(candidateReason(reason)).toBe(sentence);
    }
});

test('candidateReason renders each reason of a joined list', () => {
    expect(candidateReason('codec_not_allowed:x265,ten_bit_blocked')).toBe('Codec x265 is not in your allowed codecs; 10-bit video is blocked by your profile');
    expect(candidateReason('hdr_blocked, duplicate')).toBe('HDR is blocked by your profile; Already tried for this movie');
});

test('candidateReason falls back to the raw reason and a profile match message', () => {
    expect(candidateReason('something_new')).toBe('something_new');
    expect(candidateReason('something_new:7')).toBe('something_new:7');
    expect(candidateReason('codec_not_allowed:')).toBe('codec_not_allowed:');
    expect(candidateReason('')).toBe('Matches your quality profile');
    expect(candidateReason(undefined)).toBe('Matches your quality profile');
});

test('scoreLabel names every ranking component and falls back to the raw name', () => {
    const labels: Record<string, string> = {
        swarm_viability: 'Seeders available', quality: 'Quality match', codec: 'Codec preference',
        user_score: 'Your source and group scores', audio: 'Audio', coverage: 'Episode coverage', custom_formats: 'Custom formats',
        swarm: 'Seeders and peers', size: 'File size fit', verified_source: 'Verified source',
        historical_reliability: 'Source track record',
    };
    for (const [name, label] of Object.entries(labels)) expect(scoreLabel(name)).toBe(label);
    expect(scoreLabel('unheard_of')).toBe('unheard_of');
});

test('nextActionLabel names the backend search actions and falls back generically', () => {
    expect(nextActionLabel('next_query')).toBe('Trying the next query');
    expect(nextActionLabel('broaden')).toBe('Broadening the search');
    expect(nextActionLabel('stop_accepted_candidate')).toBe('A matching release was found');
    expect(nextActionLabel('none')).toBe('Search variants exhausted');
    expect(nextActionLabel('unheard_of')).toBe('Continue searching');
    expect(nextActionLabel()).toBe('');
});
