package subtitles

import (
	"fmt"
	"regexp"
	"strings"
)

var languageCode = regexp.MustCompile(`^[a-z]{2,3}(-[a-z0-9]{2,8})*$`)

const (
	ReasonSatisfied    = "satisfied_embedded"
	ReasonMissing      = "missing_subtitle"
	ReasonUnknownAudio = "unknown_audio_language"
	ReasonDisabled     = "profile_disabled"
	ReasonFallback     = "fallback_language"
)

// languageAliases maps every ISO 639-1, 639-2/B and 639-2/T spelling of a
// supported language to its ISO 639-1 code, the form profiles, providers and
// sidecar names share. Containers tag streams with 639-2 ("eng"), so without
// this an embedded English track never satisfies an "en" profile.
var languageAliases = map[string]string{
	"ar": "ar", "ara": "ar",
	"bg": "bg", "bul": "bg",
	"bn": "bn", "ben": "bn",
	"bs": "bs", "bos": "bs",
	"ca": "ca", "cat": "ca",
	"cs": "cs", "cze": "cs", "ces": "cs",
	"da": "da", "dan": "da",
	"de": "de", "ger": "de", "deu": "de",
	"el": "el", "gre": "el", "ell": "el",
	"en": "en", "eng": "en",
	"es": "es", "spa": "es",
	"et": "et", "est": "et",
	"eu": "eu", "baq": "eu", "eus": "eu",
	"fa": "fa", "per": "fa", "fas": "fa",
	"fi": "fi", "fin": "fi",
	"fr": "fr", "fre": "fr", "fra": "fr",
	"gl": "gl", "glg": "gl",
	"he": "he", "heb": "he",
	"hi": "hi", "hin": "hi",
	"hr": "hr", "hrv": "hr",
	"hu": "hu", "hun": "hu",
	"hy": "hy", "arm": "hy", "hye": "hy",
	"id": "id", "ind": "id",
	"is": "is", "ice": "is", "isl": "is",
	"it": "it", "ita": "it",
	"ja": "ja", "jpn": "ja",
	"ka": "ka", "geo": "ka", "kat": "ka",
	"ko": "ko", "kor": "ko",
	"lt": "lt", "lit": "lt",
	"lv": "lv", "lav": "lv",
	"mk": "mk", "mac": "mk", "mkd": "mk",
	"ms": "ms", "may": "ms", "msa": "ms",
	"nl": "nl", "dut": "nl", "nld": "nl",
	"no": "no", "nor": "no", "nb": "no", "nob": "no", "nn": "no", "nno": "no",
	"pl": "pl", "pol": "pl",
	"pt": "pt", "por": "pt",
	"ro": "ro", "rum": "ro", "ron": "ro",
	"ru": "ru", "rus": "ru",
	"sk": "sk", "slo": "sk", "slk": "sk",
	"sl": "sl", "slv": "sl",
	"sq": "sq", "alb": "sq", "sqi": "sq",
	"sr": "sr", "srp": "sr",
	"sv": "sv", "swe": "sv",
	"ta": "ta", "tam": "ta",
	"te": "te", "tel": "te",
	"th": "th", "tha": "th",
	"tr": "tr", "tur": "tr",
	"uk": "uk", "ukr": "uk",
	"ur": "ur", "urd": "ur",
	"vi": "vi", "vie": "vi",
	"zh": "zh", "chi": "zh", "zho": "zh",
}

// NormalizeLanguage returns the canonical lower-case tag for a language code:
// the primary subtag becomes ISO 639-1 when it is known, and any region
// subtag is kept ("pt_BR" and "por-br" both become "pt-br").
func NormalizeLanguage(code string) string {
	code = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(code), "_", "-"))
	primary, region, hasRegion := strings.Cut(code, "-")
	if canonical, ok := languageAliases[primary]; ok {
		primary = canonical
	}
	if hasRegion {
		return primary + "-" + region
	}
	return primary
}

func canonicalTrack(kind TrackKind, hearingImpaired bool) (TrackKind, bool) {
	if kind == TrackSDH || (hearingImpaired && kind == TrackFull) {
		return TrackSDH, true
	}
	return kind, hearingImpaired
}

func canonicalVariant(v Variant) Variant {
	v.Kind, v.HearingImpaired = canonicalTrack(v.Kind, v.HearingImpaired)
	return v
}

func sameTrack(kindA TrackKind, hearingA bool, kindB TrackKind, hearingB bool) bool {
	a, aHearing := canonicalTrack(kindA, hearingA)
	b, bHearing := canonicalTrack(kindB, hearingB)
	return a == b && aHearing == bHearing
}

func ValidateProfile(p SubtitleProfile) error {
	if strings.TrimSpace(p.Name) == "" {
		return fmt.Errorf("subtitle profile name is required")
	}
	if len(p.Languages) == 0 || len(p.Kinds) == 0 {
		return fmt.Errorf("pick at least one language and one subtitle kind for this profile")
	}
	seenLanguages := map[string]bool{}
	for i := range p.Languages {
		p.Languages[i].Code = NormalizeLanguage(p.Languages[i].Code)
		if !languageCode.MatchString(p.Languages[i].Code) || seenLanguages[p.Languages[i].Code] {
			return fmt.Errorf("every language in this profile must be filled in and listed only once")
		}
		seenLanguages[p.Languages[i].Code] = true
	}
	seenKinds := map[TrackKind]bool{}
	for _, kind := range p.Kinds {
		if kind != TrackFull && kind != TrackForced && kind != TrackSDH || seenKinds[kind] {
			return fmt.Errorf("every subtitle kind in this profile must be full, forced or sdh, and listed only once")
		}
		seenKinds[kind] = true
	}
	if p.EmbeddedPolicy != EmbeddedAllowed && p.EmbeddedPolicy != EmbeddedRequired && p.EmbeddedPolicy != ExternalRequired {
		return fmt.Errorf("the embedded subtitle setting must be allowed, required or external_required")
	}
	if p.CutoffLanguage != "" {
		cutoff := NormalizeLanguage(p.CutoffLanguage)
		if !seenLanguages[cutoff] {
			return fmt.Errorf("the cutoff language must be one of the languages this profile asks for")
		}
	}
	return nil
}

func NormalizeProfile(p *SubtitleProfile) {
	p.Name = strings.TrimSpace(p.Name)
	p.CutoffLanguage = NormalizeLanguage(p.CutoffLanguage)
	for i := range p.Languages {
		p.Languages[i].Code = NormalizeLanguage(p.Languages[i].Code)
	}
}

func Evaluate(profile SubtitleProfile, media Media) Evaluation {
	NormalizeProfile(&profile)
	e := Evaluation{MediaID: media.VerifiedMediaID, ProfileID: profile.ID, ProfileRevision: profile.Revision}
	seen := map[Variant]bool{}
	if !profile.Enabled || !profile.Monitored {
		for _, language := range profile.Languages {
			for _, kind := range profile.Kinds {
				variant := canonicalVariant(Variant{Language: NormalizeLanguage(language.Code), Kind: kind, HearingImpaired: profile.HearingImpaired})
				if seen[variant] {
					continue
				}
				seen[variant] = true
				e.Wanted = append(e.Wanted, Wanted{Variant: variant, State: StateIgnored, ReasonCode: ReasonDisabled, Explanation: "subtitle monitoring is disabled"})
			}
		}
		return e
	}
	for _, kind := range profile.Kinds {
		languages := profile.Languages
		if !profile.AllowFallback {
			languages = languages[:1]
		}
		chosen := languages[0]
		satisfied, source, chosenIndex := false, "", 0
		for index, language := range languages {
			source = trackSource(media, language.Code, kind, profile.HearingImpaired, profile.EmbeddedPolicy)
			if source != "" {
				chosen, satisfied, chosenIndex = language, true, index
				break
			}
		}
		if satisfied && profile.CutoffLanguage != "" {
			cutoffIndex := -1
			for index, language := range languages {
				if NormalizeLanguage(language.Code) == profile.CutoffLanguage {
					cutoffIndex = index
					break
				}
			}
			if cutoffIndex >= 0 && chosenIndex > cutoffIndex {
				chosen, satisfied, source = languages[cutoffIndex], false, ""
			}
		}
		variant := canonicalVariant(Variant{Language: chosen.Code, Kind: kind, HearingImpaired: profile.HearingImpaired})
		if seen[variant] {
			continue
		}
		seen[variant] = true
		w := Wanted{Variant: variant, State: StateWanted, ReasonCode: ReasonMissing, Explanation: "no matching subtitle track found"}
		if satisfied {
			w.State, w.Source, w.ReasonCode, w.Explanation = StateSatisfied, source, ReasonSatisfied, "matching subtitle track found"
		}
		if chosen.Code != profile.Languages[0].Code {
			w.ReasonCode, w.Explanation = ReasonFallback, "preferred language unavailable; fallback selected"
		}
		if profile.OriginalAudioAware && !media.AudioKnown {
			if w.State == StateWanted {
				w.ReasonCode, w.Explanation = ReasonUnknownAudio, "original audio language is unknown; subtitle fallback is not inferred"
			}
		}
		if profile.OriginalAudioAware && media.AudioKnown && NormalizeLanguage(media.OriginalAudio) == chosen.Code && kind == TrackFull {
			w.State, w.ReasonCode, w.Explanation = StateIgnored, "original_audio", "full subtitle is not wanted for original audio"
		}
		if profile.EmbeddedPolicy == EmbeddedRequired && !satisfied {
			w.ReasonCode, w.Explanation = ReasonMissing, "matching embedded subtitle track is required"
		}
		e.Wanted = append(e.Wanted, w)
	}
	return e
}

func hasEmbedded(tracks []EmbeddedTrack, language string, kind TrackKind, hearingImpaired bool) bool {
	for _, track := range tracks {
		if NormalizeLanguage(track.Language) == NormalizeLanguage(language) && sameTrack(track.Kind, track.HearingImpaired, kind, hearingImpaired) {
			return true
		}
	}
	return false
}

func trackSource(media Media, language string, kind TrackKind, hearingImpaired bool, policy EmbeddedPolicy) string {
	if policy != ExternalRequired && hasEmbedded(media.EmbeddedTracks, language, kind, hearingImpaired) {
		return "embedded"
	}
	if policy != EmbeddedRequired && hasEmbedded(media.ImportedTracks, language, kind, hearingImpaired) {
		return "imported"
	}
	return ""
}

func languageIndex(languages []Language, code string) int {
	for index, language := range languages {
		if NormalizeLanguage(language.Code) == NormalizeLanguage(code) {
			return index
		}
	}
	return -1
}

// UpgradeVariants lists the variants an already satisfied wanted row may still
// be replaced by: only rows satisfied by an external file whose language sits
// below the profile cutoff in the fallback order are eligible.
func UpgradeVariants(profile SubtitleProfile, wanted []Wanted) []Variant {
	NormalizeProfile(&profile)
	if !profile.Enabled || !profile.Monitored || !profile.AllowFallback || profile.CutoffLanguage == "" {
		return nil
	}
	cutoff := languageIndex(profile.Languages, profile.CutoffLanguage)
	if cutoff < 0 {
		return nil
	}
	var out []Variant
	for _, w := range wanted {
		if w.State != StateSatisfied || w.Source == "embedded" {
			continue
		}
		index := languageIndex(profile.Languages, w.Variant.Language)
		if index < 0 || index <= cutoff {
			continue
		}
		for _, language := range profile.Languages[:cutoff+1] {
			out = append(out, canonicalVariant(Variant{Language: language.Code, Kind: w.Variant.Kind, HearingImpaired: w.Variant.HearingImpaired}))
		}
	}
	return out
}
