package subtitlesapi

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/subtitles"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestProfilesCRUD(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	router := chi.NewRouter()
	New(subtitles.NewService(subtitles.NewRepository(db.DB))).RegisterRoutes(router)
	create := httptest.NewRequest(http.MethodPost, "/profiles", bytes.NewBufferString(`{"name":"English","enabled":true,"monitored":true,"languages":[{"code":"en"}],"kinds":["full"],"embeddedPolicy":"allowed"}`))
	create.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, create)
	if response.Code != http.StatusOK {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body.String())
	}
	list := httptest.NewRecorder()
	router.ServeHTTP(list, httptest.NewRequest(http.MethodGet, "/profiles", nil))
	if list.Code != http.StatusOK || !bytes.Contains(list.Body.Bytes(), []byte("English")) {
		t.Fatalf("list status=%d body=%s", list.Code, list.Body.String())
	}
}

func TestProviderWriteCannotExposeCredentialReference(t *testing.T) {
	var p subtitles.ProviderConfig
	if err := json.Unmarshal([]byte(`{"credentialRef":"secret"}`), &p); err != nil {
		t.Fatal(err)
	}
	if p.CredentialRef != "" {
		t.Fatal("credential reference must not be client writable")
	}
}

func TestSaveProviderHidesSecretsAndKeepsStoredCredentials(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	repo := subtitles.NewRepository(db.DB)
	router := chi.NewRouter()
	New(subtitles.NewService(repo)).RegisterRoutes(router)

	save := func(body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPut, "/providers", bytes.NewBufferString(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("save status=%d body=%s", response.Code, response.Body.String())
		}
		return response
	}

	first := save(`{"name":"OpenSubtitles","kind":"opensubtitles","baseUrl":"https://api.opensubtitles.com","enabled":true,"apiKey":"live-key","username":"operator","password":"live-pass"}`)
	var saved subtitles.ProviderConfig
	if err := json.Unmarshal(first.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}

	blank := save(`{"name":"OpenSubtitles","kind":"opensubtitles","baseUrl":"https://api.opensubtitles.com","enabled":true}`)
	for _, secret := range []string{"live-key", "operator", "live-pass", "apiKey", "password"} {
		if bytes.Contains(blank.Body.Bytes(), []byte(secret)) {
			t.Fatalf("response leaked %q: %s", secret, blank.Body.String())
		}
	}

	credentials, err := repo.ProviderCredentials(saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if credentials.APIKey != "live-key" || credentials.Username != "operator" || credentials.Password != "live-pass" {
		t.Fatalf("blank save must preserve stored credentials, got %+v", credentials)
	}

	list := httptest.NewRecorder()
	router.ServeHTTP(list, httptest.NewRequest(http.MethodGet, "/providers", nil))
	for _, secret := range []string{"live-key", "operator", "live-pass"} {
		if bytes.Contains(list.Body.Bytes(), []byte(secret)) {
			t.Fatalf("listing leaked %q: %s", secret, list.Body.String())
		}
	}
	if !bytes.Contains(list.Body.Bytes(), []byte(`"hasCredentials":true`)) {
		t.Fatalf("listing must report stored credentials: %s", list.Body.String())
	}
}

type stubProvider struct{ candidates []subtitles.Candidate }

func (stubProvider) Name() string { return "stub" }
func (stubProvider) Health(context.Context) subtitles.ProviderHealth {
	return subtitles.ProviderHealth{Healthy: true}
}
func (p stubProvider) Search(context.Context, subtitles.SearchRequest) ([]subtitles.Candidate, error) {
	return p.candidates, nil
}
func (stubProvider) Download(context.Context, subtitles.Candidate) ([]byte, error) {
	return []byte("1\n00:00:00,000 --> 00:00:01,000\nSubtitle\n"), nil
}

type contractFixture struct {
	router    *chi.Mux
	service   *subtitles.Service
	repo      *subtitles.Repository
	mediaID   int64
	movieID   int64
	profileID int
}

func seedContractFixture(t *testing.T) contractFixture {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`INSERT INTO movies (tmdb_id,title,year) VALUES (501,'Movie',2020)`); err != nil {
		t.Fatal(err)
	}
	var movieID int64
	if err := db.QueryRow(`SELECT id FROM movies WHERE tmdb_id=501`).Scan(&movieID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO fulfillment_intents (media_type,external_key,title,year,state,created_at,updated_at) VALUES ('movie','tmdb:501','Movie',2020,'intent_fulfilled','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	var intentID int64
	if err := db.QueryRow(`SELECT id FROM fulfillment_intents WHERE external_key='tmdb:501'`).Scan(&intentID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO fulfillment_verified_media_files (intent_id,path,size_bytes,kind,verified_at,content_digest) VALUES (?,'/media/Movie.2020.1080p.BluRay.x264-GRP.mkv',0,'movie','2026-01-01T00:00:00Z','version-a')`, intentID); err != nil {
		t.Fatal(err)
	}
	var mediaID int64
	if err := db.QueryRow(`SELECT id FROM fulfillment_verified_media_files WHERE intent_id=?`, intentID).Scan(&mediaID); err != nil {
		t.Fatal(err)
	}
	repo := subtitles.NewRepository(db.DB)
	service := subtitles.NewService(repo)
	profile := subtitles.SubtitleProfile{Name: "English", Enabled: true, Monitored: true, Languages: []subtitles.Language{{Code: "en"}}, Kinds: []subtitles.TrackKind{subtitles.TrackFull}, EmbeddedPolicy: subtitles.EmbeddedAllowed}
	if err := service.CreateProfile(&profile); err != nil {
		t.Fatal(err)
	}
	if err := service.AssignProfile(&subtitles.ProfileAssignment{OwnerKind: "movie", OwnerID: movieID, ProfileID: profile.ID, Monitored: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO subtitle_wanted (verified_media_file_id,profile_id,profile_revision,language,kind,hearing_impaired,state,source,reason_code,explanation) VALUES (?,?,?,'en','full',0,'wanted','profile','missing','no matching subtitle is present')`, mediaID, profile.ID, profile.Revision); err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	New(service).RegisterRoutes(router)
	return contractFixture{router: router, service: service, repo: repo, mediaID: mediaID, movieID: movieID, profileID: profile.ID}
}

func (f contractFixture) do(t *testing.T, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, target, bytes.NewBufferString(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	f.router.ServeHTTP(response, request)
	return response
}

func decodeObjects(t *testing.T, response *httptest.ResponseRecorder) []map[string]any {
	t.Helper()
	var out []map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v body=%s", err, response.Body.String())
	}
	return out
}

func requireKeys(t *testing.T, label string, object map[string]any, keys ...string) {
	t.Helper()
	for _, key := range keys {
		if _, ok := object[key]; !ok {
			t.Fatalf("%s missing key %q, got %v", label, key, object)
		}
	}
}

func TestOwnerMediaResponseUsesJSONNames(t *testing.T) {
	f := seedContractFixture(t)
	response := f.do(t, http.MethodGet, "/owners/movie/"+strconv.FormatInt(f.movieID, 10)+"/media", "")
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	for _, goName := range []string{"VerifiedMediaID", "OriginalAudio", "EmbeddedTracks", "ImportedTracks"} {
		if bytes.Contains(response.Body.Bytes(), []byte(`"`+goName+`"`)) {
			t.Fatalf("response leaks Go field name %q: %s", goName, response.Body.String())
		}
	}
	entries := decodeObjects(t, response)
	if len(entries) != 1 {
		t.Fatalf("expected one media status, got %d: %s", len(entries), response.Body.String())
	}
	requireKeys(t, "media status", entries[0], "media", "wanted", "files", "operations")
	media, ok := entries[0]["media"].(map[string]any)
	if !ok {
		t.Fatalf("media is not an object: %v", entries[0]["media"])
	}
	requireKeys(t, "media", media, "verifiedMediaFileId", "path", "digest", "title", "year", "season", "episode", "originalAudio", "audioKnown", "embeddedTracks", "importedTracks", "episodes")
	if media["verifiedMediaFileId"].(float64) != float64(f.mediaID) {
		t.Fatalf("verifiedMediaFileId=%v want %d", media["verifiedMediaFileId"], f.mediaID)
	}
	wanted, ok := entries[0]["wanted"].([]any)
	if !ok || len(wanted) != 1 {
		t.Fatalf("wanted rows missing: %v", entries[0]["wanted"])
	}
	requireKeys(t, "wanted", wanted[0].(map[string]any), "variant", "state", "source", "reasonCode", "explanation")
}

func TestEvaluateResponseIsEvaluationShape(t *testing.T) {
	f := seedContractFixture(t)
	response := f.do(t, http.MethodPost, "/media/"+strconv.FormatInt(f.mediaID, 10)+"/evaluate", `{"profileId":`+strconv.Itoa(f.profileID)+`}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var evaluation map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &evaluation); err != nil {
		t.Fatalf("decode: %v body=%s", err, response.Body.String())
	}
	requireKeys(t, "evaluation", evaluation, "mediaId", "profileId", "profileRevision", "wanted")
	rows, ok := evaluation["wanted"].([]any)
	if !ok || len(rows) == 0 {
		t.Fatalf("evaluation wanted rows missing: %s", response.Body.String())
	}
	row := rows[0].(map[string]any)
	requireKeys(t, "wanted row", row, "variant", "state", "source", "reasonCode", "explanation")
	requireKeys(t, "variant", row["variant"].(map[string]any), "language", "kind", "hearingImpaired")
}

func TestSearchReturnsCandidateShapeAndCandidatesAgree(t *testing.T) {
	f := seedContractFixture(t)
	provider := subtitles.ProviderConfig{Name: "Stub", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true, APIKey: "key"}
	if err := f.service.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	f.service.AttachProvider(provider.ID, stubProvider{candidates: []subtitles.Candidate{{
		ProviderID: "stub-1", Language: "en", Kind: subtitles.TrackFull, Title: "Movie", Year: 2020,
		MediaHash: "version-a", ReleaseName: "Movie.2020.1080p.BluRay.x264-GRP", ReleaseGroup: "GRP", DownloadCount: 400, Rating: 9, RuntimeSeconds: 7200,
	}}})
	body := `{"providerId":` + strconv.FormatInt(provider.ID, 10) + `,"profileId":` + strconv.Itoa(f.profileID) + `}`
	search := f.do(t, http.MethodPost, "/media/"+strconv.FormatInt(f.mediaID, 10)+"/search", body)
	if search.Code != http.StatusOK {
		t.Fatalf("search status=%d body=%s", search.Code, search.Body.String())
	}
	for _, goName := range []string{"Candidate", "Reasons", "Confidence"} {
		if bytes.Contains(search.Body.Bytes(), []byte(`"`+goName+`"`)) {
			t.Fatalf("search response leaks Go field name %q: %s", goName, search.Body.String())
		}
	}
	searched := decodeObjects(t, search)
	if len(searched) != 1 {
		t.Fatalf("expected one search candidate, got %d: %s", len(searched), search.Body.String())
	}
	requireKeys(t, "search candidate", searched[0], "id", "verifiedMediaFileId", "provider", "language", "kind", "hearingImpaired", "release", "score", "confidence", "rejected", "rejectionReason", "evidence")
	if searched[0]["confidence"] != "high" || searched[0]["rejected"] != false {
		t.Fatalf("search candidate lost match verdict: %s", search.Body.String())
	}

	listed := decodeObjects(t, f.do(t, http.MethodGet, "/media/"+strconv.FormatInt(f.mediaID, 10)+"/candidates", ""))
	if len(listed) != 1 {
		t.Fatalf("expected one stored candidate, got %d", len(listed))
	}
	searchKeys := make([]string, 0, len(searched[0]))
	for key := range searched[0] {
		searchKeys = append(searchKeys, key)
	}
	sort.Strings(searchKeys)
	listKeys := make([]string, 0, len(listed[0]))
	for key := range listed[0] {
		listKeys = append(listKeys, key)
	}
	sort.Strings(listKeys)
	if !reflect.DeepEqual(searchKeys, listKeys) {
		t.Fatalf("search keys %v differ from candidate list keys %v", searchKeys, listKeys)
	}
	if searched[0]["score"] != listed[0]["score"] || searched[0]["confidence"] != listed[0]["confidence"] {
		t.Fatalf("search verdict %v differs from stored verdict %v", searched[0], listed[0])
	}
}

func TestSearchWithUnavailableProviderReturnsServiceUnavailable(t *testing.T) {
	f := seedContractFixture(t)
	response := f.do(t, http.MethodPost, "/media/"+strconv.FormatInt(f.mediaID, 10)+"/search", `{"providerId":999,"profileId":`+strconv.Itoa(f.profileID)+`}`)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d want 503 body=%s", response.Code, response.Body.String())
	}
	if !bytes.Contains(response.Body.Bytes(), []byte(subtitles.ErrProviderDown.Error())) {
		t.Fatalf("response must carry the provider message: %s", response.Body.String())
	}
}

func TestMonitorUnknownAssignmentReturnsNotFound(t *testing.T) {
	f := seedContractFixture(t)
	response := f.do(t, http.MethodPatch, "/assignments/movie/987654", `{"monitored":false}`)
	if response.Code != http.StatusNotFound {
		t.Fatalf("status=%d want 404 body=%s", response.Code, response.Body.String())
	}
}

func TestEmptyListsSerializeAsArrays(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	router := chi.NewRouter()
	New(subtitles.NewService(subtitles.NewRepository(db.DB))).RegisterRoutes(router)
	for _, path := range []string{
		"/profiles",
		"/providers",
		"/assignments",
		"/media/1",
		"/media/1/candidates",
		"/owners/movie/1/media",
		"/events?mediaId=1",
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", path, response.Code, response.Body.String())
		}
		if body := strings.TrimSpace(response.Body.String()); body != "[]" {
			t.Fatalf("%s body=%s want []", path, body)
		}
	}
}

type unauthenticatedProvider struct{ stubProvider }

func (unauthenticatedProvider) Search(context.Context, subtitles.SearchRequest) ([]subtitles.Candidate, error) {
	return nil, subtitles.ErrProviderAuth
}

func TestProviderAuthFailureKeepsItsMessage(t *testing.T) {
	f := seedContractFixture(t)
	provider := subtitles.ProviderConfig{Name: "KeyOnly", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true, APIKey: "key"}
	if err := f.service.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	f.service.AttachProvider(provider.ID, unauthenticatedProvider{})
	body := `{"providerId":` + strconv.FormatInt(provider.ID, 10) + `,"profileId":` + strconv.Itoa(f.profileID) + `}`
	response := f.do(t, http.MethodPost, "/media/"+strconv.FormatInt(f.mediaID, 10)+"/search", body)
	if response.Code != http.StatusFailedDependency {
		t.Fatalf("status=%d want 424 body=%s", response.Code, response.Body.String())
	}
	if !bytes.Contains(response.Body.Bytes(), []byte(subtitles.ErrProviderAuth.Error())) {
		t.Fatalf("response must carry the provider message: %s", response.Body.String())
	}
}

func TestStatusReportsEmptyInstallAsNotReady(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	router := chi.NewRouter()
	New(subtitles.NewService(subtitles.NewRepository(db.DB))).RegisterRoutes(router)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/status", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var body subtitles.Diagnostics
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Ready {
		t.Fatal("an empty install must not report ready")
	}
	var codes []string
	for _, blocker := range body.Blockers {
		codes = append(codes, blocker.Code)
		if blocker.Action == "" {
			t.Fatalf("blocker %s has no operator action", blocker.Code)
		}
	}
	if !strings.Contains(strings.Join(codes, ","), "no_profile") {
		t.Fatalf("codes=%v", codes)
	}
	if strings.Contains(response.Body.String(), "apiKey") || strings.Contains(response.Body.String(), "password") {
		t.Fatal("status response must never carry credentials")
	}
}

func TestEvaluateAndSearchAcceptAnEmptyBody(t *testing.T) {
	f := seedContractFixture(t)
	media := "/media/" + strconv.FormatInt(f.mediaID, 10)
	evaluate := f.do(t, http.MethodPost, media+"/evaluate", "")
	if evaluate.Code != http.StatusOK {
		t.Fatalf("evaluate status=%d body=%s", evaluate.Code, evaluate.Body.String())
	}
	if !bytes.Contains(evaluate.Body.Bytes(), []byte(`"profileId":`+strconv.Itoa(f.profileID))) {
		t.Fatalf("evaluate did not resolve the assigned profile: %s", evaluate.Body.String())
	}
	provider := subtitles.ProviderConfig{Name: "Stub", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true, APIKey: "key"}
	if err := f.service.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	f.service.AttachProvider(provider.ID, stubProvider{candidates: []subtitles.Candidate{{
		ProviderID: "stub-1", Language: "en", Kind: subtitles.TrackFull, Title: "Movie", Year: 2020,
		ReleaseName: "Movie.2020.1080p.BluRay.x264-GRP", DownloadCount: 400, Rating: 9,
	}}})
	search := f.do(t, http.MethodPost, media+"/search", "")
	if search.Code != http.StatusOK {
		t.Fatalf("search status=%d body=%s", search.Code, search.Body.String())
	}
	if len(decodeObjects(t, search)) != 1 {
		t.Fatalf("search returned no candidate: %s", search.Body.String())
	}
}

// Every error an operator can read must say what happened and what to do, in
// plain words, without the vocabulary this package uses internally.
func TestOperatorFacingMessagesArePlainLanguage(t *testing.T) {
	jargon := []string{"media version", "publication", "reservoir", "operation class", "verified media", "content digest", "candidate", "idempotency", "profile revision"}
	for _, err := range []error{
		subtitles.ErrMediaReplaced,
		subtitles.ErrNoSafeCandidate,
		subtitles.ErrProviderAuth,
		subtitles.ErrProviderQuota,
		subtitles.ErrProviderRate,
		subtitles.ErrProviderDown,
		subtitles.ErrProviderCredentials,
		subtitles.ErrProfileInUse,
		subtitles.ErrAssignmentNotFound,
		subtitles.ErrNoProfile,
	} {
		message, status := errorResponse(err)
		if status < 400 || status > 599 {
			t.Fatalf("%v returned status %d", err, status)
		}
		lower := strings.ToLower(message)
		for _, word := range jargon {
			if strings.Contains(lower, word) {
				t.Fatalf("message %q uses internal vocabulary %q", message, word)
			}
		}
		if len(strings.Fields(message)) < 8 {
			t.Fatalf("message %q does not say what happened and what to do", message)
		}
	}
	if message, _ := errorResponse(subtitles.ErrMediaReplaced); !strings.Contains(message, "rescan the library") {
		t.Fatalf("replaced media must tell the operator what to do, got %q", message)
	}
}
