package seerr

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// RadarrSettings holds only the fields of Seerr's radarr settings object that ArrGo needs.
type RadarrSettings struct {
	ID                  int    `json:"id"`
	Name                string `json:"name"`
	Hostname            string `json:"hostname"`
	Port                int    `json:"port"`
	APIKey              string `json:"apiKey"`
	UseSSL              bool   `json:"useSsl"`
	BaseURL             string `json:"baseUrl,omitempty"`
	ActiveProfileID     int    `json:"activeProfileId"`
	ActiveProfileName   string `json:"activeProfileName"`
	ActiveDirectory     string `json:"activeDirectory"`
	Tags                []int  `json:"tags"`
	Is4k                bool   `json:"is4k"`
	IsDefault           bool   `json:"isDefault"`
	ExternalURL         string `json:"externalUrl,omitempty"`
	SyncEnabled         bool   `json:"syncEnabled"`
	PreventSearch       bool   `json:"preventSearch"`
	TagRequests         bool   `json:"tagRequests"`
	OverrideRule        []int  `json:"overrideRule,omitempty"`
	MinimumAvailability string `json:"minimumAvailability"`
}

// EnsureRadarrSyncEnabled turns on syncEnabled for the Seerr Radarr server that points at ArrGo.
// Without it Seerr never polls the Radarr API, so requests stay on "Requested". It only ever
// flips syncEnabled on, and is idempotent.
func EnsureRadarrSyncEnabled(ctx context.Context, baseURL, seerrKey, selfHostname string, selfPort int, timeout time.Duration) error {
	if baseURL == "" || seerrKey == "" {
		return fmt.Errorf("Seerr URL and API key are required to enable library sync")
	}
	client := &http.Client{Timeout: timeout}
	root, err := parseBaseURL(baseURL)
	if err != nil {
		return err
	}
	root.RawQuery, root.Fragment = "", ""
	root.Path = strings.TrimSuffix(root.Path, "/") + "/api/v1/settings/radarr"

	servers, err := fetchRadarrServers(ctx, client, root.String(), seerrKey)
	if err != nil {
		return err
	}
	target := -1
	for i := range servers {
		if matchesArrGoServer(servers[i].Hostname, servers[i].Name, selfHostname, "radarr", servers[i].Port, selfPort) {
			target = i
			break
		}
	}
	if target < 0 {
		return fmt.Errorf("no Seerr Radarr server points at ArrGo (%s:%d)", selfHostname, selfPort)
	}
	server := servers[target]
	if !server.SyncEnabled {
		server.SyncEnabled = true
		body, err := json.Marshal(server)
		if err != nil {
			return err
		}
		updateURL := strings.TrimSuffix(root.String(), "/radarr") + "/radarr/" + url.PathEscape(fmt.Sprintf("%d", server.ID))
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, updateURL, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("X-Api-Key", seerrKey)
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("Seerr rejected Radarr settings update: %s", resp.Status)
		}
	}
	// Scan now: Seerr's scanner sets externalServiceSlug, which gates downloadStatus, and
	// otherwise only runs on its own schedule (default 04:00 daily).
	return triggerRadarrScan(ctx, client, root.String(), seerrKey)
}

// matchesArrGoServer recognizes both the container hostname and the stable
// compatibility aliases Seerr uses to distinguish ArrGo's Radarr and Sonarr APIs.
func matchesArrGoServer(hostname, name, selfHostname, alias string, port, selfPort int) bool {
	if selfPort != 0 && port != selfPort {
		return false
	}
	for _, candidate := range []string{selfHostname, "arrgo", alias} {
		if strings.EqualFold(hostname, candidate) || strings.EqualFold(name, candidate) {
			return true
		}
	}
	return false
}

func triggerRadarrScan(ctx context.Context, client *http.Client, settingsEndpoint, seerrKey string) error {
	jobURL := strings.TrimSuffix(settingsEndpoint, "/radarr") + "/jobs/radarr-scan/run"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, jobURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Api-Key", seerrKey)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Seerr rejected radarr-scan trigger: %s", resp.Status)
	}
	return nil
}

func fetchRadarrServers(ctx context.Context, client *http.Client, endpoint, seerrKey string) ([]RadarrSettings, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Api-Key", seerrKey)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Seerr rejected settings read: %s", resp.Status)
	}
	var servers []RadarrSettings
	if err := json.NewDecoder(resp.Body).Decode(&servers); err != nil {
		return nil, err
	}
	return servers, nil
}
