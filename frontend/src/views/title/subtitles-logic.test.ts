import { expect, test } from 'bun:test';
import type { SubtitleCandidate, SubtitleWanted } from '../../types';
import { bestCandidate, candidateLabel, coverageSentence, hasMissing, languageName, rejectionSummary, searchOutcome, variantLabel } from './subtitles-logic';

const want = (language: string, state: SubtitleWanted['state'], kind: SubtitleWanted['variant']['kind'] = 'full'): SubtitleWanted =>
    ({ variant: { language, kind, hearingImpaired: false }, state, source: 'profile', reasonCode: '', explanation: '' });
const cand = (id: number, over: Partial<SubtitleCandidate> = {}): SubtitleCandidate => ({
    id, verifiedMediaFileId: 1, providerRecordId: 1, provider: 'OpenSubs', language: 'en', kind: 'full', hearingImpaired: false, downloadCount: 0, rating: 0,
    release: `Rel${id}`, releaseGroup: '', mediaHash: '', title: '', year: 0, season: 0, episode: 0, runtimeSeconds: 0, score: 10 * id, confidence: 'high', rejected: false, rejectionReason: null, evidence: '', ...over,
});

test('labels use language names and only mention special kinds', () => {
    expect(languageName('en')).toBe('English');
    expect(languageName('')).toBe('Unknown language');
    expect(variantLabel({ language: 'nl', kind: 'full', hearingImpaired: false })).toBe('Dutch');
    expect(variantLabel({ language: 'en', kind: 'forced', hearingImpaired: false })).toBe('English (forced)');
    expect(variantLabel({ language: 'en', kind: 'sdh', hearingImpaired: true })).toBe('English (SDH)');
    expect(variantLabel({ language: 'en', kind: 'full', hearingImpaired: true })).toBe('English (hearing impaired)');
    expect(candidateLabel(cand(1))).toBe('English · Rel1 · OpenSubs');
});

test('coverage sentence names what is found and what is missing', () => {
    const rows = [want('en', 'satisfied'), want('nl', 'wanted')];
    expect(coverageSentence(rows, true)).toBe('English found. Dutch missing. ArrGo keeps trying.');
    expect(coverageSentence(rows, false)).toBe('English found. Dutch missing. Automatic download is off for this title.');
    expect(coverageSentence([want('en', 'satisfied')], true)).toBe('English found.');
    expect(coverageSentence([], true)).toBe('No subtitles are wanted for this file.');
    expect(hasMissing(rows)).toBe(true);
});

test('search outcome explains what happens with the candidates', () => {
    expect(searchOutcome([], true)).toContain('no subtitles for this file yet');
    const good = [cand(1), cand(2)];
    expect(bestCandidate(good)?.id).toBe(2);
    expect(searchOutcome(good, true)).toBe('Found 2, 2 safe to download. "Rel2" is the best match and will be taken on the next pass.');
    expect(searchOutcome(good, false)).toContain('Automatic download is off');
    const bad = [cand(1, { rejected: true, rejectionReason: ['rejected: wrong runtime'] })];
    expect(searchOutcome(bad, true)).toContain('all were rejected');
    expect(rejectionSummary(bad)).toBe('rejected: wrong runtime');
    expect(rejectionSummary([cand(1, { rejected: true })])).toBe('no reason was reported');
});
