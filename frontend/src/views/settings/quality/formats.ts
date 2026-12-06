import type { CustomFormat, FormatSpecification } from '../../../types';

export type Kind = 'regex' | 'select' | 'size';
type Option = [value: string, label: string];

const opts = (values: string) => values.split('|').map(v => v.split('=') as Option);
const LANGUAGES = ['Any', 'Original', 'English', 'French', 'Spanish', 'German', 'Italian', 'Danish', 'Dutch', 'Japanese', 'Icelandic', 'Chinese', 'Russian', 'Polish', 'Vietnamese', 'Swedish', 'Norwegian', 'Finnish', 'Turkish', 'Portuguese', 'Flemish', 'Greek', 'Korean', 'Hungarian', 'Hebrew', 'Lithuanian', 'Czech', 'Hindi', 'Romanian', 'Thai', 'Bulgarian', 'Portuguese (Brazil)', 'Arabic', 'Ukrainian', 'Persian', 'Bengali', 'Slovak', 'Latvian', 'Spanish (Latino)', 'Catalan'];

// Canonical values, as internal/indexer/customformat.go documents them.
export const IMPLEMENTATIONS: { id: string; label: string; kind: Kind; options?: Option[]; hint?: string }[] = [
    { id: 'ReleaseTitleSpecification', label: 'Release title', kind: 'regex', hint: 'Regular expression, case-insensitive.' },
    { id: 'SourceSpecification', label: 'Source', kind: 'select', options: opts('cam=CAM|telesync=Telesync|telecine=Telecine|workprint=Workprint|dvd=DVD|tv=TV|tvraw=Raw TV|webdl=WEB-DL|webrip=WEBRip|bluray=Blu-ray|blurayraw=Raw Blu-ray') },
    { id: 'ResolutionSpecification', label: 'Resolution', kind: 'select', options: ['360', '480', '540', '576', '720', '1080', '2160'].map(r => [r, `${r}p`]) },
    { id: 'LanguageSpecification', label: 'Language', kind: 'select', options: LANGUAGES.map(l => [l, l]) },
    { id: 'EditionSpecification', label: 'Edition', kind: 'regex', hint: 'Regular expression matched against the edition.' },
    { id: 'ReleaseGroupSpecification', label: 'Release group', kind: 'regex', hint: 'Regular expression matched against the group name.' },
    { id: 'IndexerFlagSpecification', label: 'Indexer flag', kind: 'select', options: opts('freeleech=Freeleech|halfleech=Halfleech|doubleupload=Double upload|internal=Internal|scene=Scene|freeleech75=Freeleech 75%|freeleech25=Freeleech 25%|nuked=Nuked|golden=Golden|approved=Approved') },
    { id: 'SizeSpecification', label: 'Size', kind: 'size' },
    { id: 'QualityModifierSpecification', label: 'Quality modifier', kind: 'select', options: opts('regional=Regional|screener=Screener|rawhd=Raw HD|brdisk=BR-DISK|remux=Remux') },
    { id: 'ReleaseTypeSpecification', label: 'Release type', kind: 'select', options: opts('single_episode=Single episode|multi_episode=Multi-episode|season_pack=Season pack') },
];

export const implementation = (id: string) => IMPLEMENTATIONS.find(i => i.id === id);

// A value ArrGo has no label for (say, from an import) stays selectable instead of silently changing.
export function optionsFor(spec: FormatSpecification): Option[] {
    const known = implementation(spec.implementation)?.options ?? [];
    return spec.value && !known.some(([v]) => v === spec.value) ? [...known, [spec.value, spec.value]] : known;
}

export function blankSpec(id = IMPLEMENTATIONS[0].id): FormatSpecification {
    const impl = implementation(id);
    const spec: FormatSpecification = { name: impl?.label ?? id, implementation: id, negate: false, required: false };
    if (impl?.kind !== 'size') spec.value = impl?.options?.[0][0] ?? '';
    return spec;
}

// A name still matching its type's label follows the new type; a name the user typed stays.
export function withImplementation(spec: FormatSpecification, id: string): FormatSpecification {
    const next = blankSpec(id);
    const keepName = spec.name.trim() && spec.name !== implementation(spec.implementation)?.label;
    return { ...next, name: keepName ? spec.name : next.name, negate: spec.negate, required: spec.required };
}

export const newFormat = (): CustomFormat => ({ id: 0, name: '', includeCustomFormatWhenRenaming: false, specifications: [blankSpec()] });

export function formatBody(draft: CustomFormat): { body: CustomFormat } | { error: string } {
    const name = draft.name.trim();
    if (!name) return { error: 'Give the format a name.' };
    if (!draft.specifications.length) return { error: 'Add at least one condition.' };
    const specifications: FormatSpecification[] = [];
    for (const [i, spec] of draft.specifications.entries()) {
        const label = `Condition ${i + 1}`;
        const impl = implementation(spec.implementation);
        if (!impl) return { error: `${label} has an unknown type.` };
        const clean: FormatSpecification = { name: spec.name.trim() || impl.label, implementation: impl.id, negate: spec.negate, required: spec.required };
        if (impl.kind === 'size') {
            const min = spec.min ?? 0, max = spec.max ?? 0;
            if (!(min >= 0 && max >= 0)) return { error: `${label}: sizes must be 0 or more.` };
            if (max > 0 && max < min) return { error: `${label}: the maximum size must be at least the minimum.` };
            Object.assign(clean, { min, max });
        } else {
            const value = (spec.value ?? '').trim();
            if (!value) return { error: `${label} needs a value.` };
            clean.value = value;
            if (spec.exceptLanguage && impl.id === 'LanguageSpecification') clean.exceptLanguage = true;
        }
        specifications.push(clean);
    }
    return { body: { ...draft, name, specifications } };
}

export function formatMeta(format: CustomFormat): string {
    const n = format.specifications.length;
    const types = [...new Set(format.specifications.map(s => implementation(s.implementation)?.label ?? s.implementation))];
    return `${n} ${n === 1 ? 'condition' : 'conditions'}${types.length ? ` · ${types.join(', ')}` : ''}`;
}

export const fileName = (name: string) => `${name.replace(/[\\/:*?"<>|\x00-\x1f]+/g, '_').trim() || 'custom-format'}.json`;
