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
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/notifications"
)

const (
	prowlarrDefaultTimeout   = 30 * time.Second
	prowlarrMaxResponseBytes = 32 << 20 // 32 MiB
)

// ProwlarrReader extracts a read-only, secret-free snapshot from a live
// Prowlarr v1 API or a Prowlarr backup archive containing prowlarr.db.
type ProwlarrReader struct {
	httpClient *http.Client
}

// NewProwlarrReader returns a Prowlarr SourceReader. If httpClient is nil,
// a default client with a bounded timeout is used.
func NewProwlarrReader(httpClient *http.Client) *ProwlarrReader {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: prowlarrDefaultTimeout}
	}
	return &ProwlarrReader{httpClient: httpClient}
}

// ReadLive connects read-only (GET-only) to a live Prowlarr instance using
// ephemeral API key authentication and returns a secret-free SnapshotPayload.
func (r *ProwlarrReader) ReadLive(ctx context.Context, req LiveSourceRequest) (*SnapshotPayload, error) {
	baseURL, err := prowlarrNormalizeBaseURL(req.URL)
	if err != nil {
		return nil, fmt.Errorf("prowlarr live url: %w", err)
	}
	apiKey := strings.TrimSpace(req.APIKey)
	if apiKey == "" {
		return nil, fmt.Errorf("prowlarr live capture requires an API key")
	}

	payload := &SnapshotPayload{
		SourceApp: SourceProwlarr,
	}

	var status struct {
		Version string `json:"version"`
	}
	if err := r.prowlarrGetJSON(ctx, baseURL+"/api/v1/system/status", apiKey, &status); err != nil {
		return nil, fmt.Errorf("prowlarr system status: %w", prowlarrScrubError(err, apiKey))
	}
	payload.SourceVersion = strings.TrimSpace(status.Version)

	var rawIndexers []prowlarrAPIIndexer
	if err := r.prowlarrGetJSON(ctx, baseURL+"/api/v1/indexer", apiKey, &rawIndexers); err != nil {
		return nil, fmt.Errorf("prowlarr indexers: %w", prowlarrScrubError(err, apiKey))
	}

	var rawClients []prowlarrAPIDownloadClient
	if err := r.prowlarrGetJSON(ctx, baseURL+"/api/v1/downloadclient", apiKey, &rawClients); err != nil {
		return nil, fmt.Errorf("prowlarr download clients: %w", prowlarrScrubError(err, apiKey))
	}

	var rawNotifications []prowlarrAPINotification
	if err := r.prowlarrGetJSON(ctx, baseURL+"/api/v1/notification", apiKey, &rawNotifications); err != nil {
		return nil, fmt.Errorf("prowlarr notifications: %w", prowlarrScrubError(err, apiKey))
	}

	tagSet := make(map[int]struct{})
	for _, item := range rawIndexers {
		for _, tagID := range item.Tags {
			if tagID > 0 {
				tagSet[tagID] = struct{}{}
			}
		}
		rec, hint := prowlarrMapIndexer(prowlarrIndexerInput{
			ID:                 item.ID,
			Name:               item.Name,
			Implementation:     item.Implementation,
			ImplementationName: item.ImplementationName,
			DefinitionName:     item.DefinitionName,
			ConfigContract:     item.ConfigContract,
			Protocol:           item.Protocol,
			Fields:             prowlarrFieldsToMap(item.Fields),
			CapabilityCatIDs:   prowlarrExtractCapabilityCats(item.Capabilities),
			ProwlarrBaseURL:    baseURL,
		})
		payload.Indexers = append(payload.Indexers, rec)
		if hint != nil {
			payload.NeedsSecrets = append(payload.NeedsSecrets, *hint)
		}
	}

	for _, item := range rawClients {
		for _, tagID := range item.Tags {
			if tagID > 0 {
				tagSet[tagID] = struct{}{}
			}
		}
		rec, hint := prowlarrMapDownloadClient(prowlarrDownloadClientInput{
			ID:             item.ID,
			Name:           item.Name,
			Implementation: item.Implementation,
			ConfigContract: item.ConfigContract,
			Protocol:       item.Protocol,
			Fields:         prowlarrFieldsToMap(item.Fields),
		})
		payload.DownloadClients = append(payload.DownloadClients, rec)
		if hint != nil {
			payload.NeedsSecrets = append(payload.NeedsSecrets, *hint)
		}
	}

	for _, item := range rawNotifications {
		for _, tagID := range item.Tags {
			if tagID > 0 {
				tagSet[tagID] = struct{}{}
			}
		}
		rec, hint := prowlarrMapNotification(prowlarrNotificationInput{
			ID:                          item.ID,
			Name:                        item.Name,
			Implementation:              item.Implementation,
			ConfigContract:              item.ConfigContract,
			Fields:                      prowlarrFieldsToMap(item.Fields),
			OnGrab:                      item.OnGrab,
			OnHealthIssue:               item.OnHealthIssue,
			IncludeHealthWarnings:       item.IncludeHealthWarnings,
			OnApplicationUpdate:         item.OnApplicationUpdate,
			OnManualInteractionRequired: item.OnManualInteractionRequired,
		})
		payload.Notifications = append(payload.Notifications, rec)
		if hint != nil {
			payload.NeedsSecrets = append(payload.NeedsSecrets, *hint)
		}
	}

	if len(tagSet) > 0 {
		payload.OmittedItems = append(payload.OmittedItems, OmittedItem{
			SourceApp: SourceProwlarr,
			Category:  "Tags",
			Count:     len(tagSet),
			Reason:    "Prowlarr tags are not migrated to ArrGo",
		})
	}

	return payload, nil
}

// ReadArchive extracts a secret-free SnapshotPayload from prowlarr.db inside
// archiveDir using read-only immutable SQLite access.
func (r *ProwlarrReader) ReadArchive(ctx context.Context, archiveDir string) (*SnapshotPayload, error) {
	dbPath, err := prowlarrFindSQLiteDB(archiveDir)
	if err != nil {
		return nil, err
	}

	db, err := OpenReadOnlySQLite(ctx, dbPath)
	if err != nil {
		return nil, fmt.Errorf("opening prowlarr database: %w", err)
	}
	defer db.Close()

	payload := &SnapshotPayload{
		SourceApp: SourceProwlarr,
	}

	if version, ok := prowlarrReadVersion(ctx, db); ok {
		payload.SourceVersion = version
	}

	if err := prowlarrReadArchiveIndexers(ctx, db, payload); err != nil {
		return nil, err
	}
	if err := prowlarrReadArchiveDownloadClients(ctx, db, payload); err != nil {
		return nil, err
	}
	if err := prowlarrReadArchiveNotifications(ctx, db, payload); err != nil {
		return nil, err
	}

	if count, ok := prowlarrTableRowCount(ctx, db, "Tags"); ok && count > 0 {
		payload.OmittedItems = append(payload.OmittedItems, OmittedItem{
			SourceApp: SourceProwlarr,
			Category:  "Tags",
			Count:     count,
			Reason:    "Prowlarr tags are not migrated to ArrGo",
		})
	}
	if count, ok := prowlarrTableRowCount(ctx, db, "History"); ok && count > 0 {
		payload.OmittedItems = append(payload.OmittedItems, OmittedItem{
			SourceApp: SourceProwlarr,
			Category:  "History",
			Count:     count,
			Reason:    "Prowlarr search and grab history is not migrated to ArrGo",
		})
	}

	return payload, nil
}

type prowlarrAPIField struct {
	Name  string `json:"name"`
	Value any    `json:"value"`
}

type prowlarrAPICategory struct {
	ID            int                   `json:"id"`
	Name          string                `json:"name"`
	SubCategories []prowlarrAPICategory `json:"subCategories"`
}

type prowlarrAPICapabilities struct {
	Categories []prowlarrAPICategory `json:"categories"`
}

type prowlarrAPIIndexer struct {
	ID                 int                     `json:"id"`
	Name               string                  `json:"name"`
	Implementation     string                  `json:"implementation"`
	ImplementationName string                  `json:"implementationName"`
	DefinitionName     string                  `json:"definitionName"`
	ConfigContract     string                  `json:"configContract"`
	Protocol           string                  `json:"protocol"`
	Enable             bool                    `json:"enable"`
	Fields             []prowlarrAPIField      `json:"fields"`
	Capabilities       prowlarrAPICapabilities `json:"capabilities"`
	Tags               []int                   `json:"tags"`
}

type prowlarrAPIDownloadClient struct {
	ID             int                `json:"id"`
	Name           string             `json:"name"`
	Implementation string             `json:"implementation"`
	ConfigContract string             `json:"configContract"`
	Protocol       string             `json:"protocol"`
	Enable         bool               `json:"enable"`
	Fields         []prowlarrAPIField `json:"fields"`
	Tags           []int              `json:"tags"`
}

type prowlarrAPINotification struct {
	ID                          int                `json:"id"`
	Name                        string             `json:"name"`
	Implementation              string             `json:"implementation"`
	ConfigContract              string             `json:"configContract"`
	Fields                      []prowlarrAPIField `json:"fields"`
	OnGrab                      bool               `json:"onGrab"`
	OnHealthIssue               bool               `json:"onHealthIssue"`
	IncludeHealthWarnings       bool               `json:"includeHealthWarnings"`
	OnApplicationUpdate         bool               `json:"onApplicationUpdate"`
	OnManualInteractionRequired bool               `json:"onManualInteractionRequired"`
	Tags                        []int              `json:"tags"`
}

type prowlarrIndexerInput struct {
	ID                 int
	Name               string
	Implementation     string
	ImplementationName string
	DefinitionName     string
	ConfigContract     string
	Protocol           string
	Fields             map[string]any
	CapabilityCatIDs   []string
	ProwlarrBaseURL    string
}

type prowlarrDownloadClientInput struct {
	ID             int
	Name           string
	Implementation string
	ConfigContract string
	Protocol       string
	Fields         map[string]any
}

type prowlarrNotificationInput struct {
	ID                          int
	Name                        string
	Implementation              string
	ConfigContract              string
	Fields                      map[string]any
	OnGrab                      bool
	OnHealthIssue               bool
	IncludeHealthWarnings       bool
	OnApplicationUpdate         bool
	OnManualInteractionRequired bool
}

func (r *ProwlarrReader) prowlarrGetJSON(ctx context.Context, endpoint, apiKey string, out any) error {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	httpReq.Header.Set("X-Api-Key", apiKey)
	httpReq.Header.Set("Accept", "application/json")

	resp, err := r.httpClient.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, prowlarrMaxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("reading response: %w", err)
	}
	if int64(len(body)) > prowlarrMaxResponseBytes {
		return fmt.Errorf("response exceeds %d bytes", prowlarrMaxResponseBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("unexpected HTTP %d", resp.StatusCode)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decoding JSON response: %w", err)
	}
	return nil
}

func prowlarrNormalizeBaseURL(raw string) (string, error) {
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
	cleaned = strings.TrimSuffix(cleaned, "/api/v1")
	return strings.TrimRight(cleaned, "/"), nil
}

func prowlarrScrubError(err error, secrets ...string) error {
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

func prowlarrFieldsToMap(fields []prowlarrAPIField) map[string]any {
	out := make(map[string]any, len(fields))
	for _, f := range fields {
		if strings.TrimSpace(f.Name) != "" {
			out[f.Name] = f.Value
		}
	}
	return out
}

func prowlarrExtractCapabilityCats(caps prowlarrAPICapabilities) []string {
	if len(caps.Categories) == 0 {
		return nil
	}
	out := make([]string, 0, len(caps.Categories))
	for _, cat := range caps.Categories {
		if cat.ID > 0 {
			out = append(out, strconv.Itoa(cat.ID))
		}
	}
	return out
}

func prowlarrNormalizeProtocol(raw string, implementation, configContract string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "usenet":
		return "usenet"
	case "2", "torrent":
		return "torrent"
	}
	combined := strings.ToLower(implementation + " " + configContract)
	if strings.Contains(combined, "newznab") || strings.Contains(combined, "usenet") ||
		strings.Contains(combined, "sabnzbd") || strings.Contains(combined, "nzbget") ||
		strings.Contains(combined, "nzbvortex") || strings.Contains(combined, "pneumatic") {
		return "usenet"
	}
	return "torrent"
}

func prowlarrDetectBuiltinScraper(in prowlarrIndexerInput) (string, bool) {
	candidates := []string{
		in.DefinitionName,
		prowlarrStringField(in.Fields, "definitionFile"),
		in.Implementation,
		in.ImplementationName,
		in.ConfigContract,
		in.Name,
	}
	for _, raw := range candidates {
		norm := prowlarrAlnumLower(raw)
		switch norm {
		case "bitsearch":
			return "bitsearch", true
		case "torrentdownload", "torrentdownloads":
			return "torrentdownload", true
		case "eztv":
			return "eztv", true
		case "nyaa", "nyaasi", "nyaapantsu", "nyaasettings":
			return "nyaa", true
		}
	}
	return "", false
}

func prowlarrIsDirectTorznab(in prowlarrIndexerInput) bool {
	impl := prowlarrAlnumLower(in.Implementation)
	contract := prowlarrAlnumLower(in.ConfigContract)
	return impl == "torznab" || contract == "torznabsettings"
}

func prowlarrMapIndexer(in prowlarrIndexerInput) (IndexerRecord, *SecretHint) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = fmt.Sprintf("Prowlarr Indexer %d", in.ID)
	}
	protocol := prowlarrNormalizeProtocol(in.Protocol, in.Implementation, in.ConfigContract)
	if protocol == "usenet" || prowlarrAlnumLower(in.Implementation) == "newznab" || prowlarrAlnumLower(in.ConfigContract) == "newznabsettings" {
		return IndexerRecord{
			SourceApp:      SourceProwlarr,
			SourceID:       in.ID,
			Name:           name,
			Kind:           "newznab",
			Implementation: strings.TrimSpace(in.Implementation),
			Protocol:       "usenet",
			Enabled:        false,
			Skipped:        true,
			SkipReason:     "usenet/newznab indexers are not supported",
		}, nil
	}

	sanitized, needsSecrets := ExtractNonSecretFields(in.Fields, []string{
		"baseUrl",
		"apiPath",
		"categories",
		"animeCategories",
	})

	categories := prowlarrCollectCategories(sanitized, in.CapabilityCatIDs)
	rawBaseURL := prowlarrStringField(sanitized, "baseUrl")
	apiPath := prowlarrStringField(sanitized, "apiPath")

	var kind string
	var resolvedBaseURL string

	if builtinKind, ok := prowlarrDetectBuiltinScraper(in); ok {
		kind = builtinKind
		if rawBaseURL != "" {
			resolvedBaseURL = CanonicalBaseURL(rawBaseURL)
		} else if def, hasDef := indexer.DefaultFor(builtinKind); hasDef && def.BaseURL != "" {
			resolvedBaseURL = CanonicalBaseURL(def.BaseURL)
		}
	} else if prowlarrIsDirectTorznab(in) {
		kind = "torznab"
		if rawBaseURL != "" {
			joined := rawBaseURL
			if apiPath != "" && !strings.HasSuffix(strings.TrimRight(rawBaseURL, "/"), strings.TrimRight(apiPath, "/")) {
				joined = strings.TrimRight(rawBaseURL, "/") + "/" + strings.TrimLeft(apiPath, "/")
			}
			resolvedBaseURL = CanonicalBaseURL(joined)
		}
		needsSecrets = prowlarrEnsureSecret(needsSecrets, "apiKey")
	} else {
		// Other Prowlarr torrent indexers (e.g. Cardigann definitions) are exposed
		// by Prowlarr as a Torznab proxy endpoint at <prowlarrBase>/<id>/api.
		// When archive mode has no live base URL, leave BaseURL blank so
		// DeduplicateIndexers merges by normalized name against Radarr/Sonarr
		// "<Name> (Prowlarr)" entries.
		kind = "torznab"
		if in.ProwlarrBaseURL != "" && in.ID > 0 {
			resolvedBaseURL = CanonicalBaseURL(fmt.Sprintf("%s/%d/api", strings.TrimRight(in.ProwlarrBaseURL, "/"), in.ID))
		}
		needsSecrets = prowlarrEnsureSecret(needsSecrets, "apiKey")
	}

	rec := IndexerRecord{
		SourceApp:      SourceProwlarr,
		SourceID:       in.ID,
		Name:           name,
		Kind:           kind,
		Implementation: strings.TrimSpace(in.Implementation),
		Protocol:       "torrent",
		BaseURL:        resolvedBaseURL,
		Categories:     categories,
		Enabled:        false,
		NeedsSecrets:   needsSecrets,
	}

	var hint *SecretHint
	if len(needsSecrets) > 0 {
		hint = &SecretHint{
			Category:       "indexer",
			Name:           rec.Name,
			Implementation: rec.Kind,
			Fields:         append([]string(nil), needsSecrets...),
			SettingsPath:   SettingsPathIndexers,
		}
	}
	return rec, hint
}

func prowlarrMapDownloadClient(in prowlarrDownloadClientInput) (DownloadClientRecord, *SecretHint) {
	name := strings.TrimSpace(in.Name)
	clientType := NormalizeDownloadClientType(in.Implementation)
	if name == "" {
		name = strings.TrimSpace(in.Implementation)
	}
	protocol := prowlarrNormalizeProtocol(in.Protocol, in.Implementation, in.ConfigContract)

	if protocol == "usenet" || prowlarrIsUsenetClient(clientType) {
		return DownloadClientRecord{
			SourceApp:      SourceProwlarr,
			SourceID:       in.ID,
			Name:           name,
			ClientType:     clientType,
			Implementation: strings.TrimSpace(in.Implementation),
			Protocol:       "usenet",
			Enabled:        false,
			Skipped:        true,
			SkipReason:     "usenet download clients are not supported",
		}, nil
	}
	if !IsSupportedDownloadClientType(clientType) {
		return DownloadClientRecord{
			SourceApp:      SourceProwlarr,
			SourceID:       in.ID,
			Name:           name,
			ClientType:     clientType,
			Implementation: strings.TrimSpace(in.Implementation),
			Protocol:       "torrent",
			Enabled:        false,
			Skipped:        true,
			SkipReason:     fmt.Sprintf("unsupported download client %q (ArrGo supports qBittorrent, Transmission, and Deluge)", in.Implementation),
		}, nil
	}

	sanitized, needsSecrets := ExtractNonSecretFields(in.Fields, []string{
		"host",
		"port",
		"useSsl",
		"urlBase",
		"username",
		"category",
		"movieCategory",
		"tvCategory",
		"directory",
	})

	hostURL := prowlarrBuildHostURL(
		prowlarrStringField(sanitized, "host"),
		prowlarrIntField(sanitized, "port"),
		prowlarrBoolField(sanitized, "useSsl"),
		prowlarrStringField(sanitized, "urlBase"),
	)
	category := prowlarrFirstNonEmpty(
		prowlarrStringField(sanitized, "category"),
		prowlarrStringField(sanitized, "movieCategory"),
		prowlarrStringField(sanitized, "tvCategory"),
	)
	if len(needsSecrets) == 0 && downloader.ClientNeedsSecret(clientType) {
		needsSecrets = []string{"password"}
	}

	rec := DownloadClientRecord{
		SourceApp:      SourceProwlarr,
		SourceID:       in.ID,
		Name:           name,
		ClientType:     clientType,
		Implementation: strings.TrimSpace(in.Implementation),
		Protocol:       "torrent",
		Host:           hostURL,
		Username:       prowlarrStringField(sanitized, "username"),
		Category:       category,
		SavePath:       prowlarrStringField(sanitized, "directory"),
		Enabled:        false,
		NeedsSecrets:   needsSecrets,
	}

	var hint *SecretHint
	if len(needsSecrets) > 0 {
		hint = &SecretHint{
			Category:       "download_client",
			Name:           rec.Name,
			Implementation: rec.ClientType,
			Fields:         append([]string(nil), needsSecrets...),
			SettingsPath:   SettingsPathConnections,
		}
	}
	return rec, hint
}

func prowlarrMapNotification(in prowlarrNotificationInput) (NotificationRecord, *SecretHint) {
	name := strings.TrimSpace(in.Name)
	sourceImpl := strings.TrimSpace(in.Implementation)
	if name == "" {
		name = sourceImpl
	}

	arrgoImpl, serverType, supported := prowlarrMapNotificationImplementation(sourceImpl)
	if !supported {
		return NotificationRecord{
			SourceApp:                   SourceProwlarr,
			SourceID:                    in.ID,
			Name:                        name,
			Implementation:              sourceImpl,
			SourceImplementation:        sourceImpl,
			OnGrab:                      in.OnGrab,
			OnHealthIssue:               in.OnHealthIssue,
			IncludeHealthWarnings:       in.IncludeHealthWarnings,
			OnApplicationUpdate:         in.OnApplicationUpdate,
			OnManualInteractionRequired: in.OnManualInteractionRequired,
			Skipped:                     true,
			SkipReason:                  fmt.Sprintf("unsupported notification implementation %q", sourceImpl),
		}, nil
	}

	prepared := prowlarrPrepareNotificationFields(arrgoImpl, serverType, in.Fields)
	cfg, needsSecrets := SanitizeNotificationConfig(arrgoImpl, prepared)
	if len(needsSecrets) == 0 {
		if reqSecrets := notifications.SecretKeys(arrgoImpl); len(reqSecrets) > 0 && arrgoImpl != "Webhook" && arrgoImpl != "ArrWebhook" {
			needsSecrets = append([]string(nil), reqSecrets...)
			sort.Strings(needsSecrets)
		}
	}

	rec := NotificationRecord{
		Key:                         strings.ToLower(arrgoImpl) + "|" + strings.ToLower(name),
		SourceApp:                   SourceProwlarr,
		SourceID:                    in.ID,
		Name:                        name,
		Implementation:              arrgoImpl,
		SourceImplementation:        sourceImpl,
		Config:                      cfg,
		OnGrab:                      in.OnGrab,
		OnHealthIssue:               in.OnHealthIssue,
		IncludeHealthWarnings:       in.IncludeHealthWarnings,
		OnApplicationUpdate:         in.OnApplicationUpdate,
		OnManualInteractionRequired: in.OnManualInteractionRequired,
		NeedsSecrets:                needsSecrets,
	}

	var hint *SecretHint
	if len(needsSecrets) > 0 {
		hint = &SecretHint{
			Category:       "notification",
			Name:           rec.Name,
			Implementation: rec.Implementation,
			Fields:         append([]string(nil), needsSecrets...),
			SettingsPath:   SettingsPathNotifications,
		}
	}
	return rec, hint
}

func prowlarrMapNotificationImplementation(impl string) (arrgoImpl string, serverType string, ok bool) {
	switch prowlarrAlnumLower(impl) {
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
		return "Webhook", "", true
	case "arrwebhook":
		return "ArrWebhook", "", true
	case "jellyfin", "mediabrowser":
		return "Jellyfin", "jellyfin", true
	case "emby":
		return "Jellyfin", "emby", true
	case "plex", "plexserver":
		return "Plex", "", true
	default:
		return "", "", false
	}
}

func prowlarrPrepareNotificationFields(arrgoImpl, serverType string, raw map[string]any) map[string]any {
	out := make(map[string]any, len(raw)+2)
	for k, v := range raw {
		out[k] = v
	}
	switch arrgoImpl {
	case "Discord":
		if _, has := out["avatarUrl"]; !has {
			if av := prowlarrStringField(raw, "avatar"); av != "" {
				out["avatarUrl"] = av
			}
		}
	case "Ntfy":
		if _, has := out["topic"]; !has {
			if topic := prowlarrFirstStringFromSliceOrString(raw, "topics"); topic != "" {
				out["topic"] = topic
			}
		}
		if _, has := out["token"]; !has {
			if tok, ok := prowlarrLookupField(raw, "accessToken"); ok {
				out["token"] = tok
			}
		}
	case "Gotify":
		if _, has := out["serverUrl"]; !has {
			if srv := prowlarrStringField(raw, "server"); srv != "" {
				out["serverUrl"] = srv
			}
		}
	case "Apprise":
		if _, has := out["configKey"]; !has {
			if ck := prowlarrStringField(raw, "configurationKey"); ck != "" {
				out["configKey"] = ck
			}
		}
		if _, has := out["urls"]; !has {
			if su, ok := prowlarrLookupField(raw, "statelessUrls"); ok {
				out["urls"] = su
			}
		}
	case "Pushover":
		if _, has := out["apiToken"]; !has {
			if ak, ok := prowlarrLookupField(raw, "apiKey"); ok {
				out["apiToken"] = ak
			}
		}
	case "Webhook", "ArrWebhook":
		if m, ok := prowlarrLookupField(raw, "method"); ok {
			out["method"] = prowlarrNormalizeHTTPMethod(m)
		}
	case "Jellyfin":
		host := prowlarrBuildHostURL(
			prowlarrStringField(raw, "host"),
			prowlarrIntField(raw, "port"),
			prowlarrBoolField(raw, "useSsl"),
			"",
		)
		if host != "" {
			out["host"] = host
		}
		if serverType != "" {
			out["serverType"] = serverType
		}
	case "Plex":
		if prowlarrStringField(raw, "serverUrl") == "" {
			host := prowlarrBuildHostURL(
				prowlarrStringField(raw, "host"),
				prowlarrIntField(raw, "port"),
				prowlarrBoolField(raw, "useSsl"),
				"",
			)
			if host != "" {
				out["serverUrl"] = host
			}
		}
	}
	return out
}

func prowlarrNormalizeHTTPMethod(v any) string {
	switch x := v.(type) {
	case string:
		upper := strings.ToUpper(strings.TrimSpace(x))
		if upper != "" {
			return upper
		}
	case float64:
		switch int(x) {
		case 1:
			return http.MethodPost
		case 2:
			return http.MethodPut
		}
	case int:
		switch x {
		case 1:
			return http.MethodPost
		case 2:
			return http.MethodPut
		}
	}
	return http.MethodPost
}

func prowlarrFindSQLiteDB(archiveDir string) (string, error) {
	var exact string
	var fallback string
	err := filepath.WalkDir(archiveDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		base := strings.ToLower(d.Name())
		if base == "prowlarr.db" {
			exact = p
			return nil
		}
		ext := strings.ToLower(filepath.Ext(base))
		if (ext == ".db" || ext == ".sqlite" || ext == ".sqlite3") && !strings.HasPrefix(base, "logs.") {
			if fallback == "" {
				fallback = p
			}
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("scanning archive for prowlarr database: %w", err)
	}
	if exact != "" {
		return exact, nil
	}
	if fallback != "" {
		return fallback, nil
	}
	return "", fmt.Errorf("prowlarr.db not found in archive")
}

func prowlarrTableColumns(ctx context.Context, db *sql.DB, table string) (map[string]string, error) {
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

func prowlarrTableRowCount(ctx context.Context, db *sql.DB, table string) (int, bool) {
	cols, err := prowlarrTableColumns(ctx, db, table)
	if err != nil || len(cols) == 0 {
		return 0, false
	}
	var count int
	if err := db.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM "%s"`, table)).Scan(&count); err != nil {
		return 0, false
	}
	return count, true
}

func prowlarrReadVersion(ctx context.Context, db *sql.DB) (string, bool) {
	cols, err := prowlarrTableColumns(ctx, db, "VersionInfo")
	if err != nil || len(cols) == 0 {
		return "", false
	}
	verCol, ok := cols["version"]
	if !ok {
		return "", false
	}
	var version string
	if err := db.QueryRowContext(ctx, fmt.Sprintf(`SELECT CAST("%s" AS TEXT) FROM "VersionInfo" ORDER BY "%s" DESC LIMIT 1`, verCol, verCol)).Scan(&version); err != nil {
		return "", false
	}
	return strings.TrimSpace(version), version != ""
}

func prowlarrReadArchiveIndexers(ctx context.Context, db *sql.DB, payload *SnapshotPayload) error {
	cols, err := prowlarrTableColumns(ctx, db, "Indexers")
	if err != nil || len(cols) == 0 {
		return nil
	}

	sel := []string{
		prowlarrSelectExpr(cols, "id", "0"),
		prowlarrSelectExpr(cols, "name", "''"),
		prowlarrSelectExpr(cols, "implementation", "''"),
		prowlarrSelectExpr(cols, "configcontract", "''"),
		prowlarrSelectExpr(cols, "settings", "'{}'"),
		prowlarrSelectExpr(cols, "protocol", "''"),
		prowlarrSelectExpr(cols, "definitionname", "''"),
	}
	query := fmt.Sprintf(`SELECT %s FROM "Indexers" ORDER BY %s`, strings.Join(sel, ", "), prowlarrSelectExpr(cols, "id", "rowid"))
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("reading prowlarr Indexers table: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id int
		var name, impl, contract, settingsJSON, proto, defName sql.NullString
		if err := rows.Scan(&id, &name, &impl, &contract, &settingsJSON, &proto, &defName); err != nil {
			return fmt.Errorf("scanning prowlarr indexer row: %w", err)
		}
		fields := prowlarrDecodeSettingsJSON(settingsJSON.String)
		rec, hint := prowlarrMapIndexer(prowlarrIndexerInput{
			ID:             id,
			Name:           name.String,
			Implementation: impl.String,
			DefinitionName: defName.String,
			ConfigContract: contract.String,
			Protocol:       proto.String,
			Fields:         fields,
		})
		payload.Indexers = append(payload.Indexers, rec)
		if hint != nil {
			payload.NeedsSecrets = append(payload.NeedsSecrets, *hint)
		}
	}
	return rows.Err()
}

func prowlarrReadArchiveDownloadClients(ctx context.Context, db *sql.DB, payload *SnapshotPayload) error {
	cols, err := prowlarrTableColumns(ctx, db, "DownloadClients")
	if err != nil || len(cols) == 0 {
		return nil
	}

	sel := []string{
		prowlarrSelectExpr(cols, "id", "0"),
		prowlarrSelectExpr(cols, "name", "''"),
		prowlarrSelectExpr(cols, "implementation", "''"),
		prowlarrSelectExpr(cols, "configcontract", "''"),
		prowlarrSelectExpr(cols, "settings", "'{}'"),
		prowlarrSelectExpr(cols, "protocol", "''"),
	}
	query := fmt.Sprintf(`SELECT %s FROM "DownloadClients" ORDER BY %s`, strings.Join(sel, ", "), prowlarrSelectExpr(cols, "id", "rowid"))
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("reading prowlarr DownloadClients table: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id int
		var name, impl, contract, settingsJSON, proto sql.NullString
		if err := rows.Scan(&id, &name, &impl, &contract, &settingsJSON, &proto); err != nil {
			return fmt.Errorf("scanning prowlarr download client row: %w", err)
		}
		fields := prowlarrDecodeSettingsJSON(settingsJSON.String)
		rec, hint := prowlarrMapDownloadClient(prowlarrDownloadClientInput{
			ID:             id,
			Name:           name.String,
			Implementation: impl.String,
			ConfigContract: contract.String,
			Protocol:       proto.String,
			Fields:         fields,
		})
		payload.DownloadClients = append(payload.DownloadClients, rec)
		if hint != nil {
			payload.NeedsSecrets = append(payload.NeedsSecrets, *hint)
		}
	}
	return rows.Err()
}

func prowlarrReadArchiveNotifications(ctx context.Context, db *sql.DB, payload *SnapshotPayload) error {
	cols, err := prowlarrTableColumns(ctx, db, "Notifications")
	if err != nil || len(cols) == 0 {
		return nil
	}

	sel := []string{
		prowlarrSelectExpr(cols, "id", "0"),
		prowlarrSelectExpr(cols, "name", "''"),
		prowlarrSelectExpr(cols, "implementation", "''"),
		prowlarrSelectExpr(cols, "configcontract", "''"),
		prowlarrSelectExpr(cols, "settings", "'{}'"),
		prowlarrSelectExpr(cols, "ongrab", "0"),
		prowlarrSelectExpr(cols, "onhealthissue", "0"),
		prowlarrSelectExpr(cols, "includehealthwarnings", "0"),
		prowlarrSelectExpr(cols, "onapplicationupdate", "0"),
		prowlarrSelectExpr(cols, "onmanualinteractionrequired", "0"),
	}
	query := fmt.Sprintf(`SELECT %s FROM "Notifications" ORDER BY %s`, strings.Join(sel, ", "), prowlarrSelectExpr(cols, "id", "rowid"))
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("reading prowlarr Notifications table: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id int
		var name, impl, contract, settingsJSON sql.NullString
		var onGrab, onHealth, includeHealthWarn, onAppUpdate, onManual bool
		if err := rows.Scan(&id, &name, &impl, &contract, &settingsJSON, &onGrab, &onHealth, &includeHealthWarn, &onAppUpdate, &onManual); err != nil {
			return fmt.Errorf("scanning prowlarr notification row: %w", err)
		}
		fields := prowlarrDecodeSettingsJSON(settingsJSON.String)
		rec, hint := prowlarrMapNotification(prowlarrNotificationInput{
			ID:                          id,
			Name:                        name.String,
			Implementation:              impl.String,
			ConfigContract:              contract.String,
			Fields:                      fields,
			OnGrab:                      onGrab,
			OnHealthIssue:               onHealth,
			IncludeHealthWarnings:       includeHealthWarn,
			OnApplicationUpdate:         onAppUpdate,
			OnManualInteractionRequired: onManual,
		})
		payload.Notifications = append(payload.Notifications, rec)
		if hint != nil {
			payload.NeedsSecrets = append(payload.NeedsSecrets, *hint)
		}
	}
	return rows.Err()
}

func prowlarrSelectExpr(cols map[string]string, lowerName, fallback string) string {
	if actual, ok := cols[lowerName]; ok {
		return fmt.Sprintf(`COALESCE("%s", %s)`, actual, fallback)
	}
	return fallback
}

func prowlarrDecodeSettingsJSON(raw string) map[string]any {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return nil
	}
	return out
}

func prowlarrCollectCategories(sanitized map[string]any, capCats []string) []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	for _, key := range []string{"categories", "animeCategories"} {
		if v, ok := prowlarrLookupField(sanitized, key); ok {
			for _, c := range prowlarrValueToStringSlice(v) {
				add(c)
			}
		}
	}
	if len(out) == 0 {
		for _, c := range capCats {
			add(c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		ni, erri := strconv.Atoi(out[i])
		nj, errj := strconv.Atoi(out[j])
		if erri == nil && errj == nil {
			return ni < nj
		}
		return out[i] < out[j]
	})
	return out
}

func prowlarrValueToStringSlice(v any) []string {
	switch x := v.(type) {
	case []any:
		out := make([]string, 0, len(x))
		for _, elem := range x {
			if s := prowlarrScalarToString(elem); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return append([]string(nil), x...)
	case []int:
		out := make([]string, 0, len(x))
		for _, n := range x {
			out = append(out, strconv.Itoa(n))
		}
		return out
	case string:
		parts := strings.Split(x, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if s := strings.TrimSpace(p); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func prowlarrScalarToString(v any) string {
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
	}
	return ""
}

func prowlarrLookupField(m map[string]any, key string) (any, bool) {
	if len(m) == 0 {
		return nil, false
	}
	if v, ok := m[key]; ok {
		return v, true
	}
	target := prowlarrAlnumLower(key)
	for k, v := range m {
		if prowlarrAlnumLower(k) == target {
			return v, true
		}
	}
	return nil, false
}

func prowlarrStringField(m map[string]any, key string) string {
	v, ok := prowlarrLookupField(m, key)
	if !ok || v == nil {
		return ""
	}
	return prowlarrScalarToString(v)
}

func prowlarrFirstStringFromSliceOrString(m map[string]any, key string) string {
	v, ok := prowlarrLookupField(m, key)
	if !ok || v == nil {
		return ""
	}
	if s := prowlarrScalarToString(v); s != "" {
		return s
	}
	if sl := prowlarrValueToStringSlice(v); len(sl) > 0 {
		return sl[0]
	}
	return ""
}

func prowlarrIntField(m map[string]any, key string) int {
	v, ok := prowlarrLookupField(m, key)
	if !ok || v == nil {
		return 0
	}
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case int64:
		return int(x)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	}
	return 0
}

func prowlarrBoolField(m map[string]any, key string) bool {
	v, ok := prowlarrLookupField(m, key)
	if !ok || v == nil {
		return false
	}
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case int:
		return x != 0
	case string:
		s := strings.ToLower(strings.TrimSpace(x))
		return s == "true" || s == "1" || s == "yes"
	}
	return false
}

func prowlarrBuildHostURL(host string, port int, useSSL bool, urlBase string) string {
	host = strings.TrimSpace(host)
	if host == "" {
		return ""
	}
	if cleaned, _ := StripURLCredentials(host); cleaned != "" {
		host = cleaned
	}
	if strings.Contains(host, "://") {
		u, err := url.Parse(host)
		if err == nil && u.Hostname() != "" {
			if port > 0 && u.Port() == "" {
				u.Host = fmt.Sprintf("%s:%d", u.Hostname(), port)
			}
			if urlBase != "" && (u.Path == "" || u.Path == "/") {
				u.Path = "/" + strings.Trim(urlBase, "/")
			}
			return CanonicalBaseURL(u.String())
		}
		return CanonicalBaseURL(host)
	}

	scheme := "http"
	if useSSL {
		scheme = "https"
	}
	hostPart := host
	if strings.Contains(hostPart, ":") && !strings.HasPrefix(hostPart, "[") {
		if strings.Count(hostPart, ":") > 1 {
			hostPart = "[" + hostPart + "]"
		}
	}
	if port > 0 && !strings.Contains(strings.TrimPrefix(hostPart, "["), "]:") && strings.Count(hostPart, ":") == 0 {
		hostPart = fmt.Sprintf("%s:%d", hostPart, port)
	}
	basePath := strings.Trim(urlBase, "/")
	raw := scheme + "://" + hostPart
	if basePath != "" {
		raw += "/" + basePath
	}
	return CanonicalBaseURL(raw)
}

func prowlarrFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func prowlarrEnsureSecret(existing []string, secret string) []string {
	for _, s := range existing {
		if s == secret {
			return existing
		}
	}
	out := append(append([]string(nil), existing...), secret)
	sort.Strings(out)
	return out
}

func prowlarrIsUsenetClient(clientType string) bool {
	switch clientType {
	case "sabnzbd", "nzbget", "nzbvortex", "pneumatic", "usenetblackhole":
		return true
	}
	return false
}

func prowlarrAlnumLower(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if r >= 'A' && r <= 'Z' {
			b.WriteRune(r + ('a' - 'A'))
		}
	}
	return b.String()
}
