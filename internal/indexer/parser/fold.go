package parser

import (
	"strings"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

var letterFolds = strings.NewReplacer(
	"ß", "ss", "ẞ", "SS",
	"æ", "ae", "Æ", "AE",
	"œ", "oe", "Œ", "OE",
	"ø", "o", "Ø", "O",
	"đ", "d", "Đ", "D",
	"ł", "l", "Ł", "L",
)

// Fold strips diacritics and expands ligatures in Latin-script text while
// preserving case. Text in other scripts is only normalized to NFC.
func Fold(s string) string {
	var folded strings.Builder
	runStart, runLatin := 0, false
	for i, r := range s {
		latin := runLatin
		if !unicode.In(r, unicode.M) {
			latin = unicode.In(r, unicode.Latin)
		}
		if latin != runLatin && i > runStart {
			folded.WriteString(foldRun(s[runStart:i], runLatin))
			runStart = i
		}
		runLatin = latin
	}
	folded.WriteString(foldRun(s[runStart:], runLatin))
	return letterFolds.Replace(folded.String())
}

func foldRun(run string, latin bool) string {
	if !latin {
		return norm.NFC.String(run)
	}
	folded, _, err := transform.String(transform.Chain(norm.NFKD, runes.Remove(runes.In(unicode.Mn)), norm.NFC), run)
	if err != nil {
		return norm.NFC.String(run)
	}
	return folded
}
