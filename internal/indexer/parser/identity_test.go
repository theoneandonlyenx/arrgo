package parser

import "testing"

func TestCleanTitleEquality(t *testing.T) {
	tests := []struct {
		a, b  string
		equal bool
	}{
		{"WALL·E", "WALL-E", true},
		{"Aurélie", "Aurelie", true},
		{"Daimyō", "Daimyo", true},
		{"Léon: The Professional", "Leon The Professional", true},
		{"Fast & Furious", "Fast and Furious", true},
		{"Marlow's Eleven", "Marlows Eleven", true},
		{"Marlow’s Eleven", "Marlows Eleven", true},
		{"Rocky II", "Rocky 2", true},
		{"Saw II", "Saw III", false},
		{"The Cubicle", "Cubicle", true},
		{"S.W.A.T.", "S W A T", true},
		{"Straße", "Strasse", true},
		{"Se7en", "Seven", false},
	}
	for _, test := range tests {
		t.Run(test.a+"|"+test.b, func(t *testing.T) {
			a, b := CleanTitle(test.a), CleanTitle(test.b)
			if (a == b) != test.equal {
				t.Fatalf("CleanTitle(%q)=%q CleanTitle(%q)=%q, want equal=%v", test.a, a, test.b, b, test.equal)
			}
		})
	}
}

func TestCleanTitleStrictKeepsStopWords(t *testing.T) {
	tests := map[string]string{
		"Fast & Furious":           "fastandfurious",
		"The Fast and the Furious": "thefastandthefurious",
		"Romeo + Juliet":           "romeojuliet",
		"Rocky II":                 "rocky2",
		"Léon: The Professional":   "leontheprofessional",
	}
	for input, want := range tests {
		if got := CleanTitleStrict(input); got != want {
			t.Fatalf("CleanTitleStrict(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestCleanTitleValues(t *testing.T) {
	tests := map[string]string{
		"It":                      "it",
		"The The":                 "thethe",
		"Star Wars: Episode IV":   "starwarsepisode4",
		"Fast & Furious":          "fastfurious",
		"千と千尋の神隠し":                "千と千尋の神隠し",
		"Harry Potter and Part 1": "harrypotterpart1",
		"I, Robot":                "irobot",
	}
	for input, want := range tests {
		if got := CleanTitle(input); got != want {
			t.Fatalf("CleanTitle(%q) = %q, want %q", input, got, want)
		}
	}
}
