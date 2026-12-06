package intake

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

const maxIndexerBody = 64 << 10

// applicationVersions are sent as X-Application-Version: Prowlarr's app test
// fails without it and requires Radarr >= 4.0.4 and Sonarr >= 3.0.5
// (Prowlarr develop@49a3283 Applications/{Radarr/RadarrV3Proxy.cs,Sonarr/SonarrV3Proxy.cs} TestConnection).
var applicationVersions = map[App]string{Radarr: "5.0.0.0", Sonarr: "4.0.0.0"}

// arrCategories are the ArrGo categories a synced indexer searches.
var arrCategories = map[App]string{Radarr: indexer.CategoryMovies, Sonarr: indexer.CategoryTV}

// indexerFailure is FluentValidation's ValidationFailure as Radarr and Sonarr
// serialise it in a 400 body (Radarr.Http/ErrorManagement/RadarrErrorPipeline.cs).
type indexerFailure struct {
	PropertyName string `json:"propertyName"`
	ErrorMessage string `json:"errorMessage"`
	Severity     string `json:"severity"`
	IsWarning    bool   `json:"isWarning"`
}

type indexerTestResult struct {
	ID                 int64            `json:"id"`
	IsValid            bool             `json:"isValid"`
	ValidationFailures []indexerFailure `json:"validationFailures"`
}

type indexerHandler struct {
	app      App
	indexers *indexer.Service
}

func registerIndexerRoutes(r chi.Router, app App, deps Deps) {
	h := &indexerHandler{app: app, indexers: deps.Indexers}
	r.Group(func(r chi.Router) {
		r.Use(h.available)
		r.Get("/indexer", h.list)
		r.Post("/indexer", h.create)
		r.Get("/indexer/schema", h.schema)
		r.Post("/indexer/test", h.test)
		r.Post("/indexer/testall", h.testAll)
		r.Get("/indexer/{id}", h.get)
		r.Put("/indexer/{id}", h.update)
		r.Delete("/indexer/{id}", h.delete)
	})
}

func (h *indexerHandler) available(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Application-Version", applicationVersions[h.app])
		if h.indexers == nil {
			writeIndexerJSON(w, http.StatusServiceUnavailable, map[string]string{"message": "indexers unavailable"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *indexerHandler) list(w http.ResponseWriter, r *http.Request) {
	views, err := h.indexers.SyncedConfigurations(r.Context(), string(h.app))
	if err != nil {
		writeIndexerJSON(w, http.StatusServiceUnavailable, map[string]string{"message": "indexers unavailable"})
		return
	}
	resources := make([]indexerResource, 0, len(views))
	for _, view := range views {
		resources = append(resources, h.resource(view))
	}
	sort.SliceStable(resources, func(i, j int) bool { return resources[i].Name < resources[j].Name })
	writeIndexerJSON(w, http.StatusOK, resources)
}

func (h *indexerHandler) get(w http.ResponseWriter, r *http.Request) {
	id, ok := indexerID(w, r)
	if !ok {
		return
	}
	view, err := h.indexers.SyncedConfiguration(r.Context(), string(h.app), id)
	if err != nil {
		h.writeError(w, err)
		return
	}
	writeIndexerJSON(w, http.StatusOK, h.resource(view))
}

func (h *indexerHandler) schema(w http.ResponseWriter, _ *http.Request) {
	writeIndexerJSON(w, http.StatusOK, schemaResources(h.app))
}

// create answers 201 like Radarr's ProviderControllerBase.CreateProvider. It
// never probes, so forceSave changes nothing; an endpoint the app already
// synced is updated in place, which keeps Prowlarr's retries idempotent.
func (h *indexerHandler) create(w http.ResponseWriter, r *http.Request) {
	h.save(w, r, 0, http.StatusCreated)
}

// update answers 202 like Radarr's ProviderControllerBase.UpdateProvider.
func (h *indexerHandler) update(w http.ResponseWriter, r *http.Request) {
	id, ok := indexerID(w, r)
	if !ok {
		return
	}
	h.save(w, r, id, http.StatusAccepted)
}

func (h *indexerHandler) save(w http.ResponseWriter, r *http.Request, id int64, status int) {
	resource, ok := decodeIndexerResource(w, r)
	if !ok {
		return
	}
	configuration, failures := h.configuration(resource, true)
	if id == 0 && configuration.Kind == "torznab" && configuration.APIKey == "" {
		failures = append(failures, failure("ApiKey", "'API Key' must not be empty."))
	}
	if len(failures) > 0 {
		writeIndexerJSON(w, http.StatusBadRequest, failures)
		return
	}
	configuration.ID = id
	view, err := h.indexers.SaveSyncedConfiguration(r.Context(), configuration)
	if err != nil {
		h.writeError(w, err)
		return
	}
	writeIndexerJSON(w, status, h.resource(view))
}

func (h *indexerHandler) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := indexerID(w, r)
	if !ok {
		return
	}
	if err := h.indexers.DeleteSyncedConfiguration(r.Context(), string(h.app), id); err != nil {
		h.writeError(w, err)
		return
	}
	writeIndexerJSON(w, http.StatusOK, struct{}{})
}

// test probes the posted resource without saving it and answers 204, or 400
// with the failures, like Radarr's ProviderControllerBase.Test.
func (h *indexerHandler) test(w http.ResponseWriter, r *http.Request) {
	resource, ok := decodeIndexerResource(w, r)
	if !ok {
		return
	}
	configuration, failures := h.configuration(resource, false)
	if len(failures) > 0 {
		writeIndexerJSON(w, http.StatusBadRequest, failures)
		return
	}
	configuration.ID = resource.ID
	if err := h.indexers.ProbeDraft(r.Context(), configuration); err != nil {
		writeIndexerJSON(w, http.StatusBadRequest, []indexerFailure{probeFailure(err)})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// testAll probes this app's enabled synced indexers and answers 200, or 400
// when any failed, like Radarr's ProviderControllerBase.TestAll.
func (h *indexerHandler) testAll(w http.ResponseWriter, r *http.Request) {
	views, err := h.indexers.SyncedConfigurations(r.Context(), string(h.app))
	if err != nil {
		writeIndexerJSON(w, http.StatusServiceUnavailable, map[string]string{"message": "indexers unavailable"})
		return
	}
	results := make([]indexerTestResult, 0, len(views))
	status := http.StatusOK
	for _, view := range views {
		if !view.Enabled {
			continue
		}
		result := indexerTestResult{ID: view.ID, IsValid: true, ValidationFailures: []indexerFailure{}}
		if view.Kind != indexer.KindNewznab {
			if _, err := h.indexers.TestConnection(r.Context(), view.ID); err != nil {
				result.IsValid = false
				result.ValidationFailures = append(result.ValidationFailures, probeFailure(err))
				status = http.StatusBadRequest
			}
		}
		results = append(results, result)
	}
	writeIndexerJSON(w, status, results)
}

// configuration validates a posted resource and maps it to a synced indexer.
// A masked or empty API key is left blank so the stored key is kept.
func (h *indexerHandler) configuration(resource indexerResource, saving bool) (indexer.Configuration, []indexerFailure) {
	failures := make([]indexerFailure, 0)
	kind, ok := implementations[resource.Implementation]
	if !ok {
		return indexer.Configuration{}, []indexerFailure{failure("Implementation", "Unknown indexer implementation; ArrGo accepts Torznab and Newznab.")}
	}
	name := strings.TrimSpace(resource.Name)
	if name == "" {
		failures = append(failures, failure("Name", "'Name' must not be empty."))
	}
	if saving && (resource.Priority < 1 || resource.Priority > 50) {
		failures = append(failures, failure("Priority", "'Priority' must be between 1 and 50."))
	}

	values := make(map[string]json.RawMessage)
	for _, field := range resource.Fields {
		if field.Name != "apiKey" && len(field.Value) > 0 && hasField(h.app, kind, field.Name) {
			values[field.Name] = field.Value
		}
	}
	baseURL, ok := stringField(resource.Fields, "baseUrl")
	if !ok || !isRootURL(baseURL) {
		failures = append(failures, failure("BaseUrl", "Must be a valid http(s) URL without credentials, query or fragment."))
	}
	apiPath, ok := stringField(resource.Fields, "apiPath")
	if !ok {
		failures = append(failures, failure("ApiPath", "'API Path' must be text."))
	}
	if apiPath == "" {
		apiPath = "/api"
	}
	if !strings.HasPrefix(apiPath, "/") || strings.ContainsAny(apiPath, "?#") {
		failures = append(failures, failure("ApiPath", "'API Path' must be a path starting with /."))
	}
	apiKey, ok := stringField(resource.Fields, "apiKey")
	if !ok {
		failures = append(failures, failure("ApiKey", "'API Key' must be text."))
	}
	if apiKey == maskedAPIKey {
		apiKey = ""
	}
	if len(failures) > 0 {
		return indexer.Configuration{}, failures
	}

	tags := resource.Tags
	if tags == nil {
		tags = []int{}
	}
	state, err := json.Marshal(arrIndexerState{
		Name: name, EnableRss: resource.EnableRss, EnableAutomaticSearch: resource.EnableAutomaticSearch,
		EnableInteractiveSearch: resource.EnableInteractiveSearch, Priority: resource.Priority, Tags: tags,
		DownloadClientID: resource.DownloadClientID, Fields: values,
	})
	if err != nil {
		return indexer.Configuration{}, []indexerFailure{failure("", "Invalid indexer fields.")}
	}
	return indexer.Configuration{
		Kind:        kind,
		Name:        name,
		BaseURL:     strings.TrimRight(baseURL, "/") + apiPath,
		APIKey:      apiKey,
		Enabled:     resource.EnableRss || resource.EnableAutomaticSearch || resource.EnableInteractiveSearch,
		Categories:  []string{arrCategories[h.app]},
		RateLimit:   time.Second,
		Timeout:     30 * time.Second,
		Source:      indexer.SourceProwlarr,
		ArrApp:      string(h.app),
		ArrResource: state,
	}, nil
}

// resource renders a stored synced indexer the way Radarr/Sonarr return it,
// echoing Prowlarr's own values so its change detection sees no difference.
func (h *indexerHandler) resource(view indexer.ConfigurationView) indexerResource {
	var state arrIndexerState
	if err := json.Unmarshal(view.ArrResource, &state); err != nil || state.Name == "" {
		state = arrIndexerState{Name: view.Name}
	}
	resource := newResource(h.app, view.Kind)
	resource.ID = view.ID
	resource.Name = state.Name
	resource.Fields = schemaFields(h.app, view.Kind, state.Fields)
	for i := range resource.Fields {
		if resource.Fields[i].Name == "apiKey" && view.HasAPIKey {
			resource.Fields[i].Value = json.RawMessage(strconv.Quote(maskedAPIKey))
		}
	}
	if state.Tags != nil {
		resource.Tags = state.Tags
	}
	resource.EnableRss = state.EnableRss
	resource.EnableAutomaticSearch = state.EnableAutomaticSearch
	resource.EnableInteractiveSearch = state.EnableInteractiveSearch
	resource.Priority = state.Priority
	resource.DownloadClientID = state.DownloadClientID
	return resource
}

func (h *indexerHandler) writeError(w http.ResponseWriter, err error) {
	if errors.Is(err, indexer.ErrConfigurationNotFound) {
		writeIndexerJSON(w, http.StatusNotFound, map[string]string{"message": "NotFound"})
		return
	}
	writeIndexerJSON(w, http.StatusBadRequest, []indexerFailure{failure("", "Invalid indexer configuration.")})
}

func decodeIndexerResource(w http.ResponseWriter, r *http.Request) (indexerResource, bool) {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxIndexerBody))
	var resource indexerResource
	if err := decoder.Decode(&resource); err != nil || decoder.More() {
		writeIndexerJSON(w, http.StatusBadRequest, []indexerFailure{failure("", "Request body must be one indexer resource.")})
		return indexerResource{}, false
	}
	return resource, true
}

// stringField reads a text field; a missing or null field is "".
func stringField(fields []indexerField, name string) (string, bool) {
	for _, field := range fields {
		if field.Name != name {
			continue
		}
		if len(field.Value) == 0 || string(field.Value) == "null" {
			return "", true
		}
		var value string
		if err := json.Unmarshal(field.Value, &value); err != nil {
			return "", false
		}
		return strings.TrimSpace(value), true
	}
	return "", true
}

func isRootURL(value string) bool {
	endpoint, err := url.Parse(value)
	return err == nil && (endpoint.Scheme == "http" || endpoint.Scheme == "https") && endpoint.Host != "" &&
		endpoint.User == nil && endpoint.RawQuery == "" && !endpoint.ForceQuery && endpoint.Fragment == ""
}

func probeFailure(err error) indexerFailure {
	message := "request unavailable"
	var indexerErr *indexer.Error
	if errors.As(err, &indexerErr) && indexerErr.Msg != "" {
		message = indexerErr.Msg
	}
	return failure("", "Unable to connect to indexer: "+message+".")
}

func failure(property, message string) indexerFailure {
	return indexerFailure{PropertyName: property, ErrorMessage: message, Severity: "error"}
}

func indexerID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeIndexerJSON(w, http.StatusNotFound, map[string]string{"message": "NotFound"})
		return 0, false
	}
	return id, true
}

func writeIndexerJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
