package parser

import "testing"

func TestFold(t *testing.T) {
	for input, want := range map[string]string{
		"Aurélie":             "Aurelie",
		"ÉCOLE":               "ECOLE",
		"Straße":              "Strasse",
		"STRAẞE":              "STRASSE",
		"Æon Flax":            "AEon Flax",
		"cæsar":               "caesar",
		"Œuvre cœur":          "OEuvre coeur",
		"Søren Ørsted":        "Soren Orsted",
		"Đorđe":               "Dorde",
		"Łódź":                "Lodz",
		"ﬁlm":                 "film",
		"千と千尋の神隠し":            "千と千尋の神隠し",
		"기생충":                 "기생충",
		"Marlow's Eleven":     "Marlow's Eleven",
		"Mission: Impossible": "Mission: Impossible",
		"ガンダム":                "ガンダム",
		"ガンダム":               "ガンダム",
		"Война и мир":         "Война и мир",
		"й":                  "й",
		"ёж":                  "ёж",
		"Daimyō":              "Daimyo",
		"Aurélie":            "Aurelie",
		"Pokémon ポケモン":        "Pokemon ポケモン",
		"สวัสดี":              "สวัสดี",
		"नमस्ते":              "नमस्ते",
		"":                    "",
	} {
		if got := Fold(input); got != want {
			t.Errorf("Fold(%q) = %q, want %q", input, got, want)
		}
	}
}
