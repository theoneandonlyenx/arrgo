import type { SubtitleBlocker, SubtitleDiagnostics, SubtitleProfile, SubtitleProfileInput, SubtitleProvider, SubtitleType } from '../../../types';
import { isHttpUrl } from '../notifications/form';
import type { Errors } from '../notifications/form';

export const KINDS: { value: SubtitleType; label: string; help: string }[] = [
    { value: 'full', label: 'Full', help: 'All dialogue.' },
    { value: 'forced', label: 'Forced', help: 'Only the foreign-language lines in an otherwise familiar film.' },
    { value: 'sdh', label: 'SDH', help: 'Adds sound descriptions for deaf and hard of hearing viewers.' },
];
export const QUICK_LANGUAGES = ['en', 'es', 'fr', 'de', 'it', 'pt'];
export const EMBEDDED: { value: SubtitleProfile['embeddedPolicy']; label: string }[] = [
    { value: 'allowed', label: 'Embedded tracks count as wanted subtitles' },
    { value: 'required', label: 'Embedded tracks are required' },
    { value: 'external_required', label: 'Separate subtitle files are required' },
];

// The editable profile: languages are one comma-separated string while typing.
export type ProfileForm = Omit<SubtitleProfileInput, 'languages' | 'cutoffLanguage'> & { languages: string; cutoffLanguage: string };

export const newProfileForm = (): ProfileForm => ({
    name: '', languages: '', kinds: ['full'], enabled: true, monitored: true, hearingImpaired: false,
    originalAudioAware: false, allowFallback: true, cutoffLanguage: '', embeddedPolicy: 'allowed',
});

export function profileSeed(p: SubtitleProfile): ProfileForm {
    const { id, isDefault, revision, createdAt, updatedAt, languages, cutoffLanguage, kinds, ...rest } = p;
    return { ...rest, kinds: [...kinds], languages: languages.map(l => l.code).join(', '), cutoffLanguage: cutoffLanguage ?? '' };
}

export const parseLanguages = (text: string): string[] =>
    [...new Set(text.split(/[,\s]+/).map(code => code.trim()).filter(Boolean))];

const CODE = /^[A-Za-z]{2,3}([-_][A-Za-z0-9]{2,8})*$/;

export function validateProfile(f: ProfileForm): Errors {
    const e: Errors = {};
    const codes = parseLanguages(f.languages);
    if (!f.name.trim()) e.name = 'Give this profile a name.';
    if (!codes.length) e.languages = 'Add at least one language, for example en.';
    else {
        const bad = codes.find(code => !CODE.test(code));
        if (bad) e.languages = `"${bad}" is not a language code. Use codes such as en, es or pt-BR.`;
    }
    if (!f.kinds.length) e.kinds = 'Choose at least one subtitle type.';
    if (f.cutoffLanguage.trim() && !CODE.test(f.cutoffLanguage.trim())) e.cutoffLanguage = 'Use a language code such as en.';
    return e;
}

export function profilePayload(f: ProfileForm): SubtitleProfileInput {
    const cutoff = f.cutoffLanguage.trim();
    return {
        ...f, name: f.name.trim(), languages: parseLanguages(f.languages).map(code => ({ code })),
        cutoffLanguage: cutoff || undefined,
    };
}

export const kindLabels = (kinds: SubtitleType[]) => kinds.map(k => KINDS.find(x => x.value === k)?.label ?? k).join(', ');

export type ProviderForm = SubtitleProvider & { apiKey: string; username: string; password: string };

// Stored credentials are never sent to the browser; blank means "keep".
export const providerSeed = (p: SubtitleProvider): ProviderForm => ({ ...p, apiKey: '', username: '', password: '' });

export function validateProvider(f: ProviderForm): Errors {
    const e: Errors = {};
    if (!f.name.trim()) e.name = 'Give this provider a name.';
    if (!isHttpUrl(f.baseUrl)) e.baseUrl = 'Enter a full address starting with http:// or https://.';
    return e;
}

export interface ProviderState { tone: 'ok' | 'signal' | 'mute' | 'ink'; label: string; bad: boolean }

export function providerState(p: SubtitleProvider): ProviderState {
    if (!p.enabled) return { tone: 'mute', label: 'Disabled', bad: false };
    if (p.health === 'healthy') return { tone: 'ok', label: 'Healthy', bad: false };
    if (!p.health || p.health === 'unknown') return { tone: 'ink', label: 'Not tested', bad: false };
    return { tone: 'signal', label: 'Unhealthy', bad: true };
}

export const when = (iso: string) => { const d = new Date(iso); return Number.isNaN(d.getTime()) ? iso : d.toLocaleString(); };

// Null when the server sent no usable diagnostics, so the UI can stay quiet.
export function blockersOf(d: SubtitleDiagnostics | null): SubtitleBlocker[] | null {
    return d && Array.isArray(d.blockers) ? d.blockers : null;
}
