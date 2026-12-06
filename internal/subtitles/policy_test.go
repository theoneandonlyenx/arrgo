package subtitles

import "testing"

func TestEvaluateEmbeddedVariants(t *testing.T) {
	p := SubtitleProfile{ID: 1, Revision: 2, Name: "English", Enabled: true, Monitored: true, Languages: []Language{{Code: "en_US"}}, Kinds: []TrackKind{TrackFull, TrackForced}, EmbeddedPolicy: EmbeddedAllowed}
	m := Media{VerifiedMediaID: 9, EmbeddedTracks: []EmbeddedTrack{{Language: "en-us", Kind: TrackFull}}}
	e := Evaluate(p, m)
	if len(e.Wanted) != 2 || e.Wanted[0].State != StateSatisfied || e.Wanted[1].State != StateWanted {
		t.Fatalf("unexpected evaluation: %#v", e)
	}
}

func TestEvaluateUnknownOriginalAudio(t *testing.T) {
	p := SubtitleProfile{Name: "Fallback", Enabled: true, Monitored: true, Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull}, OriginalAudioAware: true, EmbeddedPolicy: EmbeddedAllowed}
	e := Evaluate(p, Media{})
	if e.Wanted[0].ReasonCode != ReasonUnknownAudio {
		t.Fatalf("reason=%q", e.Wanted[0].ReasonCode)
	}
}

func TestValidateProfile(t *testing.T) {
	p := SubtitleProfile{Name: "x", Languages: []Language{{Code: "en"}, {Code: "en"}}, Kinds: []TrackKind{TrackFull}, EmbeddedPolicy: EmbeddedAllowed}
	if err := ValidateProfile(p); err == nil {
		t.Fatal("expected duplicate language rejection")
	}
}

func TestEvaluateDoesNotTreatHITrackAsNormalTrack(t *testing.T) {
	p := SubtitleProfile{Enabled: true, Monitored: true, Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull}, EmbeddedPolicy: EmbeddedAllowed}
	e := Evaluate(p, Media{EmbeddedTracks: []EmbeddedTrack{{Language: "en", Kind: TrackFull, HearingImpaired: true}}})
	if e.Wanted[0].State != StateWanted {
		t.Fatalf("wanted=%#v", e.Wanted[0])
	}
}

func TestCutoffRequestsUpgradeFromLowerFallback(t *testing.T) {
	p := SubtitleProfile{Enabled: true, Monitored: true, Languages: []Language{{Code: "en"}, {Code: "fr"}, {Code: "es"}}, Kinds: []TrackKind{TrackFull}, AllowFallback: true, CutoffLanguage: "fr", EmbeddedPolicy: EmbeddedAllowed}
	e := Evaluate(p, Media{EmbeddedTracks: []EmbeddedTrack{{Language: "es", Kind: TrackFull}}})
	if len(e.Wanted) != 1 || e.Wanted[0].State != StateWanted || e.Wanted[0].Variant.Language != "fr" {
		t.Fatalf("evaluation=%#v", e)
	}
}
