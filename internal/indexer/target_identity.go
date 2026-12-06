package indexer

import (
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

var languageNamesByCode = map[string]string{
	"en": "English", "ja": "Japanese", "ko": "Korean", "fr": "French", "de": "German", "es": "Spanish",
	"it": "Italian", "pt": "Portuguese", "ru": "Russian", "zh": "Chinese", "cn": "Chinese", "hi": "Hindi",
	"ta": "Tamil", "te": "Telugu", "ml": "Malayalam", "kn": "Kannada", "bn": "Bengali", "sv": "Swedish",
	"da": "Danish", "no": "Norwegian", "nb": "Norwegian", "fi": "Finnish", "nl": "Dutch", "pl": "Polish",
	"cs": "Czech", "hu": "Hungarian", "tr": "Turkish", "ar": "Arabic", "he": "Hebrew", "uk": "Ukrainian",
	"th": "Thai", "vi": "Vietnamese", "id": "Indonesian",
}

// LanguageName maps an ISO 639-1 code to the language name the parser emits,
// or "" when the code is unknown.
func LanguageName(code string) string {
	return languageNamesByCode[strings.ToLower(strings.TrimSpace(code))]
}

// TargetTitles returns the primary title followed by the original title and
// the alternates, dropping empty titles and titles whose clean form repeats.
func TargetTitles(primary, original string, alternates []string) []string {
	titles := make([]string, 0, len(alternates)+2)
	seen := map[string]bool{}
	for _, title := range append([]string{primary, original}, alternates...) {
		title = strings.TrimSpace(title)
		key := parser.CleanTitle(title)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		titles = append(titles, title)
	}
	return titles
}
