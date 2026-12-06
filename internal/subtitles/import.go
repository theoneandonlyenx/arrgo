package subtitles

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	maxSubtitleBytes         = 4 << 20
	maxArchiveMembers        = 16
	maxArchiveExtractedBytes = 8 << 20
)

var ErrUnsafeSubtitle = errors.New("the downloaded file was not a readable subtitle, or it pointed somewhere outside the media folder, so it was discarded")

func StageSubtitle(mediaPath, language string, kind TrackKind, data []byte) (string, string, func(), error) {
	normalized, format, err := NormalizeSubtitle(data)
	if err != nil {
		return "", "", func() {}, err
	}
	dest := subtitleDestination(mediaPath, language, kind, format)
	dir := filepath.Dir(dest)
	tmp, err := os.CreateTemp(dir, ".subtitle-*")
	if err != nil {
		return "", "", func() {}, err
	}
	name := tmp.Name()
	cleanup := func() { _ = os.Remove(name) }
	if _, err = tmp.Write(normalized); err != nil {
		tmp.Close()
		cleanup()
		return "", "", func() {}, err
	}
	if err = tmp.Sync(); err != nil {
		tmp.Close()
		cleanup()
		return "", "", func() {}, err
	}
	if err = tmp.Close(); err != nil {
		cleanup()
		return "", "", func() {}, err
	}
	return name, dest, func() { cleanup() }, nil
}

func subtitleDestination(mediaPath, language string, kind TrackKind, format string) string {
	ext := filepath.Ext(mediaPath)
	base := strings.TrimSuffix(filepath.Base(mediaPath), ext)
	return filepath.Join(filepath.Dir(mediaPath), fmt.Sprintf("%s.%s.%s.%s", base, NormalizeLanguage(language), kind, format))
}

func NormalizeSubtitle(data []byte) ([]byte, string, error) {
	if len(data) == 0 || len(data) > maxSubtitleBytes {
		return nil, "", ErrUnsafeSubtitle
	}
	if !utf8.Valid(data) {
		return nil, "", fmt.Errorf("%w: subtitle must be UTF-8", ErrUnsafeSubtitle)
	}
	normalized := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	normalized = bytes.TrimSpace(normalized)
	if len(normalized) == 0 {
		return nil, "", ErrUnsafeSubtitle
	}
	text := string(normalized)
	switch {
	case strings.HasPrefix(text, "WEBVTT"):
		return append(normalized, '\n'), "vtt", nil
	case strings.Contains(text, "[Script Info]") || strings.Contains(text, "[V4+ Styles]"):
		return append(normalized, '\n'), "ass", nil
	case strings.Contains(text, " --> "):
		return append(normalized, '\n'), "srt", nil
	default:
		return nil, "", fmt.Errorf("%w: unsupported subtitle format", ErrUnsafeSubtitle)
	}
}

func ExtractSubtitle(data []byte) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		normalized, _, normalizeErr := NormalizeSubtitle(data)
		return normalized, normalizeErr
	}
	if len(zr.File) == 0 || len(zr.File) > maxArchiveMembers {
		return nil, ErrUnsafeSubtitle
	}
	var selected []byte
	var total int64
	for _, f := range zr.File {
		cleanName := filepath.Clean(f.Name)
		if f.FileInfo().IsDir() || filepath.IsAbs(f.Name) || cleanName == ".." || strings.HasPrefix(cleanName, ".."+string(filepath.Separator)) {
			return nil, ErrUnsafeSubtitle
		}
		if !strings.HasSuffix(strings.ToLower(f.Name), ".srt") && !strings.HasSuffix(strings.ToLower(f.Name), ".vtt") && !strings.HasSuffix(strings.ToLower(f.Name), ".ass") {
			continue
		}
		if f.UncompressedSize64 > maxSubtitleBytes || total+int64(f.UncompressedSize64) > maxArchiveExtractedBytes {
			return nil, ErrUnsafeSubtitle
		}
		rc, openErr := f.Open()
		if openErr != nil {
			return nil, openErr
		}
		content, readErr := io.ReadAll(io.LimitReader(rc, maxSubtitleBytes+1))
		closeErr := rc.Close()
		if readErr != nil {
			return nil, readErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if len(content) > maxSubtitleBytes {
			return nil, ErrUnsafeSubtitle
		}
		total += int64(len(content))
		if selected != nil {
			return nil, fmt.Errorf("%w: archive has multiple subtitle files", ErrUnsafeSubtitle)
		}
		selected = content
	}
	if selected == nil {
		return nil, ErrUnsafeSubtitle
	}
	_, _, err = NormalizeSubtitle(selected)
	return selected, err
}

type Sidecar struct {
	Path    string
	Variant Variant
}

var sidecarFormats = map[string]bool{".srt": true, ".vtt": true, ".ass": true}

// DiscoverSidecars lists subtitle files written beside the media file by ArrGo
// or by another manager such as Bazarr. A name whose language cannot be read
// confidently is skipped rather than guessed.
func DiscoverSidecars(mediaPath string) []Sidecar {
	dir := filepath.Dir(mediaPath)
	base := strings.TrimSuffix(filepath.Base(mediaPath), filepath.Ext(mediaPath))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []Sidecar
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || !strings.HasPrefix(name, base+".") {
			continue
		}
		ext := strings.ToLower(filepath.Ext(name))
		if !sidecarFormats[ext] || len(name) <= len(base)+1+len(ext) {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.Size() == 0 || info.Size() > maxSubtitleBytes {
			continue
		}
		variant, ok := parseSidecarName(name[len(base)+1 : len(name)-len(ext)])
		if !ok {
			continue
		}
		out = append(out, Sidecar{Path: filepath.Join(dir, name), Variant: variant})
	}
	return out
}

func parseSidecarName(suffix string) (Variant, bool) {
	parts := strings.Split(strings.ToLower(suffix), ".")
	language, ok := sidecarLanguage(parts[0])
	if !ok {
		return Variant{}, false
	}
	variant := Variant{Language: language, Kind: TrackFull}
	for _, flag := range parts[1:] {
		switch flag {
		case "full", "default":
		case "forced":
			variant.Kind = TrackForced
		case "sdh", "hi", "cc":
			variant.Kind, variant.HearingImpaired = TrackSDH, true
		default:
			return Variant{}, false
		}
	}
	return variant, true
}

// sidecarLanguage accepts only a language tag whose primary subtag is a known
// language, so an arbitrary dotted word in a file name is not read as one.
func sidecarLanguage(token string) (string, bool) {
	base, _, _ := strings.Cut(token, "-")
	if _, ok := languageAliases[base]; !ok {
		return "", false
	}
	return NormalizeLanguage(token), true
}
