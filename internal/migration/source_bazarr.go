package migration

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/subtitles"
	"gopkg.in/yaml.v3"
)

const (
	bazarrDefaultTimeout   = 30 * time.Second
	bazarrMaxResponseBytes = 32 << 20 // 32 MiB
	bazarrMaxConfigBytes   = 4 << 20  // 4 MiB
	bazarrAnyCutoffID      = 65535
)

var bazarrLangCodePattern = regexp.MustCompile(`^[a-z]{2,3}(-[a-z0-9]{2,8})*$`)

// BazarrReader extracts a read-only, secret-free snapshot from a live Bazarr
// API or a Bazarr backup archive containing bazarr.db and optional config.yaml.
type BazarrReader struct {
	httpClient *http.Client
}

// NewBazarrReader returns a Bazarr SourceReader. If httpClient is nil,
// a default client with a bounded timeout is used.
func NewBazarrReader(httpClient *http.Client) *BazarrReader {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: bazarrDefaultTimeout}
	}
	return &BazarrReader{httpClient: httpClient}
}

// ReadLive connects read-only (GET-only) to a live Bazarr instance using
// X-API-KEY authentication and returns a secret-free SnapshotPayload.
func (r *BazarrReader) ReadLive(ctx context.Context, req LiveSourceRequest) (*SnapshotPayload, error) {
	baseURL, err := bazarrNormalizeBaseURL(req.URL)
	if err != nil {
		return nil, fmt.Errorf("bazarr live url: %w", err)
	}
	apiKey := strings.TrimSpace(req.APIKey)
	if apiKey == "" {
		return nil, fmt.Errorf("bazarr live capture requires an API key")
	}

	payload := &SnapshotPayload{
		SourceApp: SourceBazarr,
	}

	statusBody, err := r.bazarrGetRaw(ctx, baseURL+"/api/system/status", apiKey)
	if err != nil {
		return nil, fmt.Errorf("bazarr system status: %w", bazarrScrubError(err, apiKey))
	}
	version, statusProviders := bazarrParseStatus(statusBody)
	payload.SourceVersion = version

	profilesBody, err := r.bazarrGetRaw(ctx, baseURL+"/api/system/languages/profiles", apiKey)
	if err != nil {
		return nil, fmt.Errorf("bazarr language profiles: %w", bazarrScrubError(err, apiKey))
	}
	rawProfiles, err := bazarrDecodeProfiles(profilesBody)
	if err != nil {
		return nil, fmt.Errorf("decoding bazarr language profiles: %w", err)
	}

	moviesBody, err := r.bazarrGetRaw(ctx, baseURL+"/api/movies", apiKey)
	if err != nil {
		return nil, fmt.Errorf("bazarr movies: %w", bazarrScrubError(err, apiKey))
	}
	rawMovies, err := bazarrDecodeMovies(moviesBody)
	if err != nil {
		return nil, fmt.Errorf("decoding bazarr movies: %w", err)
	}

	seriesBody, err := r.bazarrGetRaw(ctx, baseURL+"/api/series", apiKey)
	if err != nil {
		return nil, fmt.Errorf("bazarr series: %w", bazarrScrubError(err, apiKey))
	}
	rawSeries, err := bazarrDecodeSeries(seriesBody)
	if err != nil {
		return nil, fmt.Errorf("decoding bazarr series: %w", err)
	}

	// Best-effort non-secret provider status discovery; /api/system/providers
	// only returns provider names and health statuses, never credentials.
	providers := append([]string(nil), statusProviders...)
	if provBody, provErr := r.bazarrGetRaw(ctx, baseURL+"/api/system/providers", apiKey); provErr == nil {
		providers = append(providers, bazarrParseProvidersEndpoint(provBody)...)
	}

	profileNames := make(map[int]string, len(rawProfiles))
	for _, rp := range rawProfiles {
		rec, warns := bazarrMapProfile(rp, subtitles.EmbeddedAllowed, false)
		payload.Warnings = append(payload.Warnings, warns...)
		if rec != nil {
			payload.SubtitleProfiles = append(payload.SubtitleProfiles, *rec)
			profileNames[rec.SourceID] = rec.Name
		}
	}

	for _, m := range rawMovies {
		tmdbID := bazarrParseInt(m.TmdbID)
		profileID := bazarrParseInt(m.ProfileID)
		if tmdbID <= 0 || profileID <= 0 {
			continue
		}
		payload.SubtitleAssignments = append(payload.SubtitleAssignments, SubtitleAssignmentRecord{
			SourceApp:       SourceBazarr,
			MediaType:       "movie",
			TmdbID:          tmdbID,
			ProfileSourceID: profileID,
			ProfileName:     profileNames[profileID],
		})
	}

	for _, s := range rawSeries {
		tvdbID := bazarrParseInt(s.TvdbID)
		profileID := bazarrParseInt(s.ProfileID)
		if tvdbID <= 0 || profileID <= 0 {
			continue
		}
		payload.SubtitleAssignments = append(payload.SubtitleAssignments, SubtitleAssignmentRecord{
			SourceApp:       SourceBazarr,
			MediaType:       "show",
			TvdbID:          tvdbID,
			ProfileSourceID: profileID,
			ProfileName:     profileNames[profileID],
		})
	}

	bazarrAppendProviderHints(payload, providers)
	return payload, nil
}

// ReadArchive extracts a secret-free SnapshotPayload from bazarr.db and
// optional config.yaml inside archiveDir.
func (r *BazarrReader) ReadArchive(ctx context.Context, archiveDir string) (*SnapshotPayload, error) {
	dbPath, configPath, err := bazarrFindArchiveFiles(archiveDir)
	if err != nil {
		return nil, err
	}

	db, err := OpenReadOnlySQLite(ctx, dbPath)
	if err != nil {
		return nil, fmt.Errorf("opening bazarr database: %w", err)
	}
	defer db.Close()

	payload := &SnapshotPayload{
		SourceApp: SourceBazarr,
	}

	embeddedPolicy := subtitles.EmbeddedAllowed
	defaultProfileIDs := make(map[int]bool)
	var providers []string

	if configPath != "" {
		cfg, cfgErr := bazarrReadNonSecretConfigYAML(configPath)
		if cfgErr != nil {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "subtitle_config",
				Code:     "config_yaml_unreadable",
				Item:     filepath.Base(configPath),
				Message:  "optional config.yaml could not be parsed for non-secret settings",
			})
		} else {
			if cfg.General.UseEmbeddedSubs != nil && !*cfg.General.UseEmbeddedSubs {
				embeddedPolicy = subtitles.ExternalRequired
			}
			if cfg.General.MovieDefaultProfile != nil && *cfg.General.MovieDefaultProfile > 0 {
				defaultProfileIDs[*cfg.General.MovieDefaultProfile] = true
			}
			if cfg.General.SerieDefaultProfile != nil && *cfg.General.SerieDefaultProfile > 0 {
				defaultProfileIDs[*cfg.General.SerieDefaultProfile] = true
			}
			providers = append(providers, cfg.General.EnabledProviders...)
		}
	}

	profileNames, err := bazarrReadArchiveProfiles(ctx, db, embeddedPolicy, defaultProfileIDs, payload)
	if err != nil {
		return nil, err
	}
	if err := bazarrReadArchiveMovies(ctx, db, profileNames, payload); err != nil {
		return nil, err
	}
	if err := bazarrReadArchiveShows(ctx, db, profileNames, payload); err != nil {
		return nil, err
	}

	bazarrAppendProviderHints(payload, providers)

	historyCount := 0
	if n, ok := bazarrTableRowCount(ctx, db, "table_history_movie"); ok {
		historyCount += n
	}
	if n, ok := bazarrTableRowCount(ctx, db, "table_history_episode"); ok {
		historyCount += n
	}
	if historyCount > 0 {
		payload.OmittedItems = append(payload.OmittedItems, OmittedItem{
			SourceApp: SourceBazarr,
			Category:  "History",
			Count:     historyCount,
			Reason:    "Bazarr subtitle download history is not migrated to ArrGo",
		})
	}

	return payload, nil
}

// bazarrConfigYAML intentionally decodes ONLY non-secret general settings so
// auth credentials and provider passwords/API keys are never read into memory.
type bazarrConfigYAML struct {
	General struct {
		EnabledProviders    []string `yaml:"enabled_providers"`
		UseEmbeddedSubs     *bool    `yaml:"use_embedded_subs"`
		MovieDefaultProfile *int     `yaml:"movie_default_profile"`
		SerieDefaultProfile *int     `yaml:"serie_default_profile"`
	} `yaml:"general"`
}

type bazarrRawProfile struct {
	ProfileID int
	Name      string
	Cutoff    any
	Items     []bazarrRawProfileItem
}

type bazarrRawProfileItem struct {
	ID           any    `json:"id"`
	Language     string `json:"language"`
	AudioExclude any    `json:"audio_exclude"`
	HI           any    `json:"hi"`
	Forced       any    `json:"forced"`
}

type bazarrAPIMovie struct {
	TmdbID    any `json:"tmdbId"`
	ProfileID any `json:"profileId"`
}

type bazarrAPISeries struct {
	TvdbID    any `json:"tvdbId"`
	ProfileID any `json:"profileId"`
}

func (r *BazarrReader) bazarrGetRaw(ctx context.Context, endpoint, apiKey string) ([]byte, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("X-API-KEY", apiKey)
	httpReq.Header.Set("Accept", "application/json")

	resp, err := r.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, bazarrMaxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("reading response: %w", err)
	}
	if int64(len(body)) > bazarrMaxResponseBytes {
		return nil, fmt.Errorf("response exceeds %d bytes", bazarrMaxResponseBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("unexpected HTTP %d", resp.StatusCode)
	}
	return body, nil
}

func bazarrNormalizeBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("URL is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("URL must be an absolute http:// or https:// URL")
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	cleaned := strings.TrimRight(u.String(), "/")
	cleaned = strings.TrimSuffix(cleaned, "/api")
	return strings.TrimRight(cleaned, "/"), nil
}

func bazarrScrubError(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = fmt.Errorf("%s: %w", urlErr.Op, urlErr.Err)
	}
	msg := err.Error()
	for _, s := range secrets {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "[redacted]")
		}
	}
	return errors.New(msg)
}

func bazarrParseStatus(body []byte) (string, []string) {
	type statusFields struct {
		BazarrVersion    string   `json:"bazarr_version"`
		Version          string   `json:"version"`
		EnabledProviders []string `json:"enabled_providers"`
	}
	var wrapped struct {
		Data statusFields `json:"data"`
	}
	if err := json.Unmarshal(body, &wrapped); err == nil {
		ver := strings.TrimSpace(wrapped.Data.BazarrVersion)
		if ver == "" {
			ver = strings.TrimSpace(wrapped.Data.Version)
		}
		if ver != "" || len(wrapped.Data.EnabledProviders) > 0 {
			return ver, wrapped.Data.EnabledProviders
		}
	}
	var flat statusFields
	if err := json.Unmarshal(body, &flat); err == nil {
		ver := strings.TrimSpace(flat.BazarrVersion)
		if ver == "" {
			ver = strings.TrimSpace(flat.Version)
		}
		return ver, flat.EnabledProviders
	}
	return "", nil
}

func bazarrParseProvidersEndpoint(body []byte) []string {
	type provEntry struct {
		Name string `json:"name"`
	}
	var wrapped struct {
		Data []provEntry `json:"data"`
	}
	if err := json.Unmarshal(body, &wrapped); err == nil && len(wrapped.Data) > 0 {
		out := make([]string, 0, len(wrapped.Data))
		for _, p := range wrapped.Data {
			if name := strings.TrimSpace(p.Name); name != "" {
				out = append(out, name)
			}
		}
		return out
	}
	var flat []provEntry
	if err := json.Unmarshal(body, &flat); err == nil {
		out := make([]string, 0, len(flat))
		for _, p := range flat {
			if name := strings.TrimSpace(p.Name); name != "" {
				out = append(out, name)
			}
		}
		return out
	}
	return nil
}

func bazarrDecodeProfiles(body []byte) ([]bazarrRawProfile, error) {
	type apiProfile struct {
		ProfileID int                    `json:"profileId"`
		Name      string                 `json:"name"`
		Cutoff    any                    `json:"cutoff"`
		Items     []bazarrRawProfileItem `json:"items"`
	}
	var list []apiProfile
	if err := json.Unmarshal(body, &list); err != nil {
		var wrapped struct {
			Data []apiProfile `json:"data"`
		}
		if err2 := json.Unmarshal(body, &wrapped); err2 != nil {
			return nil, err
		}
		list = wrapped.Data
	}
	out := make([]bazarrRawProfile, 0, len(list))
	for _, p := range list {
		out = append(out, bazarrRawProfile{
			ProfileID: p.ProfileID,
			Name:      p.Name,
			Cutoff:    p.Cutoff,
			Items:     p.Items,
		})
	}
	return out, nil
}

func bazarrDecodeMovies(body []byte) ([]bazarrAPIMovie, error) {
	var wrapped struct {
		Data []bazarrAPIMovie `json:"data"`
	}
	if err := json.Unmarshal(body, &wrapped); err == nil && wrapped.Data != nil {
		return wrapped.Data, nil
	}
	var flat []bazarrAPIMovie
	if err := json.Unmarshal(body, &flat); err != nil {
		return nil, err
	}
	return flat, nil
}

func bazarrDecodeSeries(body []byte) ([]bazarrAPISeries, error) {
	var wrapped struct {
		Data []bazarrAPISeries `json:"data"`
	}
	if err := json.Unmarshal(body, &wrapped); err == nil && wrapped.Data != nil {
		return wrapped.Data, nil
	}
	var flat []bazarrAPISeries
	if err := json.Unmarshal(body, &flat); err != nil {
		return nil, err
	}
	return flat, nil
}

func bazarrNormalizeLanguage(raw string) string {
	cleaned := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(raw), "_", "-"))
	switch cleaned {
	case "pb", "pob":
		return "pt-br"
	case "zt":
		return "zh-hant"
	case "zh":
		return "zh"
	}
	return subtitles.NormalizeLanguage(cleaned)
}

func bazarrMapProfile(rp bazarrRawProfile, embeddedPolicy subtitles.EmbeddedPolicy, isDefault bool) (*SubtitleProfileRecord, []Warning) {
	name := strings.TrimSpace(rp.Name)
	if name == "" {
		name = fmt.Sprintf("Bazarr Profile %d", rp.ProfileID)
	}

	var warnings []Warning
	var languages []subtitles.Language
	seenLang := make(map[string]bool)
	idToLang := make(map[int]string)

	hasFull := false
	hasForced := false
	hasSDH := false
	audioExclude := false

	for _, item := range rp.Items {
		code := bazarrNormalizeLanguage(item.Language)
		if !bazarrLangCodePattern.MatchString(code) {
			warnings = append(warnings, Warning{
				Category: "subtitle_profile",
				Code:     "invalid_language_code",
				Item:     name,
				Message:  fmt.Sprintf("skipped invalid Bazarr language code %q in profile %q", item.Language, name),
			})
			continue
		}
		if itemID := bazarrParseInt(item.ID); itemID > 0 {
			idToLang[itemID] = code
		}
		if !seenLang[code] {
			seenLang[code] = true
			languages = append(languages, subtitles.Language{Code: code})
		}

		forced := bazarrParseBool(item.Forced)
		hi := bazarrParseBool(item.HI)
		if bazarrParseBool(item.AudioExclude) {
			audioExclude = true
		}
		switch {
		case forced:
			hasForced = true
		case hi:
			hasSDH = true
		default:
			hasFull = true
		}
	}

	if len(languages) == 0 {
		warnings = append(warnings, Warning{
			Category: "subtitle_profile",
			Code:     "empty_profile",
			Item:     name,
			Message:  fmt.Sprintf("skipped Bazarr subtitle profile %q because it has no valid languages", name),
		})
		return nil, warnings
	}

	var kinds []subtitles.TrackKind
	if hasFull {
		kinds = append(kinds, subtitles.TrackFull)
	}
	if hasForced {
		kinds = append(kinds, subtitles.TrackForced)
	}
	if hasSDH {
		kinds = append(kinds, subtitles.TrackSDH)
	}
	if len(kinds) == 0 {
		kinds = []subtitles.TrackKind{subtitles.TrackFull}
	}

	cutoffLang := bazarrResolveCutoff(rp.Cutoff, idToLang, seenLang)
	if embeddedPolicy == "" {
		embeddedPolicy = subtitles.EmbeddedAllowed
	}

	rec := SubtitleProfileRecord{
		SourceApp:          SourceBazarr,
		SourceID:           rp.ProfileID,
		Name:               name,
		Languages:          languages,
		Kinds:              kinds,
		HearingImpaired:    hasSDH,
		OriginalAudioAware: audioExclude,
		AllowFallback:      len(languages) > 1,
		CutoffLanguage:     cutoffLang,
		EmbeddedPolicy:     embeddedPolicy,
		IsDefault:          isDefault,
	}

	candidate := subtitles.SubtitleProfile{
		Name:               rec.Name,
		Enabled:            true,
		Languages:          append([]subtitles.Language(nil), rec.Languages...),
		Kinds:              append([]subtitles.TrackKind(nil), rec.Kinds...),
		HearingImpaired:    rec.HearingImpaired,
		OriginalAudioAware: rec.OriginalAudioAware,
		AllowFallback:      rec.AllowFallback,
		CutoffLanguage:     rec.CutoffLanguage,
		EmbeddedPolicy:     rec.EmbeddedPolicy,
		Monitored:          true,
		IsDefault:          rec.IsDefault,
	}
	if err := subtitles.ValidateProfile(candidate); err != nil {
		warnings = append(warnings, Warning{
			Category: "subtitle_profile",
			Code:     "invalid_profile",
			Item:     name,
			Message:  fmt.Sprintf("skipped Bazarr subtitle profile %q: %v", name, err),
		})
		return nil, warnings
	}

	return &rec, warnings
}

func bazarrResolveCutoff(raw any, idToLang map[int]string, seenLang map[string]bool) string {
	if raw == nil {
		return ""
	}
	if id := bazarrParseInt(raw); id > 0 {
		if id == bazarrAnyCutoffID {
			return ""
		}
		if code, ok := idToLang[id]; ok && seenLang[code] {
			return code
		}
		return ""
	}
	if s, ok := raw.(string); ok {
		code := bazarrNormalizeLanguage(s)
		if seenLang[code] {
			return code
		}
	}
	return ""
}

func bazarrAppendProviderHints(payload *SnapshotPayload, providers []string) {
	if len(providers) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(providers))
	sorted := make([]string, 0, len(providers))
	for _, raw := range providers {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		norm := strings.ToLower(p)
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		sorted = append(sorted, p)
	}
	sort.Slice(sorted, func(i, j int) bool {
		return strings.ToLower(sorted[i]) < strings.ToLower(sorted[j])
	})

	emittedKinds := make(map[string]struct{})
	for _, raw := range sorted {
		kind, displayName, fields, note := bazarrClassifyProvider(raw)
		if _, dup := emittedKinds[kind]; dup {
			continue
		}
		emittedKinds[kind] = struct{}{}
		payload.SubtitleProviderHints = append(payload.SubtitleProviderHints, SubtitleProviderHint{
			SourceApp:    SourceBazarr,
			Name:         displayName,
			Kind:         kind,
			Enabled:      true,
			NeedsSecrets: fields,
			Note:         note,
		})
		if len(fields) > 0 {
			payload.NeedsSecrets = append(payload.NeedsSecrets, SecretHint{
				Category:       "subtitle_provider",
				Name:           displayName,
				Implementation: kind,
				Fields:         append([]string(nil), fields...),
				SettingsPath:   SettingsPathSubtitles,
			})
		}
	}
}

func bazarrClassifyProvider(raw string) (kind, name string, needsSecrets []string, note string) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	switch norm {
	case "opensubtitles", "opensubtitlescom", "opensubtitlescomvip":
		return "opensubtitles", "OpenSubtitles", []string{"apiKey", "password"}, "Re-enter OpenSubtitles API key and account credentials in Subtitles settings"
	default:
		return norm, raw, []string{"apiKey"}, "Detected enabled in Bazarr; re-enter provider credentials in Subtitles settings if supported"
	}
}

func bazarrFindArchiveFiles(archiveDir string) (dbPath string, configPath string, err error) {
	var exactDB string
	var fallbackDB string
	err = filepath.WalkDir(archiveDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		base := strings.ToLower(d.Name())
		if base == "bazarr.db" {
			exactDB = p
			return nil
		}
		if base == "config.yaml" && configPath == "" {
			configPath = p
			return nil
		}
		ext := strings.ToLower(filepath.Ext(base))
		if ext == ".db" || ext == ".sqlite" || ext == ".sqlite3" {
			if fallbackDB == "" {
				fallbackDB = p
			}
		}
		return nil
	})
	if err != nil {
		return "", "", fmt.Errorf("scanning archive for bazarr files: %w", err)
	}
	if exactDB != "" {
		dbPath = exactDB
	} else {
		dbPath = fallbackDB
	}
	if dbPath == "" {
		return "", "", fmt.Errorf("bazarr.db not found in archive")
	}
	return dbPath, configPath, nil
}

func bazarrReadNonSecretConfigYAML(path string) (*bazarrConfigYAML, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, bazarrMaxConfigBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > bazarrMaxConfigBytes {
		return nil, fmt.Errorf("config.yaml exceeds %d bytes", bazarrMaxConfigBytes)
	}
	var cfg bazarrConfigYAML
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func bazarrTableColumns(ctx context.Context, db *sql.DB, table string) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info("%s")`, table))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	cols := make(map[string]string)
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[strings.ToLower(name)] = name
	}
	return cols, rows.Err()
}

func bazarrTableRowCount(ctx context.Context, db *sql.DB, table string) (int, bool) {
	cols, err := bazarrTableColumns(ctx, db, table)
	if err != nil || len(cols) == 0 {
		return 0, false
	}
	var count int
	if err := db.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM "%s"`, table)).Scan(&count); err != nil {
		return 0, false
	}
	return count, true
}

func bazarrSelectExpr(cols map[string]string, lowerName, fallback string) string {
	if actual, ok := cols[lowerName]; ok {
		return fmt.Sprintf(`COALESCE("%s", %s)`, actual, fallback)
	}
	return fallback
}

func bazarrReadArchiveProfiles(
	ctx context.Context,
	db *sql.DB,
	embeddedPolicy subtitles.EmbeddedPolicy,
	defaultProfileIDs map[int]bool,
	payload *SnapshotPayload,
) (map[int]string, error) {
	profileNames := make(map[int]string)
	cols, err := bazarrTableColumns(ctx, db, "table_languages_profiles")
	if err != nil || len(cols) == 0 {
		return profileNames, nil
	}

	sel := []string{
		bazarrSelectExpr(cols, "profileid", "0"),
		bazarrSelectExpr(cols, "name", "''"),
		bazarrSelectExpr(cols, "cutoff", "''"),
		bazarrSelectExpr(cols, "items", "'[]'"),
	}
	query := fmt.Sprintf(`SELECT %s FROM "table_languages_profiles" ORDER BY %s`, strings.Join(sel, ", "), bazarrSelectExpr(cols, "profileid", "rowid"))
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("reading bazarr table_languages_profiles: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var profileID int
		var name, cutoffStr, itemsJSON sql.NullString
		if err := rows.Scan(&profileID, &name, &cutoffStr, &itemsJSON); err != nil {
			return nil, fmt.Errorf("scanning bazarr profile row: %w", err)
		}
		var items []bazarrRawProfileItem
		if trimmed := strings.TrimSpace(itemsJSON.String); trimmed != "" {
			if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
				payload.Warnings = append(payload.Warnings, Warning{
					Category: "subtitle_profile",
					Code:     "malformed_items",
					Item:     name.String,
					Message:  fmt.Sprintf("could not decode items JSON for Bazarr profile %q", name.String),
				})
				continue
			}
		}
		var cutoff any
		if s := strings.TrimSpace(cutoffStr.String); s != "" {
			cutoff = s
		}
		rec, warns := bazarrMapProfile(bazarrRawProfile{
			ProfileID: profileID,
			Name:      name.String,
			Cutoff:    cutoff,
			Items:     items,
		}, embeddedPolicy, defaultProfileIDs[profileID])
		payload.Warnings = append(payload.Warnings, warns...)
		if rec != nil {
			payload.SubtitleProfiles = append(payload.SubtitleProfiles, *rec)
			profileNames[rec.SourceID] = rec.Name
		}
	}
	return profileNames, rows.Err()
}

func bazarrReadArchiveMovies(ctx context.Context, db *sql.DB, profileNames map[int]string, payload *SnapshotPayload) error {
	cols, err := bazarrTableColumns(ctx, db, "table_movies")
	if err != nil || len(cols) == 0 {
		return nil
	}
	tmdbCol, hasTmdb := cols["tmdbid"]
	profCol, hasProf := cols["profileid"]
	if !hasTmdb || !hasProf {
		return nil
	}

	query := fmt.Sprintf(`SELECT CAST("%s" AS TEXT), "%s" FROM "table_movies" WHERE "%s" IS NOT NULL ORDER BY rowid`, tmdbCol, profCol, profCol)
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("reading bazarr table_movies: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var tmdbStr sql.NullString
		var profileID sql.NullInt64
		if err := rows.Scan(&tmdbStr, &profileID); err != nil {
			return fmt.Errorf("scanning bazarr movie assignment: %w", err)
		}
		tmdbID := bazarrParseInt(tmdbStr.String)
		if tmdbID <= 0 || !profileID.Valid || profileID.Int64 <= 0 {
			continue
		}
		pid := int(profileID.Int64)
		payload.SubtitleAssignments = append(payload.SubtitleAssignments, SubtitleAssignmentRecord{
			SourceApp:       SourceBazarr,
			MediaType:       "movie",
			TmdbID:          tmdbID,
			ProfileSourceID: pid,
			ProfileName:     profileNames[pid],
		})
	}
	return rows.Err()
}

func bazarrReadArchiveShows(ctx context.Context, db *sql.DB, profileNames map[int]string, payload *SnapshotPayload) error {
	cols, err := bazarrTableColumns(ctx, db, "table_shows")
	if err != nil || len(cols) == 0 {
		return nil
	}
	tvdbCol, hasTvdb := cols["tvdbid"]
	profCol, hasProf := cols["profileid"]
	if !hasTvdb || !hasProf {
		return nil
	}

	query := fmt.Sprintf(`SELECT CAST("%s" AS TEXT), "%s" FROM "table_shows" WHERE "%s" IS NOT NULL ORDER BY rowid`, tvdbCol, profCol, profCol)
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("reading bazarr table_shows: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var tvdbStr sql.NullString
		var profileID sql.NullInt64
		if err := rows.Scan(&tvdbStr, &profileID); err != nil {
			return fmt.Errorf("scanning bazarr show assignment: %w", err)
		}
		tvdbID := bazarrParseInt(tvdbStr.String)
		if tvdbID <= 0 || !profileID.Valid || profileID.Int64 <= 0 {
			continue
		}
		pid := int(profileID.Int64)
		payload.SubtitleAssignments = append(payload.SubtitleAssignments, SubtitleAssignmentRecord{
			SourceApp:       SourceBazarr,
			MediaType:       "show",
			TvdbID:          tvdbID,
			ProfileSourceID: pid,
			ProfileName:     profileNames[pid],
		})
	}
	return rows.Err()
}

func bazarrParseInt(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case json.Number:
		n, _ := x.Int64()
		return int(n)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	}
	return 0
}

func bazarrParseBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case int:
		return x != 0
	case int64:
		return x != 0
	case float64:
		return x != 0
	case string:
		s := strings.ToLower(strings.TrimSpace(x))
		return s == "true" || s == "1" || s == "yes"
	}
	return false
}
