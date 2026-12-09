package notifications

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
)

type DiscordConfig struct {
	WebhookURL string `json:"webhookUrl"`
	Username   string `json:"username"`
	AvatarURL  string `json:"avatarUrl"`
}

type DiscordProvider struct{}

func init() { register("Discord", &DiscordProvider{}, "webhookUrl") }

type discordMessage struct {
	Username  string         `json:"username,omitempty"`
	AvatarURL string         `json:"avatar_url,omitempty"`
	Embeds    []discordEmbed `json:"embeds"`
}

type discordEmbed struct {
	Title       string         `json:"title"`
	Description string         `json:"description,omitempty"`
	Color       int            `json:"color"`
	Thumbnail   *discordImage  `json:"thumbnail,omitempty"`
	Fields      []discordField `json:"fields,omitempty"`
}

type discordImage struct {
	URL string `json:"url"`
}

type discordField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline"`
}

const discordEmbedTotalLimit = 6000

const (
	discordGreen  = 0x2ECC71
	discordBlue   = 0x3498DB
	discordOrange = 0xE67E22
	discordRed    = 0xE74C3C
	discordYellow = 0xF1C40F
	discordGrey   = 0x95A5A6
)

func (p *DiscordProvider) Send(ctx context.Context, n *Notification, ev Event) error {
	var cfg DiscordConfig
	if err := decodeConfig(n, &cfg); err != nil {
		return err
	}
	webhook, err := checkChannelURL("Discord", "webhookUrl", cfg.WebhookURL)
	if err != nil {
		return err
	}
	username := strings.TrimSpace(cfg.Username)
	if len([]rune(username)) > 80 || strings.Contains(strings.ToLower(username), "discord") {
		return fmt.Errorf("Discord username must be at most 80 characters and must not contain \"discord\"")
	}

	embed := discordEmbed{
		Title:       clip(ev.Subject, 256),
		Description: clip(ev.Message, 4096),
		Color:       discordColor(ev),
	}
	if pl := ev.Payload; pl != nil {
		if isHTTPURL(pl.PosterURL) {
			embed.Thumbnail = &discordImage{URL: pl.PosterURL}
		}
		if pl.Quality != "" {
			embed.Fields = append(embed.Fields, discordField{Name: "Quality", Value: clip(pl.Quality, 1024), Inline: true})
		}
		if pl.Release != "" {
			embed.Fields = append(embed.Fields, discordField{Name: "Release", Value: clip(pl.Release, 1024)})
		}
		if len(pl.Episodes) > 1 {
			embed.Fields = append(embed.Fields, discordField{Name: "Episodes", Value: clip(episodeSpan(pl.Episodes), 1024)})
		}
	}
	// Discord rejects the whole message when the embed's text exceeds 6000
	// characters in total; the description is the only free-length part.
	if over := embed.textLen() - discordEmbedTotalLimit; over > 0 {
		embed.Description = clip(embed.Description, max(len([]rune(embed.Description))-over, 1))
	}
	msg := discordMessage{Username: username, Embeds: []discordEmbed{embed}}
	if isHTTPURL(cfg.AvatarURL) {
		msg.AvatarURL = strings.TrimSpace(cfg.AvatarURL)
	}
	if err := sendJSON(ctx, http.MethodPost, webhook, msg, nil); err != nil {
		return fmt.Errorf("send Discord message: %w", scrubSecrets(err, discordSecrets(webhook)...))
	}
	return nil
}

// discordSecrets masks the webhook URL, its path token and any query values so
// a server that echoes the request cannot leak them into a log.
func discordSecrets(webhook string) []string {
	secrets := []string{webhook}
	parsed, err := url.Parse(webhook)
	if err != nil {
		return secrets
	}
	for _, values := range parsed.Query() {
		secrets = append(secrets, values...)
	}
	if token := path.Base(parsed.Path); token != "." && token != "/" {
		secrets = append(secrets, token)
	}
	return secrets
}

func (e discordEmbed) textLen() int {
	n := len([]rune(e.Title)) + len([]rune(e.Description))
	for _, f := range e.Fields {
		n += len([]rune(f.Name)) + len([]rune(f.Value))
	}
	return n
}

// isHTTPURL reports whether raw is an absolute http(s) URL; Discord rejects
// the message when an image URL is anything else.
func isHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func discordColor(ev Event) int {
	switch ev.Type {
	case EventTypeImport:
		return discordGreen
	case EventTypeGrab:
		return discordBlue
	case EventTypeUpgrade:
		return discordOrange
	case EventTypeDownloadFailure, EventTypeMovieDelete, EventTypeSeriesDelete, EventTypeMovieFileDelete, EventTypeMovieFileDeleteUpgrade:
		return discordRed
	case EventTypeManualInteraction:
		return discordYellow
	case EventTypeHealthIssue:
		if ev.Payload != nil && ev.Payload.HealthLevel == "warning" {
			return discordYellow
		}
		return discordRed
	}
	return discordGrey
}

// episodeSpan renders a pack compactly: "S01E01–E10" for one unbroken run,
// otherwise a comma list.
func episodeSpan(eps []EpisodeInfo) string {
	sorted := slices.Clone(eps)
	slices.SortFunc(sorted, func(a, b EpisodeInfo) int {
		return cmp.Or(cmp.Compare(a.SeasonNumber, b.SeasonNumber), cmp.Compare(a.EpisodeNumber, b.EpisodeNumber))
	})
	contiguous := true
	parts := make([]string, len(sorted))
	for i, e := range sorted {
		parts[i] = fmt.Sprintf("S%02dE%02d", e.SeasonNumber, e.EpisodeNumber)
		if i > 0 && (e.SeasonNumber != sorted[i-1].SeasonNumber || e.EpisodeNumber != sorted[i-1].EpisodeNumber+1) {
			contiguous = false
		}
	}
	if contiguous {
		return fmt.Sprintf("%s–E%02d", parts[0], sorted[len(sorted)-1].EpisodeNumber)
	}
	return strings.Join(parts, ", ")
}
