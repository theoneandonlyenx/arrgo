package indexer

import (
	"reflect"
	"testing"
)

func TestLanguageNameMapsISOCodes(t *testing.T) {
	for code, want := range map[string]string{"en": "English", "JA": "Japanese", "cn": "Chinese", "nb": "Norwegian", "id": "Indonesian", "xx": "", "": ""} {
		if got := LanguageName(code); got != want {
			t.Fatalf("LanguageName(%q) = %q, want %q", code, got, want)
		}
	}
}

func TestTargetTitlesDropsCleanDuplicates(t *testing.T) {
	got := TargetTitles("Aurélie", "Le Merveilleux Voyage d'Aurélie Marchand", []string{"Aurelie", " ", "le merveilleux voyage d aurelie marchand", "Die wundersame Welt der Aurélie"})
	want := []string{"Aurélie", "Le Merveilleux Voyage d'Aurélie Marchand", "Die wundersame Welt der Aurélie"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("titles = %q, want %q", got, want)
	}
}
