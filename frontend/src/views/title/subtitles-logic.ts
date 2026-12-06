import type { SubtitleCandidate, SubtitleDiagnostics, SubtitleImportedFile, SubtitleWanted } from '../../types';

export function languageName(code: string): string {
    if (!code) return 'Unknown language';
    try { return new Intl.DisplayNames(['en'], { type: 'language' }).of(code) ?? code.toUpperCase(); }
    catch { return code.toUpperCase(); }
}

const kindWord = (kind: string, hi: boolean) => [kind === 'forced' ? 'forced' : kind === 'sdh' ? 'SDH' : '', hi && kind !== 'sdh' ? 'hearing impaired' : ''].filter(Boolean).join(', ');

export function variantLabel(v: { language: string; kind: string; hearingImpaired: boolean }): string {
    const extra = kindWord(v.kind, v.hearingImpaired);
    return `${languageName(v.language)}${extra ? ` (${extra})` : ''}`;
}

export function coverageSentence(wanted: SubtitleWanted[], monitored: boolean): string {
    if (!wanted.length) return 'No subtitles are wanted for this file.';
    const found = wanted.filter(w => w.state === 'satisfied').map(w => variantLabel(w.variant));
    const missing = wanted.filter(w => w.state === 'wanted').map(w => variantLabel(w.variant));
    const parts: string[] = [];
    if (found.length) parts.push(`${found.join(', ')} found.`);
    if (missing.length) {
        parts.push(`${missing.join(', ')} missing.`);
        parts.push(monitored ? 'ArrGo keeps trying.' : 'Automatic download is off for this title.');
    }
    return parts.join(' ') || 'Nothing to do for this file.';
}

export const hasMissing = (wanted: SubtitleWanted[]) => wanted.some(w => w.state === 'wanted');

export function candidateLabel(c: SubtitleCandidate): string {
    return [variantLabel(c), c.release, c.provider].filter(Boolean).join(' · ') || 'Subtitle candidate';
}

export function candidateMeta(c: SubtitleCandidate): string {
    return [c.confidence ? `${c.confidence} confidence` : '', c.score === undefined ? '' : `score ${c.score}`, c.downloadCount ? `${c.downloadCount} downloads` : ''].filter(Boolean).join(' · ');
}

export const bestCandidate = (list: SubtitleCandidate[]) => [...list].filter(c => !c.rejected).sort((a, b) => (b.score ?? 0) - (a.score ?? 0))[0];

export function rejectionSummary(list: SubtitleCandidate[]): string {
    const reasons = [...new Set(list.flatMap(c => c.rejectionReason ?? []).filter(r => r.startsWith('rejected') || !r.includes('matches')))];
    return reasons.join('; ') || 'no reason was reported';
}

export function searchOutcome(list: SubtitleCandidate[], monitored: boolean): string {
    if (!list.length) return 'The provider has no subtitles for this file yet. ArrGo will search again on the next pass.';
    const usable = list.filter(c => !c.rejected);
    if (!usable.length) return `Found ${list.length}, but all were rejected, so nothing was downloaded: ${rejectionSummary(list)}. Override one to force it.`;
    const best = bestCandidate(list)!;
    const name = best.release || candidateLabel(best);
    return `Found ${list.length}, ${usable.length} safe to download. ${monitored ? `"${name}" is the best match and will be taken on the next pass.` : `Automatic download is off, so nothing is fetched until you download one. "${name}" is the best match.`}`;
}

export const fileLabel = (f: SubtitleImportedFile) => [variantLabel({ language: f.language, kind: f.kind, hearingImpaired: false }), f.provenance].filter(Boolean).join(' · ') || 'Imported subtitle';

export function blockingProblems(d: SubtitleDiagnostics | null) {
    return Array.isArray(d?.blockers) ? d!.blockers!.filter(b => b.severity === 'blocking') : [];
}

