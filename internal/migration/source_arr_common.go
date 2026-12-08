package migration

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/importlists"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/notifications"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

const (
	arrDefaultHTTPTimeout   = 30 * time.Second
	arrMaxResponseBytes     = 64 << 20 // 64 MiB per JSON endpoint
	arrMaxErrorSnippetBytes = 256
	arrBlocklistPageSize    = 1000
	arrBlocklistMaxPages    = 50
)

func arrNewHTTPClient(c *http.Client) *http.Client {
	if c == nil {
		return &http.Client{Timeout: arrDefaultHTTPTimeout}
	}
	if c.Timeout == 0 {
		clone := *c
		clone.Timeout = arrDefaultHTTPTimeout
		return &clone
	}
	return c
}

func arrNormalizeBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("source URL is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid source URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("source URL must use http or https scheme")
	}
	if u.Host == "" {
		return "", fmt.Errorf("source URL host is required")
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String(), nil
}

func arrScrubSecrets(msg string, secrets ...string) string {
	for _, s := range secrets {
		if s == "" {
			continue
		}
		msg = strings.ReplaceAll(msg, s, "[redacted]")
		if esc := url.QueryEscape(s); esc != "" && esc != s {
			msg = strings.ReplaceAll(msg, esc, "[redacted]")
		}
	}
	return msg
}

func arrSanitizeErr(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		clean := arrScrubSecrets(fmt.Sprintf("%s: %v", urlErr.Op, urlErr.Err), secrets...)
		return errors.New(clean)
	}
	return errors.New(arrScrubSecrets(err.Error(), secrets...))
}

// arrGetRaw performs a strictly read-only HTTP GET with X-Api-Key and bounded body read.
func arrGetRaw(ctx context.Context, client *http.Client, baseURL, endpoint, apiKey string) ([]byte, int, error) {
	target := baseURL + endpoint
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("building GET %s: %w", endpoint, arrSanitizeErr(err, apiKey))
	}
	req.Header.Set("Accept", "application/json")
	if strings.TrimSpace(apiKey) != "" {
		req.Header.Set("X-Api-Key", apiKey)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("GET %s: %w", endpoint, arrSanitizeErr(err, apiKey))
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, arrMaxErrorSnippetBytes))
		msg := arrScrubSecrets(strings.TrimSpace(string(snippet)), apiKey)
		if msg != "" {
			return nil, resp.StatusCode, fmt.Errorf("GET %s returned HTTP %d: %s", endpoint, resp.StatusCode, msg)
		}
		return nil, resp.StatusCode, fmt.Errorf("GET %s returned HTTP %d", endpoint, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, arrMaxResponseBytes+1))
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("reading GET %s: %w", endpoint, arrSanitizeErr(err, apiKey))
	}
	if int64(len(body)) > arrMaxResponseBytes {
		return nil, resp.StatusCode, fmt.Errorf("GET %s response exceeds %d bytes", endpoint, arrMaxResponseBytes)
	}
	return body, resp.StatusCode, nil
}

func arrGetJSON(ctx context.Context, client *http.Client, baseURL, endpoint, apiKey string, out any) (int, error) {
	body, status, err := arrGetRaw(ctx, client, baseURL, endpoint, apiKey)
	if err != nil {
		return status, err
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return status, nil
	}
	if err := json.Unmarshal(trimmed, out); err != nil {
		return status, fmt.Errorf("decoding GET %s: %w", endpoint, arrSanitizeErr(err, apiKey))
	}
	return status, nil
}

// arrGetOptionalJSON fetches an endpoint that may not exist on all versions (404/405 -> found=false, err=nil).
func arrGetOptionalJSON(ctx context.Context, client *http.Client, baseURL, endpoint, apiKey string, out any) (bool, error) {
	status, err := arrGetJSON(ctx, client, baseURL, endpoint, apiKey, out)
	if err != nil {
		if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// arrFindSQLiteDB locates a read-only SQLite database inside archiveDir matching
// requiredTables. It prioritizes preferredNames and strictly ignores config.xml,
// WAL/SHM files, and symlinks.
func arrFindSQLiteDB(ctx context.Context, archiveDir string, preferredNames []string, requiredTables []string) (string, error) {
	if strings.TrimSpace(archiveDir) == "" {
		return "", fmt.Errorf("archive directory is required")
	}

	prefRank := make(map[string]int, len(preferredNames))
	for i, name := range preferredNames {
		prefRank[strings.ToLower(name)] = i
	}

	var candidates []string
	err := filepath.WalkDir(archiveDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		base := strings.ToLower(d.Name())
		if base == "config.xml" || strings.HasSuffix(base, "-wal") || strings.HasSuffix(base, "-shm") {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(base))
		if ext != ".db" && ext != ".sqlite" && ext != ".sqlite3" {
			return nil
		}
		candidates = append(candidates, p)
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("scanning archive directory: %w", err)
	}
	if len(candidates) == 0 {
		return "", fmt.Errorf("no SQLite database found in archive")
	}

	sort.Slice(candidates, func(i, j int) bool {
		bi := strings.ToLower(filepath.Base(candidates[i]))
		bj := strings.ToLower(filepath.Base(candidates[j]))
		ri, oki := prefRank[bi]
		rj, okj := prefRank[bj]
		if oki != okj {
			return oki
		}
		if oki && ri != rj {
			return ri < rj
		}
		return candidates[i] < candidates[j]
	})

	var lastErr error
	for _, cand := range candidates {
		db, err := OpenReadOnlySQLite(ctx, cand)
		if err != nil {
			lastErr = err
			continue
		}
		tables, err := arrSQLiteTables(ctx, db)
		_ = db.Close()
		if err != nil {
			lastErr = err
			continue
		}
		matched := true
		for _, reqTable := range requiredTables {
			if _, ok := tables[strings.ToLower(reqTable)]; !ok {
				matched = false
				break
			}
		}
		if matched {
			return cand, nil
		}
	}

	if lastErr != nil {
		return "", fmt.Errorf("no matching SQLite database found in archive: %w", lastErr)
	}
	return "", fmt.Errorf("no SQLite database in archive matches required tables %v", requiredTables)
}

func arrSQLiteTables(ctx context.Context, db *sql.DB) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		return nil, fmt.Errorf("listing sqlite tables: %w", err)
	}
	defer rows.Close()

	tables := make(map[string]string)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scanning table name: %w", err)
		}
		tables[strings.ToLower(name)] = name
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return tables, nil
}

func arrSQLiteColumns(ctx context.Context, db *sql.DB, exactTable string) (map[string]string, error) {
	q := fmt.Sprintf(`PRAGMA table_info("%s")`, strings.ReplaceAll(exactTable, `"`, `""`))
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("reading columns for %s: %w", exactTable, err)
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
			return nil, fmt.Errorf("scanning column info for %s: %w", exactTable, err)
		}
		cols[strings.ToLower(name)] = name
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return cols, nil
}

func arrSQLiteQuoteIdent(ident string) string {
	return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"`
}

func arrSQLiteCountRows(ctx context.Context, db *sql.DB, tables map[string]string, tableName string) int {
	exact, ok := tables[strings.ToLower(tableName)]
	if !ok {
		return 0
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+arrSQLiteQuoteIdent(exact)).Scan(&count); err != nil {
		return 0
	}
	return count
}

func arrSQLiteReadSchemaVersion(ctx context.Context, db *sql.DB, tables map[string]string) string {
	exact, ok := tables["versioninfo"]
	if !ok {
		return ""
	}
	var version int64
	if err := db.QueryRowContext(ctx, "SELECT Version FROM "+arrSQLiteQuoteIdent(exact)+" ORDER BY Version DESC LIMIT 1").Scan(&version); err != nil || version <= 0 {
		return ""
	}
	return fmt.Sprintf("schema-v%d", version)
}

func arrSQLiteBool(v sql.NullInt64) bool {
	return v.Valid && v.Int64 != 0
}

func arrSQLiteColExpr(cols map[string]string, alias, col, fallback string) string {
	if exact, ok := cols[strings.ToLower(col)]; ok {
		if alias != "" {
			return alias + "." + arrSQLiteQuoteIdent(exact)
		}
		return arrSQLiteQuoteIdent(exact)
	}
	return fallback
}

// arrAPIField matches the {"name": "...", "value": ...} contract used across *arr v3 endpoints.
type arrAPIField struct {
	Name  string `json:"name"`
	Value any    `json:"value"`
}

func arrFieldsToMap(fields []arrAPIField) map[string]any {
	out := make(map[string]any, len(fields))
	for _, f := range fields {
		if strings.TrimSpace(f.Name) == "" {
			continue
		}
		out[f.Name] = f.Value
	}
	return out
}

func arrParseSettingsJSON(raw string) (map[string]any, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return map[string]any{}, nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

func arrMapLookup(m map[string]any, keys ...string) (any, bool) {
	if len(m) == 0 {
		return nil, false
	}
	for _, want := range keys {
		if v, ok := m[want]; ok && v != nil {
			return v, true
		}
	}
	for _, want := range keys {
		wantNorm := normalizeKey(want)
		for k, v := range m {
			if v != nil && normalizeKey(k) == wantNorm {
				return v, true
			}
		}
	}
	return nil, false
}

func arrMapString(m map[string]any, keys ...string) string {
	v, ok := arrMapLookup(m, keys...)
	if !ok {
		return ""
	}
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case float64:
		if x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	default:
		return ""
	}
}

func arrMapInt(m map[string]any, keys ...string) (int, bool) {
	v, ok := arrMapLookup(m, keys...)
	if !ok {
		return 0, false
	}
	switch x := v.(type) {
	case float64:
		return int(x), true
	case int:
		return x, true
	case int64:
		return int(x), true
	case json.Number:
		n, err := x.Int64()
		return int(n), err == nil
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(x))
		return n, err == nil
	default:
		return 0, false
	}
}

func arrMapBool(m map[string]any, keys ...string) (bool, bool) {
	v, ok := arrMapLookup(m, keys...)
	if !ok {
		return false, false
	}
	switch x := v.(type) {
	case bool:
		return x, true
	case float64:
		return x != 0, true
	case int:
		return x != 0, true
	case int64:
		return x != 0, true
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(x))
		return b, err == nil
	default:
		return false, false
	}
}

func arrMapStringSlice(m map[string]any, keys ...string) []string {
	v, ok := arrMapLookup(m, keys...)
	if !ok {
		return nil
	}
	switch x := v.(type) {
	case []any:
		out := make([]string, 0, len(x))
		for _, elem := range x {
			switch e := elem.(type) {
			case string:
				if s := strings.TrimSpace(e); s != "" {
					out = append(out, s)
				}
			case float64:
				out = append(out, strconv.FormatInt(int64(e), 10))
			case int:
				out = append(out, strconv.Itoa(e))
			case json.Number:
				if s := strings.TrimSpace(e.String()); s != "" {
					out = append(out, s)
				}
			}
		}
		return out
	case []string:
		out := make([]string, 0, len(x))
		for _, s := range x {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		parts := strings.Split(x, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out
	default:
		return nil
	}
}

// arrFileQualityModel parses Radarr/Sonarr MovieFiles.Quality / EpisodeFiles.Quality JSON.
type arrFileQualityModel struct {
	Quality SourceQualityRef `json:"quality"`
}

func arrParseFileQuality(app SourceApp, raw string) (qualityID int, qualityName string, sourceID int, ok bool, parseErr error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return 0, "", 0, false, nil
	}
	var qm arrFileQualityModel
	if err := json.Unmarshal([]byte(trimmed), &qm); err != nil {
		return 0, "", 0, false, err
	}
	sourceID = qm.Quality.ID
	q, resolved := ResolveQuality(app, qm.Quality.ID, qm.Quality.Name)
	if !resolved {
		return 0, qm.Quality.Name, sourceID, false, nil
	}
	return q.ID, q.Name, sourceID, true, nil
}

// arrCustomFormatSpecWire tolerates both live API array fields and SQLite/TRaSH object fields
// (in either camelCase or PascalCase).
type arrCustomFormatSpecWire struct {
	Name           string          `json:"name"`
	Implementation string          `json:"implementation"`
	Negate         bool            `json:"negate"`
	Required       bool            `json:"required"`
	Fields         json.RawMessage `json:"fields"`
}

func arrDecodeCustomFormatSpecs(app quality.ArrApp, sourceApp SourceApp, id int, name string, includeWhenRenaming bool, specsRaw []byte) (CustomFormatRecord, error) {
	trimmed := bytes.TrimSpace(specsRaw)
	var wireSpecs []arrCustomFormatSpecWire
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := json.Unmarshal(trimmed, &wireSpecs); err != nil {
			return CustomFormatRecord{}, fmt.Errorf("decoding specifications JSON: %w", err)
		}
	}

	arrFmt := quality.ArrFormat{
		ID:                              id,
		Name:                            name,
		IncludeCustomFormatWhenRenaming: includeWhenRenaming,
		Specifications:                  make([]quality.ArrSpecification, 0, len(wireSpecs)),
	}

	for _, ws := range wireSpecs {
		fields, err := arrDecodeCustomFormatFields(ws.Fields)
		if err != nil {
			return CustomFormatRecord{}, fmt.Errorf("specification %q: %w", ws.Name, err)
		}
		arrFmt.Specifications = append(arrFmt.Specifications, quality.ArrSpecification{
			Name:           ws.Name,
			Implementation: ws.Implementation,
			Negate:         ws.Negate,
			Required:       ws.Required,
			Fields:         fields,
		})
	}

	converted, err := quality.FromArrFormat(app, arrFmt)
	if err != nil {
		return CustomFormatRecord{}, err
	}
	return CustomFormatRecord{
		SourceApp:                       sourceApp,
		SourceID:                        id,
		Name:                            converted.Name,
		IncludeCustomFormatWhenRenaming: converted.IncludeCustomFormatWhenRenaming,
		Specifications:                  converted.Specifications,
	}, nil
}

func arrDecodeCustomFormatFields(raw json.RawMessage) ([]quality.ArrField, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if trimmed[0] == '[' {
		var fields []quality.ArrField
		if err := json.Unmarshal(trimmed, &fields); err != nil {
			return nil, err
		}
		for i := range fields {
			fields[i].Name = arrCanonicalSpecFieldName(fields[i].Name)
		}
		return fields, nil
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, err
	}
	fields := make([]quality.ArrField, 0, len(obj))
	for k, v := range obj {
		fields = append(fields, quality.ArrField{
			Name:  arrCanonicalSpecFieldName(k),
			Value: v,
		})
	}
	return fields, nil
}

func arrCanonicalSpecFieldName(name string) string {
	switch normalizeKey(name) {
	case "value":
		return "value"
	case "min":
		return "min"
	case "max":
		return "max"
	case "exceptlanguage":
		return "exceptLanguage"
	default:
		return name
	}
}

type arrProfileFormatItem struct {
	Format int    `json:"format"`
	Name   string `json:"name,omitempty"`
	Score  int    `json:"score"`
}

func arrMapQualityProfile(app SourceApp, id int, name string, upgradeAllowed bool, sourceCutoff int, items []SourceProfileItem, minFormatScore, cutoffFormatScore int, formatItems []arrProfileFormatItem, formatNames map[int]string) QualityProfileRecord {
	flatItems, cutoff, warnings := FlattenQualityProfile(app, items, sourceCutoff)

	var scores []QualityProfileFormatScore
	for _, fi := range formatItems {
		if fi.Score == 0 {
			continue
		}
		fname := strings.TrimSpace(fi.Name)
		if fname == "" && formatNames != nil {
			fname = formatNames[fi.Format]
		}
		scores = append(scores, QualityProfileFormatScore{
			SourceFormatID: fi.Format,
			FormatName:     fname,
			Score:          fi.Score,
		})
	}
	sort.Slice(scores, func(i, j int) bool {
		if scores[i].SourceFormatID != scores[j].SourceFormatID {
			return scores[i].SourceFormatID < scores[j].SourceFormatID
		}
		return scores[i].FormatName < scores[j].FormatName
	})

	return QualityProfileRecord{
		SourceApp:         app,
		SourceID:          id,
		Name:              strings.TrimSpace(name),
		UpgradeAllowed:    upgradeAllowed,
		Cutoff:            cutoff,
		Items:             flatItems,
		MinFormatScore:    minFormatScore,
		CutoffFormatScore: cutoffFormatScore,
		FormatScores:      scores,
		Warnings:          warnings,
	}
}

func arrProtocolName(raw string, num int, hasNum bool) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "1", "usenet":
		return "usenet"
	case "2", "torrent":
		return "torrent"
	}
	if hasNum {
		switch num {
		case 1:
			return "usenet"
		case 2:
			return "torrent"
		}
	}
	return s
}

func arrExtractBlocklistHash(rawHash string) (string, bool) {
	trimmed := strings.TrimSpace(rawHash)
	if trimmed == "" {
		return "", false
	}
	if h, ok := indexer.CanonicalInfoHash(trimmed); ok {
		return h, true
	}
	if strings.Contains(strings.ToLower(trimmed), "btih:") {
		if extracted := downloader.HashFromMagnet(trimmed); extracted != "" {
			if h, ok := indexer.CanonicalInfoHash(extracted); ok {
				return h, true
			}
		}
	}
	return "", false
}

func arrBuildHostURL(settings map[string]any) (string, bool) {
	rawHost := arrMapString(settings, "host", "server", "serverUrl", "baseUrl")
	if rawHost == "" {
		return "", false
	}
	lower := strings.ToLower(rawHost)
	hadSecret := false
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		cleaned, stripped := StripURLCredentials(rawHost)
		hadSecret = stripped
		u, err := url.Parse(cleaned)
		if err == nil && u.Host != "" {
			if port, ok := arrMapInt(settings, "port"); ok && port > 0 && u.Port() == "" {
				u.Host = fmt.Sprintf("%s:%d", u.Hostname(), port)
			}
			if urlBase := strings.Trim(arrMapString(settings, "urlBase"), "/"); urlBase != "" && u.Path == "" {
				u.Path = "/" + urlBase
			}
			return CanonicalBaseURL(u.String()), hadSecret
		}
		return CanonicalBaseURL(cleaned), hadSecret
	}

	scheme := "http"
	if useSSL, ok := arrMapBool(settings, "useSsl"); ok && useSSL {
		scheme = "https"
	}
	host := rawHost
	if port, ok := arrMapInt(settings, "port"); ok && port > 0 && !strings.Contains(host, ":") {
		host = fmt.Sprintf("%s:%d", host, port)
	}
	urlBase := strings.Trim(arrMapString(settings, "urlBase"), "/")
	built := scheme + "://" + host
	if urlBase != "" {
		built += "/" + urlBase
	}
	cleaned, stripped := StripURLCredentials(built)
	return CanonicalBaseURL(cleaned), hadSecret || stripped
}

func arrMapIndexer(sourceApp SourceApp, id int, name, impl, configContract, protocol string, settings map[string]any) (IndexerRecord, *SecretHint) {
	allowed := []string{"baseUrl", "apiPath", "categories", "animeCategories", "multiLanguages", "minimumSeeders"}
	sanitized, needsSecrets := ExtractNonSecretFieldsWithSecrets(settings, allowed, nil)

	proto := strings.ToLower(strings.TrimSpace(protocol))
	implLower := strings.ToLower(strings.TrimSpace(impl))
	contractLower := strings.ToLower(strings.TrimSpace(configContract))

	if proto == "" {
		if implLower == "newznab" || strings.Contains(implLower, "usenet") || strings.Contains(contractLower, "newznab") || strings.Contains(contractLower, "usenet") {
			proto = "usenet"
		} else {
			proto = "torrent"
		}
	}

	rec := IndexerRecord{
		SourceApp:      sourceApp,
		SourceID:       id,
		Name:           strings.TrimSpace(name),
		Implementation: strings.TrimSpace(impl),
		Protocol:       proto,
		Enabled:        false, // Imported paused by policy
		NeedsSecrets:   needsSecrets,
	}

	if proto == "usenet" || implLower == "newznab" {
		rec.Kind = "newznab"
		rec.Protocol = "usenet"
		rec.Skipped = true
		rec.SkipReason = "usenet indexers are not supported"
		rec.NeedsSecrets = nil
		return rec, nil
	}

	switch implLower {
	case "torznab":
		rec.Kind = "torznab"
		base := arrMapString(sanitized, "baseUrl")
		apiPath := arrMapString(sanitized, "apiPath")
		if base != "" {
			if cleaned, stripped := StripURLCredentials(base); stripped {
				base = cleaned
				rec.NeedsSecrets = unionSortedStrings(rec.NeedsSecrets, []string{"apiKey"})
			}
			if apiPath != "" {
				apiPathClean := "/" + strings.TrimLeft(apiPath, "/")
				if !strings.HasSuffix(strings.ToLower(strings.TrimRight(base, "/")), strings.ToLower(apiPathClean)) {
					base = strings.TrimRight(base, "/") + apiPathClean
				}
			}
			rec.BaseURL = CanonicalBaseURL(base)
		}
	case "nyaa", "nyaasi":
		rec.Kind = "nyaa"
		if base := arrMapString(sanitized, "baseUrl"); base != "" {
			rec.BaseURL = CanonicalBaseURL(base)
		}
	case "eztv":
		rec.Kind = "eztv"
		if base := arrMapString(sanitized, "baseUrl"); base != "" {
			rec.BaseURL = CanonicalBaseURL(base)
		}
	case "bitsearch":
		rec.Kind = "bitsearch"
		if base := arrMapString(sanitized, "baseUrl"); base != "" {
			rec.BaseURL = CanonicalBaseURL(base)
		}
	case "torrentdownload":
		rec.Kind = "torrentdownload"
		if base := arrMapString(sanitized, "baseUrl"); base != "" {
			rec.BaseURL = CanonicalBaseURL(base)
		}
	default:
		rec.Kind = implLower
		rec.Skipped = true
		rec.SkipReason = fmt.Sprintf("unsupported torrent indexer implementation %q (use Torznab or Prowlarr instead)", impl)
		rec.NeedsSecrets = nil
		return rec, nil
	}

	cats := arrMapStringSlice(sanitized, "categories")
	animeCats := arrMapStringSlice(sanitized, "animeCategories")
	rec.Categories = unionSortedCategories(cats, animeCats)

	if rec.BaseURL != "" {
		rec.Key = rec.Kind + "|" + rec.BaseURL
	} else {
		rec.Key = rec.Kind + "|name:" + NormalizeIndexerName(rec.Name)
	}

	var hint *SecretHint
	if len(rec.NeedsSecrets) > 0 {
		hint = &SecretHint{
			Category:       "indexer",
			Name:           rec.Name,
			Implementation: rec.Kind,
			Fields:         append([]string(nil), rec.NeedsSecrets...),
			SettingsPath:   SettingsPathIndexers,
		}
	}
	return rec, hint
}

func arrMapDownloadClient(sourceApp SourceApp, id int, name, impl, configContract, protocol string, settings map[string]any) (DownloadClientRecord, *SecretHint) {
	allowed := []string{
		"host", "port", "useSsl", "urlBase", "username",
		"movieCategory", "tvCategory", "category", "savePath",
	}
	sanitized, needsSecrets := ExtractNonSecretFieldsWithSecrets(settings, allowed, nil)

	clientType := NormalizeDownloadClientType(impl)
	proto := strings.ToLower(strings.TrimSpace(protocol))
	contractLower := strings.ToLower(strings.TrimSpace(configContract))
	if proto == "" {
		if knownUsenetClientTypes[clientType] || strings.Contains(contractLower, "sabnzbd") || strings.Contains(contractLower, "nzbget") || strings.Contains(contractLower, "usenet") {
			proto = "usenet"
		} else {
			proto = "torrent"
		}
	}

	rec := DownloadClientRecord{
		SourceApp:      sourceApp,
		SourceID:       id,
		Name:           strings.TrimSpace(name),
		ClientType:     clientType,
		Implementation: strings.TrimSpace(impl),
		Protocol:       proto,
		Enabled:        false, // Imported paused by policy
	}

	if proto == "usenet" || knownUsenetClientTypes[clientType] {
		rec.Protocol = "usenet"
		rec.Skipped = true
		rec.SkipReason = "usenet download clients are not supported"
		return rec, nil
	}
	if !IsSupportedDownloadClientType(clientType) {
		rec.Skipped = true
		rec.SkipReason = fmt.Sprintf("unsupported download client %q (ArrGo supports qBittorrent, Transmission, and Deluge)", impl)
		return rec, nil
	}

	host, stripped := arrBuildHostURL(sanitized)
	if stripped {
		needsSecrets = unionSortedStrings(needsSecrets, []string{"password"})
	}
	rec.Host = host
	rec.Username = arrMapString(sanitized, "username")
	if sourceApp == SourceSonarr {
		rec.Category = arrMapString(sanitized, "tvCategory", "category", "movieCategory")
	} else {
		rec.Category = arrMapString(sanitized, "movieCategory", "category", "tvCategory")
	}
	rec.SavePath = arrMapString(sanitized, "savePath")

	if len(needsSecrets) == 0 && downloader.ClientNeedsSecret(clientType) {
		needsSecrets = []string{"password"}
	}
	rec.NeedsSecrets = needsSecrets
	if rec.Host != "" {
		rec.Key = clientType + "|" + rec.Host
	} else {
		rec.Key = clientType + "|name:" + strings.ToLower(rec.Name)
	}

	var hint *SecretHint
	if len(rec.NeedsSecrets) > 0 {
		hint = &SecretHint{
			Category:       "download_client",
			Name:           rec.Name,
			Implementation: clientType,
			Fields:         append([]string(nil), rec.NeedsSecrets...),
			SettingsPath:   SettingsPathConnections,
		}
	}
	return rec, hint
}

type arrNotificationEvents struct {
	OnGrab                      bool
	OnImport                    bool
	OnUpgrade                   bool
	OnRename                    bool
	OnMovieAdded                bool
	OnMovieDelete               bool
	OnMovieFileDelete           bool
	OnMovieFileDeleteUpgrade    bool
	OnDownloadFailure           bool
	OnManualInteractionRequired bool
	OnHealthIssue               bool
	IncludeHealthWarnings       bool
	OnApplicationUpdate         bool
}

func arrMapNotificationImplementation(impl string) (arrgoImpl string, serverType string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(impl)) {
	case "discord":
		return "Discord", "", true
	case "telegram":
		return "Telegram", "", true
	case "ntfy":
		return "Ntfy", "", true
	case "pushover":
		return "Pushover", "", true
	case "gotify":
		return "Gotify", "", true
	case "apprise":
		return "Apprise", "", true
	case "webhook":
		return "ArrWebhook", "", true
	case "arrwebhook":
		return "ArrWebhook", "", true
	case "jellyfin":
		return "Jellyfin", "jellyfin", true
	case "emby", "mediabrowser":
		return "Jellyfin", "emby", true
	case "plex", "plexserver":
		return "Plex", "", true
	default:
		return "", "", false
	}
}

func arrMapNotification(sourceApp SourceApp, id int, name, impl string, settings map[string]any, events arrNotificationEvents) (NotificationRecord, *SecretHint) {
	arrgoImpl, defaultServerType, supported := arrMapNotificationImplementation(impl)
	rec := NotificationRecord{
		SourceApp:                   sourceApp,
		SourceID:                    id,
		Name:                        strings.TrimSpace(name),
		SourceImplementation:        strings.TrimSpace(impl),
		OnGrab:                      events.OnGrab,
		OnImport:                    events.OnImport,
		OnUpgrade:                   events.OnUpgrade,
		OnRename:                    events.OnRename,
		OnMovieAdded:                events.OnMovieAdded,
		OnMovieDelete:               events.OnMovieDelete,
		OnMovieFileDelete:           events.OnMovieFileDelete,
		OnMovieFileDeleteUpgrade:    events.OnMovieFileDeleteUpgrade,
		OnDownloadFailure:           events.OnDownloadFailure,
		OnManualInteractionRequired: events.OnManualInteractionRequired,
		OnHealthIssue:               events.OnHealthIssue,
		IncludeHealthWarnings:       events.IncludeHealthWarnings,
		OnApplicationUpdate:         events.OnApplicationUpdate,
	}

	if !supported {
		rec.Skipped = true
		rec.SkipReason = fmt.Sprintf("unsupported notification implementation %q", impl)
		return rec, nil
	}

	rec.Implementation = arrgoImpl
	rec.Key = strings.ToLower(arrgoImpl) + "|" + strings.ToLower(rec.Name)

	// Normalize Radarr/Sonarr field names into ArrGo's config schema while preserving
	// every original key so SanitizeNotificationConfig detects and redacts all secrets.
	normalized := make(map[string]any, len(settings)+4)
	for k, v := range settings {
		normalized[k] = v
	}

	var extraStrippedSecret bool
	switch arrgoImpl {
	case "Discord":
		if avatar := arrMapString(settings, "avatar", "avatarUrl"); avatar != "" {
			normalized["avatarUrl"] = avatar
		}
		if wh := arrMapString(settings, "webHookUrl", "webhookUrl"); wh != "" {
			normalized["webhookUrl"] = wh
		}
	case "Telegram":
		if chatID := arrMapString(settings, "chatId"); chatID != "" {
			normalized["chatId"] = chatID
		}
		if topicID := arrMapString(settings, "topicId"); topicID != "" {
			normalized["topicId"] = topicID
		}
		if silent, ok := arrMapBool(settings, "sendSilently"); ok {
			normalized["sendSilently"] = silent
		}
	case "Ntfy":
		if srv := arrMapString(settings, "serverUrl"); srv != "" {
			normalized["serverUrl"] = srv
		}
		if topic := arrMapString(settings, "topic"); topic != "" {
			normalized["topic"] = topic
		} else if topics := arrMapStringSlice(settings, "topics"); len(topics) > 0 {
			normalized["topic"] = topics[0]
		}
		if prio, ok := arrMapInt(settings, "priority"); ok {
			normalized["priority"] = prio
		}
		if tok := arrMapString(settings, "accessToken", "token"); tok != "" {
			normalized["token"] = tok
		}
	case "Pushover":
		if devices := arrMapStringSlice(settings, "devices"); len(devices) > 0 {
			normalized["devices"] = strings.Join(devices, ",")
		}
		if prio, ok := arrMapInt(settings, "priority"); ok {
			normalized["priority"] = prio
		}
		if sound := arrMapString(settings, "sound"); sound != "" {
			normalized["sound"] = sound
		}
		if tok := arrMapString(settings, "apiKey", "apiToken"); tok != "" {
			normalized["apiToken"] = tok
		}
	case "Gotify":
		if srv := arrMapString(settings, "server", "serverUrl"); srv != "" {
			normalized["serverUrl"] = srv
		}
		if prio, ok := arrMapInt(settings, "priority"); ok {
			normalized["priority"] = prio
		}
	case "Apprise":
		if srv := arrMapString(settings, "serverUrl"); srv != "" {
			normalized["serverUrl"] = srv
		}
		if cfgKey := arrMapString(settings, "configurationKey", "configKey"); cfgKey != "" {
			normalized["configKey"] = cfgKey
		}
		if tags := arrMapStringSlice(settings, "tags"); len(tags) > 0 {
			normalized["tags"] = strings.Join(tags, ",")
		}
		if urls := arrMapString(settings, "statelessUrls", "urls"); urls != "" {
			normalized["urls"] = urls
		}
	case "ArrWebhook", "Webhook":
		if rawURL := arrMapString(settings, "url"); rawURL != "" {
			normalized["url"] = rawURL
		}
		if mInt, ok := arrMapInt(settings, "method"); ok {
			if mInt == 2 {
				normalized["method"] = http.MethodPut
			} else {
				normalized["method"] = http.MethodPost
			}
		} else if mStr := strings.ToUpper(arrMapString(settings, "method")); mStr == http.MethodPut || mStr == http.MethodPost {
			normalized["method"] = mStr
		} else {
			normalized["method"] = http.MethodPost
		}
		if user := arrMapString(settings, "username"); user != "" {
			normalized["username"] = user
		}
	case "Jellyfin":
		if host, stripped := arrBuildHostURL(settings); host != "" {
			normalized["host"] = host
			extraStrippedSecret = stripped
		}
		if upd, ok := arrMapBool(settings, "updateLibrary"); ok {
			normalized["updateLibrary"] = upd
		}
		if st := arrMapString(settings, "serverType"); st != "" {
			normalized["serverType"] = strings.ToLower(st)
		} else if defaultServerType != "" {
			normalized["serverType"] = defaultServerType
		}
	case "Plex":
		if srv, stripped := arrBuildHostURL(settings); srv != "" {
			normalized["serverUrl"] = srv
			extraStrippedSecret = stripped
		}
		if upd, ok := arrMapBool(settings, "updateLibrary"); ok {
			normalized["updateLibrary"] = upd
		}
		if tok := arrMapString(settings, "authToken", "token"); tok != "" {
			normalized["token"] = tok
		}
	}

	sanitizedCfg, needsSecrets := SanitizeNotificationConfig(arrgoImpl, normalized)
	if extraStrippedSecret {
		needsSecrets = unionSortedStrings(needsSecrets, []string{"password"})
	}
	if len(needsSecrets) == 0 {
		// If the notification implementation always requires a secret in ArrGo (e.g. Discord webhookUrl),
		// ensure we flag it if the source didn't populate another secret key.
		if reqSecrets := notifications.SecretKeys(arrgoImpl); len(reqSecrets) > 0 && arrgoImpl != "ArrWebhook" && arrgoImpl != "Webhook" && arrgoImpl != "Ntfy" {
			needsSecrets = unionSortedStrings(needsSecrets, reqSecrets)
		}
	}
	rec.Config = sanitizedCfg
	rec.NeedsSecrets = needsSecrets

	var hint *SecretHint
	if len(rec.NeedsSecrets) > 0 {
		hint = &SecretHint{
			Category:       "notification",
			Name:           rec.Name,
			Implementation: arrgoImpl,
			Fields:         append([]string(nil), rec.NeedsSecrets...),
			SettingsPath:   SettingsPathNotifications,
		}
	}
	return rec, hint
}

func arrMapImportList(sourceApp SourceApp, id int, name, impl, mediaType string, enabled bool, qualityProfileID int, qualityProfileName, rootFolderPath, monitor string, searchOnAdd bool, syncIntervalMinutes int, settings map[string]any) (ImportListRecord, *SecretHint) {
	allowed := []string{
		"traktListType", "listType", "username", "listname", "listName",
		"listId", "collectionId", "keywordId", "companyId", "personId",
	}
	sanitized, needsSecrets := ExtractNonSecretFieldsWithSecrets(settings, allowed, nil)

	rec := ImportListRecord{
		SourceApp:              sourceApp,
		SourceID:               id,
		Name:                   strings.TrimSpace(name),
		Implementation:         strings.TrimSpace(impl),
		MediaType:              mediaType,
		Enabled:                enabled,
		QualityProfileSourceID: qualityProfileID,
		QualityProfileName:     qualityProfileName,
		RootFolderPath:         strings.TrimSpace(rootFolderPath),
		Monitor:                arrNormalizeImportListMonitor(mediaType, monitor),
		SearchOnAdd:            searchOnAdd,
		SyncIntervalMinutes:    arrClampSyncInterval(syncIntervalMinutes),
	}

	implLower := strings.ToLower(strings.TrimSpace(impl))
	var kind importlists.Kind
	var source string
	var needsProviderSecret string

	switch implLower {
	case "traktpopularimport", "traktpopularlist":
		lt, _ := arrMapInt(sanitized, "traktListType", "listType")
		switch lt {
		case 0:
			kind = importlists.KindTraktTrending
		case 1:
			kind = importlists.KindTraktPopular
		default:
			rec.Skipped = true
			rec.SkipReason = fmt.Sprintf("unsupported Trakt popular list subtype %d", lt)
			return rec, nil
		}
		needsProviderSecret = "accessToken"
	case "traktuserimport", "traktuserlist":
		lt, _ := arrMapInt(sanitized, "traktListType", "listType")
		if lt != 0 {
			rec.Skipped = true
			rec.SkipReason = fmt.Sprintf("unsupported Trakt user list subtype %d (only watchlist is supported)", lt)
			return rec, nil
		}
		kind = importlists.KindTraktWatchlist
		needsProviderSecret = "accessToken"
	case "traktlistimport", "traktlist":
		user := arrMapString(sanitized, "username")
		listName := arrMapString(sanitized, "listname", "listName")
		if user == "" || listName == "" {
			rec.Skipped = true
			rec.SkipReason = "Trakt list is missing username or listname"
			return rec, nil
		}
		kind = importlists.KindTraktList
		source = user + "/" + listName
		needsProviderSecret = "accessToken"
	case "imdblistimport", "imdblist":
		listID := arrMapString(sanitized, "listId")
		kind = importlists.KindIMDbList
		source = listID
	case "tmdblistimport", "tmdblist":
		kind = importlists.KindTMDbList
		source = arrMapString(sanitized, "listId")
	case "tmdbcollectionimport", "tmdbcollection":
		if mediaType != string(importlists.MediaMovie) {
			rec.Skipped = true
			rec.SkipReason = "TMDb collections only support movies"
			return rec, nil
		}
		kind = importlists.KindTMDbCollection
		source = arrMapString(sanitized, "collectionId", "listId")
	case "tmdbkeywordimport", "tmdbkeyword":
		kind = importlists.KindTMDbKeyword
		source = arrMapString(sanitized, "keywordId", "listId")
	case "tmdbcompanyimport", "tmdbcompany":
		kind = importlists.KindTMDbCompany
		source = arrMapString(sanitized, "companyId", "listId")
	case "pleximport", "plexlist", "plexwatchlistimport":
		kind = importlists.KindPlexWatchlist
		needsProviderSecret = "token"
	default:
		rec.Skipped = true
		rec.SkipReason = fmt.Sprintf("unsupported import list implementation %q", impl)
		return rec, nil
	}

	// Validate mapped kind/source against ArrGo's importlists.ListInput rules.
	probe := importlists.ListInput{
		Name:                rec.Name,
		Kind:                kind,
		Source:              source,
		MediaType:           importlists.MediaType(mediaType),
		Enabled:             false,
		Monitor:             rec.Monitor,
		SyncIntervalMinutes: rec.SyncIntervalMinutes,
	}
	if probe.Name == "" {
		probe.Name = string(kind)
	}
	if err := probe.Normalize(); err != nil {
		rec.Kind = string(kind)
		rec.Source = source
		rec.Skipped = true
		rec.SkipReason = fmt.Sprintf("import list cannot be mapped to ArrGo: %v", err)
		return rec, nil
	}

	rec.Kind = string(kind)
	rec.Source = probe.Source
	rec.Monitor = probe.Monitor
	rec.SyncIntervalMinutes = probe.SyncIntervalMinutes

	if needsProviderSecret != "" && len(needsSecrets) == 0 {
		needsSecrets = []string{needsProviderSecret}
	}
	rec.NeedsSecrets = needsSecrets

	var hint *SecretHint
	if len(rec.NeedsSecrets) > 0 {
		hint = &SecretHint{
			Category:       "import_list",
			Name:           rec.Name,
			Implementation: rec.Kind,
			Fields:         append([]string(nil), rec.NeedsSecrets...),
			SettingsPath:   SettingsPathLists,
		}
	}
	return rec, hint
}

func arrNormalizeImportListMonitor(mediaType, raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "none", "0", "false":
		return importlists.MonitorNone
	case "future":
		if mediaType == string(importlists.MediaShow) {
			return importlists.MonitorFuture
		}
		return importlists.MonitorAll
	case "missing":
		if mediaType == string(importlists.MediaShow) {
			return importlists.MonitorMissing
		}
		return importlists.MonitorAll
	default:
		return importlists.MonitorAll
	}
}

func arrClampSyncInterval(minutes int) int {
	if minutes <= 0 {
		return importlists.DefaultSyncInterval
	}
	if minutes < importlists.MinSyncInterval {
		return importlists.MinSyncInterval
	}
	if minutes > importlists.MaxSyncInterval {
		return importlists.MaxSyncInterval
	}
	return minutes
}

// arrParseDurationMinutes converts Radarr/Sonarr MinRefreshInterval strings like
// "06:00:00" or "1.00:00:00" (or integer minutes) into minutes.
func arrParseDurationMinutes(raw string) int {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	days := 0
	if dot := strings.IndexByte(s, '.'); dot >= 0 && strings.Contains(s[dot+1:], ":") {
		if d, err := strconv.Atoi(s[:dot]); err == nil {
			days = d
			s = s[dot+1:]
		}
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 {
		return 0
	}
	hours, err1 := strconv.Atoi(parts[0])
	mins, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return 0
	}
	return days*24*60 + hours*60 + mins
}

func arrInferRootFolder(itemPath string, rootFolders []RootFolderRecord) string {
	cleanItem := filepath.Clean(strings.TrimSpace(itemPath))
	if cleanItem == "" || cleanItem == "." {
		return ""
	}
	best := ""
	for _, rf := range rootFolders {
		cleanRoot := filepath.Clean(strings.TrimSpace(rf.Path))
		if cleanRoot == "" || cleanRoot == "." {
			continue
		}
		prefix := cleanRoot
		if !strings.HasSuffix(prefix, string(filepath.Separator)) {
			prefix += string(filepath.Separator)
		}
		if (cleanItem == cleanRoot || strings.HasPrefix(cleanItem, prefix)) && len(cleanRoot) > len(best) {
			best = cleanRoot
		}
	}
	return best
}

func arrJoinMediaPath(parentDir, relPath string) string {
	rel := strings.TrimSpace(relPath)
	if rel == "" {
		return ""
	}
	if filepath.IsAbs(rel) {
		return filepath.Clean(rel)
	}
	parent := strings.TrimSpace(parentDir)
	if parent == "" {
		return filepath.Clean(rel)
	}
	return filepath.Join(parent, rel)
}

func arrAppendSecretHint(hints *[]SecretHint, hint *SecretHint) {
	if hint == nil || len(hint.Fields) == 0 {
		return
	}
	*hints = append(*hints, *hint)
}

func arrSortSecretHints(hints []SecretHint) {
	sort.Slice(hints, func(i, j int) bool {
		if hints[i].Category != hints[j].Category {
			return hints[i].Category < hints[j].Category
		}
		if hints[i].Name != hints[j].Name {
			return hints[i].Name < hints[j].Name
		}
		return hints[i].Implementation < hints[j].Implementation
	})
}

func arrCollectSQLiteOmitted(ctx context.Context, db *sql.DB, tables map[string]string, app SourceApp) []OmittedItem {
	specs := []struct {
		table    string
		category string
		reason   string
	}{
		{"Tags", "tags", "ArrGo does not migrate tags"},
		{"DelayProfiles", "delay_profiles", "ArrGo does not migrate delay profiles"},
		{"ReleaseProfiles", "release_profiles", "ArrGo does not migrate release word profiles"},
		{"History", "history", "ArrGo does not migrate historical grab/download logs"},
	}
	var omitted []OmittedItem
	for _, sp := range specs {
		if n := arrSQLiteCountRows(ctx, db, tables, sp.table); n > 0 {
			omitted = append(omitted, OmittedItem{
				SourceApp: app,
				Category:  sp.category,
				Count:     n,
				Reason:    sp.reason,
			})
		}
	}
	return omitted
}

func arrCollectLiveOmitted(ctx context.Context, client *http.Client, baseURL, apiKey string, app SourceApp) []OmittedItem {
	var omitted []OmittedItem

	checkSlice := func(endpoint, category, reason string) {
		var items []json.RawMessage
		if ok, err := arrGetOptionalJSON(ctx, client, baseURL, endpoint, apiKey, &items); err == nil && ok && len(items) > 0 {
			omitted = append(omitted, OmittedItem{
				SourceApp: app,
				Category:  category,
				Count:     len(items),
				Reason:    reason,
			})
		}
	}

	checkSlice("/api/v3/tag", "tags", "ArrGo does not migrate tags")
	checkSlice("/api/v3/delayprofile", "delay_profiles", "ArrGo does not migrate delay profiles")
	checkSlice("/api/v3/releaseprofile", "release_profiles", "ArrGo does not migrate release word profiles")

	var hist struct {
		TotalRecords int `json:"totalRecords"`
	}
	if ok, err := arrGetOptionalJSON(ctx, client, baseURL, "/api/v3/history?page=1&pageSize=1", apiKey, &hist); err == nil && ok && hist.TotalRecords > 0 {
		omitted = append(omitted, OmittedItem{
			SourceApp: app,
			Category:  "history",
			Count:     hist.TotalRecords,
			Reason:    "ArrGo does not migrate historical grab/download logs",
		})
	}

	return omitted
}

// arrDecodeBlocklistEnvelope decodes either a paginated *arr response
// ({"records": [...], "totalRecords": N}) or a bare JSON array ([...]).
func arrDecodeBlocklistEnvelope(raw []byte) (records []json.RawMessage, totalRecords int, paginated bool, err error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, 0, false, nil
	}
	if trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &records); err != nil {
			return nil, 0, false, err
		}
		return records, len(records), false, nil
	}
	var env struct {
		TotalRecords int               `json:"totalRecords"`
		Records      []json.RawMessage `json:"records"`
	}
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return nil, 0, true, err
	}
	return env.Records, env.TotalRecords, true, nil
}
