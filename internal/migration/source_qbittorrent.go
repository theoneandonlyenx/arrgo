package migration

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

const (
	qbitDefaultTimeout   = 30 * time.Second
	qbitMaxResponseBytes = 16 << 20 // 16 MiB
	qbitMaxConfigBytes   = 4 << 20  // 4 MiB
	qbitDefaultPort      = 8080
)

// QBittorrentReader extracts a read-only, secret-free snapshot from a live
// qBittorrent WebUI API or a backup archive containing qBittorrent.conf and
// optional categories.json.
type QBittorrentReader struct {
	httpClient *http.Client
}

// NewQBittorrentReader returns a qBittorrent SourceReader. If httpClient is
// nil, a default client with a bounded timeout is used.
func NewQBittorrentReader(httpClient *http.Client) *QBittorrentReader {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: qbitDefaultTimeout}
	}
	return &QBittorrentReader{httpClient: httpClient}
}

// ReadLive authenticates ephemerally via POST /api/v2/auth/login with a
// per-call cookie jar that is discarded immediately before returning, then
// issues strictly read-only GET requests for version, preferences, and
// torrent categories.
func (r *QBittorrentReader) ReadLive(ctx context.Context, req LiveSourceRequest) (*SnapshotPayload, error) {
	baseURL, err := qbitNormalizeBaseURL(req.URL)
	if err != nil {
		return nil, fmt.Errorf("qbittorrent live url: %w", err)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("creating ephemeral cookie jar: %w", err)
	}

	ephemeralClient := &http.Client{
		Transport: r.httpClient.Transport,
		Timeout:   r.httpClient.Timeout,
		Jar:       jar,
	}
	if ephemeralClient.Timeout <= 0 {
		ephemeralClient.Timeout = qbitDefaultTimeout
	}
	// Guarantee the ephemeral cookie jar is detached and discarded before return.
	defer func() {
		ephemeralClient.Jar = nil
		jar = nil
	}()

	if err := qbitEphemeralLogin(ctx, ephemeralClient, baseURL, req.Username, req.Password); err != nil {
		return nil, fmt.Errorf("qbittorrent login: %w", qbitScrubError(err, req.Password, req.APIKey))
	}

	versionBytes, err := qbitGetBytes(ctx, ephemeralClient, baseURL+"/api/v2/app/version")
	if err != nil {
		return nil, fmt.Errorf("qbittorrent app version: %w", qbitScrubError(err, req.Password, req.APIKey))
	}

	prefsBytes, err := qbitGetBytes(ctx, ephemeralClient, baseURL+"/api/v2/app/preferences")
	if err != nil {
		return nil, fmt.Errorf("qbittorrent app preferences: %w", qbitScrubError(err, req.Password, req.APIKey))
	}
	// Decode strictly non-secret fields only so web_ui_password / proxy secrets
	// are never captured in memory or structs.
	var prefs struct {
		SavePath      string `json:"save_path"`
		WebUIUsername string `json:"web_ui_username"`
	}
	if err := json.Unmarshal(prefsBytes, &prefs); err != nil {
		return nil, fmt.Errorf("decoding qbittorrent preferences: %w", err)
	}

	catsBytes, err := qbitGetBytes(ctx, ephemeralClient, baseURL+"/api/v2/torrents/categories")
	if err != nil {
		return nil, fmt.Errorf("qbittorrent categories: %w", qbitScrubError(err, req.Password, req.APIKey))
	}
	category, catSavePath := qbitParseCategoriesJSON(catsBytes)

	savePath := strings.TrimSpace(prefs.SavePath)
	if savePath == "" {
		savePath = catSavePath
	}
	username := strings.TrimSpace(prefs.WebUIUsername)
	if username == "" {
		username = strings.TrimSpace(req.Username)
	}

	client := DownloadClientRecord{
		SourceApp:      SourceQBittorrent,
		Name:           "qBittorrent",
		ClientType:     downloader.ClientQBittorrent,
		Implementation: "QBittorrent",
		Protocol:       "torrent",
		Host:           CanonicalBaseURL(baseURL),
		Username:       username,
		Category:       category,
		SavePath:       savePath,
		Enabled:        false,
		NeedsSecrets:   []string{"password"},
	}

	payload := &SnapshotPayload{
		SourceApp:       SourceQBittorrent,
		SourceVersion:   strings.TrimSpace(string(versionBytes)),
		DownloadClients: []DownloadClientRecord{client},
		NeedsSecrets: []SecretHint{
			{
				Category:       "download_client",
				Name:           client.Name,
				Implementation: client.ClientType,
				Fields:         []string{"password"},
				SettingsPath:   SettingsPathConnections,
			},
		},
	}
	return payload, nil
}

// ReadArchive parses non-secret settings from qBittorrent.conf (INI) and
// optional categories.json inside archiveDir, explicitly ignoring
// Password_PBKDF2 and all credential/cookie keys.
func (r *QBittorrentReader) ReadArchive(ctx context.Context, archiveDir string) (*SnapshotPayload, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	confPath, catsPath, err := qbitFindArchiveFiles(archiveDir)
	if err != nil {
		return nil, err
	}

	cfg, err := qbitParseConfINI(confPath)
	if err != nil {
		return nil, fmt.Errorf("parsing qBittorrent.conf: %w", err)
	}

	var category string
	var catSavePath string
	if catsPath != "" {
		if data, readErr := qbitReadBoundedFile(catsPath, qbitMaxConfigBytes); readErr == nil {
			category, catSavePath = qbitParseCategoriesJSON(data)
		}
	}

	payload := &SnapshotPayload{
		SourceApp: SourceQBittorrent,
	}

	hostURL, wildcardWarn := qbitBuildArchiveHostURL(cfg)
	if wildcardWarn {
		payload.Warnings = append(payload.Warnings, Warning{
			Category: "download_client",
			Code:     "wildcard_bind_address",
			Item:     "qBittorrent",
			Message:  "qBittorrent.conf binds WebUI to a wildcard address; defaulted host to localhost — verify the host before enabling",
		})
	}

	savePath := strings.TrimSpace(cfg.SavePath)
	if savePath == "" {
		savePath = strings.TrimSpace(cfg.SessionSavePath)
	}
	if savePath == "" {
		savePath = catSavePath
	}

	client := DownloadClientRecord{
		SourceApp:      SourceQBittorrent,
		Name:           "qBittorrent",
		ClientType:     downloader.ClientQBittorrent,
		Implementation: "QBittorrent",
		Protocol:       "torrent",
		Host:           hostURL,
		Username:       strings.TrimSpace(cfg.Username),
		Category:       category,
		SavePath:       savePath,
		Enabled:        false,
		NeedsSecrets:   []string{"password"},
	}
	payload.DownloadClients = append(payload.DownloadClients, client)
	payload.NeedsSecrets = append(payload.NeedsSecrets, SecretHint{
		Category:       "download_client",
		Name:           client.Name,
		Implementation: client.ClientType,
		Fields:         []string{"password"},
		SettingsPath:   SettingsPathConnections,
	})

	return payload, nil
}

type qbitConfValues struct {
	Address         string
	Port            int
	Username        string
	HTTPSEnabled    bool
	SavePath        string
	SessionSavePath string
}

func qbitNormalizeBaseURL(raw string) (string, error) {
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
	cleaned = strings.TrimSuffix(cleaned, "/api/v2")
	return strings.TrimRight(cleaned, "/"), nil
}

func qbitEphemeralLogin(ctx context.Context, client *http.Client, baseURL, username, password string) error {
	form := url.Values{}
	form.Set("username", username)
	form.Set("password", password)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v2/auth/login", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", baseURL)

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return fmt.Errorf("reading login response: %w", err)
	}
	if resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("authentication rejected (HTTP 403)")
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("unexpected login HTTP %d", resp.StatusCode)
	}
	if strings.EqualFold(strings.TrimSpace(string(body)), "Fails.") {
		return fmt.Errorf("invalid qBittorrent credentials")
	}
	return nil
}

func qbitGetBytes(ctx context.Context, client *http.Client, endpoint string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json, text/plain")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, qbitMaxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("reading response: %w", err)
	}
	if int64(len(body)) > qbitMaxResponseBytes {
		return nil, fmt.Errorf("response exceeds %d bytes", qbitMaxResponseBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("unexpected HTTP %d", resp.StatusCode)
	}
	return body, nil
}

func qbitScrubError(err error, secrets ...string) error {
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

func qbitFindArchiveFiles(archiveDir string) (confPath string, catsPath string, err error) {
	err = filepath.WalkDir(archiveDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		base := strings.ToLower(d.Name())
		switch base {
		case "qbittorrent.conf":
			if confPath == "" {
				confPath = p
			}
		case "categories.json":
			if catsPath == "" {
				catsPath = p
			}
		}
		return nil
	})
	if err != nil {
		return "", "", fmt.Errorf("scanning archive for qbittorrent files: %w", err)
	}
	if confPath == "" {
		return "", "", fmt.Errorf("qBittorrent.conf not found in archive")
	}
	return confPath, catsPath, nil
}

func qbitReadBoundedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%s exceeds %d bytes", filepath.Base(path), maxBytes)
	}
	return data, nil
}

func qbitParseConfINI(path string) (qbitConfValues, error) {
	data, err := qbitReadBoundedFile(path, qbitMaxConfigBytes)
	if err != nil {
		return qbitConfValues{}, err
	}

	var cfg qbitConfValues
	section := ""
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		rawKey := strings.TrimSpace(line[:eq])
		rawVal := strings.TrimSpace(line[eq+1:])
		if len(rawVal) >= 2 && rawVal[0] == '"' && rawVal[len(rawVal)-1] == '"' {
			rawVal = rawVal[1 : len(rawVal)-1]
		}

		// Explicitly drop any credential, password hash, or cookie keys.
		normKey := strings.ToLower(strings.ReplaceAll(rawKey, "/", `\`))
		if qbitIsIgnoredSecretINIKey(normKey) {
			continue
		}

		// Strict non-secret allowlist only.
		switch normKey {
		case `webui\address`:
			if section == "" || section == "preferences" {
				cfg.Address = rawVal
			}
		case `webui\port`:
			if section == "" || section == "preferences" {
				if p, convErr := strconv.Atoi(rawVal); convErr == nil && p > 0 && p <= 65535 {
					cfg.Port = p
				}
			}
		case `webui\username`:
			if section == "" || section == "preferences" {
				cfg.Username = rawVal
			}
		case `webui\https\enabled`:
			if section == "" || section == "preferences" {
				v := strings.ToLower(rawVal)
				cfg.HTTPSEnabled = v == "true" || v == "1" || v == "yes"
			}
		case `downloads\savepath`:
			if section == "" || section == "preferences" {
				cfg.SavePath = rawVal
			}
		case `session\defaultsavepath`:
			if section == "bittorrent" {
				cfg.SessionSavePath = rawVal
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return qbitConfValues{}, err
	}
	return cfg, nil
}

func qbitIsIgnoredSecretINIKey(normKey string) bool {
	if IsSecretField(normKey) {
		return true
	}
	parts := strings.Split(normKey, `\`)
	for _, part := range parts {
		if IsSecretField(part) {
			return true
		}
		if strings.Contains(part, "password") || strings.Contains(part, "pbkdf2") || strings.Contains(part, "cookie") {
			return true
		}
	}
	return false
}

func qbitBuildArchiveHostURL(cfg qbitConfValues) (hostURL string, wildcard bool) {
	scheme := "http"
	if cfg.HTTPSEnabled {
		scheme = "https"
	}
	addr := strings.TrimSpace(cfg.Address)
	switch addr {
	case "", "*", "0.0.0.0", "::", "[::]":
		if addr != "" {
			wildcard = true
		}
		addr = "localhost"
	}
	addr = strings.TrimPrefix(strings.TrimSuffix(addr, "]"), "[")
	port := cfg.Port
	if port <= 0 {
		port = qbitDefaultPort
	}
	hostPort := net.JoinHostPort(addr, strconv.Itoa(port))
	return CanonicalBaseURL(scheme + "://" + hostPort), wildcard
}

func qbitParseCategoriesJSON(raw []byte) (category string, savePath string) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return "", ""
	}
	var cats map[string]struct {
		Name          string `json:"name"`
		SavePathSnake string `json:"save_path"`
		SavePathCamel string `json:"savePath"`
	}
	if err := json.Unmarshal(raw, &cats); err != nil || len(cats) == 0 {
		return "", ""
	}
	names := make([]string, 0, len(cats))
	for k := range cats {
		if trimmed := strings.TrimSpace(k); trimmed != "" {
			names = append(names, trimmed)
		}
	}
	if len(names) == 0 {
		return "", ""
	}
	sort.Strings(names)
	chosen := names[0]
	entry := cats[chosen]
	sp := strings.TrimSpace(entry.SavePathCamel)
	if sp == "" {
		sp = strings.TrimSpace(entry.SavePathSnake)
	}
	return chosen, sp
}
