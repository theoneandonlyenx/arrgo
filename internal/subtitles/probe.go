package subtitles

import (
	"context"
	"encoding/json"
	"os/exec"
	"strconv"
	"strings"
)

// ProbeResult is the media identity a container probe can establish for one
// verified media version: its embedded subtitle inventory, the original audio
// language when the container states one, the container runtime, and the
// codec and bit depth of its first video stream.
type ProbeResult struct {
	Tracks         []EmbeddedTrack
	OriginalAudio  string
	AudioKnown     bool
	RuntimeSeconds int
	VideoCodec     string
	VideoBitDepth  int
}

// MediaProbe inspects a media container. Discovery is best-effort verification
// evidence: no probe available means nothing is claimed for the verified media
// version.
type MediaProbe interface {
	Probe(ctx context.Context, mediaPath string) (ProbeResult, error)
}

type FFprobeProbe struct {
	// Binary is the ffprobe executable; defaults to "ffprobe".
	Binary string
}

func (p FFprobeProbe) Probe(ctx context.Context, mediaPath string) (ProbeResult, error) {
	binary := p.Binary
	if binary == "" {
		binary = "ffprobe"
	}
	if _, err := exec.LookPath(binary); err != nil {
		return ProbeResult{}, nil
	}
	cmd := exec.CommandContext(ctx, binary, "-v", "quiet", "-print_format", "json", "-show_streams", "-show_format", mediaPath)
	out, err := cmd.Output()
	if err != nil {
		return ProbeResult{}, nil
	}
	var probe struct {
		Streams []struct {
			Index       int    `json:"index"`
			CodecType   string `json:"codec_type"`
			CodecName   string `json:"codec_name"`
			BitsPerRaw  string `json:"bits_per_raw_sample"`
			PixFmt      string `json:"pix_fmt"`
			Disposition struct {
				Default     int `json:"default"`
				AttachedPic int `json:"attached_pic"`
			} `json:"disposition"`
			Tags struct {
				Language string `json:"language"`
				Title    string `json:"title"`
			} `json:"tags"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &probe); err != nil {
		return ProbeResult{}, nil
	}
	var result ProbeResult
	audioSeen, audioDefault := false, false
	for _, stream := range probe.Streams {
		if stream.CodecType == "video" {
			if result.VideoCodec == "" && stream.Disposition.AttachedPic == 0 {
				result.VideoCodec = stream.CodecName
				result.VideoBitDepth, _ = strconv.Atoi(stream.BitsPerRaw)
				for _, depth := range []int{10, 12} {
					suffix := strconv.Itoa(depth)
					if result.VideoBitDepth == 0 && (strings.HasSuffix(stream.PixFmt, suffix+"le") || strings.HasSuffix(stream.PixFmt, suffix+"be")) {
						result.VideoBitDepth = depth
					}
				}
			}
			continue
		}
		if stream.CodecType == "audio" {
			if !audioSeen || (stream.Disposition.Default == 1 && !audioDefault) {
				result.OriginalAudio = NormalizeLanguage(stream.Tags.Language)
				audioSeen, audioDefault = true, stream.Disposition.Default == 1
			}
			continue
		}
		if stream.CodecType != "subtitle" {
			continue
		}
		track := EmbeddedTrack{
			Language:    NormalizeLanguage(stream.Tags.Language),
			Kind:        TrackFull,
			Codec:       stream.CodecName,
			Title:       stream.Tags.Title,
			StreamIndex: stream.Index,
		}
		title := strings.ToLower(stream.Tags.Title + " " + stream.Tags.Language)
		switch {
		case strings.Contains(title, "sdh"), strings.Contains(title, "hearing"):
			track.Kind = TrackSDH
			track.HearingImpaired = true
		case strings.Contains(title, "forced"), strings.Contains(title, "foreign"):
			track.Kind = TrackForced
		}
		result.Tracks = append(result.Tracks, track)
	}
	if result.OriginalAudio == "" || result.OriginalAudio == "und" {
		result.OriginalAudio = ""
	} else {
		result.AudioKnown = true
	}
	if seconds, err := strconv.ParseFloat(probe.Format.Duration, 64); err == nil && seconds > 0 {
		result.RuntimeSeconds = int(seconds)
	}
	return result, nil
}
