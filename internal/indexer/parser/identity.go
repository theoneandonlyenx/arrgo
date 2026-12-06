package parser

import (
	"strings"
	"unicode"
)

var romanNumerals = map[string]string{
	"ii": "2", "iii": "3", "iv": "4", "v": "5", "vi": "6", "vii": "7", "viii": "8", "ix": "9", "x": "10",
	"xi": "11", "xii": "12", "xiii": "13", "xiv": "14", "xv": "15", "xvi": "16", "xvii": "17", "xviii": "18", "xix": "19", "xx": "20",
}

var identityStopWords = map[string]bool{"a": true, "an": true, "the": true, "and": true, "or": true, "of": true}

// CleanTitle reduces a title to the identity key compared for exact equality.
func CleanTitle(s string) string { return cleanIdentity(s, true) }

// CleanTitleStrict is CleanTitle without dropping stop words.
func CleanTitleStrict(s string) string { return cleanIdentity(s, false) }

func cleanIdentity(s string, dropStopWords bool) string {
	s = strings.ReplaceAll(Fold(strings.ToLower(s)), "&", " and ")
	s = strings.Map(func(r rune) rune {
		switch {
		case strings.ContainsRune("'\"`´‘’‚‛“”„‟ʼ′″", r):
			return -1
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			return r
		}
		return ' '
	}, s)
	tokens := strings.Fields(strings.ToLower(s))
	kept := make([]string, 0, len(tokens))
	for i, token := range tokens {
		if arabic, ok := romanNumerals[token]; ok {
			tokens[i] = arabic
		}
		if !dropStopWords || !identityStopWords[tokens[i]] {
			kept = append(kept, tokens[i])
		}
	}
	if len(kept) == 0 {
		kept = tokens
	}
	return strings.Join(kept, "")
}
