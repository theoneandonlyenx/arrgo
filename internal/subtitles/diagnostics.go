package subtitles

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"
)

const ProviderHealthWorkKind = "subtitles.provider_health"

type Blocker struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Summary  string `json:"summary"`
	Action   string `json:"action"`
}

type OperationFailure struct {
	ID           int64  `json:"id"`
	MediaID      int64  `json:"verifiedMediaFileId"`
	Action       string `json:"action"`
	ErrorClass   string `json:"errorClass"`
	ErrorMessage string `json:"errorMessage"`
	UpdatedAt    string `json:"updatedAt"`
}

type WorkItemStatus struct {
	Present   bool   `json:"present"`
	State     string `json:"state"`
	RunAt     string `json:"runAt"`
	Attempts  int    `json:"attempts"`
	LastError string `json:"lastError"`
}

type Diagnostics struct {
	Profiles               []SubtitleProfile  `json:"profiles"`
	DefaultProfile         string             `json:"defaultProfile"`
	Providers              []ProviderConfig   `json:"providers"`
	VerifiedMedia          int                `json:"verifiedMedia"`
	UnmonitoredOwners      int                `json:"unmonitoredOwners"`
	MonitoredOwners        int                `json:"monitoredOwners"`
	WantedByState          map[string]int     `json:"wantedByState"`
	OperationsByState      map[string]int     `json:"operationsByState"`
	OperationsByErrorClass map[string]int     `json:"operationsByErrorClass"`
	RecentFailures         []OperationFailure `json:"recentFailures"`
	ProviderHealthWork     WorkItemStatus     `json:"providerHealthWork"`
	Blockers               []Blocker          `json:"blockers"`
	Ready                  bool               `json:"ready"`
}

func (s *Service) Diagnostics() (Diagnostics, error) { return s.repo.Diagnostics() }

func (r *Repository) Diagnostics() (Diagnostics, error) {
	d := Diagnostics{Blockers: []Blocker{}, RecentFailures: []OperationFailure{}}
	profiles, err := r.ListProfiles()
	if err != nil {
		return d, err
	}
	d.Profiles = profiles
	for _, p := range profiles {
		if p.IsDefault {
			d.DefaultProfile = p.Name
		}
	}
	if d.Providers, err = r.ListProviders(); err != nil {
		return d, err
	}
	if err = r.db.QueryRow(`SELECT COUNT(*) FROM fulfillment_verified_media_files`).Scan(&d.VerifiedMedia); err != nil {
		return d, err
	}
	if err = r.db.QueryRow(`SELECT COALESCE(SUM(monitored=0),0),COALESCE(SUM(monitored=1),0) FROM subtitle_profile_assignments`).Scan(&d.UnmonitoredOwners, &d.MonitoredOwners); err != nil {
		return d, err
	}
	if d.WantedByState, err = r.countBy(`SELECT state,COUNT(*) FROM subtitle_wanted GROUP BY state`); err != nil {
		return d, err
	}
	if d.OperationsByState, err = r.countBy(`SELECT state,COUNT(*) FROM subtitle_operations GROUP BY state`); err != nil {
		return d, err
	}
	if d.OperationsByErrorClass, err = r.countBy(`SELECT error_class,COUNT(*) FROM subtitle_operations WHERE error_class<>'' GROUP BY error_class`); err != nil {
		return d, err
	}
	if d.RecentFailures, err = r.recentFailures(); err != nil {
		return d, err
	}
	if d.ProviderHealthWork, err = r.workItemStatus(ProviderHealthWorkKind); err != nil {
		return d, err
	}
	d.Blockers = d.blockers(time.Now().UTC())
	d.Ready = true
	for _, blocker := range d.Blockers {
		if blocker.Severity == "blocking" {
			d.Ready = false
		}
	}
	return d, nil
}

func (r *Repository) countBy(query string) (map[string]int, error) {
	rows, err := r.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var key string
		var count int
		if err := rows.Scan(&key, &count); err != nil {
			return nil, err
		}
		out[key] = count
	}
	return out, rows.Err()
}

func (r *Repository) recentFailures() ([]OperationFailure, error) {
	rows, err := r.db.Query(`SELECT id,verified_media_file_id,action,error_class,error_message,updated_at FROM subtitle_operations WHERE state='failed' ORDER BY updated_at DESC,id DESC LIMIT 10`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OperationFailure{}
	for rows.Next() {
		var f OperationFailure
		if err := rows.Scan(&f.ID, &f.MediaID, &f.Action, &f.ErrorClass, &f.ErrorMessage, &f.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (r *Repository) workItemStatus(kind string) (WorkItemStatus, error) {
	var w WorkItemStatus
	err := r.db.QueryRow(`SELECT state,run_at,attempts,last_error FROM fulfillment_work_items WHERE kind=? ORDER BY id DESC LIMIT 1`, kind).Scan(&w.State, &w.RunAt, &w.Attempts, &w.LastError)
	if err == sql.ErrNoRows {
		return w, nil
	}
	w.Present = err == nil
	return w, err
}

func (d Diagnostics) blockers(now time.Time) []Blocker {
	out := []Blocker{}
	add := func(code, severity, summary, action string) {
		out = append(out, Blocker{Code: code, Severity: severity, Summary: summary, Action: action})
	}
	switch {
	case len(d.Profiles) == 0:
		add("no_profile", "blocking",
			"No subtitle profile exists, so no media is ever evaluated for subtitles.",
			"Create a subtitle profile in Settings -> Subtitles with at least one language and one subtitle type, and make it the default.")
	case d.DefaultProfile == "":
		add("no_default_profile", "blocking",
			"Subtitle profiles exist but none is the default, so media without an explicit assignment is skipped.",
			"Open Settings -> Subtitles and choose Make default on the profile that should apply to all media.")
	}
	for _, p := range d.Profiles {
		if !p.IsDefault {
			continue
		}
		if !p.Enabled {
			add("default_profile_disabled", "blocking",
				fmt.Sprintf("The default subtitle profile %q is disabled, so every wanted subtitle is marked ignored.", p.Name),
				"Edit the profile in Settings -> Subtitles and turn Enabled on.")
		}
		if !p.Monitored {
			add("default_profile_unmonitored", "blocking",
				fmt.Sprintf("The default subtitle profile %q is not monitored, so nothing is searched automatically.", p.Name),
				"Edit the profile in Settings -> Subtitles and turn Monitor matching media on.")
		}
	}
	d.providerBlockers(now, add)
	if d.VerifiedMedia == 0 {
		add("no_verified_media", "blocking",
			"No verified media files exist, so there is nothing to fetch subtitles for.",
			"Import or scan a movie or episode first; subtitles only apply to verified media files.")
	} else if d.MonitoredOwners == 0 && d.UnmonitoredOwners > 0 {
		add("all_owners_unmonitored", "blocking",
			fmt.Sprintf("All %d subtitle assignments are set to unmonitored, so their media is skipped.", d.UnmonitoredOwners),
			"Turn subtitle monitoring back on for the movie or show in its subtitle panel.")
	} else if d.UnmonitoredOwners > 0 {
		add("some_owners_unmonitored", "warning",
			fmt.Sprintf("%d subtitle assignments are set to unmonitored and are skipped.", d.UnmonitoredOwners),
			"Turn subtitle monitoring on for those titles if they should get subtitles.")
	}
	if d.VerifiedMedia > 0 && len(d.Profiles) > 0 {
		if total(d.WantedByState) == 0 {
			add("never_evaluated", "blocking",
				"No media has been evaluated against a subtitle profile yet, so nothing is wanted.",
				"Wait for the next subtitle monitor run, or open the title's subtitle panel and re-evaluate it.")
		} else if d.WantedByState["wanted"] == 0 {
			add("nothing_wanted", "warning",
				"Every evaluated subtitle is already satisfied or ignored; nothing is queued to download.",
				"Add a language to the profile, or check whether embedded tracks already satisfy it.")
		}
	}
	if failed := d.OperationsByState["failed"]; failed > 0 {
		add("failed_operations", "warning",
			fmt.Sprintf("%d subtitle operations ended in failure%s.", failed, errorClassSummary(d.OperationsByErrorClass)),
			"Read the most recent failure messages below and fix the cause, then re-run the title's search.")
	}
	if !d.ProviderHealthWork.Present {
		add("monitor_not_scheduled", "blocking",
			"The recurring subtitle monitor work item does not exist, so queued subtitle work is never processed.",
			"Restart ArrGo; the monitor is scheduled at startup. If it stays missing, the scheduler failed to register it.")
	} else if d.ProviderHealthWork.State == "work.failed" || d.ProviderHealthWork.State == "work.cancelled" {
		add("monitor_failed", "blocking",
			fmt.Sprintf("The recurring subtitle monitor is in state %s: %s", d.ProviderHealthWork.State, d.ProviderHealthWork.LastError),
			"Fix the reported error and restart ArrGo to reschedule the monitor.")
	}
	return out
}

func (d Diagnostics) providerBlockers(now time.Time, add func(code, severity, summary, action string)) {
	if len(d.Providers) == 0 {
		add("no_provider", "blocking",
			"No subtitle provider is configured, so no subtitle can ever be searched or downloaded.",
			"Add the OpenSubtitles provider in Settings -> Subtitles and store its API key.")
		return
	}
	usable := 0
	for _, p := range d.Providers {
		switch {
		case !p.HasCredentials:
			add("provider_no_credentials", "blocking",
				fmt.Sprintf("Provider %q has no stored API key, so every request fails authentication.", p.Name),
				"Open the provider in Settings -> Subtitles, paste the opensubtitles.com API key, and use Test connection.")
		case !p.Enabled:
			add("provider_disabled", "warning",
				fmt.Sprintf("Provider %q is disabled and is skipped.", p.Name),
				"Enable the provider in Settings -> Subtitles if it should be used.")
		case p.Health == "auth_failed":
			add("provider_auth_failed", "blocking",
				fmt.Sprintf("Provider %q rejected the stored credentials: %s", p.Name, p.HealthMessage),
				"Replace the API key (and account username and password, if used) and run Test connection.")
		case p.Health == "unavailable":
			add("provider_unavailable", "warning",
				fmt.Sprintf("Provider %q is unavailable: %s", p.Name, p.HealthMessage),
				"Check network access to the provider; ArrGo retries automatically.")
		case p.Health == "quota_exhausted" || p.QuotaRemaining != nil && *p.QuotaRemaining <= 0:
			add("provider_quota_exhausted", "blocking",
				fmt.Sprintf("Provider %q has no download quota left: %s", p.Name, p.HealthMessage),
				"Add an OpenSubtitles account username and password to raise the limit, or wait for the quota to reset.")
		case p.RetryAfter != nil && p.RetryAfter.After(now):
			add("provider_rate_limited", "warning",
				fmt.Sprintf("Provider %q is rate limited until %s.", p.Name, p.RetryAfter.Format(time.RFC3339)),
				"No action needed; ArrGo resumes after that time.")
		default:
			usable++
		}
	}
	if usable == 0 {
		add("no_usable_provider", "blocking",
			"No configured subtitle provider is currently usable, so queued subtitle work cannot run.",
			"Resolve the provider problems listed above in Settings -> Subtitles.")
	}
}

func total(counts map[string]int) int {
	sum := 0
	for _, count := range counts {
		sum += count
	}
	return sum
}

func errorClassSummary(classes map[string]int) string {
	if len(classes) == 0 {
		return ""
	}
	keys := make([]string, 0, len(classes))
	for key := range classes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%s: %d", key, classes[key]))
	}
	return " (" + strings.Join(parts, ", ") + ")"
}
