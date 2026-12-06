package subtitles

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
)

func TestProbeCapturesFirstVideoStreamCodecAndBitDepth(t *testing.T) {
	cases := []struct {
		name     string
		payload  string
		codec    string
		bitDepth int
	}{
		{"h264 8-bit", `{"streams":[{"index":0,"codec_type":"video","codec_name":"h264","bits_per_raw_sample":"8","pix_fmt":"yuv420p"},{"index":1,"codec_type":"audio","codec_name":"aac"}],"format":{"duration":"60"}}`, "h264", 8},
		{"hevc 10-bit", `{"streams":[{"index":0,"codec_type":"video","codec_name":"mjpeg","disposition":{"attached_pic":1}},{"index":1,"codec_type":"video","codec_name":"hevc","pix_fmt":"yuv420p10le"},{"index":2,"codec_type":"video","codec_name":"h264","bits_per_raw_sample":"8"}],"format":{"duration":"60"}}`, "hevc", 10},
		{"hevc 10-bit big endian", `{"streams":[{"index":0,"codec_type":"video","codec_name":"hevc","pix_fmt":"yuv420p10be"}],"format":{"duration":"60"}}`, "hevc", 10},
		{"hevc 12-bit", `{"streams":[{"index":0,"codec_type":"video","codec_name":"hevc","pix_fmt":"yuv420p12le"}],"format":{"duration":"60"}}`, "hevc", 12},
		{"av1 12-bit big endian", `{"streams":[{"index":0,"codec_type":"video","codec_name":"av1","pix_fmt":"yuv444p12be"}],"format":{"duration":"60"}}`, "av1", 12},
		{"no video stream", `{"streams":[{"index":0,"codec_type":"audio","codec_name":"aac"}],"format":{"duration":"60"}}`, "", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := FFprobeProbe{Binary: fakeFFprobe(t, tc.payload)}.Probe(context.Background(), "Movie.mkv")
			if err != nil {
				t.Fatal(err)
			}
			if result.VideoCodec != tc.codec || result.VideoBitDepth != tc.bitDepth {
				t.Fatalf("video = %q/%d, want %q/%d", result.VideoCodec, result.VideoBitDepth, tc.codec, tc.bitDepth)
			}
		})
	}
}

func fakeFFprobe(t *testing.T, payload string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ffprobe")
	if err := os.WriteFile(path, []byte("#!/bin/sh\ncat <<'PROBEJSON'\n"+payload+"\nPROBEJSON\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProbeCapturesAudioLanguageAndRuntime(t *testing.T) {
	binary := fakeFFprobe(t, `{"streams":[
		{"index":0,"codec_type":"video","codec_name":"h264"},
		{"index":1,"codec_type":"audio","codec_name":"eac3","disposition":{"default":0},"tags":{"language":"eng"}},
		{"index":2,"codec_type":"audio","codec_name":"aac","disposition":{"default":1},"tags":{"language":"JPN"}},
		{"index":3,"codec_type":"subtitle","codec_name":"subrip","tags":{"language":"en","title":"Forced"}}
	],"format":{"duration":"7215.360000"}}`)
	result, err := FFprobeProbe{Binary: binary}.Probe(context.Background(), "Movie.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if !result.AudioKnown || result.OriginalAudio != "ja" {
		t.Fatalf("default audio stream language must be captured: %#v", result)
	}
	if result.RuntimeSeconds != 7215 {
		t.Fatalf("container duration must be captured: %#v", result)
	}
	if len(result.Tracks) != 1 || result.Tracks[0].Kind != TrackForced || result.Tracks[0].StreamIndex != 3 {
		t.Fatalf("embedded inventory must survive audio discovery: %#v", result.Tracks)
	}
}

func TestProbeUndefinedAudioStaysUnknown(t *testing.T) {
	for _, tag := range []string{`"und"`, `""`} {
		binary := fakeFFprobe(t, `{"streams":[{"index":0,"codec_type":"audio","codec_name":"aac","disposition":{"default":1},"tags":{"language":`+tag+`}}],"format":{"duration":"3600.0"}}`)
		result, err := FFprobeProbe{Binary: binary}.Probe(context.Background(), "Movie.mkv")
		if err != nil {
			t.Fatal(err)
		}
		if result.AudioKnown || result.OriginalAudio != "" {
			t.Fatalf("tag %s must not be guessed into a language: %#v", tag, result)
		}
		profile := SubtitleProfile{Name: "English", Enabled: true, Monitored: true, Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull}, OriginalAudioAware: true, EmbeddedPolicy: EmbeddedAllowed}
		wanted := Evaluate(profile, Media{OriginalAudio: result.OriginalAudio, AudioKnown: result.AudioKnown}).Wanted
		if len(wanted) != 1 || wanted[0].ReasonCode != ReasonUnknownAudio {
			t.Fatalf("tag %s must keep the unknown-audio reason: %#v", tag, wanted)
		}
	}
}

func TestOriginalAudioAwareProfileSuppressesFullSubtitle(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	mediaPath := filepath.Join(t.TempDir(), "Movie.mkv")
	if err := os.WriteFile(mediaPath, []byte("media"), 0600); err != nil {
		t.Fatal(err)
	}
	mediaID, _, _ := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	if err := r.SaveProbeResult(mediaID, ProbeResult{OriginalAudio: "eng", AudioKnown: true, RuntimeSeconds: 7200}); err != nil {
		t.Fatal(err)
	}
	media, err := r.Media(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if !media.AudioKnown || media.OriginalAudio != "en" || media.RuntimeSeconds != 7200 {
		t.Fatalf("probe metadata must reach the media identity: %#v", media)
	}
	profile := SubtitleProfile{Name: "English", Enabled: true, Monitored: true, Languages: []Language{{Code: "eng"}}, Kinds: []TrackKind{TrackFull}, OriginalAudioAware: true, EmbeddedPolicy: EmbeddedAllowed}
	wanted := Evaluate(profile, media).Wanted
	if len(wanted) != 1 || wanted[0].State != StateIgnored || wanted[0].ReasonCode != "original_audio" {
		t.Fatalf("full subtitle must be suppressed for original-audio content: %#v", wanted)
	}
}

func TestProbeMetadataIsNotInheritedByReplacedMediaVersion(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	mediaPath := filepath.Join(t.TempDir(), "Movie.mkv")
	if err := os.WriteFile(mediaPath, []byte("media"), 0600); err != nil {
		t.Fatal(err)
	}
	mediaID, _, _ := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	if err := r.SaveProbeResult(mediaID, ProbeResult{OriginalAudio: "jpn", AudioKnown: true, RuntimeSeconds: 7200}); err != nil {
		t.Fatal(err)
	}
	var intentID int64
	if err := db.QueryRow(`SELECT intent_id FROM fulfillment_verified_media_files WHERE id=?`, mediaID).Scan(&intentID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO fulfillment_verified_media_files (intent_id,path,size_bytes,kind,verified_at,content_digest) VALUES (?,?,0,'movie','2026-01-02T00:00:00Z','version-b')`, intentID, mediaPath); err != nil {
		t.Fatal(err)
	}
	var replacementID int64
	if err := db.QueryRow(`SELECT id FROM fulfillment_verified_media_files WHERE content_digest='version-b'`).Scan(&replacementID); err != nil {
		t.Fatal(err)
	}
	replacement, err := r.Media(replacementID)
	if err != nil {
		t.Fatal(err)
	}
	if replacement.AudioKnown || replacement.OriginalAudio != "" || replacement.RuntimeSeconds != 0 {
		t.Fatalf("a replaced media version must start unknown: %#v", replacement)
	}
}
