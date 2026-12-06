package admin

import (
	"encoding/json"
	"errors"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

func (h *Handler) handleIndexerSearch(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query().Get("q")
	if query == "" {
		http.Error(w, "query parameter 'q' is required", http.StatusBadRequest)
		return
	}

	opts := indexer.SearchOptions{
		SortBy:   r.URL.Query().Get("sortBy"),
		Category: r.URL.Query().Get("category"),
	}

	if pageStr := r.URL.Query().Get("page"); pageStr != "" {
		if p, err := strconv.Atoi(pageStr); err == nil {
			opts.Page = p
		}
	}

	var results []indexer.Torrent
	var err error
	if h.managedIndexers != nil {
		results, _, err = h.managedIndexers.SearchAll(r.Context(), query, opts)
	} else if h.indexer != nil {
		results, err = h.indexer.SearchAll(query, opts)
	} else {
		results = []indexer.Torrent{}
	}
	if err != nil {
		http.Error(w, "indexer search unavailable", http.StatusServiceUnavailable)
		return
	}

	renderJSON(w, results)
}

// handleNormalizedIndexerSearch is observation-only: it returns parsed candidates and grabs nothing.
func (h *Handler) handleNormalizedIndexerSearch(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query().Get("q")
	if query == "" {
		http.Error(w, "query parameter 'q' is required", http.StatusBadRequest)
		return
	}
	opts := indexer.SearchOptions{
		SortBy:   r.URL.Query().Get("sortBy"),
		Category: r.URL.Query().Get("category"),
	}
	if pageStr := r.URL.Query().Get("page"); pageStr != "" {
		if page, err := strconv.Atoi(pageStr); err == nil {
			opts.Page = page
		}
	}

	target, err := normalizedSearchTarget(query, r.URL.Query(), &opts)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	var policy *indexer.Policy
	if profileID := r.URL.Query().Get("profileId"); profileID != "" {
		id, err := strconv.Atoi(profileID)
		if err != nil || id <= 0 {
			http.Error(w, "invalid quality profile ID", http.StatusBadRequest)
			return
		}
		if h.qualityService == nil {
			http.Error(w, "quality profiles unavailable", http.StatusServiceUnavailable)
			return
		}
		profile, err := h.qualityService.Get(id)
		if err != nil {
			http.Error(w, "quality profiles unavailable", http.StatusServiceUnavailable)
			return
		}
		if profile == nil {
			http.Error(w, "quality profile not found", http.StatusNotFound)
			return
		}
		resolved := profile.EvaluationPolicy()
		resolved.EvaluatedAt = time.Now().UTC()
		resolved.Target = target
		policy = &resolved
	}

	var results []indexer.Torrent
	if h.managedIndexers != nil {
		results, _, err = h.managedIndexers.SearchAllRaw(r.Context(), query, opts)
	} else if h.indexer != nil {
		results, err = h.indexer.SearchAllRaw(r.Context(), query, opts)
	} else {
		results = []indexer.Torrent{}
	}
	if err != nil {
		http.Error(w, "indexer search unavailable", http.StatusServiceUnavailable)
		return
	}
	candidates := indexer.NormalizeCandidates(results)
	if policy != nil {
		for i := range candidates {
			evaluation := indexer.EvaluatePolicy(candidates[i], *policy)
			candidates[i].QualityID = evaluation.QualityID
			candidates[i].Evaluation = &evaluation
		}
	}
	renderJSON(w, candidates)
}

func (h *Handler) handleListIndexers(w http.ResponseWriter, r *http.Request) {
	type indexerInfo struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}

	if h.managedIndexers != nil {
		configurations, err := h.managedIndexers.ListConfigurations(r.Context())
		if err != nil {
			http.Error(w, "indexer configuration unavailable", http.StatusServiceUnavailable)
			return
		}
		info := make([]indexerInfo, 0, len(configurations))
		for _, configuration := range configurations {
			info = append(info, indexerInfo{Name: configuration.Kind, Enabled: configuration.Enabled})
		}
		renderJSON(w, info)
		return
	}

	renderJSON(w, []indexerInfo{})
}

type managedIndexerRequest struct {
	Kind        *string   `json:"kind"`
	Name        *string   `json:"name"`
	BaseURL     *string   `json:"baseUrl"`
	APIKey      *string   `json:"apiKey"`
	Cookie      *string   `json:"cookie"`
	Enabled     *bool     `json:"enabled"`
	Categories  *[]string `json:"categories"`
	RateLimitMS *int64    `json:"rateLimitMs"`
	TimeoutMS   *int64    `json:"timeoutMs"`
}

func (h *Handler) handleManagedIndexers(w http.ResponseWriter, r *http.Request) {
	if h.managedIndexers == nil {
		http.Error(w, "managed indexers unavailable", http.StatusServiceUnavailable)
		return
	}
	configurations, err := h.managedIndexers.ListConfigurations(r.Context())
	if err != nil {
		http.Error(w, "indexer configuration unavailable", http.StatusServiceUnavailable)
		return
	}
	renderJSON(w, configurations)
}

// handleIndexerDefaults serves the shipped name/endpoint catalog so the
// editor only asks for credentials when adding a predefined indexer.
func (h *Handler) handleIndexerDefaults(w http.ResponseWriter, _ *http.Request) {
	renderJSON(w, indexer.Defaults)
}

func (h *Handler) handleCreateManagedIndexer(w http.ResponseWriter, r *http.Request) {
	if h.managedIndexers == nil {
		http.Error(w, "managed indexers unavailable", http.StatusServiceUnavailable)
		return
	}
	request, ok := decodeManagedIndexerRequest(w, r)
	if !ok {
		return
	}
	configuration, err := applyManagedIndexerRequest(indexer.ConfigurationView{}, request)
	if err != nil {
		http.Error(w, "invalid indexer configuration", http.StatusBadRequest)
		return
	}
	configuration = applyIndexerDefaults(configuration)
	view, err := h.managedIndexers.CreateConfiguration(r.Context(), configuration)
	if err != nil {
		writeManagedIndexerError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	renderJSON(w, view)
}

func (h *Handler) handleUpdateManagedIndexer(w http.ResponseWriter, r *http.Request) {
	if h.managedIndexers == nil {
		http.Error(w, "managed indexers unavailable", http.StatusServiceUnavailable)
		return
	}
	id, ok := managedIndexerID(w, r)
	if !ok {
		return
	}
	current, err := h.managedIndexers.GetConfiguration(r.Context(), id)
	if err != nil {
		writeManagedIndexerError(w, err)
		return
	}
	request, ok := decodeManagedIndexerRequest(w, r)
	if !ok {
		return
	}
	configuration, err := applyManagedIndexerRequest(current, request)
	if err != nil {
		http.Error(w, "invalid indexer configuration", http.StatusBadRequest)
		return
	}
	configuration.ID = id
	view, err := h.managedIndexers.UpdateConfiguration(r.Context(), configuration)
	if err != nil {
		writeManagedIndexerError(w, err)
		return
	}
	renderJSON(w, view)
}

func (h *Handler) handleDeleteManagedIndexer(w http.ResponseWriter, r *http.Request) {
	if h.managedIndexers == nil {
		http.Error(w, "managed indexers unavailable", http.StatusServiceUnavailable)
		return
	}
	id, ok := managedIndexerID(w, r)
	if !ok {
		return
	}
	if err := h.managedIndexers.DeleteConfiguration(r.Context(), id); err != nil {
		writeManagedIndexerError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleTestManagedIndexer(w http.ResponseWriter, r *http.Request) {
	if h.managedIndexers == nil {
		http.Error(w, "managed indexers unavailable", http.StatusServiceUnavailable)
		return
	}
	id, ok := managedIndexerID(w, r)
	if !ok {
		return
	}
	view, err := h.managedIndexers.TestConnection(r.Context(), id)
	if err != nil {
		if errors.Is(err, indexer.ErrConfigurationNotFound) {
			http.Error(w, "indexer configuration not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	renderJSON(w, view)
}

func decodeManagedIndexerRequest(w http.ResponseWriter, r *http.Request) (managedIndexerRequest, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var request managedIndexerRequest
	if err := decoder.Decode(&request); err != nil {
		http.Error(w, "invalid indexer configuration", http.StatusBadRequest)
		return managedIndexerRequest{}, false
	}
	if decoder.More() {
		http.Error(w, "invalid indexer configuration", http.StatusBadRequest)
		return managedIndexerRequest{}, false
	}
	return request, true
}

const maxManagedIndexerMilliseconds int64 = 300000

func applyManagedIndexerRequest(current indexer.ConfigurationView, request managedIndexerRequest) (indexer.Configuration, error) {
	configuration := indexer.Configuration{
		Kind:       current.Kind,
		Name:       current.Name,
		BaseURL:    current.BaseURL,
		Enabled:    current.Enabled,
		Categories: append([]string(nil), current.Categories...),
		RateLimit:  time.Duration(current.RateLimitMS) * time.Millisecond,
		Timeout:    time.Duration(current.TimeoutMS) * time.Millisecond,
	}
	if request.Kind != nil {
		configuration.Kind = *request.Kind
	}
	if request.Name != nil {
		configuration.Name = *request.Name
	}
	if request.BaseURL != nil {
		configuration.BaseURL = *request.BaseURL
	}
	if request.APIKey != nil {
		configuration.APIKey = *request.APIKey
	}
	if request.Cookie != nil {
		configuration.Cookie = *request.Cookie
	}
	if request.Enabled != nil {
		configuration.Enabled = *request.Enabled
	}
	if request.Categories != nil {
		configuration.Categories = append([]string(nil), (*request.Categories)...)
	}
	if request.RateLimitMS != nil {
		if !validManagedIndexerMilliseconds(*request.RateLimitMS) {
			return indexer.Configuration{}, errors.New("invalid rate limit")
		}
		configuration.RateLimit = time.Duration(*request.RateLimitMS) * time.Millisecond
	}
	if request.TimeoutMS != nil {
		if !validManagedIndexerMilliseconds(*request.TimeoutMS) {
			return indexer.Configuration{}, errors.New("invalid timeout")
		}
		configuration.Timeout = time.Duration(*request.TimeoutMS) * time.Millisecond
	}
	return configuration, nil
}

func validManagedIndexerMilliseconds(value int64) bool {
	return value >= 1 && value <= maxManagedIndexerMilliseconds
}

// applyIndexerDefaults fills the shipped name/endpoint for a new predefined
// indexer so the operator only picks a kind and enters credentials. Kinds
// without a shipped endpoint (Torznab) keep what the operator supplied. Omitted
// timing limits default like the YAML bootstrap path does.
func applyIndexerDefaults(configuration indexer.Configuration) indexer.Configuration {
	if configuration.BaseURL == "" || configuration.Name == "" {
		if def, ok := indexer.DefaultFor(configuration.Kind); ok {
			if configuration.BaseURL == "" {
				configuration.BaseURL = def.BaseURL
			}
			if configuration.Name == "" {
				configuration.Name = def.Name
			}
		}
	}
	if configuration.RateLimit <= 0 {
		configuration.RateLimit = time.Second
	}
	if configuration.Timeout <= 0 {
		configuration.Timeout = 30 * time.Second
	}
	return configuration
}

func managedIndexerID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid indexer configuration ID", http.StatusBadRequest)
		return 0, false
	}
	return id, true
}

func writeManagedIndexerError(w http.ResponseWriter, err error) {
	if errors.Is(err, indexer.ErrConfigurationNotFound) {
		http.Error(w, "indexer configuration not found", http.StatusNotFound)
		return
	}
	if errors.Is(err, indexer.ErrReadOnlyConfiguration) {
		http.Error(w, "indexer is managed by Prowlarr; change it in Prowlarr", http.StatusConflict)
		return
	}
	if indexer.KindOf(err) == indexer.ErrKindUnavailable {
		http.Error(w, "indexer configuration unavailable", http.StatusServiceUnavailable)
		return
	}
	http.Error(w, "invalid indexer configuration", http.StatusBadRequest)
}

func normalizedSearchTarget(query string, params url.Values, opts *indexer.SearchOptions) (*indexer.Target, error) {
	parsedQuery := parser.Parse(query)
	target := &indexer.Target{Kind: indexer.TargetMovie, Titles: []string{parsedQuery.Title}, Year: parsedQuery.Year}
	if parsedQuery.Title == "" {
		target.Titles = []string{query}
	}
	if parsedQuery.MediaKind == parser.MediaKindEpisode || parsedQuery.MediaKind == parser.MediaKindSeasonPack {
		target.Kind, target.Season, target.Episode = indexer.TargetEpisode, parsedQuery.Season, parsedQuery.Episode
		target.AirDate, target.AbsoluteEpisode = parsedQuery.AirDate, parsedQuery.AbsoluteEpisode
	}

	switch kind := params.Get("kind"); kind {
	case "":
	case string(indexer.TargetMovie):
		target.Kind, target.Season, target.Episode, target.AirDate, target.AbsoluteEpisode = indexer.TargetMovie, 0, 0, "", 0
		opts.MediaKind = kind
	case string(indexer.TargetEpisode):
		target.Kind = indexer.TargetEpisode
		opts.MediaKind = kind
	default:
		return nil, errors.New("invalid kind: want movie or episode")
	}
	for _, field := range []struct {
		name string
		dest *int
		sink *int
	}{
		{"season", &target.Season, &opts.Season},
		{"episode", &target.Episode, &opts.Episode},
		{"year", &target.Year, &opts.Year},
	} {
		raw := params.Get(field.name)
		if raw == "" {
			continue
		}
		value, err := strconv.Atoi(raw)
		if err != nil || value < 0 {
			return nil, errors.New("invalid " + field.name)
		}
		*field.dest, *field.sink = value, value
	}
	if imdbID := params.Get("imdbId"); imdbID != "" {
		target.ImdbID, opts.ImdbID = imdbID, imdbID
	}
	return target, nil
}
